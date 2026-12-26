package netmux

import (
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"golang.org/x/net/dns/dnsmessage"
)

// SetDNSOff records whether the user explicitly disabled MyGo DNS, so sleeping
// zones alone do not keep virtual interface DNS enabled.
func (m *Mux) SetDNSOff(off bool) {
	m.mu.Lock()
	if m.dnsOff == off {
		m.mu.Unlock()
		return
	}
	m.dnsOff = off
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if fn != nil {
		fn(cfg)
	}
}

// SetZones records the DNS suffixes owned by network id so matching queries
// keep routing through the VPN and wake id from standby.
func (m *Mux) SetZones(id string, zones []string) {
	norm := normalizeStrings(zones)
	m.mu.Lock()
	if slices.Equal(m.zones[id], norm) {
		m.mu.Unlock()
		return
	}
	if len(norm) == 0 {
		delete(m.zones, id)
	} else {
		m.zones[id] = norm
	}
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if fn != nil {
		fn(cfg)
	}
}

// SetDNS updates the local MyGo DNS server address ("ip:port", "" when stopped)
// and search suffixes.
func (m *Mux) SetDNS(addr string, search []string) {
	search = normalizeStrings(search)
	m.mu.Lock()
	if m.dnsTo == addr && slices.Equal(m.search, search) {
		m.mu.Unlock()
		return
	}
	m.dnsTo = addr
	m.search = search
	m.broadcastDNSUpdateLocked()
	fn, cfg := m.changedLocked()
	m.mu.Unlock()
	if fn != nil {
		fn(cfg)
	}
}

// NotifyDNSReady signals that network id has published current DNS records into
// MyGo DNS after waking from standby.
func (m *Mux) NotifyDNSReady(id string) {
	m.mu.Lock()
	if id != "" {
		m.dnsReady[id] = true
	}
	m.broadcastDNSUpdateLocked()
	m.mu.Unlock()
}

func (m *Mux) dnsUpdateChLocked() <-chan struct{} {
	if m.dnsUpdates == nil {
		m.dnsUpdates = make(chan struct{})
	}
	return m.dnsUpdates
}

func (m *Mux) broadcastDNSUpdateLocked() {
	if m.dnsUpdates != nil {
		close(m.dnsUpdates)
		m.dnsUpdates = nil
	}
}

// answerDNS handles a UDP/53 query addressed to DNSAddr: wakes any matching
// sleeping network, relays through MyGo DNS (retrying transient NXDOMAIN or
// SERVFAIL during post-wake mesh convergence), or uses the underlying network
// only for unrelated queries while the local listener is stopped.
func (m *Mux) answerDNS(q udp4) {
	qname, _ := parseDNSQuestion(q.payload)
	private := matchZone(qname, "mygo.internal")
	start := time.Now()
	type wakeCall struct {
		id, reason, target string
		fn                 func(id, reason, target string)
	}
	var wakes []wakeCall
	var matchedIDs []string
	var waitIDs []string
	var shouldSettle bool
	var wokeAt time.Time

	m.mu.Lock()
	if qname != "" {
		var bestLen int
		var matchID string
		for id, zs := range m.zones {
			for _, z := range zs {
				if matchZone(qname, z) && len(z) > bestLen {
					bestLen, matchID = len(z), id
				}
			}
		}
		if matchID != "" {
			matchedIDs = []string{matchID}
		} else if private {
			for id, zs := range m.zones {
				for _, z := range zs {
					if _, after, ok := strings.Cut(z, "."); ok && after == "mygo.internal" {
						matchedIDs = append(matchedIDs, id)
						break
					}
				}
			}
		}
		for _, id := range matchedIDs {
			b := m.backends[id]
			if b == nil {
				continue
			}
			settling := !b.wokeAt.IsZero() && start.Sub(b.wokeAt) < dnsSettleWindow
			if b.state == stateSleeping || b.state == stateWaking {
				waitIDs = append(waitIDs, id)
				shouldSettle = true
				if b.state == stateSleeping && start.Sub(b.lastWake) >= wakeCooldown {
					b.lastWake = start
					if m.onWake != nil {
						wakes = append(wakes, wakeCall{id: id, reason: "dns", target: qname, fn: m.onWake})
					}
				}
			} else {
				b.lastAct.Store(start.UnixNano())
				if settling {
					shouldSettle = true
				}
			}
			if b.wokeAt.After(wokeAt) {
				wokeAt = b.wokeAt
			}
		}
	}
	m.mu.Unlock()

	for _, w := range wakes {
		w.fn(w.id, w.reason, w.target)
	}
	deadline := start.Add(dnsWakeTimeout)
	if len(waitIDs) > 0 {
		for {
			m.mu.Lock()
			anyAlive := false
			ready := m.dnsTo != ""
			for _, id := range waitIDs {
				if m.backends[id] == nil {
					continue
				}
				anyAlive = true
				if !m.dnsReady[id] {
					ready = false
				}
			}
			var ch <-chan struct{}
			if anyAlive && !ready {
				ch = m.dnsUpdateChLocked()
			}
			m.mu.Unlock()
			if !anyAlive || ready {
				break
			}
			rem := time.Until(deadline)
			if rem <= 0 {
				break
			}
			t := time.NewTimer(rem)
			select {
			case <-ch:
				t.Stop()
			case <-t.C:
			}
		}
	}

	m.mu.Lock()
	to := m.dnsTo
	fallback := m.fallbackDNS
	for _, id := range matchedIDs {
		if b := m.backends[id]; b != nil && b.wokeAt.After(wokeAt) {
			wokeAt = b.wokeAt
		}
	}
	m.mu.Unlock()

	if to != "" {
		reply := exchangeDNSUDP(to, q.payload, dnsWakeTimeout)
		if shouldSettle && (reply == nil || dnsRCode(reply) == 2 || dnsRCode(reply) == 3) {
			base := wokeAt
			if base.IsZero() {
				base = start
			}
			settleDeadline := base.Add(dnsSettleWindow)
			if deadline.Before(settleDeadline) {
				settleDeadline = deadline
			}
			for to != "" && (reply == nil || dnsRCode(reply) == 2 || dnsRCode(reply) == 3) {
				rem := time.Until(settleDeadline)
				if rem <= 0 {
					break
				}
				m.mu.Lock()
				ch := m.dnsUpdateChLocked()
				to = m.dnsTo
				m.mu.Unlock()
				if to == "" {
					break
				}
				t := time.NewTimer(min(rem, 300*time.Millisecond))
				select {
				case <-ch:
					t.Stop()
				case <-t.C:
				}
				reply = exchangeDNSUDP(to, q.payload, dnsWakeTimeout)
			}
		}
		if reply != nil {
			m.toIngress(buildUDP4(q.dst, q.src, q.dstPort, q.srcPort, reply))
		}
		return
	}
	// The wake lookup examined only the first question. Never forward a second,
	// unchecked question or a packet that cannot be classified as a query.
	var query dnsmessage.Message
	if query.Unpack(q.payload) != nil || query.Response || query.OpCode != 0 || len(query.Questions) != 1 {
		return
	}
	// Keep the original zone match even if the network detached during wake.
	if len(matchedIDs) != 0 || dnsmanager.BlocksFallback(query.Questions[0].Name.String()) {
		failure := dnsmessage.Message{
			Header: dnsmessage.Header{
				ID: query.ID, Response: true, RecursionDesired: query.RecursionDesired,
				RecursionAvailable: true, RCode: dnsmessage.RCodeServerFailure,
			},
			Questions: query.Questions,
		}
		if reply, err := failure.Pack(); err == nil {
			m.toIngress(buildUDP4(q.dst, q.src, q.dstPort, q.srcPort, reply))
		}
		return
	}
	if fallback != nil {
		for _, srv := range fallback() {
			if reply := exchangeDNSUDP(srv.String(), q.payload, 3*time.Second); reply != nil {
				m.toIngress(buildUDP4(q.dst, q.src, q.dstPort, q.srcPort, reply))
				return
			}
		}
	}
}

func dnsRCode(reply []byte) int {
	if len(reply) < 4 {
		return -1
	}
	return int(reply[3] & 0x0f)
}

func exchangeDNSUDP(addr string, payload []byte, timeout time.Duration) []byte {
	c, err := net.Dial("udp", addr)
	if err != nil {
		return nil
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	if _, err := c.Write(payload); err != nil {
		return nil
	}
	buf := make([]byte, 65535-28)
	k, err := c.Read(buf)
	if err != nil {
		return nil
	}
	return buf[:k]
}

// DNS is Android's dnsmanager.System adapter backed by Mux.
type DNS struct {
	Mux     *Mux
	Servers func() []netip.AddrPort
}

// Name names the mechanism.
func (d *DNS) Name() string { return "Android VPN" }

// Supported is always nil: the VPN carries DNS.
func (d *DNS) Supported() error { return nil }

// Prepare binds a loopback port and registers the underlying DNS fallback.
func (d *DNS) Prepare() (string, error) {
	if d.Mux != nil && d.Servers != nil {
		d.Mux.SetFallbackDNS(d.Upstreams)
	}
	return "127.0.0.1:0", nil
}

// Route points the VPN's DNS at the local MyGo DNS server.
func (d *DNS) Route(addr string, zones []string, _ bool) error {
	if d.Mux != nil && d.Servers != nil {
		d.Mux.SetFallbackDNS(d.Upstreams)
	}
	d.Mux.SetDNS(addr, slices.Clone(zones))
	return nil
}

// Clear disables the VPN's DNS server.
func (d *DNS) Clear() error {
	d.Mux.SetDNS("", nil)
	return nil
}

// Upstreams returns the underlying network's DNS servers.
func (d *DNS) Upstreams() []netip.AddrPort {
	if d.Servers == nil {
		return nil
	}
	return d.Servers()
}
