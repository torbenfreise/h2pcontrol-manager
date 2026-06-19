package cmd

import (
	"github.com/spf13/cobra"
	"github.com/torbenfreise/h2pcontrol-manager/internal/server"
)

var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the h2pcontrol manager server",
	RunE: func(cmd *cobra.Command, args []string) error {
		port, _ := cmd.Flags().GetInt("port")
		return server.RunServer(port)
	},
}

func init() {
	startCmd.Flags().IntP("port", "p", 50051, "Port to listen on")
	rootCmd.AddCommand(startCmd)
}
