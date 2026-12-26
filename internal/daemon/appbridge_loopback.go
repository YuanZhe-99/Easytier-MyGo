package daemon

import (
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/cores"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
)

var loopbackVersion = regexp.MustCompile(`^2\.7\.2(-[0-9a-f]{7,40}(-[0-9]{8})?)?$`)

// loopbackRelease restricts native forwarding to the verified full release.
func loopbackRelease(c cores.Core) bool {
	return c.Kind == cores.KindFull && !c.Pre && c.Release() == "v2.7.2"
}

// loopbackPolicy holds only launch facts, never a raw document or a service list.
type loopbackPolicy struct {
	rev       string
	projected time.Time
	proxy     netip.AddrPort
	allowed   [][2]uint16
}

// loopbackObservation tracks the additional bridge facts on the worker's publication goroutine.
type loopbackObservation struct {
	version   string
	listeners []string
}

// changed consumes the worker's detached detail snapshot, retaining only the listener list and version.
func (o *loopbackObservation) changed(detail localapi.NetworkDetail) bool {
	if o.version == detail.Status.CoreVersion && slices.Equal(o.listeners, detail.Listeners) {
		return false
	}
	o.version, o.listeners = detail.Status.CoreVersion, detail.Listeners
	return true
}

// newLoopbackPolicy reads the exact projected launch copy once. The route cache
// can fall back to a saved draft and cannot establish these permissions.
func newLoopbackPolicy(frozen, started string) *loopbackPolicy {
	var doc struct {
		Flags struct {
			NoTUN bool `toml:"no_tun"`
			Stack bool `toml:"use_smoltcp"`
		} `toml:"flags"`
		ACL       *struct{} `toml:"acl"`
		Whitelist []string  `toml:"tcp_whitelist"`
		SOCKS5    string    `toml:"socks5_proxy"`
	}
	if toml.Unmarshal([]byte(started), &doc) != nil || !doc.Flags.NoTUN || !doc.Flags.Stack || doc.ACL != nil {
		return nil
	}
	if !strings.HasPrefix(doc.SOCKS5, "socks5://") {
		return nil
	}
	proxy := parseEasyTierSocks5(started)
	if !proxy.Addr().IsLoopback() || proxy.Port() == 0 {
		return nil
	}
	p := &loopbackPolicy{rev: configdoc.Revision(frozen), projected: time.Now(), proxy: proxy}
	for _, item := range doc.Whitelist {
		first, last, ranged := strings.Cut(item, "-")
		if !ranged {
			last = first
		}
		lo, err1 := strconv.ParseUint(first, 10, 16)
		hi, err2 := strconv.ParseUint(last, 10, 16)
		if err1 != nil || err2 != nil || lo > hi {
			return nil
		}
		p.allowed = append(p.allowed, [2]uint16{uint16(lo), uint16(hi)})
	}
	return p
}

// registeredTCPPorts applies the bridge's default TCP registration semantics once per snapshot.
func registeredTCPPorts(services []samehost.ServiceInfo) []uint16 {
	var ports []uint16
	for _, svc := range services {
		if svc.Port == 0 || svc.Port == samehost.Port {
			continue
		}
		if len(svc.Protos) == 0 || slices.ContainsFunc(svc.Protos, func(proto string) bool { return strings.EqualFold(strings.TrimSpace(proto), "tcp") }) {
			ports = append(ports, svc.Port)
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

// loopbackTCPPorts reports the policy for registered ports. The client must check that
// its existing local socket can receive IPv4 loopback connections on this port.
func (e *workerEntry) loopbackTCPPorts(detail localapi.NetworkDetail, proxy netip.AddrPort, registered []uint16) string {
	p := e.loopback.Load()
	s := detail.Status
	if len(registered) == 0 || p == nil || !e.loopbackOfficial.Load() || e.port <= 0 || e.mini || s.Mini {
		return ""
	}
	if !s.Run || s.State != localapi.StateConnected || !loopbackVersion.MatchString(s.CoreVersion) {
		return ""
	}
	// Projection precedes process startup. During a restart the last published
	// observation can still describe the previous launch of the same revision.
	if s.Applied != p.rev || s.StartedAt.Before(p.projected) || proxy != p.proxy {
		return ""
	}
	if ip, ok := parsePeerAddr(s.VirtualIPv4); !ok || !ip.Is4() || !ip.IsGlobalUnicast() {
		return ""
	}
	blocked := map[uint16]bool{uint16(e.port): true, proxy.Port(): true}
	for _, raw := range detail.Listeners {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		switch u.Scheme {
		case "udp", "wg", "quic", "ring":
			continue
		}
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil {
			return ""
		}
		blocked[uint16(port)] = true
	}
	var out strings.Builder
	for _, port := range registered {
		if blocked[port] {
			continue
		}
		if len(p.allowed) > 0 && !slices.ContainsFunc(p.allowed, func(r [2]uint16) bool { return r[0] <= port && port <= r[1] }) {
			continue
		}
		if out.Len() != 0 {
			out.WriteByte(',')
		}
		out.WriteString(strconv.Itoa(int(port)))
	}
	return out.String()
}

// claimBridgeProxy withdraws both capabilities from every ambiguous owner.
func claimBridgeProxy(owners map[netip.AddrPort]int, out []appbridge.NetworkSnapshot, n *appbridge.NetworkSnapshot, addr netip.AddrPort) {
	if i, exists := owners[addr]; exists {
		out[i].ScopedSOCKS5, n.ScopedSOCKS5 = false, false
		out[i].LoopbackTCPPorts, n.LoopbackTCPPorts = "", ""
	} else {
		owners[addr] = len(out)
	}
}
