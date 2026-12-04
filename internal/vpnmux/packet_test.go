package vpnmux

import (
	"net/netip"
	"testing"
)

// A reply built for the VPN parses back to the same datagram and carries
// valid checksums (a wrong one makes Android drop the DNS answer).
func TestUDP4RoundTrip(t *testing.T) {
	src, dst := netip.MustParseAddr("100.100.100.53"), netip.MustParseAddr("10.144.9.10")
	for _, payload := range [][]byte{{}, {1}, []byte("odd-length payload")} {
		p := buildUDP4(src, dst, 53, 40000, payload)
		if checksum(p[:20], 0) != 0 {
			t.Fatalf("IPv4 header checksum invalid")
		}
		u, ok := parseUDP4(p)
		if !ok || u.src != src || u.dst != dst || u.srcPort != 53 || u.dstPort != 40000 || string(u.payload) != string(payload) {
			t.Fatalf("round trip: %+v %v", u, ok)
		}
		var sum uint32
		s, d := src.As4(), dst.As4()
		for i := 0; i < 4; i += 2 {
			sum += uint32(s[i])<<8 | uint32(s[i+1])
			sum += uint32(d[i])<<8 | uint32(d[i+1])
		}
		sum += 17 + uint32(len(p)-20)
		if checksum(p[20:], sum) != 0 {
			t.Fatalf("UDP checksum invalid for %q", payload)
		}
	}
}

// Fragments and other protocols are not taken for DNS queries.
func TestParseUDP4Rejects(t *testing.T) {
	p := buildUDP4(netip.MustParseAddr("10.0.0.1"), DNSAddr, 1000, 53, []byte("q"))
	frag := append([]byte(nil), p...)
	frag[6] = 0x20 // more fragments
	tcp := append([]byte(nil), p...)
	tcp[9] = 6
	for name, b := range map[string][]byte{"fragment": frag, "tcp": tcp, "short": p[:20]} {
		if _, ok := parseUDP4(b); ok {
			t.Errorf("%s accepted", name)
		}
	}
}
