package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/torbenfreise/h2pcontrol-manager/internal/logging"
	"github.com/torbenfreise/h2pcontrol-manager/internal/registry"

	managergrpc "buf.build/gen/go/beyer-labs/h2pcontrol/grpc/go/h2pcontrol/manager/v1/managerv1grpc"
	managerpb "buf.build/gen/go/beyer-labs/h2pcontrol/protocolbuffers/go/h2pcontrol/manager/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/peer"
)

type server struct {
	managergrpc.UnimplementedManagerServiceServer
	registry   *registry.Registry
	grpcServer *grpc.Server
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

func RunServer(port int, logLevel slog.Level) error {
	cleanupLog, err := logging.Setup(logLevel)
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

	if err := s.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}
