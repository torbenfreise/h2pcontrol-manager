package cmd

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/spf13/cobra"
	"github.com/torbenfreise/h2pcontrol-manager/internal/server"
)

func parseLogLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unknown log level %q (valid: debug, info, warn, error)", s)
	}
}

var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the h2pcontrol manager server",
	RunE: func(cmd *cobra.Command, args []string) error {
		port, _ := cmd.Flags().GetInt("port")
		levelStr, _ := cmd.Flags().GetString("log-level")
		level, err := parseLogLevel(levelStr)
		if err != nil {
			return err
		}
		return server.RunServer(port, level)
	},
}

func init() {
	startCmd.Flags().IntP("port", "p", 50051, "Port to listen on")
	startCmd.Flags().StringP("log-level", "l", "info", "Log level (debug, info, warn, error)")
	rootCmd.AddCommand(startCmd)
}
