package logging

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// Setup initialises the default slog logger. Logs are written as JSON
// to ~/.h2pmanager/YYYY-MM-DD.log. Returns the log file path and a
// cleanup function that closes the file.
func Setup() (logPath string, cleanup func(), err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil, fmt.Errorf("resolve home directory: %w", err)
	}
	dir := filepath.Join(home, ".h2pmanager")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", nil, fmt.Errorf("create log directory: %w", err)
	}

	logPath = filepath.Join(dir, time.Now().Format("2006-01-02")+".log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return "", nil, fmt.Errorf("open log file: %w", err)
	}

	slog.SetDefault(slog.New(slog.NewJSONHandler(f, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return logPath, func() { _ = f.Close() }, nil
}
