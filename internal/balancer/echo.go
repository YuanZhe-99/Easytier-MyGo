package balancer

import (
	"encoding/binary"
	"net/netip"
)

// echo is an ICMP echo request an application sent to a balanced address.
type echo struct {
	src, dst netip.Addr
	id, seq  uint16
	data     []byte
}

// parseEcho recognizes an IPv4 ICMP echo request.
func parseEcho(pkt []byte) (echo, bool) {
	ihl := int(pkt[0]&0x0f) * 4
	if pkt[9] != 1 || ihl < 20 || len(pkt) < ihl+8 || binary.BigEndian.Uint16(pkt[6:8])&0x3fff != 0 {
		return echo{}, false
	}
	icmp := pkt[ihl:]
	if icmp[0] != 8 || icmp[1] != 0 {
		return echo{}, false
	}
	return echo{
		src:  netip.AddrFrom4([4]byte(pkt[12:16])),
		dst:  netip.AddrFrom4([4]byte(pkt[16:20])),
		id:   binary.BigEndian.Uint16(icmp[4:6]),
		seq:  binary.BigEndian.Uint16(icmp[6:8]),
		data: append([]byte(nil), icmp[8:]...),
	}, true
}

// reply is the echo reply packet from dst back to src.
func (e echo) reply() []byte {
	n := 20 + 8 + len(e.data)
	p := make([]byte, n)
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], uint16(n))
	p[8] = 64
	p[9] = 1
	s, d := e.dst.As4(), e.src.As4()
	copy(p[12:16], s[:])
	copy(p[16:20], d[:])
	binary.BigEndian.PutUint16(p[10:12], checksum(p[:20]))
	icmp := p[20:]
	binary.BigEndian.PutUint16(icmp[4:6], e.id)
	binary.BigEndian.PutUint16(icmp[6:8], e.seq)
	copy(icmp[8:], e.data)
	binary.BigEndian.PutUint16(icmp[2:4], checksum(icmp))
	return p
}

// echoRequest is an ICMP echo request message (no IP header).
func echoRequest(id, seq uint16, data []byte) []byte {
	m := make([]byte, 8+len(data))
	m[0] = 8
	binary.BigEndian.PutUint16(m[4:6], id)
	binary.BigEndian.PutUint16(m[6:8], seq)
	copy(m[8:], data)
	binary.BigEndian.PutUint16(m[2:4], checksum(m))
	return m
}

func checksum(b []byte) uint16 {
	var s uint32
	for i := 0; i+1 < len(b); i += 2 {
		s += uint32(b[i])<<8 | uint32(b[i+1])
	}
	if len(b)%2 == 1 {
		s += uint32(b[len(b)-1]) << 8
	}
	for s>>16 != 0 {
		s = s&0xffff + s>>16
	}
	return ^uint16(s)
}
