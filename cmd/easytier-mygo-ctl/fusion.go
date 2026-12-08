package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// runFusion handles `easytier-mygo-ctl fusion ...`: status, mode switching,
// Fusion proxy address configuration, and network priority ordering.
func runFusion(ctx context.Context, c *localapi.Client, args []string) error {
	if len(args) == 0 || args[0] == "status" {
		r, err := c.Do(ctx, localapi.Request{Type: localapi.RequestInfo})
		if err != nil {
			return err
		}
		if r.Info == nil || r.Info.Fusion == nil {
			fmt.Println("mode: independent")
			return nil
		}
		return printJSON(r.Info.Fusion)
	}
	getSettings := func() (*localapi.Settings, error) {
		r, err := c.Do(ctx, localapi.Request{Type: localapi.RequestSettingsGet})
		if err != nil {
			return nil, err
		}
		if r.Settings == nil {
			return &localapi.Settings{}, nil
		}
		return r.Settings, nil
	}
	switch args[0] {
	case "mode":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: easytier-mygo-ctl fusion mode independent|fusion")
			os.Exit(2)
		}
		s, err := getSettings()
		if err != nil {
			return err
		}
		s.NetworkMode = localapi.NetworkMode(strings.ToLower(args[1]))
		r, err := c.Do(ctx, localapi.Request{Type: localapi.RequestSettingsSet, Settings: s})
		if err != nil {
			return err
		}
		return printJSON(r.Settings)
	case "proxy":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: easytier-mygo-ctl fusion proxy ADDR|default")
			os.Exit(2)
		}
		s, err := getSettings()
		if err != nil {
			return err
		}
		if args[1] == "default" {
			s.FusionProxy = ""
		} else {
			s.FusionProxy = args[1]
		}
		r, err := c.Do(ctx, localapi.Request{Type: localapi.RequestSettingsSet, Settings: s})
		if err != nil {
			return err
		}
		return printJSON(r.Settings)
	case "priority":
		s, err := getSettings()
		if err != nil {
			return err
		}
		if len(args) == 1 {
			if len(s.NetworkPriority) == 0 {
				fmt.Println("(default order)")
				return nil
			}
			for i, id := range s.NetworkPriority {
				fmt.Printf("%d. %s\n", i+1, id)
			}
			return nil
		}
		if len(args) == 2 && args[1] == "clear" {
			s.NetworkPriority = nil
		} else {
			s.NetworkPriority = args[1:]
		}
		r, err := c.Do(ctx, localapi.Request{Type: localapi.RequestSettingsSet, Settings: s})
		if err != nil {
			return err
		}
		return printJSON(r.Settings)
	default:
		fmt.Fprintln(os.Stderr, "usage: easytier-mygo-ctl fusion [status | mode independent|fusion | proxy ADDR|default | priority [clear | ID...]]")
		os.Exit(2)
	}
	return nil
}
