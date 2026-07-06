package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"github.com/nxadm/tail"
	"github.com/torbenfreise/h2pcontrol-manager/internal/logging"
	"github.com/torbenfreise/h2pcontrol-manager/internal/registry"

	managergrpc "buf.build/gen/go/beyer-labs/h2pcontrol/grpc/go/h2pcontrol/manager/v1/managerv1grpc"
	managerpb "buf.build/gen/go/beyer-labs/h2pcontrol/protocolbuffers/go/h2pcontrol/manager/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/peer"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type server struct {
	managergrpc.UnimplementedManagerServiceServer
	registry   *registry.Registry
	grpcServer *grpc.Server
	logPath    string
}

func (s *server) Register(ctx context.Context, in *managerpb.RegisterRequest) (*managerpb.RegisterResponse, error) {
	peerInfo, _ := peer.FromContext(ctx)
	return s.registry.RegisterService(in, peerInfo.Addr.String())
}

func (s *server) List(_ context.Context, _ *managerpb.ListRequest) (*managerpb.ListResponse, error) {
	return s.registry.List()
}

func (s *server) Watch(_ *managerpb.WatchRequest, stream grpc.ServerStreamingServer[managerpb.WatchResponse]) error {
	id, ch := s.registry.Subscribe()
	defer s.registry.Unsubscribe(id)

	send := func() error {
		resp, err := s.registry.List()
		if err != nil {
			return err
		}
		return stream.Send(&managerpb.WatchResponse{Services: resp.GetServices()})
	}

	if err := send(); err != nil {
		return err
	}

	for {
		select {
		case <-stream.Context().Done():
			return nil
		case <-ch:
			if err := send(); err != nil {
				return err
			}
		}
	}
}

func (s *server) StreamLogs(req *managerpb.StreamLogsRequest, stream grpc.ServerStreamingServer[managerpb.StreamLogsResponse]) error {
	follow := req.GetFollow()

	var location *tail.SeekInfo
	switch {
	case req.HasTail():
		offset, err := offsetOfLastN(s.logPath, req.GetTail())
		if err != nil {
			return fmt.Errorf("compute tail offset: %w", err)
		}
		location = &tail.SeekInfo{Offset: offset, Whence: io.SeekStart}
	case follow:
		location = &tail.SeekInfo{Offset: 0, Whence: io.SeekEnd}
	default:
		// Neither tail nor follow are set ->  start from the beginning
		location = &tail.SeekInfo{Offset: 0, Whence: io.SeekStart}
	}

	t, err := tail.TailFile(s.logPath, tail.Config{
		Follow:    follow,
		ReOpen:    follow,
		Poll:      follow,
		MustExist: true,
		Location:  location,
	})
	if err != nil {
		return fmt.Errorf("tail log file: %w", err)
	}
	defer func() { _ = t.Stop() }()

	for {
		select {
		case <-stream.Context().Done():
			return nil
		case line, ok := <-t.Lines:
			if !ok {
				return nil
			}
			if line.Err != nil {
				return line.Err
			}
			entry, err := parseJSONLogLine(line.Text)
			if err != nil {
				continue
			}
			if err := stream.Send(&managerpb.StreamLogsResponse{Entry: entry}); err != nil {
				return err
			}
		}
	}
}

// offsetOfLastN returns the byte offset of the start of the Nth-to-last line in the file.
func offsetOfLastN(path string, n int64) (int64, error) {
	if n < 0 {
		return 0, nil // all lines
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()

	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return size, nil // no lines
	}
	// Read file in chunks to save memory
	const chunkSize = 8192
	buf := make([]byte, chunkSize)
	count := int64(0)
	pos := size

	for pos > 0 {
		readSize := int64(chunkSize)
		if readSize > pos {
			readSize = pos
		}
		pos -= readSize
		if _, err := f.ReadAt(buf[:readSize], pos); err != nil {
			return 0, err
		}
		for i := readSize - 1; i >= 0; i-- {
			if buf[i] == '\n' {
				count++
				if count == n {
					return pos + i + 1, nil
				}
			}
		}
	}
	return 0, nil
}

func parseJSONLogLine(text string) (*managerpb.LogEntry, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return nil, err
	}

	var ts time.Time
	if v, ok := raw["time"]; ok {
		_ = json.Unmarshal(v, &ts)
		delete(raw, "time")
	}
	var level string
	if v, ok := raw["level"]; ok {
		_ = json.Unmarshal(v, &level)
		delete(raw, "level")
	}
	var msg string
	if v, ok := raw["msg"]; ok {
		_ = json.Unmarshal(v, &msg)
		delete(raw, "msg")
	}
	var service string
	if v, ok := raw["service"]; ok {
		_ = json.Unmarshal(v, &service)
		delete(raw, "service")
	}

	var attrs []*managerpb.Attr
	for key, val := range raw {
		av := &managerpb.AttrValue{}
		var s string
		if err := json.Unmarshal(val, &s); err == nil {
			av.SetStringValue(s)
		} else {
			av.SetStringValue(string(val))
		}
		attrs = append(attrs, managerpb.Attr_builder{Key: key, Value: av}.Build())
	}

	return managerpb.LogEntry_builder{
		ServiceName: service,
		Level:       slogLevelStringToProto(level),
		Message:     msg,
		Timestamp:   timestamppb.New(ts),
		Attrs:       attrs,
	}.Build(), nil
}

func slogLevelStringToProto(s string) managerpb.Level {
	switch strings.ToUpper(s) {
	case "DEBUG":
		return managerpb.Level_LEVEL_DEBUG
	case "INFO":
		return managerpb.Level_LEVEL_INFO
	case "WARN", "WARNING":
		return managerpb.Level_LEVEL_WARN
	case "ERROR":
		return managerpb.Level_LEVEL_ERROR
	default:
		return managerpb.Level_LEVEL_INFO
	}
}

const (
	heartbeatInterval   = 2 * time.Second
	maxMissedHeartbeats = 3
)

func protoLevelToSlog(l managerpb.Level) slog.Level {
	switch l {
	case managerpb.Level_LEVEL_DEBUG:
		return slog.LevelDebug
	case managerpb.Level_LEVEL_WARN:
		return slog.LevelWarn
	case managerpb.Level_LEVEL_ERROR:
		return slog.LevelError
	case managerpb.Level_LEVEL_INFO, managerpb.Level_LEVEL_UNSPECIFIED:
		return slog.LevelInfo
	default:
		return slog.LevelInfo
	}
}

func (s *server) Log(stream grpc.ClientStreamingServer[managerpb.LogRequest, managerpb.LogResponse]) error {
	peerInfo, _ := peer.FromContext(stream.Context())
	addr := peerInfo.Addr.String()
	recvCh := make(chan *managerpb.LogRequest)
	errCh := make(chan error, 1)

	go func() {
		for {
			logStatement, err := stream.Recv()
			if err != nil {
				errCh <- err
				return
			}
			recvCh <- logStatement
		}
	}()

	for {
		select {
		case <-stream.Context().Done():
			return nil
		case logRequest := <-recvCh:
			logStatement := logRequest.GetEntry()
			level := protoLevelToSlog(logStatement.GetLevel())
			rec := slog.NewRecord(logStatement.GetTimestamp().AsTime(), level, logStatement.GetMessage(), 0)
			rec.AddAttrs(slog.String("service", logStatement.GetServiceName()))
			for _, attr := range logStatement.GetAttrs() {
				key := attr.GetKey()
				v := attr.GetValue()
				switch {
				case v.HasIntValue():
					rec.AddAttrs(slog.Int64(key, v.GetIntValue()))
				case v.HasDoubleValue():
					rec.AddAttrs(slog.Float64(key, v.GetDoubleValue()))
				case v.HasBoolValue():
					rec.AddAttrs(slog.Bool(key, v.GetBoolValue()))
				default:
					rec.AddAttrs(slog.String(key, v.GetStringValue()))
				}
			}
			_ = slog.Default().Handler().Handle(stream.Context(), rec)

		case err := <-errCh:
			slog.Debug("log stream closed", "service", "manager", "name", s.registry.ServiceName(addr), "addr", addr, "error", err)
			_ = stream.SendAndClose(&managerpb.LogResponse{})
			return nil
		}
	}
}

func (s *server) Heartbeat(stream grpc.BidiStreamingServer[managerpb.HeartbeatRequest, managerpb.HeartbeatResponse]) error {
	peerInfo, _ := peer.FromContext(stream.Context())
	addr := peerInfo.Addr.String()

	recvCh := make(chan *managerpb.HeartbeatRequest)
	errCh := make(chan error, 1)

	// Receive client pings in background
	go func() {
		for {
			ping, err := stream.Recv()
			if err != nil {
				errCh <- err
				return
			}
			recvCh <- ping
		}
	}()

	missed := 0
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case ping := <-recvCh:
			missed = 0
			s.registry.UpdateHeartbeat(addr, ping.GetHealthy())
			slog.Debug("received heartbeat", "service", "manager", "name", s.registry.ServiceName(addr), "addr", addr)

		case err := <-errCh:
			slog.Debug("heartbeat stream closed", "service", "manager", "name", s.registry.ServiceName(addr), "addr", addr, "error", err)
			s.registry.RemoveService(addr)
			return nil

		case <-ticker.C:
			pong := &managerpb.HeartbeatResponse{}
			if err := stream.Send(pong); err != nil {
				slog.Error("error sending heartbeat", "service", "manager", "name", s.registry.ServiceName(addr), "addr", addr, "error", err)
				s.registry.RemoveService(addr)
				return nil
			}
			missed++
			if missed >= maxMissedHeartbeats {
				slog.Warn("removing service, no heartbeat received", "service", "manager", "name", s.registry.ServiceName(addr), "addr", addr, "missed", missed)
				s.registry.RemoveService(addr)
				return nil
			}
		}
	}
}

func RunServer(port int) error {
	logPath, cleanupLog, err := logging.Setup()
	if err != nil {
		return fmt.Errorf("set up logging: %w", err)
	}
	defer cleanupLog()

	lis, err := net.Listen("tcp4", fmt.Sprintf(":%d", port))
	if err != nil {
		return fmt.Errorf("listen on port %d: %w", port, err)
	}

	srv := &server{
		registry: registry.NewRegistry(),
		logPath:  logPath,
	}

	serverOpts := []grpc.ServerOption{
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             5 * time.Second,
			PermitWithoutStream: true,
		}),
	}

	s := grpc.NewServer(serverOpts...)
	srv.grpcServer = s
	managergrpc.RegisterManagerServiceServer(s, srv)
	slog.Info(fmt.Sprintf("server listening on %s", lis.Addr()), "service", "manager")
	fmt.Fprintf(os.Stderr, "h2pmanager started on %s\n", lis.Addr())

	if err := s.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}
