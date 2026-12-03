package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

const exitUsage = `usage: easytier-mygo-ctl exit <command>
  list                          the computer's exit node and every candidate
  use NETWORK NODE [--allow-lan]  route this computer through NODE (a Tailscale node ID or an
                                EasyTier peer's address; "list" for the network's exit_nodes)
  off                           no exit node`

// runExit handles `exit …`: the computer's one exit node.
func runExit(ctx context.Context, c *localapi.Client, args []string) error {
	if len(args) == 0 {
		return errors.New(exitUsage)
	}
	var req localapi.Request
	switch args[0] {
	case "list":
		req = localapi.Request{Type: localapi.RequestExitList}
	case "use":
		if len(args) < 3 {
			return errors.New(exitUsage)
		}
		ch := &localapi.ExitChoice{Network: args[1], Node: args[2]}
		if ch.Node == "list" {
			ch.Node = ""
		}
		ch.AllowLAN = len(args) > 3 && args[3] == "--allow-lan"
		req = localapi.Request{Type: localapi.RequestExitSet, Exit: ch}
	case "off":
		req = localapi.Request{Type: localapi.RequestExitSet, Exit: &localapi.ExitChoice{}}
	default:
		return errors.New(exitUsage)
	}
	r, err := c.Do(ctx, req)
	if err != nil {
		return err
	}
	printExit(r.Exit)
	return nil
}

func printExit(p *localapi.ExitPage) {
	if p == nil {
		return
	}
	ch := p.Choice
	switch {
	case ch.Network == "":
		fmt.Println("exit node: none")
	case ch.Node == "":
		fmt.Printf("exit node: the exit_nodes list of network %s\n", ch.Network)
	default:
		lan := ""
		if ch.AllowLAN {
			lan = " (local network allowed)"
		}
		fmt.Printf("exit node: %s (%s) of network %s%s\n", ch.Name, ch.Node, ch.Network, lan)
	}
	if p.Notice != "" {
		fmt.Println("notice:", p.Notice)
	}
	if len(p.Candidates) == 0 {
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "\nNETWORK\tNODE\tNAME\tADDRESS\tCAPABILITY\tSTATE")
	for _, c := range p.Candidates {
		state := "online"
		if !c.Online {
			state = "offline"
		}
		if !c.Selectable {
			state += ", " + c.Reason
		}
		if c.Active {
			state += ", in use"
		} else if c.Chosen {
			state += ", chosen"
		}
		node := c.Node
		if node == "" {
			node = "list"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", c.NetworkName, node, c.Hostname, c.Addr, c.Capability, state)
	}
	tw.Flush()
}
