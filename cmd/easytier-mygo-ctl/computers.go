package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// runComputers lists verified MyGo computers seen on active networks (both
// multi-network balancing candidates and single-network nodes with services),
// or changes whether connections to them are balanced:
//
//	computers
//	computers balance on|off
//	computers exclude|include <id-or-node-id>
func runComputers(ctx context.Context, c *localapi.Client, args []string) error {
	do := func(req localapi.Request) (*localapi.Response, error) { return c.Do(ctx, req) }
	if len(args) == 0 {
		r, err := do(localapi.Request{Type: localapi.RequestComputers})
		if err != nil {
			return err
		}
		v := r.Computers
		fmt.Printf("this computer %s, balancing %s", localapi.FormatNodeID(v.Self), v.Balance)
		if v.Error != "" {
			fmt.Printf(" (%s)", v.Error)
		}
		if v.Open > 0 {
			fmt.Printf(", %d open", v.Open)
		}
		fmt.Println()
		shown := map[string]bool{}
		for _, pc := range v.List {
			shown[pc.ID] = true
			printComputerInfo(pc, true)
		}
		for _, pc := range v.Peers {
			if shown[pc.ID] {
				continue
			}
			printComputerInfo(pc, false)
		}
		return nil
	}
	cur, err := do(localapi.Request{Type: localapi.RequestSettingsGet})
	if err != nil {
		return err
	}
	s := *cur.Settings
	switch {
	case args[0] == "balance" && len(args) == 2 && (args[1] == "on" || args[1] == "off"):
		s.NoBalance = args[1] == "off"
	case args[0] == "exclude" && len(args) >= 2:
		target := normalizeComputerArg(strings.Join(args[1:], " "))
		if !slices.Contains(s.NoBalanceComputers, target) {
			s.NoBalanceComputers = append(s.NoBalanceComputers, target)
		}
	case args[0] == "include" && len(args) >= 2:
		target := normalizeComputerArg(strings.Join(args[1:], " "))
		s.NoBalanceComputers = slices.DeleteFunc(s.NoBalanceComputers, func(id string) bool {
			return id == target || (localapi.NormalizeNodeID(id) != "" && localapi.NormalizeNodeID(id) == target)
		})
	default:
		return fmt.Errorf("usage: computers [balance on|off | exclude ID | include ID]")
	}
	_, err = do(localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s})
	return err
}

// normalizeComputerArg canonicalizes a 4x4/16-hex NodeID or preserves a legacy key ID.
func normalizeComputerArg(raw string) string {
	if norm := localapi.NormalizeNodeID(raw); norm != "" {
		return norm
	}
	return strings.TrimSpace(raw)
}

// printComputerInfo formats one verified computer, its paths, and advertised services for CLI output.
func printComputerInfo(pc localapi.ComputerInfo, multi bool) {
	state := "single-network"
	if multi {
		state = "not balanced"
		switch {
		case pc.Excluded:
			state = "excluded"
		case pc.Balanced:
			state = "balanced"
		}
	}
	name := pc.DisplayName
	if name == "" {
		name = pc.Name
	}
	idLabel := pc.ID
	if pc.NodeID != "" {
		idLabel = localapi.FormatNodeID(pc.NodeID)
	}
	fmt.Printf("%s  %s  %s\n", idLabel, name, state)
	for _, p := range pc.Paths {
		up := "down"
		if p.Up {
			up = "up"
			if p.RTTMS > 0 {
				up = fmt.Sprintf("up %.1f ms", p.RTTMS)
			}
		}
		via := "direct"
		if p.Relayed {
			via = "relayed"
		}
		fmt.Printf("    %-20s %-16s %-14s %-8s %d connections\n", p.NetworkName, p.Addr, up, via, p.Connections)
	}
	for _, svc := range pc.Services {
		protos := strings.Join(svc.Protos, "/")
		if protos == "" {
			protos = "tcp"
		}
		label := svc.AppName
		if label == "" {
			label = svc.AppID
		}
		fmt.Printf("    service %-14s port %-5d (%s)  %s\n", svc.Service, svc.Port, protos, label)
	}
}
