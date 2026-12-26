package netmux

import (
	"encoding/binary"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func buildTCP4Packet(src, dst netip.Addr, sport, dport uint16, flags byte) []byte {
	s, d := src.As4(), dst.As4()
	p := make([]byte, 40)
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], 40)
	p[8] = 64
	p[9] = 6
	copy(p[12:16], s[:])
	copy(p[16:20], d[:])
	binary.BigEndian.PutUint16(p[20:22], sport)
	binary.BigEndian.PutUint16(p[22:24], dport)
	p[32] = 0x50
	p[33] = flags
	return p
}

func buildICMP4Packet(src, dst netip.Addr, icmpType byte) []byte {
	s, d := src.As4(), dst.As4()
	p := make([]byte, 28)
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], 28)
	p[8] = 64
	p[9] = 1
	copy(p[12:16], s[:])
	copy(p[16:20], d[:])
	p[20] = icmpType
	return p
}

func buildICMP6Packet(src, dst netip.Addr, icmpType byte) []byte {
	s, d := src.As16(), dst.As16()
	p := make([]byte, 48)
	p[0] = 0x60
	binary.BigEndian.PutUint16(p[4:6], 8)
	p[6] = 58
	p[7] = 64
	copy(p[8:24], s[:])
	copy(p[24:40], d[:])
	p[40] = icmpType
	return p
}

func buildTCP4DataPacket(src, dst netip.Addr, sport, dport uint16, flags byte, payload []byte) []byte {
	s, d := src.As4(), dst.As4()
	p := make([]byte, 40+len(payload))
	p[0] = 0x45
	binary.BigEndian.PutUint16(p[2:4], uint16(len(p)))
	p[8] = 64
	p[9] = 6
	copy(p[12:16], s[:])
	copy(p[16:20], d[:])
	binary.BigEndian.PutUint16(p[20:22], sport)
	binary.BigEndian.PutUint16(p[22:24], dport)
	p[32] = 0x50
	p[33] = flags
	copy(p[40:], payload)
	return p
}

func TestShouldWakePacket(t *testing.T) {
	self := []netip.Prefix{netip.MustParsePrefix("10.144.9.10/24")}
	routes := []netip.Prefix{netip.MustParsePrefix("10.144.9.0/24")}
	src := FusionIPv4
	peer := netip.MustParseAddr("10.144.9.2")

	cases := []struct {
		name string
		pkt  []byte
		want bool
	}{
		{"tcp syn wakes", buildTCP4Packet(src, peer, 50000, 443, 0x02), true},
		{"tcp samehost 25880 syn ignored", buildTCP4Packet(src, peer, 50000, 25880, 0x02), false},
		{"tcp samehost 25880 reply data ignored", buildTCP4DataPacket(src, peer, 25880, 50000, 0x18, []byte(`{"p":"mygo-same/1"}`)), false},
		{"tcp fin+ack ignored", buildTCP4Packet(src, peer, 50000, 443, 0x11), false},
		{"tcp rst ignored", buildTCP4Packet(src, peer, 50000, 443, 0x04), false},
		{"tcp pure ack ignored", buildTCP4Packet(src, peer, 50000, 443, 0x10), false},
		{"tcp syn+ack ignored", buildTCP4Packet(src, peer, 50000, 443, 0x12), false},
		{"udp data wakes", buildUDP4(src, peer, 40000, 51820, []byte("hi")), true},
		{"udp mdns ignored", buildUDP4(src, peer, 5353, 5353, []byte("hi")), false},
		{"udp port 0 ignored", buildUDP4(src, peer, 40000, 0, []byte("hi")), false},
		{"self ip ignored", buildTCP4Packet(src, netip.MustParseAddr("10.144.9.10"), 50000, 443, 0x02), false},
		{"fusion ip ignored", buildTCP4Packet(src, FusionIPv4, 50000, 443, 0x02), false},
		{"subnet broadcast ignored", buildUDP4(src, netip.MustParseAddr("10.144.9.255"), 137, 137, []byte("nb")), false},
		{"multicast ignored", buildUDP4(src, netip.MustParseAddr("224.0.0.251"), 5353, 5353, []byte("mdns")), false},
		{"dns addr ignored by ip wake", buildUDP4(src, DNSAddr, 40000, 53, []byte("q")), false},
		{"icmp echo req wakes", buildICMP4Packet(src, peer, 8), true},
		{"icmp dest unreachable ignored", buildICMP4Packet(src, peer, 3), false},
		{"icmp6 echo req wakes", buildICMP6Packet(netip.MustParseAddr("fd00::1"), netip.MustParseAddr("fd00::2"), 128), true},
		{"icmp6 neighbor solicitation ignored", buildICMP6Packet(netip.MustParseAddr("fd00::1"), netip.MustParseAddr("fd00::2"), 135), false},
	}
	for _, tc := range cases {
		if got := shouldWakePacket(tc.pkt, self, routes); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestParseDNSQuestionAndMatchZone(t *testing.T) {
	msg := dnsmessage.Message{
		Header: dnsmessage.Header{ID: 1, RecursionDesired: true},
		Questions: []dnsmessage.Question{{
			Name:  dnsmessage.MustNewName("NAS.M52.MyGo.Internal."),
			Type:  dnsmessage.TypeA,
			Class: dnsmessage.ClassINET,
		}},
	}
	wire, err := msg.Pack()
	if err != nil {
		t.Fatal(err)
	}
	name, ok := parseDNSQuestion(wire)
	if !ok || name != "nas.m52.mygo.internal" {
		t.Fatalf("parseDNSQuestion = %q %v", name, ok)
	}
	if !matchZone(name, "m52.mygo.internal") {
		t.Error("expected matchZone to match subdomain")
	}
	if !matchZone("m52.mygo.internal", ".m52.mygo.internal.") {
		t.Error("expected matchZone exact match")
	}
	if matchZone("other-m52.mygo.internal", "m52.mygo.internal") {
		t.Error("substring label must not match zone")
	}
}

// TestStandbyDNSPrivacy checks which packets can reach the phone's DNS while
// MyGo DNS is unavailable. A loopback responder makes forwarding observable.
func TestStandbyDNSPrivacy(t *testing.T) {
	upstream, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	seen := make(chan uint16, 16)
	go func() {
		buf := make([]byte, 1500)
		for {
			n, peer, err := upstream.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if n < 12 {
				continue
			}
			seen <- binary.BigEndian.Uint16(buf[:2])
			buf[2] |= 0x80
			_, _ = upstream.WriteToUDP(buf[:n], peer)
		}
	}()
	for i, tc := range []struct {
		name string
		want string
	}{
		{"Absent.MyGo.Internal.", "SERVFAIL"}, {"mygo.internal.", "SERVFAIL"},
		{"node.mesh.test.", "SERVFAIL"}, {"mesh.test.", "SERVFAIL"},
		{"Printer.LoCaL.", "SERVFAIL"}, {"local.", "SERVFAIL"}, {"notlocal.", "fallback"},
		{"4.3.2.10.in-addr.arpa.", "SERVFAIL"}, {"4.3.64.100.in-addr.arpa.", "SERVFAIL"},
		{"4.3.128.100.in-addr.arpa.", "fallback"}, {"d.f.ip6.arpa.", "SERVFAIL"},
		{"c.f.ip6.arpa.", "SERVFAIL"}, {"8.e.f.ip6.arpa.", "SERVFAIL"},
		{"notmesh.test.", "fallback"}, {"outside.example.", "fallback"}, {".", "fallback"},
		{"ready.mesh.test.", "local"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(Options{})
			link := newMemLink(1)
			m.SetIngress(link)
			defer m.CloseIngress()
			m.SetFallbackDNS(func() []netip.AddrPort {
				if tc.want != "fallback" {
					t.Error("consulted fallback for a private name")
				}
				return []netip.AddrPort{upstream.LocalAddr().(*net.UDPAddr).AddrPort()}
			})
			m.SetZones("tail", []string{"mesh.test"})
			m.UpsertBackend(BackendSpec{ID: "tail"})
			m.Sleep("tail")
			m.OnWake(func(id, _, _ string) {
				if tc.want == "local" {
					m.SetDNS(upstream.LocalAddr().String(), nil)
					m.NotifyDNSReady(id)
					return
				}
				m.Detach(id) // The zone disappears during wake.
			})
			q := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: uint16(i + 1), RecursionDesired: true},
				Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(tc.name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}},
			}
			if strings.HasSuffix(tc.name, ".arpa.") {
				q.Questions[0].Type = dnsmessage.TypePTR
			}
			wire, err := q.Pack()
			if err != nil {
				t.Fatal(err)
			}
			m.answerDNS(udp4{src: FusionIPv4, dst: DNSAddr, srcPort: 45555, dstPort: 53, payload: wire})
			select {
			case id := <-seen:
				if tc.want == "SERVFAIL" || id != q.ID {
					t.Errorf("unexpected UDP query, id=%d", id)
				}
			default:
				if tc.want != "SERVFAIL" {
					t.Errorf("query did not reach %s DNS", tc.want)
				}
			}
			select {
			case p := <-link.outCh:
				verifyIPv4AndUDPChecksums(t, p)
				u, ok := parseUDP4(p)
				var reply dnsmessage.Message
				if !ok || u.src != DNSAddr || u.dst != FusionIPv4 || u.srcPort != 53 || u.dstPort != 45555 ||
					reply.Unpack(u.payload) != nil || !reply.Response || reply.ID != q.ID || !slices.Equal(reply.Questions, q.Questions) {
					t.Fatal("missing or misdirected DNS reply")
				}
				wantCode := dnsmessage.RCodeSuccess
				if tc.want == "SERVFAIL" {
					wantCode = dnsmessage.RCodeServerFailure
				}
				if reply.RCode != wantCode {
					t.Errorf("reply %v, want %v", reply.RCode, wantCode)
				}
			default:
				t.Error("no DNS reply")
			}
		})
	}
}

// TestStandbyDNSTimeout exercises a full wake timeout without delaying the test suite.
func TestStandbyDNSTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := New(Options{})
		m.UpsertBackend(BackendSpec{ID: "et"})
		m.SetZones("et", []string{"lab.mygo.internal"})
		m.Sleep("et")
		m.SetFallbackDNS(func() []netip.AddrPort {
			t.Error("consulted underlying DNS for a private or ambiguous question")
			return nil
		})
		wake := 0
		m.OnWake(func(id, reason, target string) {
			if id != "et" || reason != "dns" || target != "box.lab.mygo.internal" {
				t.Fatal("unexpected wake", id, reason, target)
			}
			wake++
		})
		private := dnsmessage.Question{Name: dnsmessage.MustNewName("box.lab.mygo.internal."), Type: dnsmessage.TypeAAAA, Class: dnsmessage.ClassINET}
		outside := dnsmessage.Question{Name: dnsmessage.MustNewName("outside.example."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}
		for _, q := range []dnsmessage.Message{
			{Questions: []dnsmessage.Question{private}},
			{Questions: []dnsmessage.Question{outside, private}},
			{Header: dnsmessage.Header{Response: true}, Questions: []dnsmessage.Question{outside}},
			{Header: dnsmessage.Header{OpCode: 5}, Questions: []dnsmessage.Question{outside}},
			{},
		} {
			wire, err := q.Pack()
			if err != nil {
				t.Fatal(err)
			}
			m.answerDNS(udp4{src: FusionIPv4, dst: DNSAddr, srcPort: 45555, dstPort: 53, payload: wire})
		}
		m.answerDNS(udp4{payload: []byte{1, 2}})
		if wake != 1 {
			t.Fatalf("got %d wake requests, want one", wake)
		}
	})
}

func TestFlowClassificationSeparatesProbesAndActiveTraffic(t *testing.T) {
	self := []netip.Prefix{netip.MustParsePrefix("100.70.119.75/10")}
	routes := []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10")}
	phone := FusionIPv4
	desktop := netip.MustParseAddr("100.88.224.42")
	etSelf := netip.MustParseAddr("10.144.9.20")
	ft := newFlowTracker()
	nowNS := time.Now().UnixNano()

	probeIn := buildTCP4Packet(desktop, phone, 57336, 25880, 0x02)
	if fk, data := classifyInbound(probeIn); data || ft.MatchInbound(fk, nowNS) {
		t.Fatalf("unsolicited inbound SYN classified as active data=%v", data)
	}
	rstOut := buildTCP4Packet(phone, desktop, 25880, 57336, 0x14)
	if _, active, td := classifyOutbound(rstOut, self, routes); active || !td {
		t.Fatalf("outbound RST active=%v teardown=%v", active, td)
	}
	// Outbound and inbound samehost (TCP 25880) recognition traffic must never
	// count as activity or refresh Android standby deadlines.
	sameOutSyn := buildTCP4Packet(phone, desktop, 49152, 25880, 0x02)
	if _, active, td := classifyOutbound(sameOutSyn, self, routes); active || td {
		t.Fatalf("samehost outbound SYN active=%v teardown=%v, want false/false", active, td)
	}
	sameOutData := buildTCP4DataPacket(phone, desktop, 49152, 25880, 0x18, []byte(`{"p":"mygo-same/1"}`))
	if _, active, td := classifyOutbound(sameOutData, self, routes); active || td {
		t.Fatalf("samehost outbound data active=%v teardown=%v, want false/false", active, td)
	}
	sameInData := buildTCP4DataPacket(desktop, etSelf, 25880, 49152, 0x18, []byte(`{"p":"mygo-same/1"}`))
	if _, data := classifyInbound(sameInData); data {
		t.Fatalf("samehost inbound data must not count as activity")
	}

	synOut := buildTCP4Packet(phone, desktop, 45000, 80, 0x02)
	fkOut, active, _ := classifyOutbound(synOut, self, routes)
	if !active {
		t.Fatal("outbound SYN must be active")
	}
	ft.RecordOutbound(fkOut, nowNS)

	dataIn := buildTCP4DataPacket(desktop, etSelf, 80, 45000, 0x18, []byte("HTTP/1.1 200 OK"))
	fkIn, data := classifyInbound(dataIn)
	if !data || !ft.MatchInbound(fkIn, nowNS) {
		t.Fatalf("inbound data belonging to initiated flow did not match: data=%v", data)
	}

	rogueIn := buildTCP4DataPacket(desktop, phone, 9999, 12345, 0x18, []byte("probe"))
	if fkRogue, ok := classifyInbound(rogueIn); !ok || ft.MatchInbound(fkRogue, nowNS) {
		t.Fatalf("unsolicited inbound data matched flowTracker unexpectedly")
	}

	finOut := buildTCP4Packet(phone, desktop, 45000, 80, 0x11)
	if fkTD, active, td := classifyOutbound(finOut, self, routes); active || !td {
		t.Fatalf("FIN active=%v td=%v", active, td)
	} else {
		ft.Delete(fkTD)
	}
	if ft.MatchInbound(fkIn, nowNS) {
		t.Fatal("flow remained active after FIN teardown")
	}

	inPingReq := buildICMP4Packet(desktop, phone, 8)
	if _, data := classifyInbound(inPingReq); data {
		t.Fatal("inbound ICMP Echo Request must not count as active data")
	}
	outPingRep := buildICMP4Packet(phone, desktop, 0)
	if _, active, _ := classifyOutbound(outPingRep, self, routes); active {
		t.Fatal("outbound ICMP Echo Reply must not count as active")
	}
}
