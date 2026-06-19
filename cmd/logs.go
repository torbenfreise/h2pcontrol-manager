package cmd

import (
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	managergrpc "buf.build/gen/go/beyer-labs/h2pcontrol/grpc/go/h2pcontrol/manager/v1/managerv1grpc"
	managerpb "buf.build/gen/go/beyer-labs/h2pcontrol/protocolbuffers/go/h2pcontrol/manager/v1"
	"github.com/spf13/cobra"
)

var logsCmd = &cobra.Command{
	Use:               "logs",
	Short:             "Stream logs from the manager",
	Long:              "Stream live log entries from the h2pcontrol manager and all connected services.",
	PersistentPreRun:  clientPreRun,
	PersistentPostRun: clientPostRun,
	Run: func(cmd *cobra.Command, args []string) {
		ctx := cmd.Context()
		client, ok := ctx.Value(clientKey).(managergrpc.ManagerServiceClient)
		if !ok {
			log.Fatal("manager client not found in context")
		}

		minLevel, err := parseLevel(cmd.Flag("level").Value.String())
		if err != nil {
			log.Fatalf("invalid log level: %v", err)
		}

		follow, _ := cmd.Flags().GetBool("follow")
		tailN, _ := cmd.Flags().GetInt64("tail")

		req := managerpb.StreamLogsRequest_builder{
			Follow: follow,
		}.Build()
		req.SetTail(tailN)

		stream, err := client.StreamLogs(ctx, req)
		if err != nil {
			log.Fatalf("could not start log stream: %v", err)
		}

		serviceWidth := len("manager")
		for {
			resp, err := stream.Recv()
			if err != nil {
				if errors.Is(err, io.EOF) || ctx.Err() != nil {
					return
				}
				log.Fatalf("log stream error: %v", err)
			}
			entry := resp.GetEntry()
			if entry.GetLevel() < minLevel {
				continue
			}
			service := entry.GetServiceName()
			if len(service) > serviceWidth {
				serviceWidth = len(service)
			}
			ts := entry.GetTimestamp().AsTime().Format(time.DateTime)
			level := protoLevelString(entry.GetLevel())
			fmt.Printf("%s  %-*s  %-5s - %s", ts, serviceWidth, service, level, entry.GetMessage())
			for _, a := range entry.GetAttrs() {
				fmt.Printf("  %s=%s", a.GetKey(), attrValueString(a.GetValue()))
			}
			fmt.Println()
		}
	},
}

func parseLevel(s string) (managerpb.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return managerpb.Level_LEVEL_DEBUG, nil
	case "info", "":
		return managerpb.Level_LEVEL_INFO, nil
	case "warn":
		return managerpb.Level_LEVEL_WARN, nil
	case "error":
		return managerpb.Level_LEVEL_ERROR, nil
	default:
		return 0, fmt.Errorf("unknown level %q (valid: debug, info, warn, error)", s)
	}
}

func protoLevelString(l managerpb.Level) string {
	switch l {
	case managerpb.Level_LEVEL_DEBUG:
		return "DEBUG"
	case managerpb.Level_LEVEL_INFO:
		return "INFO"
	case managerpb.Level_LEVEL_WARN:
		return "WARN"
	case managerpb.Level_LEVEL_ERROR:
		return "ERROR"
	case managerpb.Level_LEVEL_UNSPECIFIED:
		return "INFO"
	default:
		return "INFO"
	}
}

func attrValueString(v *managerpb.AttrValue) string {
	switch {
	case v.HasIntValue():
		return fmt.Sprintf("%d", v.GetIntValue())
	case v.HasDoubleValue():
		return fmt.Sprintf("%g", v.GetDoubleValue())
	case v.HasBoolValue():
		return fmt.Sprintf("%t", v.GetBoolValue())
	default:
		return v.GetStringValue()
	}
}

func init() {
	logsCmd.Flags().BoolP("follow", "f", false, "follow log output")
	logsCmd.Flags().Int64P("tail", "n", -1, "number of lines to show from the end (-1 for all)")
	logsCmd.Flags().StringP("level", "l", "info", "minimum log level to display (debug, info, warn, error)")
	registerClientFlags(logsCmd)
	rootCmd.AddCommand(logsCmd)
}
