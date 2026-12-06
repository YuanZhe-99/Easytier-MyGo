package vpnmux

import (
	"encoding/binary"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func pseudoSum4(src, dst netip.Addr, proto byte, ulen int) uint32 {
	s, d := src.As4(), dst.As4()
	var sum uint32
	for i := 0; i < 4; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(s[i : i+2]))
		sum += uint32(binary.BigEndian.Uint16(d[i : i+2]))
	}
	return sum + uint32(proto) + uint32(ulen)
}

func pseudoSum6(src, dst netip.Addr, proto byte, ulen int) uint32 {
	s, d := src.As16(), dst.As16()
	var sum uint32
	for i := 0; i < 16; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(s[i : i+2]))
		sum += uint32(binary.BigEndian.Uint16(d[i : i+2]))
	}
	return sum + uint32(proto) + uint32(ulen)
}

func buildValidTCP4(src, dst netip.Addr, sport, dport uint16, flags byte, payload []byte) []byte {
	ihl := 20
	tlen := 20 + len(payload)
	p := make([]byte, ihl+tlen)
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], uint16(len(p)))
	p[8] = 64
	p[9] = 6
	s, d := src.As4(), dst.As4()
	copy(p[12:16], s[:])
	copy(p[16:20], d[:])
	binary.BigEndian.PutUint16(p[10:12], checksum(p[:ihl], 0))

	t := p[ihl:]
	binary.BigEndian.PutUint16(t[0:2], sport)
	binary.BigEndian.PutUint16(t[2:4], dport)
	t[12] = 0x50
	t[13] = flags
	copy(t[20:], payload)
	binary.BigEndian.PutUint16(t[16:18], checksum(t, pseudoSum4(src, dst, 6, tlen)))
	return p
}

func buildValidICMP4Echo(src, dst netip.Addr, typ byte, id, seq uint16, payload []byte) []byte {
	p := make([]byte, 28+len(payload))
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], uint16(len(p)))
	p[8] = 64
	p[9] = 1
	s, d := src.As4(), dst.As4()
	copy(p[12:16], s[:])
	copy(p[16:20], d[:])
	binary.BigEndian.PutUint16(p[10:12], checksum(p[:20], 0))
	icmp := p[20:]
	icmp[0] = typ
	binary.BigEndian.PutUint16(icmp[4:6], id)
	binary.BigEndian.PutUint16(icmp[6:8], seq)
	copy(icmp[8:], payload)
	binary.BigEndian.PutUint16(icmp[2:4], checksum(icmp, 0))
	return p
}

func buildValidTCP6(src, dst netip.Addr, sport, dport uint16, payload []byte) []byte {
	tlen := 20 + len(payload)
	p := make([]byte, 40+tlen)
	p[0] = 0x60
	binary.BigEndian.PutUint16(p[4:6], uint16(tlen))
	p[6] = 6
	p[7] = 64
	s, d := src.As16(), dst.As16()
	copy(p[8:24], s[:])
	copy(p[24:40], d[:])
	t := p[40:]
	binary.BigEndian.PutUint16(t[0:2], sport)
	binary.BigEndian.PutUint16(t[2:4], dport)
	t[12] = 0x50
	t[13] = 0x02
	copy(t[20:], payload)
	binary.BigEndian.PutUint16(t[16:18], checksum(t, pseudoSum6(src, dst, 6, tlen)))
	return p
}

func buildValidICMP6Echo(src, dst netip.Addr, typ byte, id, seq uint16, payload []byte) []byte {
	ilen := 8 + len(payload)
	p := make([]byte, 40+ilen)
	p[0] = 0x60
	binary.BigEndian.PutUint16(p[4:6], uint16(ilen))
	p[6] = 58
	p[7] = 64
	s, d := src.As16(), dst.As16()
	copy(p[8:24], s[:])
	copy(p[24:40], d[:])
	icmp := p[40:]
	icmp[0] = typ
	binary.BigEndian.PutUint16(icmp[4:6], id)
	binary.BigEndian.PutUint16(icmp[6:8], seq)
	copy(icmp[8:], payload)
	binary.BigEndian.PutUint16(icmp[2:4], checksum(icmp, pseudoSum6(src, dst, 58, ilen)))
	return p
}

func assertValidIPv4L4Checksums(t *testing.T, p []byte) {
	t.Helper()
	if checksum(p[:20], 0) != 0 {
		t.Fatalf("invalid IPv4 header checksum: %x", checksum(p[:20], 0))
	}
	src := netip.AddrFrom4([4]byte(p[12:16]))
	dst := netip.AddrFrom4([4]byte(p[16:20]))
	switch p[9] {
	case 6:
		if got := checksum(p[20:], pseudoSum4(src, dst, 6, len(p)-20)); got != 0 {
			t.Fatalf("invalid TCPv4 checksum: %x", got)
		}
	case 17:
		if binary.BigEndian.Uint16(p[26:28]) != 0 {
			if got := checksum(p[20:], pseudoSum4(src, dst, 17, len(p)-20)); got != 0 {
				t.Fatalf("invalid UDPv4 checksum: %x", got)
			}
		}
	case 1:
		if got := checksum(p[20:], 0); got != 0 {
			t.Fatalf("invalid ICMPv4 checksum: %x", got)
		}
	}
}

func TestNATTableIPv4AndICMPv4ErrorAndUDPZero(t *testing.T) {
	nat := newNATTable()
	now := time.Now()
	origSrc := netip.MustParseAddr("100.70.119.75")
	etSelf := netip.MustParseAddr("10.144.9.20")
	peer := netip.MustParseAddr("10.144.9.10")

	// 1. Matching source IP is a zero-cost no-op.
	same := buildValidTCP4(etSelf, peer, 41000, 80, 0x02, []byte("hello"))
	if rw, _, _ := nat.Outbound(same, etSelf, netip.Addr{}, now); rw {
		t.Fatal("expected matching source IP not to rewrite")
	}

	// 2. TCPv4 mismatched source IP rewritten outbound and restored inbound with exact checksums.
	tcpOut := buildValidTCP4(origSrc, peer, 41001, 443, 0x18, []byte("payload"))
	rw, o, n := nat.Outbound(tcpOut, etSelf, netip.Addr{}, now)
	if !rw || o != origSrc || n != etSelf {
		t.Fatalf("Outbound = (%v, %v, %v), want (true, %v, %v)", rw, o, n, origSrc, etSelf)
	}
	if got := netip.AddrFrom4([4]byte(tcpOut[12:16])); got != etSelf {
		t.Fatalf("rewritten src = %v, want %v", got, etSelf)
	}
	assertValidIPv4L4Checksums(t, tcpOut)

	tcpIn := buildValidTCP4(peer, etSelf, 443, 41001, 0x18, []byte("reply"))
	if !nat.Inbound(tcpIn, etSelf, netip.Addr{}, now) {
		t.Fatal("expected Inbound TCPv4 restore")
	}
	if got := netip.AddrFrom4([4]byte(tcpIn[16:20])); got != origSrc {
		t.Fatalf("restored dst = %v, want %v", got, origSrc)
	}
	assertValidIPv4L4Checksums(t, tcpIn)

	// 3. UDPv4 including 0xffff / 0x0000 edge case and checksum==0 preserved.
	udpZero := buildUDP4(origSrc, peer, 50000, 9999, []byte("abc"))
	binary.BigEndian.PutUint16(udpZero[26:28], 0) // checksum disabled
	if rw, _, _ := nat.Outbound(udpZero, etSelf, netip.Addr{}, now); !rw {
		t.Fatal("expected UDP checksum=0 outbound rewrite")
	}
	if binary.BigEndian.Uint16(udpZero[26:28]) != 0 {
		t.Fatalf("UDPv4 checksum=0 must remain 0, got %#x", binary.BigEndian.Uint16(udpZero[26:28]))
	}
	assertValidIPv4L4Checksums(t, udpZero)

	// Craft UDP packet whose post-rewrite checksum evaluates to 0 -> must encode as 0xffff.
	udpEdge := buildUDP4(origSrc, peer, 50001, 8888, []byte("edge"))
	// Reverse-compute an old sum that would land on 0 after replacing origSrc->etSelf by testing expected:
	// First verify normal roundtrip first:
	if rw, _, _ := nat.Outbound(udpEdge, etSelf, netip.Addr{}, now); !rw {
		t.Fatal("expected UDP outbound rewrite")
	}
	assertValidIPv4L4Checksums(t, udpEdge)
	// Increasing a covered word by 1 decreases the inverted checksum from 0x0001 to 0x0000 -> UDP encodes 0xffff.
	if got := csumUpdate(0x0001, []byte{0x00, 0x01}, []byte{0x00, 0x02}, true); got != 0xffff {
		t.Fatalf("UDP csumUpdate zero result = %#x, want 0xffff", got)
	}
	if got := csumUpdate(0x0001, []byte{0x00, 0x01}, []byte{0x00, 0x02}, false); got != 0x0000 {
		t.Fatalf("TCP csumUpdate zero result = %#x, want 0x0000", got)
	}

	// 4. ICMPv4 Echo + ICMPv4 Destination Unreachable restoring outer dst AND inner src.
	ping := buildValidICMP4Echo(origSrc, peer, 8, 0x1234, 1, []byte("pingdata"))
	innerSnapshot := slices.Clone(ping[:28]) // 20B rewritten IP + 8B ICMP header after Outbound
	if rw, _, _ := nat.Outbound(ping, etSelf, netip.Addr{}, now); !rw {
		t.Fatal("expected ICMPv4 outbound rewrite")
	}
	assertValidIPv4L4Checksums(t, ping)
	copy(innerSnapshot, ping[:28])

	// Build ICMPv4 Dest Unreachable from peer -> etSelf carrying innerSnapshot.
	errPkt := make([]byte, 20+8+len(innerSnapshot))
	errPkt[0] = 0x45
	binary.BigEndian.PutUint16(errPkt[2:4], uint16(len(errPkt)))
	errPkt[8] = 64
	errPkt[9] = 1
	p4, e4 := peer.As4(), etSelf.As4()
	copy(errPkt[12:16], p4[:])
	copy(errPkt[16:20], e4[:])
	binary.BigEndian.PutUint16(errPkt[10:12], checksum(errPkt[:20], 0))
	errPkt[20] = 3 // Destination Unreachable
	copy(errPkt[28:], innerSnapshot)
	binary.BigEndian.PutUint16(errPkt[22:24], checksum(errPkt[20:], 0))

	if !nat.Inbound(errPkt, etSelf, netip.Addr{}, now) {
		t.Fatal("expected ICMPv4 error restore")
	}
	if got := netip.AddrFrom4([4]byte(errPkt[16:20])); got != origSrc {
		t.Fatalf("outer ICMPv4 error dst = %v, want %v", got, origSrc)
	}
	if got := netip.AddrFrom4([4]byte(errPkt[28+12 : 28+16])); got != origSrc {
		t.Fatalf("inner embedded IPv4 src = %v, want %v", got, origSrc)
	}
	assertValidIPv4L4Checksums(t, errPkt)
	if checksum(errPkt[28:48], 0) != 0 {
		t.Fatal("invalid embedded IPv4 header checksum after ICMP error restore")
	}
}

func TestNATTableIPv6TCPAndICMPv6(t *testing.T) {
	nat := newNATTable()
	now := time.Now()
	orig6 := netip.MustParseAddr("fd10::20")
	tsSelf6 := netip.MustParseAddr("fd7a:115c:a1e0::7231:774c")
	tsPeer6 := netip.MustParseAddr("fd7a:115c:a1e0::1")

	tcp6Out := buildValidTCP6(orig6, tsPeer6, 51000, 8080, []byte("hello6"))
	if rw, o, n := nat.Outbound(tcp6Out, netip.Addr{}, tsSelf6, now); !rw || o != orig6 || n != tsSelf6 {
		t.Fatalf("IPv6 Outbound = (%v, %v, %v)", rw, o, n)
	}
	if got := checksum(tcp6Out[40:], pseudoSum6(tsSelf6, tsPeer6, 6, len(tcp6Out)-40)); got != 0 {
		t.Fatalf("invalid TCPv6 checksum after Outbound: %x", got)
	}

	tcp6In := buildValidTCP6(tsPeer6, tsSelf6, 8080, 51000, []byte("world6"))
	if !nat.Inbound(tcp6In, netip.Addr{}, tsSelf6, now) {
		t.Fatal("expected IPv6 Inbound restore")
	}
	if got := netip.AddrFrom16([16]byte(tcp6In[24:40])); got != orig6 {
		t.Fatalf("restored IPv6 dst = %v, want %v", got, orig6)
	}
	if got := checksum(tcp6In[40:], pseudoSum6(tsPeer6, orig6, 6, len(tcp6In)-40)); got != 0 {
		t.Fatalf("invalid TCPv6 checksum after Inbound: %x", got)
	}

	icmp6Out := buildValidICMP6Echo(orig6, tsPeer6, 128, 77, 1, []byte("ping6"))
	if rw, _, _ := nat.Outbound(icmp6Out, netip.Addr{}, tsSelf6, now); !rw {
		t.Fatal("expected ICMPv6 outbound rewrite")
	}
	if got := checksum(icmp6Out[40:], pseudoSum6(tsSelf6, tsPeer6, 58, len(icmp6Out)-40)); got != 0 {
		t.Fatalf("invalid ICMPv6 checksum after Outbound: %x", got)
	}
	icmp6In := buildValidICMP6Echo(tsPeer6, tsSelf6, 129, 77, 1, []byte("ping6"))
	if !nat.Inbound(icmp6In, netip.Addr{}, tsSelf6, now) {
		t.Fatal("expected ICMPv6 inbound restore")
	}
	if got := checksum(icmp6In[40:], pseudoSum6(tsPeer6, orig6, 58, len(icmp6In)-40)); got != 0 {
		t.Fatalf("invalid ICMPv6 checksum after Inbound: %x", got)
	}
}
