package vpnmux

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	flowMaxEntries = 2048
	flowTTL        = 5 * time.Minute
)

// flowKey identifies an active transport conversation without binding to local
// IP so source NAT rewrites still match inbound replies seamlessly.
type flowKey struct {
	v6        bool
	proto     byte
	localPort uint16
	remote    netip.Addr
	remPort   uint16
}

// flowTracker remembers phone-initiated outbound flows so inbound data belonging
// to active downloads/streams counts as activity while unsolicited inbound
// probes and background keepalives never prevent on-demand standby.
type flowTracker struct {
	mu    sync.Mutex
	flows map[flowKey]time.Time
}

func newFlowTracker() *flowTracker {
	return &flowTracker{flows: map[flowKey]time.Time{}}
}

// Clear drops all tracked outbound flows.
func (ft *flowTracker) Clear() {
	if ft == nil {
		return
	}
	ft.mu.Lock()
	clear(ft.flows)
	ft.mu.Unlock()
}

// RecordOutbound marks k as a recently active phone-initiated flow.
func (ft *flowTracker) RecordOutbound(k flowKey, now time.Time) {
	if ft == nil || !k.remote.IsValid() {
		return
	}
	ft.mu.Lock()
	if len(ft.flows) >= flowMaxEntries {
		for fk, exp := range ft.flows {
			if !now.Before(exp) {
				delete(ft.flows, fk)
			}
		}
		if len(ft.flows) >= flowMaxEntries {
			n := len(ft.flows) / 2
			for fk := range ft.flows {
				delete(ft.flows, fk)
				n--
				if n <= 0 {
					break
				}
			}
		}
	}
	ft.flows[k] = now.Add(flowTTL)
	ft.mu.Unlock()
}

// Delete removes flow k when a connection tears down (FIN/RST).
func (ft *flowTracker) Delete(k flowKey) {
	if ft == nil {
		return
	}
	ft.mu.Lock()
	delete(ft.flows, k)
	ft.mu.Unlock()
}

// MatchInbound reports whether k belongs to a non-expired phone-initiated flow,
// refreshing its lifetime on active traffic.
func (ft *flowTracker) MatchInbound(k flowKey, now time.Time) bool {
	if ft == nil || !k.remote.IsValid() {
		return false
	}
	ft.mu.Lock()
	defer ft.mu.Unlock()
	exp, ok := ft.flows[k]
	if !ok {
		return false
	}
	if !now.Before(exp) {
		delete(ft.flows, k)
		return false
	}
	ft.flows[k] = now.Add(flowTTL)
	return true
}

func isChatterUDPPort(port uint16) bool {
	switch port {
	case 0, 67, 68, 137, 138, 1900, 5353, 5355:
		return true
	}
	return false
}

// shouldWakePacket reports whether an outbound packet from the VPN interface
// represents genuine application traffic that should wake a sleeping network,
// filtering out multicast, broadcast, self-IPs, TCP teardown/keepalive ACKs,
// discovery chatter, and non-echo ICMP chatter.
//
// Inputs: p is the raw IP packet; selfAddrs and routes belong to the matching network.
func shouldWakePacket(p []byte, selfAddrs, routes []netip.Prefix) bool {
	_, active, _ := classifyOutbound(p, selfAddrs, routes)
	return active
}

// classifyOutbound classifies an outbound packet from the VPN interface.
// Returns: key identifies the flow, active is true for genuine app-initiated
// traffic (TCP SYN/data, non-chatter UDP with payload, ICMP Echo Request),
// and teardown is true for TCP FIN/RST segments.
func classifyOutbound(p []byte, selfAddrs, routes []netip.Prefix) (key flowKey, active bool, teardown bool) {
	if len(p) < 1 {
		return flowKey{}, false, false
	}
	var v6 bool
	var dst netip.Addr
	var proto byte
	var payload []byte
	switch p[0] >> 4 {
	case 4:
		if len(p) < 20 {
			return flowKey{}, false, false
		}
		ihl := int(p[0]&0x0f) * 4
		total := int(binary.BigEndian.Uint16(p[2:4]))
		if ihl < 20 || total > len(p) || total < ihl {
			return flowKey{}, false, false
		}
		// Non-initial IPv4 fragments carry no transport header to classify.
		if binary.BigEndian.Uint16(p[6:8])&0x1fff != 0 {
			return flowKey{}, false, false
		}
		dst = netip.AddrFrom4([4]byte(p[16:20]))
		proto = p[9]
		payload = p[ihl:total]
	case 6:
		if len(p) < 40 {
			return flowKey{}, false, false
		}
		v6 = true
		dst = netip.AddrFrom16([16]byte(p[24:40]))
		end := ipv6End(p)
		nxt, off, isFrag, ok := ipv6Upper(p[:end])
		if !ok || isFrag {
			return flowKey{}, false, false
		}
		proto = nxt
		payload = p[off:end]
	default:
		return flowKey{}, false, false
	}
	if !isWakeableDest(dst, selfAddrs, routes) {
		return flowKey{}, false, false
	}
	switch proto {
	case 6: // TCP
		if len(payload) < 20 {
			return flowKey{}, false, false
		}
		key = flowKey{
			v6:        v6,
			proto:     6,
			localPort: binary.BigEndian.Uint16(payload[0:2]),
			remote:    dst,
			remPort:   binary.BigEndian.Uint16(payload[2:4]),
		}
		flags := payload[13]
		if flags&0x05 != 0 { // FIN or RST
			return key, false, true
		}
		doff := int(payload[12]>>4) * 4
		if doff < 20 || doff > len(payload) {
			doff = len(payload)
		}
		dataLen := len(payload) - doff
		if flags&0x12 == 0x02 || dataLen > 0 { // fresh SYN (without ACK) or payload data
			return key, true, false
		}
		return key, false, false // pure ACK or SYN+ACK answering inbound probe
	case 17: // UDP
		if len(payload) < 8 {
			return flowKey{}, false, false
		}
		dstPort := binary.BigEndian.Uint16(payload[2:4])
		if isChatterUDPPort(dstPort) || len(payload) <= 8 {
			return flowKey{}, false, false
		}
		key = flowKey{
			v6:        v6,
			proto:     17,
			localPort: binary.BigEndian.Uint16(payload[0:2]),
			remote:    dst,
			remPort:   dstPort,
		}
		return key, true, false
	case 1: // ICMPv4: Echo Request only
		if len(payload) >= 8 && payload[0] == 8 {
			key = flowKey{v6: false, proto: 1, localPort: binary.BigEndian.Uint16(payload[4:6]), remote: dst}
			return key, true, false
		}
		return flowKey{}, false, false
	case 58: // ICMPv6: Echo Request only (suppresses ND/MLD/errors)
		if len(payload) >= 8 && payload[0] == 128 {
			key = flowKey{v6: true, proto: 58, localPort: binary.BigEndian.Uint16(payload[4:6]), remote: dst}
			return key, true, false
		}
		return flowKey{}, false, false
	default:
		return flowKey{v6: v6, proto: proto, remote: dst}, true, false
	}
}

// classifyInbound classifies an inbound packet arriving from a backend engine.
// Returns: key identifies the corresponding outbound flow (invariant to NAT IPs),
// and data is true only for real payload data / Echo Reply (never unsolicited SYNs,
// empty ACKs, RSTs, or discovery chatter).
func classifyInbound(p []byte) (key flowKey, data bool) {
	if len(p) < 1 {
		return flowKey{}, false
	}
	var v6 bool
	var src netip.Addr
	var proto byte
	var payload []byte
	switch p[0] >> 4 {
	case 4:
		if len(p) < 20 {
			return flowKey{}, false
		}
		ihl := int(p[0]&0x0f) * 4
		total := int(binary.BigEndian.Uint16(p[2:4]))
		if ihl < 20 || total > len(p) || total < ihl {
			return flowKey{}, false
		}
		if binary.BigEndian.Uint16(p[6:8])&0x1fff != 0 {
			return flowKey{}, false
		}
		src = netip.AddrFrom4([4]byte(p[12:16]))
		proto = p[9]
		payload = p[ihl:total]
	case 6:
		if len(p) < 40 {
			return flowKey{}, false
		}
		v6 = true
		src = netip.AddrFrom16([16]byte(p[8:24]))
		end := ipv6End(p)
		nxt, off, isFrag, ok := ipv6Upper(p[:end])
		if !ok || isFrag {
			return flowKey{}, false
		}
		proto = nxt
		payload = p[off:end]
	default:
		return flowKey{}, false
	}
	switch proto {
	case 6: // TCP
		if len(payload) < 20 {
			return flowKey{}, false
		}
		flags := payload[13]
		if flags&0x04 != 0 { // RST
			return flowKey{}, false
		}
		doff := int(payload[12]>>4) * 4
		if doff < 20 || doff > len(payload) {
			doff = len(payload)
		}
		if len(payload) <= doff {
			return flowKey{}, false
		}
		key = flowKey{
			v6:        v6,
			proto:     6,
			localPort: binary.BigEndian.Uint16(payload[2:4]),
			remote:    src,
			remPort:   binary.BigEndian.Uint16(payload[0:2]),
		}
		return key, true
	case 17: // UDP
		if len(payload) <= 8 {
			return flowKey{}, false
		}
		srcPort := binary.BigEndian.Uint16(payload[0:2])
		dstPort := binary.BigEndian.Uint16(payload[2:4])
		if isChatterUDPPort(srcPort) || isChatterUDPPort(dstPort) {
			return flowKey{}, false
		}
		key = flowKey{
			v6:        v6,
			proto:     17,
			localPort: dstPort,
			remote:    src,
			remPort:   srcPort,
		}
		return key, true
	case 1: // ICMPv4 Echo Reply
		if len(payload) >= 8 && payload[0] == 0 {
			key = flowKey{v6: false, proto: 1, localPort: binary.BigEndian.Uint16(payload[4:6]), remote: src}
			return key, true
		}
		return flowKey{}, false
	case 58: // ICMPv6 Echo Reply
		if len(payload) >= 8 && payload[0] == 129 {
			key = flowKey{v6: true, proto: 58, localPort: binary.BigEndian.Uint16(payload[4:6]), remote: src}
			return key, true
		}
		return flowKey{}, false
	default:
		return flowKey{v6: v6, proto: proto, remote: src}, true
	}
}

func isWakeableDest(dst netip.Addr, selfAddrs, routes []netip.Prefix) bool {
	if !dst.IsValid() || dst.IsMulticast() || dst.IsLoopback() || dst.IsUnspecified() || dst.IsLinkLocalMulticast() || dst.IsLinkLocalUnicast() {
		return false
	}
	if dst == DNSAddr {
		return false
	}
	if dst.Is4() && dst.As4() == [4]byte{255, 255, 255, 255} {
		return false
	}
	for _, a := range selfAddrs {
		if a.Addr() == dst {
			return false
		}
	}
	if dst.Is4() {
		d4 := binary.BigEndian.Uint32(dst.AsSlice())
		for _, r := range routes {
			if !r.Addr().Is4() || r.Bits() > 30 || !r.Contains(dst) {
				continue
			}
			base := binary.BigEndian.Uint32(r.Masked().Addr().AsSlice())
			mask := ^uint32(0) >> r.Bits()
			if d4 == base|mask {
				return false
			}
		}
	}
	return true
}

// parseDNSQuestion extracts the normalized lowercase domain name (no trailing
// dot) from a wire-format DNS query payload.
func parseDNSQuestion(payload []byte) (string, bool) {
	var p dnsmessage.Parser
	if _, err := p.Start(payload); err != nil {
		return "", false
	}
	q, err := p.Question()
	if err != nil {
		return "", false
	}
	name := strings.TrimSuffix(strings.ToLower(q.Name.String()), ".")
	if name == "" {
		return "", false
	}
	return name, true
}

// matchZone reports whether qname matches zone directly or as a subdomain.
func matchZone(qname, zone string) bool {
	z := strings.Trim(strings.ToLower(zone), ".")
	if qname == "" || z == "" {
		return false
	}
	return qname == z || strings.HasSuffix(qname, "."+z)
}
