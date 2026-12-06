//go:build linux

package vpnmux

import (
	"net"
	"net/netip"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func pair(t *testing.T) (mine, theirs int) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fds[1]) })
	return fds[0], fds[1]
}

func pfx(s ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, x := range s {
		out = append(out, netip.MustParsePrefix(x))
	}
	return out
}

// Packets go to the network with the longest matching range; the
// interface's configuration follows the networks and the DNS.
func TestRoutingAndConfig(t *testing.T) {
	m := New(nil)
	var got []Config
	m.OnChange(func(c Config) { got = append(got, c) })
	a, _ := pair(t)
	b, _ := pair(t)
	m.Attach("et", a)
	m.Attach("ts", b)
	m.SetRanges("et", pfx("10.144.9.10/24"), pfx("10.144.9.0/24", "192.168.1.0/24"))
	m.SetRanges("ts", pfx("100.101.102.103/10"), pfx("100.64.0.0/10", "192.168.1.128/25"))
	for dst, want := range map[string]string{"10.144.9.1": "et", "192.168.1.5": "et", "192.168.1.200": "ts", "100.70.1.1": "ts", "8.8.8.8": ""} {
		n := m.lookup(netip.MustParseAddr(dst))
		name := ""
		if n != nil {
			name = n.id
		}
		if name != want {
			t.Errorf("%s went to %q, want %q", dst, name, want)
		}
	}
	m.SetDNS("127.0.0.1:5353", []string{"et.mygo.internal"})
	c := m.Config()
	if c.DNS != DNSAddr || len(c.Addresses) != 2 ||
		!slices.Equal(c.Addresses, pfx("10.144.9.10/32", "100.101.102.103/32")) ||
		!slices.Contains(c.Routes, netip.PrefixFrom(DNSAddr, 32)) {
		t.Fatalf("config: %+v", c)
	}
	m.SetDNS("127.0.0.1:5353", []string{"et.mygo.internal"}) // no change
	n := len(got)
	m.Detach("ts")
	m.Detach("et")
	if len(got) != n+2 || !got[len(got)-1].Empty() || got[len(got)-1].DNS.IsValid() {
		t.Fatalf("changes after detach: %+v", got[n:])
	}
}

func TestStandbyQueuesPacketAndKeepsConfig(t *testing.T) {
	m := New(nil)
	var changes []Config
	m.OnChange(func(c Config) { changes = append(changes, c) })
	var wakes []string
	m.OnWake(func(id, reason, target string) {
		wakes = append(wakes, id+":"+reason+":"+target)
	})

	a1, _ := pair(t)
	m.Attach("et", a1)
	m.SetRanges("et", pfx("10.144.9.10/24"), pfx("10.144.9.0/24"))
	m.SetZones("et", []string{"et.mygo.internal"})
	m.SetDNS("127.0.0.1:5353", []string{"et.mygo.internal"})
	before := len(changes)
	beforeCfg := m.Config()

	// Sleep closes engine socket but keeps routes, addresses, DNS and search unchanged.
	m.Sleep("et")
	m.SetDNS("", nil)
	if !m.Sleeping("et") || !m.HasRoutes("et") {
		t.Fatalf("expected et sleeping with saved routes")
	}
	if afterCfg := m.Config(); !afterCfg.Equal(beforeCfg) || len(changes) != before {
		t.Fatalf("standby changed VPN config: before=%+v after=%+v changes=%d->%d", beforeCfg, afterCfg, before, len(changes))
	}

	// TCP FIN while sleeping must be ignored; TCP SYN wakes and queues.
	src := netip.MustParseAddr("10.144.9.10")
	dst := netip.MustParseAddr("10.144.9.2")
	m.dispatch(buildTCP4Packet(src, dst, 40000, 22, 0x11))
	if len(wakes) != 0 {
		t.Fatalf("FIN triggered wake: %v", wakes)
	}
	syn := buildTCP4Packet(src, dst, 40000, 22, 0x02)
	m.dispatch(syn)
	if len(wakes) != 1 || wakes[0] != "et:packet:10.144.9.2" {
		t.Fatalf("SYN wake = %v", wakes)
	}

	// Re-attach and Ready flushes queued SYN packet into the new socket.
	a2, peer2 := pair(t)
	m.Attach("et", a2)
	m.Ready("et")
	buf := make([]byte, 256)
	n, err := syscall.Read(peer2, buf)
	if err != nil || n != len(syn) {
		t.Fatalf("flush queued SYN: n=%d err=%v", n, err)
	}
}

func TestStandbySearchStableAcrossPartialAndFullSleep(t *testing.T) {
	m := New(nil)
	var changes []Config
	m.OnChange(func(c Config) { changes = append(changes, c) })

	a1, _ := pair(t)
	b1, _ := pair(t)
	m.Attach("et", a1)
	m.SetRanges("et", pfx("10.144.9.10/24"), pfx("10.144.9.0/24"))
	m.SetZones("et", []string{"et.mygo.internal"})
	m.Attach("ts", b1)
	m.SetRanges("ts", pfx("100.70.119.75/32"), pfx("100.64.0.0/10"))
	m.SetZones("ts", []string{"ts.mygo.internal", "tailnet.ts.net"})
	m.SetDNS("127.0.0.1:5353", []string{"mygo.internal", "et.mygo.internal", "ts.mygo.internal", "tailnet.ts.net", "9.144.10.in-addr.arpa"})

	before := len(changes)
	wantSearch := []string{"et.mygo.internal", "mygo.internal", "tailnet.ts.net", "ts.mygo.internal"}
	if got := m.Config().Search; len(got) != len(wantSearch) {
		t.Fatalf("initial search = %v, want %v", got, wantSearch)
	}

	// Partial sleep (et sleeps while ts stays awake): dnsmanager drops et's reverse zone.
	m.Sleep("et")
	m.SetDNS("127.0.0.1:5353", []string{"mygo.internal", "ts.mygo.internal", "tailnet.ts.net"})
	// Full sleep (ts sleeps too): dnsmanager clears server and search list.
	m.Sleep("ts")
	m.SetDNS("", nil)
	// Partial wake (et wakes first): dnsmanager restores server and et's reverse zone.
	a2, _ := pair(t)
	m.Attach("et", a2)
	m.SetRanges("et", nil, nil) // waking empty snapshot must not drop standby routes
	m.SetDNS("127.0.0.1:5353", []string{"mygo.internal", "et.mygo.internal", "9.144.10.in-addr.arpa"})

	if len(changes) != before {
		t.Fatalf("unexpected TUN Config changes across standby/wake: %d -> %d (%+v)", before, len(changes), changes[before:])
	}

	// Detach cleanly removes ts suffixes.
	m.Detach("ts")
	if len(changes) != before+1 {
		t.Fatalf("expected 1 Config change after Detach(ts), got %d", len(changes)-before)
	}
	for _, s := range m.Config().Search {
		if s == "tailnet.ts.net" || s == "ts.mygo.internal" {
			t.Fatalf("stale ts search suffix after Detach: %v", m.Config().Search)
		}
	}
}

func TestStandbySetRangesPreservesProxyCIDRsWhileWaking(t *testing.T) {
	m := New(nil)
	var changes []Config
	m.OnChange(func(c Config) { changes = append(changes, c) })

	a1, _ := pair(t)
	m.Attach("et", a1)
	m.SetRanges("et", pfx("10.144.9.10/24"), pfx("10.144.9.0/24", "192.168.10.0/24"))
	m.Sleep("et")
	before := len(changes)

	a2, _ := pair(t)
	m.Attach("et", a2)
	if !m.Waking("et") {
		t.Fatalf("expected Waking(et) == true right after Attach from Sleep")
	}
	// Partial wake snapshot before OSPF ProxyCIDRs sync arrives must not drop 192.168.10.0/24.
	m.SetRanges("et", pfx("10.144.9.10/24"), pfx("10.144.9.0/24"))
	if len(changes) != before {
		t.Fatalf("unexpected VPN Config rebuild during partial wake SetRanges: %d -> %d", before, len(changes))
	}
	if n := m.lookup(netip.MustParseAddr("192.168.10.5")); n == nil || n.id != "et" {
		t.Fatalf("ProxyCIDR 192.168.10.0/24 was dropped during wake")
	}
}

func TestSleepResetsWakeCooldown(t *testing.T) {
	m := New(nil)
	wakes := 0
	m.OnWake(func(id, reason, target string) { wakes++ })

	a1, _ := pair(t)
	m.Attach("et", a1)
	m.SetRanges("et", pfx("10.144.9.10/24"), pfx("10.144.9.0/24"))
	m.Sleep("et")

	src := netip.MustParseAddr("10.144.9.10")
	dst := netip.MustParseAddr("10.144.9.2")
	m.dispatch(buildTCP4Packet(src, dst, 40001, 22, 0x02))
	if wakes != 1 {
		t.Fatalf("first wake count = %d, want 1", wakes)
	}
	// Re-attach and immediately Sleep again within wakeCooldown (3s).
	a2, _ := pair(t)
	m.Attach("et", a2)
	m.Ready("et")
	m.Sleep("et")
	m.dispatch(buildTCP4Packet(src, dst, 40002, 22, 0x02))
	if wakes != 2 {
		t.Fatalf("second wake immediately after Sleep count = %d, want 2", wakes)
	}
}

func TestDNSWakeRetriesNXDOMAINDuringSettleAndAliasWakes(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()

	var mu sync.Mutex
	nasReady := false
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var q dnsmessage.Message
			if err := q.Unpack(buf[:n]); err != nil || len(q.Questions) == 0 {
				continue
			}
			qu := q.Questions[0]
			mu.Lock()
			ready := nasReady
			mu.Unlock()
			resp := dnsmessage.Message{
				Header: dnsmessage.Header{
					ID:                 q.ID,
					Response:           true,
					RecursionDesired:   q.RecursionDesired,
					RecursionAvailable: true,
					RCode:              dnsmessage.RCodeSuccess,
				},
				Questions: q.Questions,
			}
			switch {
			case qu.Name.String() == "nas.et.net." && qu.Type == dnsmessage.TypeA:
				if !ready {
					resp.Header.RCode = dnsmessage.RCodeNameError
				} else {
					resp.Answers = []dnsmessage.Resource{{
						Header: dnsmessage.ResourceHeader{Name: qu.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 10},
						Body:   &dnsmessage.AResource{A: [4]byte{10, 144, 9, 2}},
					}}
				}
			case qu.Name.String() == "v4only.et.net." && qu.Type == dnsmessage.TypeAAAA:
				// Existing IPv4-only host answers NODATA (RCodeSuccess) for AAAA immediately.
			case qu.Name.String() == "nas.mygo.internal." && qu.Type == dnsmessage.TypeA:
				resp.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: qu.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 10},
					Body:   &dnsmessage.AResource{A: [4]byte{10, 144, 9, 2}},
				}}
			default:
				resp.Header.RCode = dnsmessage.RCodeNameError
			}
			wire, err := resp.Pack()
			if err == nil {
				_, _ = pc.WriteTo(wire, addr)
			}
		}
	}()

	m := New(nil)
	vpnNet, vpnPeer := pair(t)
	m.SetVPN(vpnNet)
	a1, _ := pair(t)
	m.Attach("et", a1)
	m.SetRanges("et", pfx("10.144.9.10/24"), pfx("10.144.9.0/24"))
	m.SetZones("et", []string{"home.mygo.internal", "et.net"})
	m.SetDNS(pc.LocalAddr().String(), []string{"home.mygo.internal", "et.net"})

	wakes := make(chan string, 4)
	m.OnWake(func(id, reason, target string) {
		wakes <- id + ":" + reason + ":" + target
	})

	queryPacket := func(qname string, qtype dnsmessage.Type) []byte {
		msg := dnsmessage.Message{
			Header:    dnsmessage.Header{ID: 7, RecursionDesired: true},
			Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(qname), Type: qtype, Class: dnsmessage.ClassINET}},
		}
		wire, err := msg.Pack()
		if err != nil {
			t.Fatal(err)
		}
		return buildUDP4(netip.MustParseAddr("10.144.9.10"), DNSAddr, 45000, 53, wire)
	}
	readDNSReply := func() dnsmessage.Message {
		buf := make([]byte, 2048)
		_ = syscall.SetsockoptTimeval(vpnPeer, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Sec: 3})
		n, err := syscall.Read(vpnPeer, buf)
		if err != nil {
			t.Fatalf("read DNS reply from VPN: %v", err)
		}
		u, ok := parseUDP4(buf[:n])
		if !ok {
			t.Fatalf("non-UDP reply from VPN")
		}
		var rep dnsmessage.Message
		if err := rep.Unpack(u.payload); err != nil {
			t.Fatalf("unpack DNS reply: %v", err)
		}
		return rep
	}

	// 1. Sleep -> query nas.et.net -> first peer arrives with NXDOMAIN, second peer updates nasReady 150ms later.
	m.Sleep("et")
	m.SetDNS("", nil)
	go func() {
		w := <-wakes
		_ = w
		a2, _ := pair(t)
		m.Attach("et", a2)
		m.SetDNS(pc.LocalAddr().String(), []string{"home.mygo.internal", "et.net"})
		m.NotifyDNSReady("et")
		time.Sleep(150 * time.Millisecond)
		mu.Lock()
		nasReady = true
		mu.Unlock()
		m.NotifyDNSReady("et")
	}()
	m.dispatch(queryPacket("nas.et.net.", dnsmessage.TypeA))
	rep := readDNSReply()
	if rep.Header.RCode != dnsmessage.RCodeSuccess || len(rep.Answers) != 1 {
		t.Fatalf("expected settled A record for nas.et.net, got RCode=%v answers=%d", rep.Header.RCode, len(rep.Answers))
	}

	// 2. AAAA NODATA returns immediately with RCodeSuccess even while still in dnsSettleWindow.
	start := time.Now()
	m.dispatch(queryPacket("v4only.et.net.", dnsmessage.TypeAAAA))
	rep6 := readDNSReply()
	if rep6.Header.RCode != dnsmessage.RCodeSuccess || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("AAAA NODATA waited or failed: rcode=%v elapsed=%v", rep6.Header.RCode, time.Since(start))
	}

	// 3. Alias under mygo.internal wakes a sleeping network owning *.mygo.internal.
	m.Sleep("et")
	m.SetDNS("", nil)
	go func() {
		w := <-wakes
		if w != "et:dns:nas.mygo.internal" {
			return
		}
		a3, _ := pair(t)
		m.Attach("et", a3)
		m.SetDNS(pc.LocalAddr().String(), []string{"home.mygo.internal", "et.net"})
		m.NotifyDNSReady("et")
	}()
	m.dispatch(queryPacket("nas.mygo.internal.", dnsmessage.TypeA))
	repAlias := readDNSReply()
	if repAlias.Header.RCode != dnsmessage.RCodeSuccess || len(repAlias.Answers) != 1 {
		t.Fatalf("alias DNS wake failed: rcode=%v answers=%d", repAlias.Header.RCode, len(repAlias.Answers))
	}
}

func TestDualEngineNATAndHostAddresses(t *testing.T) {
	m := New(nil)
	vpnNet, vpnPeer := pair(t)
	m.SetVPN(vpnNet)
	etNet, etPeer := pair(t)
	tsNet, tsPeer := pair(t)
	m.Attach("et", etNet)
	m.Attach("ts", tsNet)

	// Overlapping CGNAT address for EasyTier inside 100.64.0.0/10 plus shared ProxyCIDR & Tailscale exit route.
	m.SetRanges("et", pfx("100.126.9.20/24"), pfx("100.126.9.0/24", "192.168.55.0/24"))
	m.SetRanges("ts", pfx("100.70.119.75/10"), pfx("100.64.0.0/10", "192.168.55.0/24", "0.0.0.0/0"))

	// Config.Addresses must emit /32 host prefixes so VpnService avoids overlapping table-main routes.
	cfg := m.Config()
	if !slices.Equal(cfg.Addresses, pfx("100.70.119.75/32", "100.126.9.20/32")) {
		t.Fatalf("host addresses = %v", cfg.Addresses)
	}
	// Deterministic own-subnet-first routing: EasyTier own subnet beats Tailscale foreign route for equal /24.
	if n := m.lookup(netip.MustParseAddr("192.168.55.10")); n == nil || n.id != "et" {
		t.Fatalf("deterministic route tie-break got %v, want et", n)
	}

	tsIP := netip.MustParseAddr("100.70.119.75")
	etIP := netip.MustParseAddr("100.126.9.20")
	etPeerIP := netip.MustParseAddr("100.126.9.10")
	extIP := netip.MustParseAddr("1.1.1.1")

	readPkt := func(fd int) []byte {
		buf := make([]byte, 2048)
		_ = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Sec: 2})
		n, err := syscall.Read(fd, buf)
		if err != nil {
			t.Fatalf("read fd=%d: %v", fd, err)
		}
		return buf[:n]
	}

	// 1. Phone stamps Tailscale IP onto packet headed to EasyTier peer -> EasyTier receives etIP, reply restores tsIP.
	pkt1 := buildValidTCP4(tsIP, etPeerIP, 42000, 22, 0x02, []byte("syn"))
	if _, err := syscall.Write(vpnPeer, pkt1); err != nil {
		t.Fatal(err)
	}
	gotET := readPkt(etPeer)
	if got := netip.AddrFrom4([4]byte(gotET[12:16])); got != etIP {
		t.Fatalf("EasyTier src = %v, want NATed %v", got, etIP)
	}
	assertValidIPv4L4Checksums(t, gotET)

	repET := buildValidTCP4(etPeerIP, etIP, 22, 42000, 0x18, []byte("ssh-banner"))
	if _, err := syscall.Write(etPeer, repET); err != nil {
		t.Fatal(err)
	}
	gotVPN := readPkt(vpnPeer)
	if got := netip.AddrFrom4([4]byte(gotVPN[16:20])); got != tsIP {
		t.Fatalf("VPN restored dst = %v, want %v", got, tsIP)
	}
	assertValidIPv4L4Checksums(t, gotVPN)

	// 2. Phone stamps EasyTier IP onto packet headed to Tailscale exit route -> Tailscale receives tsIP, reply restores etIP.
	pkt2 := buildValidTCP4(etIP, extIP, 43000, 443, 0x02, []byte("hi"))
	if _, err := syscall.Write(vpnPeer, pkt2); err != nil {
		t.Fatal(err)
	}
	gotTS := readPkt(tsPeer)
	if got := netip.AddrFrom4([4]byte(gotTS[12:16])); got != tsIP {
		t.Fatalf("Tailscale src = %v, want NATed %v", got, tsIP)
	}
	assertValidIPv4L4Checksums(t, gotTS)

	repTS := buildValidTCP4(extIP, tsIP, 443, 43000, 0x18, []byte("ok"))
	if _, err := syscall.Write(tsPeer, repTS); err != nil {
		t.Fatal(err)
	}
	gotVPN2 := readPkt(vpnPeer)
	if got := netip.AddrFrom4([4]byte(gotVPN2[16:20])); got != etIP {
		t.Fatalf("VPN restored dst = %v, want %v", got, etIP)
	}
	assertValidIPv4L4Checksums(t, gotVPN2)

	// 3. Non-UDP/53 packet to DNSAddr must be dropped and never leak into Tailscale's 100.64.0.0/10.
	beforeDrops := m.Counters().Dropped
	m.dispatch(buildValidTCP4(tsIP, DNSAddr, 44000, 53, 0x02, nil))
	if m.Counters().Dropped != beforeDrops+1 {
		t.Fatalf("expected non-UDP/53 DNSAddr packet to be dropped")
	}
}

func TestActivityIgnoresUnsolicitedInboundAndRST(t *testing.T) {
	m := New(nil)
	vpnNet, _ := pair(t)
	m.SetVPN(vpnNet)
	tsNet, tsPeer := pair(t)
	m.Attach("ts", tsNet)
	m.SetRanges("ts", pfx("100.70.119.75/10"), pfx("100.64.0.0/10"))

	phone := netip.MustParseAddr("100.70.119.75")
	desktop := netip.MustParseAddr("100.88.224.42")
	initialAct := m.LastActivity("ts")
	time.Sleep(15 * time.Millisecond)

	// Simulate unsolicited inbound SYN from desktop :25880 followed by Android's outbound RST.
	if _, err := syscall.Write(tsPeer, buildTCP4Packet(desktop, phone, 57336, 25880, 0x02)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	m.dispatch(buildTCP4Packet(phone, desktop, 25880, 57336, 0x14))
	if got := m.LastActivity("ts"); !got.Equal(initialAct) {
		t.Fatalf("LastActivity advanced on unsolicited SYN+RST: %v -> %v", initialAct, got)
	}

	// Genuine outbound SYN followed by inbound payload data MUST advance LastActivity.
	m.dispatch(buildTCP4Packet(phone, desktop, 46000, 443, 0x02))
	afterSYN := m.LastActivity("ts")
	if !afterSYN.After(initialAct) {
		t.Fatalf("LastActivity did not advance on outbound SYN")
	}
	time.Sleep(15 * time.Millisecond)
	if _, err := syscall.Write(tsPeer, buildTCP4DataPacket(desktop, phone, 443, 46000, 0x18, []byte("stream"))); err != nil {
		t.Fatal(err)
	}
	dl := time.Now().Add(time.Second)
	for time.Now().Before(dl) && !m.LastActivity("ts").After(afterSYN) {
		time.Sleep(5 * time.Millisecond)
	}
	if !m.LastActivity("ts").After(afterSYN) {
		t.Fatalf("LastActivity did not advance on inbound flow payload")
	}
}
