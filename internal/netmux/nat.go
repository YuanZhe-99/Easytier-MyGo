package netmux

import (
	"encoding/binary"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

const (
	natMaxEntries = 4096
	natEntryTTL   = 5 * time.Minute
)

// natFlowKey identifies a fallback-rewritten flow when the OS emitted a source
// IP other than the fixed Fusion host IP (FusionIPv4 / FusionIPv6).
type natFlowKey struct {
	v6        bool
	proto     byte
	localPort uint16
	remote    netip.Addr
	remPort   uint16
}

type natProtoKey struct {
	v6     bool
	proto  byte
	remote netip.Addr
}

type natEntry struct {
	origSrc netip.Addr
	expires time.Time
}

// natTable rewrites packet source/destination addresses between EasyTier-MyGo's
// fixed Fusion host address (FusionIPv4 / FusionIPv6) and one backend network's
// own virtual IP.
//
// Notes: when packets carry FusionIPv4/FusionIPv6 (the steady-state fast path),
// Outbound and Inbound are completely stateless, lock-free, and zero-allocation,
// handling both outbound replies and unsolicited inbound connections cleanly.
// A bounded fallback table handles rare non-fusion OS source addresses.
type natTable struct {
	host4, host6 netip.Addr
	hasForeign   atomic.Bool
	mu           sync.Mutex
	flows        map[natFlowKey]natEntry
	byProto      map[natProtoKey]natEntry
}

// newNATTable allocates a backend NAT state table.
func newNATTable() *natTable {
	return &natTable{
		host4: FusionIPv4, host6: FusionIPv6,
		flows:   map[natFlowKey]natEntry{},
		byProto: map[natProtoKey]natEntry{},
	}
}

// Clear drops any fallback stateful NAT entries.
func (t *natTable) Clear() {
	if t == nil || !t.hasForeign.Load() {
		return
	}
	t.mu.Lock()
	clear(t.flows)
	clear(t.byProto)
	t.hasForeign.Store(false)
	t.mu.Unlock()
}

// Outbound rewrites p's source address to selfV4/selfV6 in place.
// Inputs: p is the raw IP packet; selfV4/selfV6 are the backend's virtual IPs;
// now is used only if a non-fusion source IP needs fallback flow tracking.
// Returns: whether p was rewritten, along with original and replacement IPs.
func (t *natTable) Outbound(p []byte, selfV4, selfV6 netip.Addr, now time.Time) (rewritten bool, origSrc, newSrc netip.Addr) {
	if t == nil || len(p) < 1 {
		return false, netip.Addr{}, netip.Addr{}
	}
	switch p[0] >> 4 {
	case 4:
		if !selfV4.IsValid() || !selfV4.Is4() || len(p) < 20 {
			return false, netip.Addr{}, netip.Addr{}
		}
		ihl := int(p[0]&0x0f) * 4
		total := int(binary.BigEndian.Uint16(p[2:4]))
		if ihl < 20 || total > len(p) || total < ihl {
			return false, netip.Addr{}, netip.Addr{}
		}
		orig := netip.AddrFrom4([4]byte(p[12:16]))
		if orig == selfV4 {
			return false, netip.Addr{}, netip.Addr{}
		}
		proto := p[9]
		fragOff := binary.BigEndian.Uint16(p[6:8]) & 0x1fff
		// Only record stateful flow state when OS used a non-fusion source IP.
		if orig != t.host4 {
			dst := netip.AddrFrom4([4]byte(p[16:20]))
			var fk natFlowKey
			hasFlow := false
			if fragOff == 0 {
				fk, hasFlow = extractOutboundFlow(false, proto, dst, p[ihl:total])
			}
			t.record(fk, hasFlow, natProtoKey{v6: false, proto: proto, remote: dst}, orig, now)
		}
		var oldSrc4 [4]byte
		copy(oldSrc4[:], p[12:16])
		newSrc4 := selfV4.As4()
		copy(p[12:16], newSrc4[:])
		ipSum := binary.BigEndian.Uint16(p[10:12])
		binary.BigEndian.PutUint16(p[10:12], csumUpdate(ipSum, oldSrc4[:], newSrc4[:], false))
		if fragOff == 0 {
			updateTransportCsum4(p[ihl:total], proto, oldSrc4[:], newSrc4[:])
		}
		return true, orig, selfV4

	case 6:
		if !selfV6.IsValid() || !selfV6.Is6() || len(p) < 40 {
			return false, netip.Addr{}, netip.Addr{}
		}
		orig := netip.AddrFrom16([16]byte(p[8:24]))
		if orig == selfV6 {
			return false, netip.Addr{}, netip.Addr{}
		}
		end := ipv6End(p)
		proto, off, isFrag, ok := ipv6Upper(p[:end])
		if !ok {
			return false, netip.Addr{}, netip.Addr{}
		}
		if orig != t.host6 {
			dst := netip.AddrFrom16([16]byte(p[24:40]))
			var fk natFlowKey
			hasFlow := false
			if !isFrag {
				fk, hasFlow = extractOutboundFlow(true, proto, dst, p[off:end])
			}
			t.record(fk, hasFlow, natProtoKey{v6: true, proto: proto, remote: dst}, orig, now)
		}
		var oldSrc16 [16]byte
		copy(oldSrc16[:], p[8:24])
		newSrc16 := selfV6.As16()
		copy(p[8:24], newSrc16[:])
		if !isFrag {
			updateTransportCsum6(p[off:end], proto, oldSrc16[:], newSrc16[:])
		}
		return true, orig, selfV6
	}
	return false, netip.Addr{}, netip.Addr{}
}

// Inbound rewrites an inbound packet's destination address from this backend's
// selfV4/selfV6 to the target host address (FusionIPv4/FusionIPv6 on the
// stateless fast path, or a recorded foreign source address when present).
// Inputs: p is mutated in place; selfV4/selfV6 are the backend's virtual IPs;
// fusionDest is true when the host interface holds fixed FusionIPv4/FusionIPv6.
// Returns: true if p was rewritten.
func (t *natTable) Inbound(p []byte, selfV4, selfV6 netip.Addr, fusionDest bool, now time.Time) bool {
	if t == nil || len(p) < 1 {
		return false
	}
	switch p[0] >> 4 {
	case 4:
		if !selfV4.IsValid() || !selfV4.Is4() || len(p) < 20 {
			return false
		}
		ihl := int(p[0]&0x0f) * 4
		total := int(binary.BigEndian.Uint16(p[2:4]))
		if ihl < 20 || total > len(p) || total < ihl {
			return false
		}
		dst := netip.AddrFrom4([4]byte(p[16:20]))
		if dst != selfV4 {
			return false
		}
		proto := p[9]
		fragOff := binary.BigEndian.Uint16(p[6:8]) & 0x1fff

		if fragOff == 0 && proto == 1 && total >= ihl+8 && isICMP4Error(p[ihl]) {
			return t.inboundICMP4Error(p, ihl, total, selfV4, fusionDest, now)
		}

		target := netip.Addr{}
		if t.hasForeign.Load() {
			src := netip.AddrFrom4([4]byte(p[12:16]))
			var fk natFlowKey
			hasFlow := false
			if fragOff == 0 {
				fk, hasFlow = extractInboundFlow(false, proto, src, p[ihl:total])
			}
			if orig, ok := t.lookup(fk, hasFlow, natProtoKey{v6: false, proto: proto, remote: src}, now); ok && orig.Is4() {
				target = orig
			}
		}
		if !target.IsValid() && fusionDest {
			target = t.host4
		}
		if !target.IsValid() || target == selfV4 {
			return false
		}
		var oldDst4 [4]byte
		copy(oldDst4[:], p[16:20])
		newDst4 := target.As4()
		copy(p[16:20], newDst4[:])
		ipSum := binary.BigEndian.Uint16(p[10:12])
		binary.BigEndian.PutUint16(p[10:12], csumUpdate(ipSum, oldDst4[:], newDst4[:], false))
		if fragOff == 0 {
			updateTransportCsum4(p[ihl:total], proto, oldDst4[:], newDst4[:])
		}
		return true

	case 6:
		if !selfV6.IsValid() || !selfV6.Is6() || len(p) < 40 {
			return false
		}
		dst := netip.AddrFrom16([16]byte(p[24:40]))
		if dst != selfV6 {
			return false
		}
		end := ipv6End(p)
		proto, off, isFrag, ok := ipv6Upper(p[:end])
		if !ok {
			return false
		}
		target := netip.Addr{}
		if t.hasForeign.Load() {
			src := netip.AddrFrom16([16]byte(p[8:24]))
			var fk natFlowKey
			hasFlow := false
			if !isFrag {
				fk, hasFlow = extractInboundFlow(true, proto, src, p[off:end])
			}
			if orig, ok := t.lookup(fk, hasFlow, natProtoKey{v6: true, proto: proto, remote: src}, now); ok && orig.Is6() {
				target = orig
			}
		}
		if !target.IsValid() && fusionDest {
			target = t.host6
		}
		if !target.IsValid() || target == selfV6 {
			return false
		}
		var oldDst16 [16]byte
		copy(oldDst16[:], p[24:40])
		newDst16 := target.As16()
		copy(p[24:40], newDst16[:])
		if !isFrag {
			updateTransportCsum6(p[off:end], proto, oldDst16[:], newDst16[:])
		}
		return true
	}
	return false
}

func (t *natTable) inboundICMP4Error(p []byte, outerIHL, total int, selfV4 netip.Addr, fusionDest bool, now time.Time) bool {
	innerStart := outerIHL + 8
	if total < innerStart+20 {
		return false
	}
	inner := p[innerStart:total]
	if inner[0]>>4 != 4 {
		return false
	}
	innerIHL := int(inner[0]&0x0f) * 4
	if innerIHL < 20 || len(inner) < innerIHL+8 {
		return false
	}
	if netip.AddrFrom4([4]byte(inner[12:16])) != selfV4 {
		return false
	}
	target := netip.Addr{}
	if t.hasForeign.Load() {
		innerDst := netip.AddrFrom4([4]byte(inner[16:20]))
		innerProto := inner[9]
		fk, hasFlow := extractOutboundFlow(false, innerProto, innerDst, inner[innerIHL:])
		if orig, ok := t.lookup(fk, hasFlow, natProtoKey{v6: false, proto: innerProto, remote: innerDst}, now); ok && orig.Is4() {
			target = orig
		}
	}
	if !target.IsValid() && fusionDest {
		target = t.host4
	}
	if !target.IsValid() || target == selfV4 {
		return false
	}

	var oldOuterDst [4]byte
	copy(oldOuterDst[:], p[16:20])
	newDst4 := target.As4()
	copy(p[16:20], newDst4[:])
	outerIPSum := binary.BigEndian.Uint16(p[10:12])
	binary.BigEndian.PutUint16(p[10:12], csumUpdate(outerIPSum, oldOuterDst[:], newDst4[:], false))

	var oldInnerHdr [6]byte
	copy(oldInnerHdr[0:2], inner[10:12])
	copy(oldInnerHdr[2:6], inner[12:16])

	oldInnerSrc := oldInnerHdr[2:6]
	copy(inner[12:16], newDst4[:])
	innerIPSum := binary.BigEndian.Uint16(inner[10:12])
	newInnerIPSum := csumUpdate(innerIPSum, oldInnerSrc, newDst4[:], false)
	binary.BigEndian.PutUint16(inner[10:12], newInnerIPSum)

	var newInnerHdr [6]byte
	copy(newInnerHdr[0:2], inner[10:12])
	copy(newInnerHdr[2:6], newDst4[:])

	icmpSum := binary.BigEndian.Uint16(p[outerIHL+2 : outerIHL+4])
	binary.BigEndian.PutUint16(p[outerIHL+2:outerIHL+4], csumUpdate(icmpSum, oldInnerHdr[:], newInnerHdr[:], false))
	return true
}

func isICMP4Error(t byte) bool {
	return t == 3 || t == 11 || t == 12
}

func (t *natTable) record(fk natFlowKey, hasFlow bool, pk natProtoKey, origSrc netip.Addr, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.flows) >= natMaxEntries {
		t.evictLocked(now)
	}
	ent := natEntry{origSrc: origSrc, expires: now.Add(natEntryTTL)}
	if hasFlow {
		t.flows[fk] = ent
	}
	t.byProto[pk] = ent
	t.hasForeign.Store(true)
}

func (t *natTable) lookup(fk natFlowKey, hasFlow bool, pk natProtoKey, now time.Time) (netip.Addr, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if hasFlow {
		if ent, ok := t.flows[fk]; ok {
			if !now.Before(ent.expires) {
				delete(t.flows, fk)
			} else {
				ent.expires = now.Add(natEntryTTL)
				t.flows[fk] = ent
				return ent.origSrc, true
			}
		}
	}
	if ent, ok := t.byProto[pk]; ok {
		if !now.Before(ent.expires) {
			delete(t.byProto, pk)
			return netip.Addr{}, false
		}
		ent.expires = now.Add(natEntryTTL)
		t.byProto[pk] = ent
		return ent.origSrc, true
	}
	return netip.Addr{}, false
}

func (t *natTable) evictLocked(now time.Time) {
	for k, e := range t.flows {
		if !now.Before(e.expires) {
			delete(t.flows, k)
		}
	}
	for k, e := range t.byProto {
		if !now.Before(e.expires) {
			delete(t.byProto, k)
		}
	}
	if len(t.flows) >= natMaxEntries {
		n := len(t.flows) / 2
		for k := range t.flows {
			delete(t.flows, k)
			n--
			if n <= 0 {
				break
			}
		}
	}
	if len(t.byProto) >= natMaxEntries {
		clear(t.byProto)
	}
}

func extractOutboundFlow(v6 bool, proto byte, dst netip.Addr, payload []byte) (natFlowKey, bool) {
	switch proto {
	case 6, 17:
		if len(payload) < 4 {
			return natFlowKey{}, false
		}
		return natFlowKey{
			v6:        v6,
			proto:     proto,
			localPort: binary.BigEndian.Uint16(payload[0:2]),
			remote:    dst,
			remPort:   binary.BigEndian.Uint16(payload[2:4]),
		}, true
	case 1, 58:
		if len(payload) < 8 {
			return natFlowKey{}, false
		}
		if (proto == 1 && (payload[0] == 8 || payload[0] == 0)) ||
			(proto == 58 && (payload[0] == 128 || payload[0] == 129)) {
			return natFlowKey{
				v6:        v6,
				proto:     proto,
				localPort: binary.BigEndian.Uint16(payload[4:6]),
				remote:    dst,
			}, true
		}
	}
	return natFlowKey{}, false
}

func extractInboundFlow(v6 bool, proto byte, src netip.Addr, payload []byte) (natFlowKey, bool) {
	switch proto {
	case 6, 17:
		if len(payload) < 4 {
			return natFlowKey{}, false
		}
		return natFlowKey{
			v6:        v6,
			proto:     proto,
			localPort: binary.BigEndian.Uint16(payload[2:4]),
			remote:    src,
			remPort:   binary.BigEndian.Uint16(payload[0:2]),
		}, true
	case 1, 58:
		if len(payload) < 8 {
			return natFlowKey{}, false
		}
		if (proto == 1 && (payload[0] == 0 || payload[0] == 8)) ||
			(proto == 58 && (payload[0] == 129 || payload[0] == 128)) {
			return natFlowKey{
				v6:        v6,
				proto:     proto,
				localPort: binary.BigEndian.Uint16(payload[4:6]),
				remote:    src,
			}, true
		}
	}
	return natFlowKey{}, false
}

func updateTransportCsum4(payload []byte, proto byte, oldAddr, newAddr []byte) {
	switch proto {
	case 6:
		if len(payload) >= 18 {
			old := binary.BigEndian.Uint16(payload[16:18])
			binary.BigEndian.PutUint16(payload[16:18], csumUpdate(old, oldAddr, newAddr, false))
		}
	case 17:
		if len(payload) >= 8 {
			old := binary.BigEndian.Uint16(payload[6:8])
			if old != 0 {
				binary.BigEndian.PutUint16(payload[6:8], csumUpdate(old, oldAddr, newAddr, true))
			}
		}
	}
}

func updateTransportCsum6(payload []byte, proto byte, oldAddr, newAddr []byte) {
	switch proto {
	case 6:
		if len(payload) >= 18 {
			old := binary.BigEndian.Uint16(payload[16:18])
			binary.BigEndian.PutUint16(payload[16:18], csumUpdate(old, oldAddr, newAddr, false))
		}
	case 17:
		if len(payload) >= 8 {
			old := binary.BigEndian.Uint16(payload[6:8])
			binary.BigEndian.PutUint16(payload[6:8], csumUpdate(old, oldAddr, newAddr, true))
		}
	case 58:
		if len(payload) >= 4 {
			old := binary.BigEndian.Uint16(payload[2:4])
			binary.BigEndian.PutUint16(payload[2:4], csumUpdate(old, oldAddr, newAddr, false))
		}
	}
}

// selfAddrs extracts a backend's primary IPv4 and IPv6 addresses from prefixes.
func selfAddrs(addrs []netip.Prefix) (v4, v6 netip.Addr) {
	for _, a := range addrs {
		ip := a.Addr().Unmap()
		if !ip.IsValid() {
			continue
		}
		if ip.Is4() && !v4.IsValid() {
			v4 = ip
		} else if ip.Is6() && !v6.IsValid() {
			v6 = ip
		}
	}
	return v4, v6
}
