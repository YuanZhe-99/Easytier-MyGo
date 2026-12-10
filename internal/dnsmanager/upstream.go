package dnsmanager

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// UpstreamKind distinguishes the dynamic system DNS placeholder from an
// explicit user-configured server.
type UpstreamKind string

const (
	// UpstreamSystem dynamically resolves to this computer's current DNS
	// servers on every query, automatically following network switches.
	UpstreamSystem UpstreamKind = "system"
	// UpstreamCustom is an explicit DNS server (IP, IP:port, udp://, tcp://,
	// tls:// DoT, or https:// DoH).
	UpstreamCustom UpstreamKind = "custom"
)

// UpstreamRoute controls how a custom DNS server is reached.
type UpstreamRoute string

const (
	// RouteDirect sends queries directly over this computer's own network
	// (default), bypassing an active global exit node.
	RouteDirect UpstreamRoute = "direct"
	// RouteExit sends queries through a chosen exit node (independent of the
	// global exit node, or following it when ExitNetwork is empty), falling
	// back to a direct connection when that exit node is unavailable.
	RouteExit UpstreamRoute = "exit"
)

// UpstreamStrategy chooses how multiple upstream entries are queried.
type UpstreamStrategy string

const (
	// StrategyFallback asks entries in list order, starting the next one
	// when the previous has not answered within stagger or failed (default).
	StrategyFallback UpstreamStrategy = "fallback"
	// StrategyStrict asks entries in list order one at a time, trying the
	// next entry only after the current one fails or times out.
	StrategyStrict UpstreamStrategy = "strict"
	// StrategyParallel asks every entry at once and returns the first valid
	// answer, cancelling the rest.
	StrategyParallel UpstreamStrategy = "parallel"
	// StrategyFastest tracks recent response times per entry and prefers the
	// fastest healthy one automatically, failing over on errors.
	StrategyFastest UpstreamStrategy = "fastest"
)

// UpstreamProto names the wire protocol of a parsed custom DNS server.
type UpstreamProto string

const (
	ProtoUDP UpstreamProto = "udp"
	ProtoTCP UpstreamProto = "tcp"
	ProtoDoT UpstreamProto = "dot"
	ProtoDoH UpstreamProto = "doh"
)

// UpstreamEntry is one item in Settings.UpstreamList.
type UpstreamEntry struct {
	Kind    UpstreamKind `json:"kind"`
	Address string       `json:"address,omitempty"`
	// Bootstrap is an optional IP address used to dial a hostname-based DoH
	// or DoT server without relying on local DNS resolution.
	Bootstrap string        `json:"bootstrap,omitempty"`
	Route     UpstreamRoute `json:"route,omitempty"`
	// ExitNetwork is the network ID carrying exit-routed queries ("" means
	// follow the computer's active global exit node).
	ExitNetwork string `json:"exit_network,omitempty"`
	// ExitNode is the peer IP or Tailscale node ID ("" for EasyTier's
	// document exit_nodes list or when following the global exit node).
	ExitNode string `json:"exit_node,omitempty"`
	// ExitName is a display label snapshot for the chosen exit node.
	ExitName string `json:"exit_name,omitempty"`
}

// DNSExitCandidate describes an exit node that can be selected for a custom
// DNS entry in the current run mode and network mode.
type DNSExitCandidate struct {
	Network     string `json:"network"`
	NetworkName string `json:"network_name"`
	Engine      string `json:"engine"`
	Node        string `json:"node"`
	Hostname    string `json:"hostname"`
	Addr        string `json:"addr,omitempty"`
	Online      bool   `json:"online"`
	Selectable  bool   `json:"selectable"`
	Reason      string `json:"reason,omitempty"`
	Global      bool   `json:"global,omitempty"`
}

// UpstreamState reports live status for one entry in EffectiveUpstreams.
type UpstreamState struct {
	Kind           UpstreamKind  `json:"kind"`
	Address        string        `json:"address,omitempty"`
	Proto          UpstreamProto `json:"proto,omitempty"`
	Route          UpstreamRoute `json:"route,omitempty"`
	DirectFallback bool          `json:"direct_fallback,omitempty"`
	Reason         string        `json:"reason,omitempty"`
}

// DialFunc opens a TCP or UDP connection to addr.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// ExitDialer dials an upstream DNS server through a chosen exit node.
type ExitDialer interface {
	// DialExit opens a TCP or UDP connection to addr through (networkID, exitNode).
	// Inputs: networkID "" means follow the computer's active global exit node;
	// proto is "udp" or "tcp"; addr is "host:port" or "ip:port".
	// Returns: the connection, the resolved network ID (for QueryLog.Network),
	// or ErrExitTCPOnly when the backend supports TCP only, or
	// ErrExitUnavailable when the exit target cannot currently be used.
	DialExit(ctx context.Context, networkID, exitNode, proto, addr string) (conn net.Conn, resolvedNet string, err error)
}

var (
	// ErrExitTCPOnly reports that an exit backend (such as EasyTier's Fusion
	// SOCKS5 bridge) supports TCP only; the forwarder retries plain DNS over
	// RFC 1035 TCP.
	ErrExitTCPOnly = errors.New("exit backend supports TCP only")
	// ErrExitUnavailable reports that the chosen exit node is offline,
	// stopped, or unavailable in the current mode; the forwarder falls back
	// to a direct connection.
	ErrExitUnavailable = errors.New("exit node unavailable")
)

// ParsedUpstream is a validated custom DNS server specification.
type ParsedUpstream struct {
	Proto    UpstreamProto
	AddrPort netip.AddrPort // valid when the server host is an IP literal
	Host     string         // IP literal or domain name (TLS ServerName / HTTP Host)
	Port     uint16
	URL      string // normalized URL for DoH
	Raw      string // display address
}

// NeedsBootstrap reports whether dialing p requires resolving a domain name.
func (p ParsedUpstream) NeedsBootstrap() bool {
	return (p.Proto == ProtoDoT || p.Proto == ProtoDoH) && !p.AddrPort.IsValid()
}

// ValidStrategy reports whether s is a supported query strategy ("" means default).
func ValidStrategy(s UpstreamStrategy) bool {
	switch s {
	case "", StrategyFallback, StrategyStrict, StrategyParallel, StrategyFastest:
		return true
	}
	return false
}

// EffectiveStrategy returns s or StrategyFallback when s is empty.
func EffectiveStrategy(s UpstreamStrategy) UpstreamStrategy {
	if s == "" {
		return StrategyFallback
	}
	return s
}

// EffectiveUpstreams returns the ordered upstream list represented by s:
// Settings.UpstreamList when set, else legacy Settings.Upstreams mapped to
// direct custom entries, else the single default system DNS placeholder.
func EffectiveUpstreams(s Settings) []UpstreamEntry {
	if len(s.UpstreamList) > 0 {
		out := make([]UpstreamEntry, len(s.UpstreamList))
		for i, e := range s.UpstreamList {
			out[i] = normalizeEntry(e)
		}
		return out
	}
	if len(s.Upstreams) > 0 {
		out := make([]UpstreamEntry, 0, len(s.Upstreams))
		for _, raw := range s.Upstreams {
			if raw = strings.TrimSpace(raw); raw != "" {
				out = append(out, UpstreamEntry{Kind: UpstreamCustom, Address: raw, Route: RouteDirect})
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return []UpstreamEntry{{Kind: UpstreamSystem}}
}

// HasCustomUpstreams reports whether s explicitly overrides the default
// single "system" upstream (used to decide whether Tailscale's automatic
// global exit DNS proxy takes precedence).
func HasCustomUpstreams(s Settings) bool {
	if len(s.Upstreams) > 0 {
		return true
	}
	for _, e := range s.UpstreamList {
		if e.Kind == UpstreamCustom {
			return true
		}
	}
	return false
}

func normalizeEntry(e UpstreamEntry) UpstreamEntry {
	e.Address = strings.TrimSpace(e.Address)
	e.Bootstrap = strings.TrimSpace(e.Bootstrap)
	e.ExitNetwork = strings.TrimSpace(e.ExitNetwork)
	e.ExitNode = strings.TrimSpace(e.ExitNode)
	e.ExitName = strings.TrimSpace(e.ExitName)
	if e.Kind == "" {
		if strings.EqualFold(e.Address, string(UpstreamSystem)) {
			e.Kind = UpstreamSystem
		} else {
			e.Kind = UpstreamCustom
		}
	}
	if e.Kind == UpstreamSystem {
		return UpstreamEntry{Kind: UpstreamSystem}
	}
	if e.Route == "" {
		e.Route = RouteDirect
	}
	if e.Route != RouteExit {
		e.ExitNetwork, e.ExitNode, e.ExitName = "", "", ""
	}
	return e
}

// forbiddenUpstreamAddr rejects addresses that would loop back into this
// resolver, the OS stub resolver, or an engine's internal DNS server.
// Notes: loopback on non-53 ports is permitted so local custom forwarders
// (and unit tests) can bind ephemeral loopback ports.
func forbiddenUpstreamAddr(a netip.Addr, port uint16) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsUnspecified() || coreDNS[a] {
		return true
	}
	if a == netip.MustParseAddr("169.254.53.53") || a == netip.MustParseAddr("127.0.0.153") {
		return true
	}
	if a.IsLoopback() && port == 53 {
		return true
	}
	return false
}

// ParseUpstream validates and parses one custom DNS server address:
//   - IP or IP:port (plain UDP, default port 53)
//   - udp://IP[:port] or tcp://IP[:port] (default port 53)
//   - tls://host[:port] or tls://IP[:port] (DoT, default port 853)
//   - https://host[:port]/path (DoH, default port 443)
//
// Returns: the parsed server or an error describing why raw is invalid.
func ParseUpstream(raw string) (ParsedUpstream, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ParsedUpstream{}, errors.New("DNS server address is empty")
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "https://"):
		return parseDoHUpstream(raw)
	case strings.HasPrefix(lower, "tls://"):
		return parseDoTUpstream(raw)
	case strings.HasPrefix(lower, "tcp://"):
		return parseIPSchemeUpstream(raw, "tcp://", ProtoTCP)
	case strings.HasPrefix(lower, "udp://"):
		return parseIPSchemeUpstream(raw, "udp://", ProtoUDP)
	case strings.Contains(raw, "://"):
		scheme, _, _ := strings.Cut(raw, "://")
		return ParsedUpstream{}, fmt.Errorf("unsupported DNS protocol %q (use IP, tcp://, tls:// or https://)", scheme)
	default:
		ap, ok := ParseServer(raw)
		if !ok {
			return ParsedUpstream{}, fmt.Errorf("%q is not a DNS server address", raw)
		}
		if forbiddenUpstreamAddr(ap.Addr(), ap.Port()) {
			return ParsedUpstream{}, fmt.Errorf("%q cannot be used as an upstream DNS server", raw)
		}
		return ParsedUpstream{
			Proto:    ProtoUDP,
			AddrPort: ap,
			Host:     ap.Addr().String(),
			Port:     ap.Port(),
			Raw:      ap.String(),
		}, nil
	}
}

func parseIPSchemeUpstream(raw, prefix string, proto UpstreamProto) (ParsedUpstream, error) {
	body := strings.TrimSpace(raw[len(prefix):])
	if strings.ContainsAny(body, "/?#@") {
		return ParsedUpstream{}, fmt.Errorf("%q is not a valid %s DNS server address", raw, proto)
	}
	ap, ok := ParseServer(body)
	if !ok {
		return ParsedUpstream{}, fmt.Errorf("%q is not a DNS server address", raw)
	}
	if forbiddenUpstreamAddr(ap.Addr(), ap.Port()) {
		return ParsedUpstream{}, fmt.Errorf("%q cannot be used as an upstream DNS server", raw)
	}
	return ParsedUpstream{
		Proto:    proto,
		AddrPort: ap,
		Host:     ap.Addr().String(),
		Port:     ap.Port(),
		Raw:      string(proto) + "://" + ap.String(),
	}, nil
}

func parseDoTUpstream(raw string) (ParsedUpstream, error) {
	body := strings.TrimSpace(raw[len("tls://"):])
	if body == "" || strings.ContainsAny(body, "/?#@ \t") {
		return ParsedUpstream{}, fmt.Errorf("%q is not a valid DNS-over-TLS server", raw)
	}
	var host string
	var port uint16 = 853
	if ap, err := netip.ParseAddrPort(body); err == nil {
		host, port = ap.Addr().Unmap().String(), ap.Port()
	} else if a, err := netip.ParseAddr(strings.Trim(body, "[]")); err == nil {
		host = a.Unmap().String()
	} else if h, p, err := net.SplitHostPort(body); err == nil {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil || n == 0 {
			return ParsedUpstream{}, fmt.Errorf("%q has an invalid port", raw)
		}
		host, port = h, uint16(n)
	} else {
		host = body
	}
	p := ParsedUpstream{Proto: ProtoDoT, Host: host, Port: port}
	if a, err := netip.ParseAddr(host); err == nil {
		a = a.Unmap()
		if forbiddenUpstreamAddr(a, port) {
			return ParsedUpstream{}, fmt.Errorf("%q cannot be used as an upstream DNS server", raw)
		}
		p.AddrPort = netip.AddrPortFrom(a, port)
		p.Host = a.String()
		p.Raw = "tls://" + p.AddrPort.String()
		return p, nil
	}
	canon := Canonical(host)
	if !ValidZone(canon) {
		return ParsedUpstream{}, fmt.Errorf("%q is not a valid DNS-over-TLS host", raw)
	}
	p.Host = canon
	if port == 853 {
		p.Raw = "tls://" + canon
	} else {
		p.Raw = fmt.Sprintf("tls://%s:%d", canon, port)
	}
	return p, nil
}

func parseDoHUpstream(raw string) (ParsedUpstream, error) {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil || u.Fragment != "" {
		return ParsedUpstream{}, fmt.Errorf("%q is not a valid DNS-over-HTTPS URL", raw)
	}
	host := u.Hostname()
	if host == "" {
		return ParsedUpstream{}, fmt.Errorf("%q is not a valid DNS-over-HTTPS URL", raw)
	}
	var port uint16 = 443
	if ps := u.Port(); ps != "" {
		n, err := strconv.ParseUint(ps, 10, 16)
		if err != nil || n == 0 {
			return ParsedUpstream{}, fmt.Errorf("%q has an invalid port", raw)
		}
		port = uint16(n)
	}
	u.Scheme = "https"
	if u.Path == "" {
		u.Path = "/dns-query"
	}
	p := ParsedUpstream{Proto: ProtoDoH, Host: host, Port: port, URL: u.String(), Raw: u.String()}
	if a, err := netip.ParseAddr(host); err == nil {
		a = a.Unmap()
		if forbiddenUpstreamAddr(a, port) {
			return ParsedUpstream{}, fmt.Errorf("%q cannot be used as an upstream DNS server", raw)
		}
		p.AddrPort = netip.AddrPortFrom(a, port)
		p.Host = a.String()
		return p, nil
	}
	canon := Canonical(host)
	if !ValidZone(canon) {
		return ParsedUpstream{}, fmt.Errorf("%q is not a valid DNS-over-HTTPS host", raw)
	}
	p.Host = canon
	return p, nil
}

// ParseBootstrap validates an optional bootstrap IP address for hostname-based
// DoH or DoT servers. Returns the zero Addr when raw is empty.
func ParseBootstrap(raw string) (netip.Addr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Addr{}, nil
	}
	a, err := netip.ParseAddr(raw)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("%q is not a valid bootstrap IP address", raw)
	}
	a = a.Unmap()
	if forbiddenUpstreamAddr(a, 53) {
		return netip.Addr{}, fmt.Errorf("%q cannot be used as a bootstrap IP address", raw)
	}
	return a, nil
}

// ValidateUpstreamList checks every entry in list (at most one system entry,
// valid addresses, valid routes, valid optional bootstrap IPs).
func ValidateUpstreamList(list []UpstreamEntry) error {
	seenSystem := false
	for _, raw := range list {
		e := normalizeEntry(raw)
		switch e.Kind {
		case UpstreamSystem:
			if seenSystem {
				return errors.New("system default DNS can only appear once in the list")
			}
			seenSystem = true
		case UpstreamCustom:
			p, err := ParseUpstream(e.Address)
			if err != nil {
				return err
			}
			if e.Bootstrap != "" {
				if !p.NeedsBootstrap() {
					return fmt.Errorf("bootstrap IP only applies to hostname-based DoH or DoT servers (%s)", e.Address)
				}
				if _, err := ParseBootstrap(e.Bootstrap); err != nil {
					return err
				}
			}
			switch e.Route {
			case RouteDirect, RouteExit:
			default:
				return fmt.Errorf("unknown DNS route %q", e.Route)
			}
		default:
			return fmt.Errorf("unknown upstream kind %q", e.Kind)
		}
	}
	return nil
}

// NormalizeUpstreamList returns a canonicalized copy of list.
func NormalizeUpstreamList(list []UpstreamEntry) []UpstreamEntry {
	if len(list) == 0 {
		return nil
	}
	out := make([]UpstreamEntry, len(list))
	for i, e := range list {
		out[i] = normalizeEntry(e)
	}
	return out
}

// FormatUpstreamsDisplay builds a flattened list of strings describing the
// current effective upstreams (for backward-compatible Status.Upstreams).
func FormatUpstreamsDisplay(entries []UpstreamEntry, sysAddrs []netip.AddrPort) []string {
	var out []string
	for _, e := range entries {
		switch e.Kind {
		case UpstreamSystem:
			for _, a := range sysAddrs {
				out = append(out, a.String())
			}
		case UpstreamCustom:
			if p, err := ParseUpstream(e.Address); err == nil {
				out = append(out, p.Raw)
			} else if e.Address != "" {
				out = append(out, e.Address)
			}
		}
	}
	return out
}

// SameAddrPorts reports whether two server lists have the same addresses in order.
func SameAddrPorts(a, b []netip.AddrPort) bool {
	return slices.Equal(a, b)
}
