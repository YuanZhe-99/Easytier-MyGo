package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// runTailscaleLogin signs a Tailscale network in. An auth key is read from
// standard input (--auth-key-stdin), never from the command line, where
// other users could see it.
func runTailscaleLogin(ctx context.Context, c *localapi.Client, args []string) error {
	if len(args) < 1 {
		return errors.New(tailscaleUsage)
	}
	id := args[0]
	lr := &localapi.LoginRequest{}
	wait := false
	for _, a := range args[1:] {
		switch a {
		case "--force":
			lr.Force = true
		case "--wait":
			wait = true
		case "--auth-key-stdin":
			line, err := bufio.NewReader(os.Stdin).ReadString('\n')
			if err != nil && line == "" {
				return fmt.Errorf("read the auth key: %w", err)
			}
			lr.AuthKey = strings.TrimSpace(line)
		default:
			return errors.New(tailscaleUsage)
		}
	}
	r, err := c.Do(ctx, localapi.Request{Type: localapi.RequestTSLogin, Network: id, Login: lr})
	if err != nil {
		return err
	}
	res := r.Login
	switch {
	case res.Done:
		fmt.Println("signed in")
		return nil
	case res.NeedsApproval:
		fmt.Println("signed in; waiting for an administrator of the tailnet to approve this device")
	case res.AuthURL != "":
		fmt.Printf("To sign in, open:\n\n\t%s\n\n", res.AuthURL)
	default:
		fmt.Printf("state: %s\n", res.State)
	}
	if !wait {
		return nil
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
		list, err := c.Do(ctx, localapi.Request{Type: localapi.RequestNetworks})
		if err != nil {
			return err
		}
		for _, n := range list.Networks {
			if n.ID == id && n.Tailscale != nil && n.Tailscale.State == "Running" {
				fmt.Printf("signed in as %s (%s)\n", n.Tailscale.LoginName, n.Tailscale.Tailnet)
				return nil
			}
		}
	}
}

// printAccounts lists the Tailscale networks with their accounts.
func printAccounts(ns []localapi.NetworkStatus) {
	for _, n := range ns {
		if n.Engine != "tailscale" {
			continue
		}
		a := n.Tailscale
		if a == nil {
			fmt.Printf("%s  %-16s  not running\n", n.ID, n.Name)
			continue
		}
		line := fmt.Sprintf("%s  %-16s  %-16s %s", n.ID, n.Name, a.State, a.LoginName)
		if a.Tailnet != "" {
			line += "  tailnet " + a.Tailnet
		}
		if a.NodeName != "" {
			line += "  node " + a.NodeName
		}
		if a.CertDomain != "" {
			line += "  HTTPS certificates on"
		} else if a.NodeName != "" && a.ControlHost == "" { // never on a custom control server
			line += "  HTTPS certificates off"
		}
		if a.KeyExpiry != nil {
			line += "  key expires " + a.KeyExpiry.Local().Format("2006-01-02 15:04")
		}
		if a.Expired {
			line += "  (expired)"
		}
		if a.ControlHost != "" {
			line += "  control " + a.ControlHost
		}
		if a.ControlChanged {
			line += "  (control server changes at the next sign-in)"
		}
		fmt.Println(line)
	}
}
