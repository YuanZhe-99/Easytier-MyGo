package vpnmux

import (
	"encoding/binary"
	"net/netip"
)

// destination is an IP packet's destination address.
func destination(p []byte) (netip.Addr, bool) {
	if len(p) < 1 {
		return netip.Addr{}, false
	}
	switch p[0] >> 4 {
	case 4:
		if len(p) >= 20 {
			return netip.AddrFrom4([4]byte(p[16:20])), true
		}
	case 6:
		if len(p) >= 40 {
			return netip.AddrFrom16([16]byte(p[24:40])), true
		}
	}
	return netip.Addr{}, false
}

// udp4 is an IPv4 UDP datagram.
type udp4 struct {
	src, dst         netip.Addr
	srcPort, dstPort uint16
	payload          []byte
}

// parseUDP4 reads an unfragmented IPv4 UDP datagram; the payload is
// copied.
func parseUDP4(p []byte) (udp4, bool) {
	if len(p) < 28 || p[0]>>4 != 4 || p[9] != 17 {
		return udp4{}, false
	}
	ihl := int(p[0]&0x0f) * 4
	total := int(binary.BigEndian.Uint16(p[2:4]))
	if ihl < 20 || total > len(p) || total < ihl+8 {
		return udp4{}, false
	}
	if binary.BigEndian.Uint16(p[6:8])&0x3fff != 0 { // more fragments or an offset
		return udp4{}, false
	}
	u := p[ihl:total]
	ulen := int(binary.BigEndian.Uint16(u[4:6]))
	if ulen < 8 || ulen > len(u) {
		return udp4{}, false
	}
	return udp4{
		src:     netip.AddrFrom4([4]byte(p[12:16])),
		dst:     netip.AddrFrom4([4]byte(p[16:20])),
		srcPort: binary.BigEndian.Uint16(u[0:2]),
		dstPort: binary.BigEndian.Uint16(u[2:4]),
		payload: append([]byte(nil), u[8:ulen]...),
	}, true
}

// buildUDP4 builds an IPv4 UDP datagram with both checksums.
func buildUDP4(src, dst netip.Addr, srcPort, dstPort uint16, payload []byte) []byte {
	p := make([]byte, 28+len(payload))
	p[0], p[8], p[9] = 0x45, 64, 17
	binary.BigEndian.PutUint16(p[2:4], uint16(len(p)))
	s, d := src.As4(), dst.As4()
	copy(p[12:16], s[:])
	copy(p[16:20], d[:])
	binary.BigEndian.PutUint16(p[10:12], checksum(p[:20], 0))
	u := p[20:]
	binary.BigEndian.PutUint16(u[0:2], srcPort)
	binary.BigEndian.PutUint16(u[2:4], dstPort)
	binary.BigEndian.PutUint16(u[4:6], uint16(len(u)))
	copy(u[8:], payload)
	// The pseudo-header: addresses, protocol and UDP length.
	var sum uint32
	for i := 0; i < 4; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(s[i:])) + uint32(binary.BigEndian.Uint16(d[i:]))
	}
	sum += 17 + uint32(len(u))
	c := checksum(u, sum)
	if c == 0 {
		c = 0xffff
	}
	binary.BigEndian.PutUint16(u[6:8], c)
	return p
}

// checksum is the Internet checksum of b added to sum.
func checksum(b []byte, sum uint32) uint16 {
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(binary.BigEndian.Uint16(b[i:]))
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

// DNSAddr is MyGo DNS's address inside the VPN. It lies in the block
// Tailscale reserves for its own services (100.100.100.0/24), which no
// node is ever given.
var DNSAddr = netip.MustParseAddr("100.100.100.53")

// MTU is the interface's MTU (Tailscale's and EasyTier's safe size).
const MTU = 1280
