package netmux

import (
	"encoding/binary"
	"net/netip"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

// destination extracts the destination IP address from a raw IPv4 or IPv6 packet.
// Returns: the destination address and true, or invalid and false if malformed.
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

// udp4 is a parsed unfragmented IPv4 UDP datagram.
type udp4 struct {
	src, dst         netip.Addr
	srcPort, dstPort uint16
	payload          []byte
}

// parseUDP4 reads an unfragmented IPv4 UDP datagram and copies its payload.
func parseUDP4(p []byte) (udp4, bool) {
	if len(p) < 28 || p[0]>>4 != 4 || p[9] != 17 {
		return udp4{}, false
	}
	ihl := int(p[0]&0x0f) * 4
	total := int(binary.BigEndian.Uint16(p[2:4]))
	if ihl < 20 || total > len(p) || total < ihl+8 {
		return udp4{}, false
	}
	if binary.BigEndian.Uint16(p[6:8])&0x3fff != 0 {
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

// buildUDP4 constructs an IPv4 UDP datagram with valid IP and UDP checksums.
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

// checksum computes the one's-complement Internet checksum of b added to sum.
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

// csumUpdate performs an RFC 1624 incremental one's-complement checksum update
// when even-length slice oldBytes is replaced by equal-length newBytes.
func csumUpdate(oldSum uint16, oldBytes, newBytes []byte, isUDP bool) uint16 {
	sum := uint32(^oldSum)
	for i := 0; i+1 < len(oldBytes); i += 2 {
		sum += uint32(^binary.BigEndian.Uint16(oldBytes[i : i+2]))
		sum += uint32(binary.BigEndian.Uint16(newBytes[i : i+2]))
	}
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	res := ^uint16(sum)
	if isUDP && res == 0 {
		res = 0xffff
	}
	return res
}

// ipv6End returns the end offset of the IPv6 packet bounded by PayloadLength.
func ipv6End(p []byte) int {
	plen := int(binary.BigEndian.Uint16(p[4:6]))
	if plen > 0 && 40+plen <= len(p) {
		return 40 + plen
	}
	return len(p)
}

// ipv6Upper walks IPv6 extension headers to locate the upper-layer protocol
// number and byte offset.
func ipv6Upper(p []byte) (proto byte, off int, isFrag bool, ok bool) {
	if len(p) < 40 {
		return 0, 0, false, false
	}
	nxt := p[6]
	off = 40
	for {
		switch nxt {
		case 0, 43, 60: // Hop-by-Hop, Routing, Destination Options
			if off+2 > len(p) {
				return 0, 0, false, false
			}
			hdrLen := (int(p[off+1]) + 1) * 8
			if off+hdrLen > len(p) {
				return 0, 0, false, false
			}
			nxt = p[off]
			off += hdrLen
		case 44: // Fragment header
			if off+8 > len(p) {
				return 0, 0, false, false
			}
			if binary.BigEndian.Uint16(p[off+2:off+4])&0xfff8 != 0 {
				isFrag = true
			}
			nxt = p[off]
			off += 8
		default:
			return nxt, off, isFrag, true
		}
	}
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
