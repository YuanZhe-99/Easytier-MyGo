package main

import (
	"context"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// dnsUsage lists the dns subcommands.
const dnsUsage = `usage: easytier-mygo-ctl dns status [-json]
       easytier-mygo-ctl dns query NAME [TYPE]              answer NAME as MyGo DNS would (A by default)
       easytier-mygo-ctl dns on|off                         MyGo DNS (off: EasyTier's own MagicDNS)
       easytier-mygo-ctl dns all on|off                     handle every DNS query of this computer
       easytier-mygo-ctl dns strategy fallback|strict|parallel|fastest
       easytier-mygo-ctl dns upstreams [system|SERVER...]   replace the upstream list (none: system default DNS)
       easytier-mygo-ctl dns upstream-add system|ADDRESS [--direct|--exit global|NETWORK[:NODE]] [--bootstrap IP] [--pos N]
       easytier-mygo-ctl dns upstream-remove INDEX|ADDRESS|system
       easytier-mygo-ctl dns upstream-move FROM TO          move entry FROM to position TO (1-based)
       easytier-mygo-ctl dns rule-add SUFFIX SERVER...      send names under SUFFIX to SERVERs
       easytier-mygo-ctl dns rule-remove SUFFIX
       easytier-mygo-ctl dns alias NAME TARGET              NAME (under mygo.internal) points at TARGET
       easytier-mygo-ctl dns alias-remove NAME
       easytier-mygo-ctl dns label NETWORK-ID [LABEL]       names become <host>.LABEL.mygo.internal (none: follow the network's name)
       easytier-mygo-ctl dns bind NAME NETWORK-ID           a legacy name (nas.et.net) stays with that network
       easytier-mygo-ctl dns tailnet-upstream NETWORK-ID|off  a Tailscale network's global DNS servers answer all other names`

// runDNS wraps the dns.* requests.
func runDNS(ctx context.Context, c *localapi.Client, args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, dnsUsage)
		os.Exit(2)
	}
	do := func(req localapi.Request) (*localapi.Response, error) { return c.Do(ctx, req) }
	status := func() (*dnsmanager.Status, error) {
		r, err := do(localapi.Request{Type: localapi.RequestDNSStatus})
		if err != nil {
			return nil, err
		}
		return r.DNS, nil
	}
	set := func(change func(*dnsmanager.Settings) error) error {
		st, err := status()
		if err != nil {
			return err
		}
		s := st.Settings
		if err := change(&s); err != nil {
			return err
		}
		r, err := do(localapi.Request{Type: localapi.RequestDNSSet, DNS: &localapi.DNSRequest{Settings: &s}})
		if err != nil {
			return err
		}
		printDNS(r.DNS)
		return nil
	}
	switch args[0] {
	case "status":
		fs := flag.NewFlagSet("dns status", flag.ExitOnError)
		asJSON := fs.Bool("json", false, "print the full status as JSON")
		fs.Parse(args[1:])
		st, err := status()
		if err != nil {
			return err
		}
		if *asJSON {
			return printJSON(st)
		}
		printDNS(st)
	case "query":
		needDNS(args, 2)
		typ := ""
		if len(args) > 2 {
			typ = args[2]
		}
		r, err := do(localapi.Request{Type: localapi.RequestDNSQuery, DNS: &localapi.DNSRequest{Name: args[1], Type: typ}})
		if err != nil {
			return err
		}
		q := r.DNSQuery
		fmt.Printf("%s %s: %s (%s", q.Name, q.Type, q.RCode, q.Rule)
		if q.Suffix != "" {
			fmt.Printf(" %s", q.Suffix)
		}
		if q.Upstream != "" {
			fmt.Printf(", %s", q.Upstream)
		}
		if q.Rule == dnsmanager.RuleUpstream && q.Network != "" {
			fmt.Printf(" via %s", q.Network)
		} else if q.DirectFallback {
			fmt.Printf(" direct fallback")
		}
		fmt.Printf(", %.1f ms)\n", q.MS)
		for _, a := range q.Answers {
			fmt.Println("  " + a)
		}
	case "on", "off":
		return set(func(s *dnsmanager.Settings) error { s.Off = args[0] == "off"; return nil })
	case "all":
		needDNS(args, 2)
		if args[1] != "on" && args[1] != "off" {
			return fmt.Errorf("expected on or off, got %q", args[1])
		}
		return set(func(s *dnsmanager.Settings) error { s.All = args[1] == "on"; return nil })
	case "strategy":
		needDNS(args, 2)
		strat := dnsmanager.UpstreamStrategy(strings.ToLower(strings.TrimSpace(args[1])))
		if !dnsmanager.ValidStrategy(strat) || strat == "" {
			return fmt.Errorf("expected fallback, strict, parallel or fastest, got %q", args[1])
		}
		return set(func(s *dnsmanager.Settings) error { s.UpstreamStrategy = strat; return nil })
	case "tailnet-upstream":
		needDNS(args, 2)
		return set(func(s *dnsmanager.Settings) error {
			s.TailnetUpstream = args[1]
			if args[1] == "off" {
				s.TailnetUpstream = ""
			}
			return nil
		})
	case "upstreams":
		return set(func(s *dnsmanager.Settings) error {
			s.Upstreams = nil
			if len(args) == 1 {
				s.UpstreamList = nil
				return nil
			}
			var list []dnsmanager.UpstreamEntry
			for _, raw := range args[1:] {
				if strings.EqualFold(raw, string(dnsmanager.UpstreamSystem)) {
					list = append(list, dnsmanager.UpstreamEntry{Kind: dnsmanager.UpstreamSystem})
				} else {
					list = append(list, dnsmanager.UpstreamEntry{Kind: dnsmanager.UpstreamCustom, Address: raw, Route: dnsmanager.RouteDirect})
				}
			}
			s.UpstreamList = list
			return nil
		})
	case "upstream-add":
		needDNS(args, 2)
		addr := args[1]
		fs := flag.NewFlagSet("dns upstream-add", flag.ContinueOnError)
		direct := fs.Bool("direct", false, "send queries directly over this computer's network")
		exitSpec := fs.String("exit", "", "send queries through an exit node (global or NETWORK[:NODE])")
		bootstrap := fs.String("bootstrap", "", "optional bootstrap IP for hostname-based DoH/DoT")
		pos := fs.Int("pos", 0, "1-based position in the list (0 appends at end)")
		if err := fs.Parse(args[2:]); err != nil {
			return err
		}
		if *direct && *exitSpec != "" {
			return fmt.Errorf("use either --direct or --exit, not both")
		}
		var entry dnsmanager.UpstreamEntry
		if strings.EqualFold(addr, string(dnsmanager.UpstreamSystem)) {
			entry = dnsmanager.UpstreamEntry{Kind: dnsmanager.UpstreamSystem}
		} else {
			entry = dnsmanager.UpstreamEntry{
				Kind:      dnsmanager.UpstreamCustom,
				Address:   addr,
				Bootstrap: strings.TrimSpace(*bootstrap),
				Route:     dnsmanager.RouteDirect,
			}
			if *exitSpec != "" {
				entry.Route = dnsmanager.RouteExit
				if !strings.EqualFold(*exitSpec, "global") {
					netID, node, _ := strings.Cut(*exitSpec, ":")
					entry.ExitNetwork, entry.ExitNode = strings.TrimSpace(netID), strings.TrimSpace(node)
				}
			}
		}
		return set(func(s *dnsmanager.Settings) error {
			list := dnsmanager.EffectiveUpstreams(*s)
			idx := len(list)
			if *pos > 0 && *pos-1 < len(list) {
				idx = *pos - 1
			}
			list = slices.Insert(list, idx, entry)
			s.UpstreamList = list
			s.Upstreams = nil
			return nil
		})
	case "upstream-remove":
		needDNS(args, 2)
		target := args[1]
		return set(func(s *dnsmanager.Settings) error {
			list := dnsmanager.EffectiveUpstreams(*s)
			if n, err := strconv.Atoi(target); err == nil && n >= 1 && n <= len(list) {
				list = slices.Delete(list, n-1, n)
			} else if strings.EqualFold(target, string(dnsmanager.UpstreamSystem)) {
				list = slices.DeleteFunc(list, func(e dnsmanager.UpstreamEntry) bool { return e.Kind == dnsmanager.UpstreamSystem })
			} else {
				before := len(list)
				list = slices.DeleteFunc(list, func(e dnsmanager.UpstreamEntry) bool {
					return e.Kind == dnsmanager.UpstreamCustom && strings.EqualFold(e.Address, target)
				})
				if len(list) == before {
					return fmt.Errorf("upstream %q not found", target)
				}
			}
			s.UpstreamList = list
			s.Upstreams = nil
			return nil
		})
	case "upstream-move":
		needDNS(args, 3)
		from, err1 := strconv.Atoi(args[1])
		to, err2 := strconv.Atoi(args[2])
		if err1 != nil || err2 != nil {
			return fmt.Errorf("expected 1-based positions FROM and TO")
		}
		return set(func(s *dnsmanager.Settings) error {
			list := dnsmanager.EffectiveUpstreams(*s)
			if from < 1 || from > len(list) || to < 1 || to > len(list) {
				return fmt.Errorf("positions must be between 1 and %d", len(list))
			}
			item := list[from-1]
			list = slices.Delete(list, from-1, from)
			list = slices.Insert(list, to-1, item)
			s.UpstreamList = list
			s.Upstreams = nil
			return nil
		})
	case "rule-add":
		needDNS(args, 3)
		return set(func(s *dnsmanager.Settings) error {
			s.Rules = withoutRule(s.Rules, args[1])
			s.Rules = append(s.Rules, dnsmanager.ForwardRule{Suffix: args[1], Servers: args[2:]})
			return nil
		})
	case "rule-remove":
		needDNS(args, 2)
		return set(func(s *dnsmanager.Settings) error { s.Rules = withoutRule(s.Rules, args[1]); return nil })
	case "alias":
		needDNS(args, 3)
		return set(func(s *dnsmanager.Settings) error {
			if s.Aliases == nil {
				s.Aliases = map[string]string{}
			}
			s.Aliases[dnsmanager.Canonical(args[1])] = args[2]
			return nil
		})
	case "alias-remove":
		needDNS(args, 2)
		return set(func(s *dnsmanager.Settings) error { delete(s.Aliases, dnsmanager.Canonical(args[1])); return nil })
	case "label":
		needDNS(args, 2)
		label := ""
		if len(args) > 2 {
			label = args[2]
		}
		r, err := do(localapi.Request{Type: localapi.RequestDNSLabel, Network: args[1], DNS: &localapi.DNSRequest{Label: label}})
		if err != nil {
			return err
		}
		printDNS(r.DNS)
	case "bind":
		needDNS(args, 3)
		r, err := do(localapi.Request{Type: localapi.RequestDNSBind, Network: args[2], DNS: &localapi.DNSRequest{Name: args[1]}})
		if err != nil {
			return err
		}
		printDNS(r.DNS)
	default:
		fmt.Fprintln(os.Stderr, dnsUsage)
		os.Exit(2)
	}
	return nil
}

func needDNS(args []string, n int) {
	if len(args) < n {
		fmt.Fprintln(os.Stderr, dnsUsage)
		os.Exit(2)
	}
}

func withoutRule(rules []dnsmanager.ForwardRule, suffix string) []dnsmanager.ForwardRule {
	var out []dnsmanager.ForwardRule
	for _, r := range rules {
		if dnsmanager.Canonical(r.Suffix) != dnsmanager.Canonical(suffix) {
			out = append(out, r)
		}
	}
	return out
}

func printDNS(st *dnsmanager.Status) {
	line := string(st.State)
	if st.System != "" {
		line += " (" + st.System + ")"
	}
	if st.Error != "" {
		line += ": " + st.Error
	}
	fmt.Println("MyGo DNS:", line)
	if st.Listen != "" {
		fmt.Println("resolver:", st.Listen)
	}
	if len(st.Zones) > 0 {
		fmt.Println("routed:  ", strings.Join(st.Zones, " "))
	}
	if st.Settings.All {
		switch st.AllPaused {
		case dnsmanager.PauseUnreachable:
			fmt.Println("all DNS: on, paused: this computer's lookups do not reach the resolver (another VPN or a firewall may hold DNS)")
		case dnsmanager.PauseNoAnswer:
			fmt.Println("all DNS: on, paused: the servers for other names do not answer")
		case dnsmanager.PauseLoop:
			fmt.Println("all DNS: on, paused: forwarding looped back into the resolver (another VPN or DNS proxy may forward through system DNS)")
		default:
			fmt.Println("all DNS: on")
		}
	}
	fmt.Println("strategy:", dnsmanager.EffectiveStrategy(st.Settings.UpstreamStrategy))
	entries := dnsmanager.EffectiveUpstreams(st.Settings)
	for i, e := range entries {
		var stInfo dnsmanager.UpstreamState
		if i < len(st.UpstreamStates) {
			stInfo = st.UpstreamStates[i]
		}
		if e.Kind == dnsmanager.UpstreamSystem {
			sysStr := "none detected"
			if len(st.SystemUpstreams) > 0 {
				sysStr = strings.Join(st.SystemUpstreams, ", ")
			}
			fmt.Printf("upstream %d: system (%s)\n", i+1, sysStr)
			continue
		}
		route := "direct"
		if e.Route == dnsmanager.RouteExit {
			target := "global"
			if e.ExitNetwork != "" {
				target = e.ExitNetwork
				if e.ExitNode != "" {
					target += ":" + e.ExitNode
				}
			}
			route = "exit " + target
			if stInfo.DirectFallback {
				route += ", direct fallback"
				if stInfo.Reason != "" {
					route += ": " + stInfo.Reason
				}
			}
		}
		extra := ""
		if e.Bootstrap != "" {
			extra = ", bootstrap " + e.Bootstrap
		}
		fmt.Printf("upstream %d: %s [%s%s]\n", i+1, e.Address, route, extra)
	}
	if st.Settings.TailnetUpstream != "" {
		fmt.Println("other names through the tailnet of", st.Settings.TailnetUpstream)
	}
	for _, n := range st.Networks {
		if n.Tailnet == nil {
			continue
		}
		via := ""
		if n.Tailnet.ViaInstance {
			via = " (through its tailscaled)"
		}
		for _, r := range n.Tailnet.Routes {
			servers := "its own names"
			if len(r.Servers) > 0 {
				servers = strings.Join(r.Servers, " ") + via
			}
			fmt.Printf("tailnet:  %s %s → %s\n", n.Title, r.Suffix, servers)
		}
	}
	for _, r := range st.Settings.Rules {
		fmt.Printf("rule:     %s → %s\n", r.Suffix, strings.Join(r.Servers, " "))
	}
	for _, a := range slices.Sorted(maps.Keys(st.Settings.Aliases)) {
		fmt.Printf("alias:    %s → %s\n", a, st.Settings.Aliases[a])
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	if len(st.Records) > 0 {
		fmt.Fprintln(tw, "\nNAME\tADDRESSES\tHOST")
		for _, r := range st.Records {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Name, strings.Join(r.Addrs, " "), r.Host)
		}
	}
	for _, c := range st.Conflicts {
		bound := ""
		if c.Bound != "" {
			bound = " (stays with " + c.Bound + ")"
		}
		if c.Suffix {
			fmt.Fprintf(tw, "conflict %s\tclaimed by networks %s (routed by neither)\n", c.Name, strings.Join(c.Networks, ", "))
			continue
		}
		fmt.Fprintf(tw, "conflict %s\t%s%s\n", c.Name, strings.Join(c.Hosts, ", "), bound)
	}
	tw.Flush()
}
