package main

import (
	"context"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// dnsUsage lists the dns subcommands.
const dnsUsage = `usage: easytier-mygo-ctl dns status [-json]
       easytier-mygo-ctl dns query NAME [TYPE]          answer NAME as MyGo DNS would (A by default)
       easytier-mygo-ctl dns on|off                       MyGo DNS (off: EasyTier's own MagicDNS)
       easytier-mygo-ctl dns all on|off                   handle every DNS query of this computer
       easytier-mygo-ctl dns upstreams [SERVER...]        servers for other names (none: this computer's)
       easytier-mygo-ctl dns rule-add SUFFIX SERVER...    send names under SUFFIX to SERVERs
       easytier-mygo-ctl dns rule-remove SUFFIX
       easytier-mygo-ctl dns alias NAME TARGET            NAME (under mygo.internal) points at TARGET
       easytier-mygo-ctl dns alias-remove NAME
       easytier-mygo-ctl dns label NETWORK-ID [LABEL]     names become <host>.LABEL.mygo.internal (none: follow the network's name)
       easytier-mygo-ctl dns bind NAME NETWORK-ID         a legacy name (nas.et.net) stays with that network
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
	set := func(change func(*dnsmanager.Settings)) error {
		st, err := status()
		if err != nil {
			return err
		}
		s := st.Settings
		change(&s)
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
		fmt.Printf(", %.1f ms)\n", q.MS)
		for _, a := range q.Answers {
			fmt.Println("  " + a)
		}
	case "on", "off":
		return set(func(s *dnsmanager.Settings) { s.Off = args[0] == "off" })
	case "all":
		needDNS(args, 2)
		if args[1] != "on" && args[1] != "off" {
			return fmt.Errorf("expected on or off, got %q", args[1])
		}
		return set(func(s *dnsmanager.Settings) { s.All = args[1] == "on" })
	case "tailnet-upstream":
		needDNS(args, 2)
		return set(func(s *dnsmanager.Settings) {
			s.TailnetUpstream = args[1]
			if args[1] == "off" {
				s.TailnetUpstream = ""
			}
		})
	case "upstreams":
		return set(func(s *dnsmanager.Settings) { s.Upstreams = args[1:] })
	case "rule-add":
		needDNS(args, 3)
		return set(func(s *dnsmanager.Settings) {
			s.Rules = withoutRule(s.Rules, args[1])
			s.Rules = append(s.Rules, dnsmanager.ForwardRule{Suffix: args[1], Servers: args[2:]})
		})
	case "rule-remove":
		needDNS(args, 2)
		return set(func(s *dnsmanager.Settings) { s.Rules = withoutRule(s.Rules, args[1]) })
	case "alias":
		needDNS(args, 3)
		return set(func(s *dnsmanager.Settings) {
			if s.Aliases == nil {
				s.Aliases = map[string]string{}
			}
			s.Aliases[dnsmanager.Canonical(args[1])] = args[2]
		})
	case "alias-remove":
		needDNS(args, 2)
		return set(func(s *dnsmanager.Settings) { delete(s.Aliases, dnsmanager.Canonical(args[1])) })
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
		fmt.Println("all DNS: on")
	}
	if len(st.Upstreams) > 0 {
		fmt.Println("upstream:", strings.Join(st.Upstreams, " "))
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
