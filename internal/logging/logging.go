package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// prettyHandler formats log lines as:
//
//	2026-06-13 10:00:14  [manager]  INFO  - server listening on 0.0.0.0:50051  key=value ...
type prettyHandler struct {
	w            io.Writer
	mu           *sync.Mutex
	level        slog.Leveler
	attrs        []slog.Attr
	serviceWidth *int // shared across WithAttrs copies
}

func (h *prettyHandler) Enabled(_ context.Context, l slog.Level) bool {
	return l >= h.level.Level()
}

func (h *prettyHandler) Handle(_ context.Context, r slog.Record) error {
	ts := r.Time.Format(time.DateTime)
	level := r.Level.String()
	service := ""
	var rest []slog.Attr
	for _, a := range h.attrs {
		if a.Key == "service" {
			service = a.Value.String()
		} else {
			rest = append(rest, a)
		}
	}
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "service" {
			service = a.Value.String()
		} else {
			rest = append(rest, a)
		}
		return true
	})
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(service) > *h.serviceWidth {
		*h.serviceWidth = len(service)
	}
	_, _ = fmt.Fprintf(h.w, "%s  [%-*s]  %-5s - %s", ts, *h.serviceWidth, service, level, strings.TrimRight(r.Message, "\n"))
	for _, a := range rest {
		_, _ = fmt.Fprintf(h.w, "  %s=%s", a.Key, a.Value.String())
	}
	_, _ = fmt.Fprintln(h.w)
	return nil
}

func (h *prettyHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &prettyHandler{
		w:            h.w,
		mu:           h.mu,
		level:        h.level,
		attrs:        append(append([]slog.Attr{}, h.attrs...), attrs...),
		serviceWidth: h.serviceWidth,
	}
}

func (h *prettyHandler) WithGroup(_ string) slog.Handler {
	return h // unsupported.
}

// multiHandler distributes logs to multiple other handlers.
type multiHandler struct {
	handlers []slog.Handler
}

func (m *multiHandler) Enabled(ctx context.Context, l slog.Level) bool {
	for _, h := range m.handlers {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	return false
}

func (m *multiHandler) Handle(ctx context.Context, r slog.Record) error {
	for _, h := range m.handlers {
		if h.Enabled(ctx, r.Level) {
			if err := h.Handle(ctx, r); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *multiHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	handlers := make([]slog.Handler, len(m.handlers))
	for i, h := range m.handlers {
		handlers[i] = h.WithAttrs(attrs)
	}
	return &multiHandler{handlers: handlers}
}

func (m *multiHandler) WithGroup(name string) slog.Handler {
	handlers := make([]slog.Handler, len(m.handlers))
	for i, h := range m.handlers {
		handlers[i] = h.WithGroup(name)
	}
	return &multiHandler{handlers: handlers}
}

// Setup initialises the default slog logger. Logs are written to
// Stderr in a human-readable format using the prettyHandler.
// Each log event is also written as a JSON object to ~/.h2pmanager/h2pmanager.log.
func Setup(level slog.Level) (cleanup func(), err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home directory: %w", err)
	}
	dir := filepath.Join(home, ".h2pmanager")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}

	logPath := filepath.Join(dir, time.Now().Format("2006-01-02")+".log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}

	initialWidth := len("manager")
	pretty := &prettyHandler{w: os.Stderr, mu: &sync.Mutex{}, level: level, serviceWidth: &initialWidth}
	json := slog.NewJSONHandler(f, &slog.HandlerOptions{Level: level})
	slog.SetDefault(slog.New(&multiHandler{handlers: []slog.Handler{pretty, json}}))
	return func() { _ = f.Close() }, nil
}
