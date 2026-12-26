// easytier-mygo-ctl is a command-line client of the daemon's local API.
//
//	easytier-mygo-ctl [-socket PATH] list
//	easytier-mygo-ctl create NAME FILE.toml
//	easytier-mygo-ctl connect|disconnect|apply|retry|delete ID
//	easytier-mygo-ctl detail ID
//	easytier-mygo-ctl config ID              print the document
//	easytier-mygo-ctl save ID FILE.toml      save (conflict-checked)
//	easytier-mygo-ctl events | info | diagnostics
//	easytier-mygo-ctl watch [ID...]          attach a session and print frames
//	easytier-mygo-ctl background on|off      helper only
//	easytier-mygo-ctl cores | releases [--pre] | install-core TAG | remove-core TAG | use-core TAG
//	easytier-mygo-ctl mini-releases | install-mini TAG   EasyTier mini (optional)
//	easytier-mygo-ctl ts-cores | ts-releases [--pre] | ts-install VERSION | ts-remove VERSION   Tailscale cores
//	easytier-mygo-ctl ts-build VERSION       build a stable Tailscale here from its source (macOS, Linux; minutes)
//	easytier-mygo-ctl ts-homebrew            copy in Homebrew's tailscaled (macOS; the helper: `easytier-mygo-svc helper add-tailscale`)
//	easytier-mygo-ctl ts-keep-tools on|off   keep Build here's Go and Tailscale source for faster builds (off deletes them)
//	easytier-mygo-ctl ts-auto-build on|off   unattended Tailscale updates build the newest stable version here
//	easytier-mygo-ctl updates                what unattended core updates last did
//	easytier-mygo-ctl auto-update easytier|tailscale off|stable|pre [any|HOUR]   an engine's update policy and install hour (0–23)
//	easytier-mygo-ctl mini-copy ID           copy a network for EasyTier mini
//	easytier-mygo-ctl exit-auto-route ID on|off
//	easytier-mygo-ctl exit-test ID           test exit-node internet reachability
//	easytier-mygo-ctl cert ...               private CA and TLS certificates (cert alone: usage)
//	easytier-mygo-ctl dns ...                MyGo DNS: names, routing, queries (dns alone: usage)
//	easytier-mygo-ctl assistant [on|off]     App Network Assistant status and toggle
//
// Without -socket it uses the privileged helper's socket when it exists,
// else the per-user socket.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/version"
)

func main() {
	socket := flag.String("socket", "", "daemon socket")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: easytier-mygo-ctl [-socket PATH] list|info|events|diagnostics|create|connect|disconnect|sleep|wake|apply|retry|delete|detail|config|save|watch|background|cert|dns|tailscale|exit|computers|fusion|assistant ...")
	}
	flag.Parse()
	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	path := *socket
	if path == "" {
		path = localapi.UserSocketPath()
		if _, err := os.Stat(localapi.SystemSocketPath); err == nil {
			path = localapi.SystemSocketPath
		}
	}
	c := localapi.NewClient(path)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := runCmd(ctx, c, args); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func need(args []string, n int) {
	if len(args) < n {
		flag.Usage()
		os.Exit(2)
	}
}

func runCmd(ctx context.Context, c *localapi.Client, args []string) error {
	do := func(req localapi.Request) (*localapi.Response, error) { return c.Do(ctx, req) }
	switch args[0] {
	case "list":
		r, err := do(localapi.Request{Type: localapi.RequestNetworks})
		if err != nil {
			return err
		}
		printNetworks(r.Networks)
	case "info":
		r, err := do(localapi.Request{Type: localapi.RequestInfo})
		if err != nil {
			return err
		}
		return printJSON(r.Info)
	case "events":
		r, err := do(localapi.Request{Type: localapi.RequestEvents})
		if err != nil {
			return err
		}
		return printJSON(r.Events)
	case "diagnostics":
		infoResp, err := do(localapi.Request{Type: localapi.RequestInfo})
		if err != nil {
			return err
		}
		setResp, err := do(localapi.Request{Type: localapi.RequestSettingsGet})
		if err != nil {
			return err
		}
		netResp, err := do(localapi.Request{Type: localapi.RequestNetworks})
		if err != nil {
			return err
		}
		evResp, err := do(localapi.Request{Type: localapi.RequestEvents})
		if err != nil {
			return err
		}
		var coreLogs map[string][]string
		if logResp, lerr := do(localapi.Request{Type: localapi.RequestCoreLogs}); lerr == nil && logResp != nil {
			coreLogs = logResp.CoreLogs
		}
		bundle := struct {
			Created  time.Time                `json:"created"`
			App      string                   `json:"app"`
			Platform string                   `json:"platform"`
			Daemon   *localapi.Info           `json:"daemon"`
			Settings *localapi.Settings       `json:"settings"`
			Networks []localapi.NetworkStatus `json:"networks"`
			Events   any                      `json:"events"`
			CoreLogs map[string][]string      `json:"core_logs,omitempty"`
		}{
			Created:  time.Now().UTC(),
			App:      version.Version,
			Platform: runtime.GOOS + "/" + runtime.GOARCH,
			Daemon:   infoResp.Info,
			Settings: setResp.Settings,
			Networks: netResp.Networks,
			Events:   evResp.Events,
			CoreLogs: coreLogs,
		}
		return printJSON(bundle)
	case "create":
		need(args, 3)
		text, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		r, err := do(localapi.Request{Type: localapi.RequestNetworkCreate, Name: args[1], Text: string(text)})
		if err != nil {
			return err
		}
		printNetworks(r.Networks)
	case "connect", "disconnect", "sleep", "wake", "apply", "retry", "delete":
		need(args, 2)
		types := map[string]localapi.RequestType{
			"connect":    localapi.RequestConnect,
			"disconnect": localapi.RequestDisconnect,
			"sleep":      localapi.RequestSleep,
			"wake":       localapi.RequestWake,
			"apply":      localapi.RequestApply,
			"retry":      localapi.RequestRetry,
			"delete":     localapi.RequestNetworkDelete,
		}
		r, err := do(localapi.Request{Type: types[args[0]], Network: args[1]})
		if err != nil {
			return err
		}
		printNetworks(r.Networks)
	case "detail":
		need(args, 2)
		r, err := do(localapi.Request{Type: localapi.RequestDetail, Network: args[1]})
		if err != nil {
			return err
		}
		return printJSON(r.Detail)
	case "config":
		need(args, 2)
		r, err := do(localapi.Request{Type: localapi.RequestConfigGet, Network: args[1]})
		if err != nil {
			return err
		}
		fmt.Print(r.Config.Text)
	case "save":
		need(args, 3)
		text, err := os.ReadFile(args[2])
		if err != nil {
			return err
		}
		cur, err := do(localapi.Request{Type: localapi.RequestConfigGet, Network: args[1]})
		if err != nil {
			return err
		}
		_, err = do(localapi.Request{Type: localapi.RequestConfigSave, Network: args[1], Text: string(text), Expected: cur.Config.Revision})
		return err
	case "cores":
		r, err := do(localapi.Request{Type: localapi.RequestCores})
		if err != nil {
			return err
		}
		for _, c := range r.Cores {
			mark := " "
			if c.Selected {
				mark = "*"
			}
			fmt.Printf("%s %-12s %-9s tested=%v pre=%v\n", mark, c.Tag, c.Source, c.IsTested(), c.Pre)
		}
	case "releases", "mini-releases":
		mini := args[0] == "mini-releases"
		r, err := do(localapi.Request{Type: localapi.RequestReleases, Pre: mini || len(args) > 1 && args[1] == "--pre", Mini: mini})
		if err != nil {
			return err
		}
		for _, rel := range r.Releases {
			fmt.Printf("%-10s %s pre=%v installed=%v tested=%v %.1f MB\n", rel.Tag, rel.Published.Format("2006-01-02"), rel.Prerelease, rel.Installed, rel.IsTested(), float64(rel.Size)/1e6)
		}
	case "install-core", "remove-core":
		need(args, 2)
		t := localapi.RequestCoreInstall
		if args[0] == "remove-core" {
			t = localapi.RequestCoreRemove
		}
		_, err := do(localapi.Request{Type: t, Tag: args[1]})
		return err
	case "install-mini":
		need(args, 2)
		_, err := do(localapi.Request{Type: localapi.RequestCoreInstall, Tag: args[1], Mini: true})
		return err
	case "mini-copy":
		need(args, 2)
		r, err := do(localapi.Request{Type: localapi.RequestMiniCopy, Network: args[1]})
		if err != nil {
			return err
		}
		fmt.Printf("created %s, left out: %v\n", r.Created, r.Removed)
	case "shutdown":
		_, err := do(localapi.Request{Type: localapi.RequestShutdown})
		return err
	case "helper-update":
		need(args, 2)
		_, err := do(localapi.Request{Type: localapi.RequestHelperUpdate, Text: args[1]})
		return err
	case "add-core":
		need(args, 3)
		_, err := do(localapi.Request{Type: localapi.RequestCoreAdd, Name: args[1], Text: args[2]})
		return err
	case "ts-cores", "ts-releases":
		ts := string(profiles.EngineTailscale)
		if args[0] == "ts-cores" {
			r, err := do(localapi.Request{Type: localapi.RequestCores, Engine: ts})
			if err != nil {
				return err
			}
			fmt.Println(tailscaleAPIText(r.TailscaleAPI))
			for _, c := range r.Cores {
				fmt.Printf("%-10s %-10s pre=%v in-use=%v\n", c.Tag, c.Source, c.Pre, c.InUse)
			}
			if r.BuildTools > 0 {
				fmt.Printf("kept build tools: %d MB\n", r.BuildTools>>20)
			}
			return nil
		}
		r, err := do(localapi.Request{Type: localapi.RequestReleases, Engine: ts, Pre: len(args) > 1 && args[1] == "--pre"})
		if err != nil {
			return err
		}
		fmt.Println(tailscaleAPIText(r.TailscaleAPI))
		for _, rel := range r.Releases {
			fmt.Printf("%-10s pre=%v installed=%v not-built=%v\n", rel.Tag, rel.Prerelease, rel.Installed, rel.NotBuilt)
		}
	case "ts-install", "ts-build", "ts-remove":
		need(args, 2)
		req := localapi.Request{Type: localapi.RequestCoreInstall, Engine: string(profiles.EngineTailscale), Tag: args[1], Build: args[0] == "ts-build"}
		if args[0] == "ts-remove" {
			req.Type = localapi.RequestCoreRemove
		}
		_, err := do(req)
		return err
	case "ts-homebrew":
		_, err := do(localapi.Request{Type: localapi.RequestCoreAdd, Engine: string(profiles.EngineTailscale)})
		return err
	case "ts-keep-tools", "ts-auto-build":
		need(args, 2)
		if args[1] != "on" && args[1] != "off" {
			return fmt.Errorf("%s: on or off", args[0])
		}
		cur, err := do(localapi.Request{Type: localapi.RequestSettingsGet})
		if err != nil {
			return err
		}
		s := *cur.Settings
		if args[0] == "ts-keep-tools" {
			s.KeepTailscaleBuild = args[1] == "on"
		} else {
			s.TailscaleUpdates.Build = args[1] == "on"
		}
		_, err = do(localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s})
		return err
	case "updates":
		r, err := do(localapi.Request{Type: localapi.RequestCoreUpdates})
		if err != nil {
			return err
		}
		cur, err := do(localapi.Request{Type: localapi.RequestSettingsGet})
		if err != nil {
			return err
		}
		pols := map[string]localapi.CoreUpdatePolicy{"easytier": cur.Settings.EasyTierUpdates, "tailscale": cur.Settings.TailscaleUpdates}
		for _, u := range r.Updates {
			p, checked, at, next := pols[u.Engine], "never", "any", "-"
			if !u.Checked.IsZero() {
				checked = u.Checked.Local().Format("2006-01-02 15:04")
			}
			if p.Daily {
				at = fmt.Sprintf("%02d:00", p.Hour)
			}
			if !u.Next.IsZero() {
				next = u.Next.Local().Format("2006-01-02 15:04")
			}
			compat := fmt.Sprintf("untested=%v", u.Untested)
			if u.Engine == string(profiles.EngineTailscale) {
				compat = tailscaleAPIText(r.TailscaleAPI)
			}
			fmt.Printf("%-9s auto=%v pre=%v build=%v at=%s next=%s running=%v checked=%s installed=%s %s failed=%s skipped=%s error=%q\n",
				u.Engine, p.Auto, p.PreRelease, p.Build, at, next, u.Running, checked, u.Installed, compat, u.Failed, u.Skipped, u.Error)
		}
	case "auto-update":
		need(args, 3)
		cur, err := do(localapi.Request{Type: localapi.RequestSettingsGet})
		if err != nil {
			return err
		}
		s := *cur.Settings
		var pol *localapi.CoreUpdatePolicy
		switch args[1] {
		case "easytier":
			pol = &s.EasyTierUpdates
		case "tailscale":
			pol = &s.TailscaleUpdates
		default:
			return fmt.Errorf("auto-update: easytier or tailscale")
		}
		switch args[2] {
		case "off": // keeps the channel the GUI's check follows
			pol.Auto = false
		case "stable":
			pol.Auto, pol.PreRelease = true, false
		case "pre":
			pol.Auto, pol.PreRelease = true, true
		default:
			return fmt.Errorf("auto-update: off, stable or pre")
		}
		if len(args) > 3 { // the install hour: any, or 0–23
			h, herr := strconv.Atoi(strings.TrimSuffix(args[3], ":00"))
			switch {
			case args[3] == "any":
				pol.Daily = false
			case herr == nil && h >= 0 && h <= 23:
				pol.Daily, pol.Hour = true, h
			default:
				return fmt.Errorf("auto-update: the hour is any or 0–23")
			}
		}
		_, err = do(localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s})
		return err
	case "use-core":
		need(args, 2)
		cur, err := do(localapi.Request{Type: localapi.RequestSettingsGet})
		if err != nil {
			return err
		}
		s := *cur.Settings
		s.Core = args[1]
		_, err = do(localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s})
		return err
	case "background":
		need(args, 2)
		cur, err := do(localapi.Request{Type: localapi.RequestSettingsGet})
		if err != nil {
			return err
		}
		s := *cur.Settings
		s.Background = args[1] == "on"
		_, err = do(localapi.Request{Type: localapi.RequestSettingsSet, Settings: &s})
		return err
	case "exit-auto-route":
		need(args, 3)
		if args[2] != "on" && args[2] != "off" {
			return fmt.Errorf("expected on or off, got %q", args[2])
		}
		r, err := do(localapi.Request{Type: localapi.RequestExitAutoRoute, Network: args[1], AutoRoute: args[2] == "on"})
		if err != nil {
			return err
		}
		printNetworks(r.Networks)
	case "exit-test":
		need(args, 2)
		r, err := do(localapi.Request{Type: localapi.RequestExitNodeTest, Network: args[1]})
		if err != nil {
			return err
		}
		return printJSON(r.ExitTest)
	case "cert":
		return runCert(ctx, c, args[1:])
	case "dns":
		return runDNS(ctx, c, args[1:])
	case "tailscale":
		return runTailscale(ctx, c, args[1:])
	case "exit":
		return runExit(ctx, c, args[1:])
	case "computers":
		return runComputers(ctx, c, args[1:])
	case "fusion":
		return runFusion(ctx, c, args[1:])
	case "assistant":
		return runAssistant(ctx, c, args[1:])
	case "watch":
		return c.Attach(ctx, args[1:], func(p *localapi.Push) error {
			if p.Session != "" {
				fmt.Println("session", p.Session)
			}
			printNetworks(p.Networks)
			for id, pts := range p.Traffic {
				last := pts[len(pts)-1]
				fmt.Printf("  traffic %s: +%d points, rx %.0f B/s tx %.0f B/s\n", id, len(pts), last.Rx, last.Tx)
			}
			for _, e := range p.Events {
				fmt.Printf("  event %s %s %s\n", e.Time.Format("15:04:05"), e.Kind, e.Reason)
			}
			return nil
		})
	default:
		flag.Usage()
		os.Exit(2)
	}
	return nil
}

func printNetworks(ns []localapi.NetworkStatus) {
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tENGINE\tSTATE\tVIRTUAL IP\tPEERS\tRX/TX B/s\tNOTE")
	for _, n := range ns {
		note := n.Error
		if note == "" && n.Reason != "" {
			note = n.Reason
		}
		if note == "" && n.ExitNode != nil && n.ExitNode.State != "" {
			note = "exit:" + string(n.ExitNode.State)
		}
		engine := n.Engine
		if engine == "" {
			engine = "easytier"
		}
		if n.Mini {
			engine = "easytier-mini"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%.0f/%.0f\t%s\n", n.ID, n.Name, engine, n.State, n.VirtualIPv4, n.PeerCount, n.RxRate, n.TxRate, note)
	}
	tw.Flush()
	for _, n := range ns {
		for _, o := range n.Overlaps {
			fmt.Println(overlapLine(n.Name, o))
		}
	}
}

// overlapLine describes one route overlap for `list`.
func overlapLine(network string, o localapi.RouteOverlap) string {
	what := network + " " + o.Range
	if o.Node != "" {
		what += " (shared by " + o.Node + ")"
	}
	if o.Kind == "lan" {
		return fmt.Sprintf("overlap: %s and local network %s (%s)", what, o.With, o.Other)
	}
	return fmt.Sprintf("overlap: %s and %s %s", what, o.Other, o.With)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
