package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// runAssistant inspects or configures the App Network Assistant
// (mygo-netbridge/v1) server for sibling MyGo applications:
//
//	assistant
//	assistant status
//	assistant on|off
//	assistant android-userspace on|off
func runAssistant(ctx context.Context, c *localapi.Client, args []string) error {
	do := func(req localapi.Request) (*localapi.Response, error) { return c.Do(ctx, req) }
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		infoResp, err := do(localapi.Request{Type: localapi.RequestInfo})
		if err != nil {
			return err
		}
		st := infoResp.Info.AppAssistant
		if st == nil {
			ar, err := do(localapi.Request{Type: localapi.RequestAppAssistant})
			if err != nil {
				return err
			}
			st = ar.AppAssistant
		}
		if st == nil {
			return fmt.Errorf("daemon does not report App Network Assistant status")
		}
		state := "disabled"
		if st.Enabled {
			if st.Ready {
				state = "ready"
			} else {
				state = "not ready"
			}
		}
		fmt.Printf("node %s, assistant %s, dataplane %s", localapi.FormatNodeID(infoResp.Info.NodeID), state, st.Dataplane)
		if st.AndroidUserspaceHub {
			fmt.Print(", android-userspace=on")
		}
		if st.VPNRevokedFallback {
			fmt.Print(", vpn-revoked-fallback")
		}
		if st.Error != "" {
			fmt.Printf(" (%s)", st.Error)
		}
		fmt.Println()
		if st.SocketPath != "" {
			fmt.Printf("socket: %s\n", st.SocketPath)
		}
		if len(st.Apps) == 0 {
			fmt.Println("connected apps: none")
			return nil
		}
		fmt.Printf("connected apps: %d (active standby leases: %d)\n", st.ConnectedCount, st.ActiveLeases)
		for _, app := range st.Apps {
			name := app.AppName
			if name == "" {
				name = app.AppID
			}
			lease := ""
			if app.ActiveLease {
				lease = " [lease]"
				if app.LeaseReason != "" {
					lease = fmt.Sprintf(" [lease: %s]", app.LeaseReason)
				}
			}
			fmt.Printf("  %-24s (%s, pid=%d)%s\n", name, app.AppID, app.PID, lease)
			for _, svc := range app.Services {
				protos := strings.Join(svc.Protos, "/")
				if protos == "" {
					protos = "tcp"
				}
				fmt.Printf("      service %-14s port %-5d (%s)\n", svc.Service, svc.Port, protos)
			}
		}
		return nil
	}

	cur, err := do(localapi.Request{Type: localapi.RequestSettingsGet})
	if err != nil {
		return err
	}
	s := *cur.Settings
	switch {
	case len(args) == 1 && (args[0] == "on" || args[0] == "off"):
		s.SetAppBridge(args[0] == "on")
	case len(args) == 2 && args[0] == "android-userspace" && (args[1] == "on" || args[1] == "off"):
		s.AndroidUserspaceHub = args[1] == "on"
	default:
		return fmt.Errorf("usage: assistant [status | on | off | android-userspace on|off]")
	}
	_, err = do(localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s})
	return err
}
