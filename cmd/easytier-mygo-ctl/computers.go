package main

import (
	"context"
	"fmt"
	"slices"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// runComputers lists the computers seen on several networks, or changes
// whether connections to them are balanced:
//
//	computers
//	computers balance on|off
//	computers exclude|include <id>
func runComputers(ctx context.Context, c *localapi.Client, args []string) error {
	do := func(req localapi.Request) (*localapi.Response, error) { return c.Do(ctx, req) }
	if len(args) == 0 {
		r, err := do(localapi.Request{Type: localapi.RequestComputers})
		if err != nil {
			return err
		}
		v := r.Computers
		fmt.Printf("this computer %s, balancing %s", v.Self, v.Balance)
		if v.Error != "" {
			fmt.Printf(" (%s)", v.Error)
		}
		if v.Open > 0 {
			fmt.Printf(", %d open", v.Open)
		}
		fmt.Println()
		for _, pc := range v.List {
			state := "not balanced"
			switch {
			case pc.Excluded:
				state = "excluded"
			case pc.Balanced:
				state = "balanced"
			}
			name := pc.DisplayName
			if name == "" {
				name = pc.Name
			}
			fmt.Printf("%s  %s  %s\n", pc.ID, name, state)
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
	case args[0] == "exclude" && len(args) == 2:
		if !slices.Contains(s.NoBalanceComputers, args[1]) {
			s.NoBalanceComputers = append(s.NoBalanceComputers, args[1])
		}
	case args[0] == "include" && len(args) == 2:
		s.NoBalanceComputers = slices.DeleteFunc(s.NoBalanceComputers, func(id string) bool { return id == args[1] })
	default:
		return fmt.Errorf("usage: computers [balance on|off | exclude ID | include ID]")
	}
	_, err = do(localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s})
	return err
}
