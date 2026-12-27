package netmux

import (
	"encoding/binary"
	"net/netip"
	"sync"
	"time"
)

const (
	flowMaxEntries  = 2048
	flowTTL         = 5 * time.Minute
	samehostTCPPort = 25880
)

// flowKey identifies an active transport conversation without binding to local
// IP so Fusion NAT rewrites still match inbound replies seamlessly.
type flowKey struct {
	v6        bool
	proto     byte
	localPort uint16
	remote    netip.Addr
	remPort   uint16
}

// flowTracker remembers locally initiated outbound flows so inbound payload
// belonging to active streams counts as activity while unsolicited inbound
// probes and background keepalives never prevent on-demand standby.
type flowTracker struct {
	mu    sync.Mutex
	flows map[flowKey]int64 // expiration UnixNano
}

func newFlowTracker() *flowTracker {
	return &flowTracker{flows: map[flowKey]int64{}}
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

// RecordOutbound marks k as a recently active locally initiated flow.
func (ft *flowTracker) RecordOutbound(k flowKey, nowNS int64) {
	if ft == nil || !k.remote.IsValid() {
		return
	}
	exp := nowNS + int64(flowTTL)
	ft.mu.Lock()
	if len(ft.flows) >= flowMaxEntries {
		for fk, e := range ft.flows {
			if nowNS >= e {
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
	ft.flows[k] = exp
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

// MatchInbound reports whether k belongs to a non-expired locally initiated
// flow, refreshing its lifetime on active traffic.
func (ft *flowTracker) MatchInbound(k flowKey, nowNS int64) bool {
	if ft == nil || !k.remote.IsValid() {
		return false
	}
	ft.mu.Lock()
	defer ft.mu.Unlock()
	exp, ok := ft.flows[k]
	if !ok {
		return false
	}
	if nowNS >= exp {
		delete(ft.flows, k)
		return false
	}
	ft.flows[k] = nowNS + int64(flowTTL)
	return true
}

func isChatterUDPPort(port uint16) bool {
	switch port {
	case 0, 67, 68, 137, 138, 1900, 5353, 5355:
		return true
	}
	return false
}

// shouldWakePacket reports whether an outbound packet represents genuine
// application traffic that should wake a sleeping network.
func shouldWakePacket(p []byte, selfAddrs, routes []netip.Prefix) bool {
	_, active, _ := classifyOutbound(p, selfAddrs, routes)
	return active
}

// classifyOutbound classifies an outbound packet with zero heap allocations.
// Returns: flow key, active=true for genuine app traffic (TCP SYN/data,
// non-chatter UDP with payload, ICMP Echo Request), and teardown=true for TCP FIN/RST.
func classifyOutbound(p []byte, selfAddrs, routes []netip.Prefix, local ...Addresses) (key flowKey, active bool, teardown bool) {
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
	a := DefaultAddresses()
	if len(local) != 0 {
		a = local[0]
	}
	if !isWakeableDest(dst, selfAddrs, routes, a) {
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
		// Internal samehost (TCP 25880) recognition and RTT probes must never
		// count as user activity or wake sleeping networks on Android.
		if key.localPort == samehostTCPPort || key.remPort == samehostTCPPort {
			return key, false, false
		}
		doff := int(payload[12]>>4) * 4
		if doff < 20 || doff > len(payload) {
			doff = len(payload)
		}
		if flags&0x12 == 0x02 || len(payload)-doff > 0 {
			return key, true, false
		}
		return key, false, false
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
	case 1: // ICMPv4 Echo Request
		if len(payload) >= 8 && payload[0] == 8 {
			key = flowKey{v6: false, proto: 1, localPort: binary.BigEndian.Uint16(payload[4:6]), remote: dst}
			return key, true, false
		}
		return flowKey{}, false, false
	case 58: // ICMPv6 Echo Request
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
	case 6:
		if len(payload) < 20 {
			return flowKey{}, false
		}
		flags := payload[13]
		if flags&0x04 != 0 {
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
		if key.localPort == samehostTCPPort || key.remPort == samehostTCPPort {
			return flowKey{}, false
		}
		return key, true
	case 17:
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
	case 1:
		if len(payload) >= 8 && payload[0] == 0 {
			key = flowKey{v6: false, proto: 1, localPort: binary.BigEndian.Uint16(payload[4:6]), remote: src}
			return key, true
		}
		return flowKey{}, false
	case 58:
		if len(payload) >= 8 && payload[0] == 129 {
			key = flowKey{v6: true, proto: 58, localPort: binary.BigEndian.Uint16(payload[4:6]), remote: src}
			return key, true
		}
		return flowKey{}, false
	default:
		return flowKey{v6: v6, proto: proto, remote: src}, true
	}
}

func isWakeableDest(dst netip.Addr, selfAddrs, routes []netip.Prefix, a Addresses) bool {
	if !dst.IsValid() || dst.IsMulticast() || dst.IsLoopback() || dst.IsUnspecified() || dst.IsLinkLocalMulticast() || dst.IsLinkLocalUnicast() {
		return false
	}
	if a.Contains(dst) {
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
		a4 := dst.As4()
		d4 := binary.BigEndian.Uint32(a4[:])
		for _, r := range routes {
			if !r.Addr().Is4() || r.Bits() > 30 || !r.Contains(dst) {
				continue
			}
			r4 := r.Masked().Addr().As4()
			base := binary.BigEndian.Uint32(r4[:])
			mask := ^uint32(0) >> r.Bits()
			if d4 == base|mask {
				return false
			}
		}
	}
	return true
}
