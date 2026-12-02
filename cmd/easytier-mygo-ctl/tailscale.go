package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

const tailscaleUsage = `usage: easytier-mygo-ctl tailscale <command>
  create NAME [FILE]        a Tailscale network (FILE: its document; default: the template)
  cores                     installed Tailscale versions
  releases [--pre]          the newest stable (and unstable) version and the pinned one
  install VERSION           download and verify a version (keeps the others)
  remove VERSION            remove a version no network uses
  use NETWORK VERSION|newest  run a network on a version (a running one restarts)`

// runTailscale handles `tailscale …`: Tailscale networks and cores.
func runTailscale(ctx context.Context, c *localapi.Client, args []string) error {
	if len(args) == 0 {
		return errors.New(tailscaleUsage)
	}
	do := func(req localapi.Request) (*localapi.Response, error) { return c.Do(ctx, req) }
	const engine = "tailscale"
	switch args[0] {
	case "create":
		if len(args) < 2 {
			return errors.New(tailscaleUsage)
		}
		req := localapi.Request{Type: localapi.RequestNetworkCreate, Name: args[1], Engine: engine}
		if len(args) > 2 {
			text, err := os.ReadFile(args[2])
			if err != nil {
				return err
			}
			req.Text = string(text)
		}
		r, err := do(req)
		if err != nil {
			return err
		}
		printNetworks(r.Networks)
	case "cores":
		r, err := do(localapi.Request{Type: localapi.RequestCores, Engine: engine})
		if err != nil {
			return err
		}
		for _, core := range r.Cores {
			mark := " "
			if core.InUse {
				mark = "*"
			}
			fmt.Printf("%s %-10s tested=%v unstable=%v\n", mark, core.Tag, core.Tested, core.Pre)
		}
	case "releases":
		r, err := do(localapi.Request{Type: localapi.RequestReleases, Engine: engine, Pre: len(args) > 1 && args[1] == "--pre"})
		if err != nil {
			return err
		}
		for _, rel := range r.Releases {
			fmt.Printf("%-10s unstable=%v installed=%v tested=%v\n", rel.Tag, rel.Prerelease, rel.Installed, rel.Tested)
		}
	case "install", "remove":
		if len(args) < 2 {
			return errors.New(tailscaleUsage)
		}
		t := localapi.RequestCoreInstall
		if args[0] == "remove" {
			t = localapi.RequestCoreRemove
		}
		_, err := do(localapi.Request{Type: t, Tag: args[1], Engine: engine})
		return err
	case "use":
		if len(args) < 3 {
			return errors.New(tailscaleUsage)
		}
		v := args[2]
		if v == "newest" {
			v = ""
		}
		r, err := do(localapi.Request{Type: localapi.RequestNetworkCore, Network: args[1], Tag: v})
		if err != nil {
			return err
		}
		printNetworks(r.Networks)
	default:
		return errors.New(tailscaleUsage)
	}
	return nil
}
