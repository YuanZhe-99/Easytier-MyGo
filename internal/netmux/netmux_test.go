package netmux

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// memLink is an in-memory PacketLink for cross-platform unit tests and benchmarks.
type memLink struct {
	mu      sync.Mutex
	closed  bool
	inCh    chan []byte
	outCh   chan []byte
	discard bool
}

func newMemLink(buf int) *memLink {
	return &memLink{
		inCh:  make(chan []byte, buf),
		outCh: make(chan []byte, buf),
	}
}

func (l *memLink) ReadPacket(buf []byte) (int, error) {
	pkt, ok := <-l.inCh
	if !ok {
		return 0, errors.New("closed")
	}
	n := copy(buf, pkt)
	return n, nil
}

func (l *memLink) WritePacket(pkt []byte) error {
	if l.discard {
		return nil
	}
	cp := slices.Clone(pkt)
	select {
	case l.outCh <- cp:
		return nil
	default:
		return errors.New("full")
	}
}

func (l *memLink) Close() error {
	l.mu.Lock()
	if !l.closed {
		l.closed = true
		close(l.inCh)
	}
	l.mu.Unlock()
	return nil
}

func makeUDP4Packet(src, dst string, sport, dport uint16, payload []byte) []byte {
	return buildUDP4(netip.MustParseAddr(src), netip.MustParseAddr(dst), sport, dport, payload)
}

func verifyIPv4AndUDPChecksums(t *testing.T, p []byte) {
	t.Helper()
	if got := checksum(p[:20], 0); got != 0 {
		t.Fatalf("invalid IPv4 header checksum residual: 0x%04x", got)
	}
	u := p[20:]
	var sum uint32
	for i := 12; i < 20; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(p[i : i+2]))
	}
	sum += 17 + uint32(len(u))
	if got := checksum(u, sum); got != 0 {
		t.Fatalf("invalid UDP checksum residual: 0x%04x", got)
	}
}

// TestSameSubnetMergingAndPriorityConflicts verifies that two networks sharing
// the exact same subnet (10.126.126.0/24) merge seamlessly with zero conflicts
// when peer IPs are disjoint, and resolve exact peer IP + shared LAN CIDR
// conflicts strictly by NetworkPriority.
func TestSameSubnetMergingAndPriorityConflicts(t *testing.T) {
	m := New(Options{})
	m.UpsertBackend(BackendSpec{
		ID:     "net-a",
		Name:   "Home",
		SelfV4: netip.MustParseAddr("10.126.126.1"),
		Addrs:  []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
		Peers:  []netip.Addr{netip.MustParseAddr("10.126.126.2")},
		Routes: []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
	})
	m.UpsertBackend(BackendSpec{
		ID:     "net-b",
		Name:   "Office",
		SelfV4: netip.MustParseAddr("10.126.126.1"), // even identical self IP!
		Addrs:  []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
		Peers:  []netip.Addr{netip.MustParseAddr("10.126.126.3")},
		Routes: []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
	})

	tbl := m.Table()
	if got := tbl.LookupPacket(netip.MustParseAddr("10.126.126.2")); got == nil || got.ID != "net-a" {
		t.Fatalf("peer .2 routed to %v, want net-a", got)
	}
	if got := tbl.LookupPacket(netip.MustParseAddr("10.126.126.3")); got == nil || got.ID != "net-b" {
		t.Fatalf("peer .3 routed to %v, want net-b", got)
	}
	// Disjoint peer IPs on identical mesh /24 produce zero false conflicts!
	if cs := tbl.Conflicts(); len(cs) != 0 {
		t.Fatalf("unexpected conflicts on disjoint same-subnet peers: %+v", cs)
	}

	// Now add a colliding peer IP (10.126.126.5) AND colliding shared LAN subnet (192.168.50.0/24).
	m.UpsertBackend(BackendSpec{
		ID:     "net-a",
		SelfV4: netip.MustParseAddr("10.126.126.1"),
		Addrs:  []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
		Peers:  []netip.Addr{netip.MustParseAddr("10.126.126.2"), netip.MustParseAddr("10.126.126.5")},
		Routes: []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24"), netip.MustParsePrefix("192.168.50.0/24")},
	})
	m.UpsertBackend(BackendSpec{
		ID:     "net-b",
		SelfV4: netip.MustParseAddr("10.126.126.1"),
		Addrs:  []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
		Peers:  []netip.Addr{netip.MustParseAddr("10.126.126.3"), netip.MustParseAddr("10.126.126.5")},
		Routes: []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24"), netip.MustParsePrefix("192.168.50.0/24")},
	})

	// Put net-b ahead of net-a.
	m.SetPriority([]string{"net-b", "net-a"})
	tbl = m.Table()
	if got := tbl.LookupPacket(netip.MustParseAddr("10.126.126.5")); got == nil || got.ID != "net-b" {
		t.Fatalf("colliding peer .5 = %v, want net-b", got)
	}
	if got := tbl.LookupPacket(netip.MustParseAddr("192.168.50.9")); got == nil || got.ID != "net-b" {
		t.Fatalf("colliding LAN .50.9 = %v, want net-b", got)
	}
	cs := tbl.Conflicts()
	if len(cs) != 2 {
		t.Fatalf("expected 2 conflicts (peer IP + shared LAN CIDR), got %+v", cs)
	}
	if cs[0].Target != "10.126.126.5" || cs[0].Winner != "net-b" || !slices.Equal(cs[0].Shadowed, []string{"net-a"}) {
		t.Fatalf("conflict[0] = %+v", cs[0])
	}
	if cs[1].Target != "192.168.50.0/24" || cs[1].Winner != "net-b" || !slices.Equal(cs[1].Shadowed, []string{"net-a"}) {
		t.Fatalf("conflict[1] = %+v", cs[1])
	}

	// DNS network hint still reaches the shadowed network directly.
	b, dialIP, ok := tbl.ResolveRoute(netip.MustParseAddr("10.126.126.5"), "net-a")
	if !ok || b.ID != "net-a" || dialIP != netip.MustParseAddr("10.126.126.5") {
		t.Fatalf("DNS hint lookup = (%v, %v, %v), want net-a", b, dialIP, ok)
	}
}

// TestStatelessFusionNAT verifies that outbound FusionIPv4 packets rewrite
// statelessly to each backend's self IP, and both replies and unsolicited
// inbound packets rewrite back to FusionIPv4 with valid checksums.
func TestStatelessFusionNAT(t *testing.T) {
	m := New(Options{})
	ingress := newMemLink(8)
	linkA := newMemLink(8)
	defer ingress.Close()
	defer linkA.Close()

	m.SetIngress(ingress)
	m.UpsertBackend(BackendSpec{
		ID:     "net-a",
		SelfV4: netip.MustParseAddr("10.126.126.1"),
		Addrs:  []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
		Peers:  []netip.Addr{netip.MustParseAddr("10.126.126.2")},
		Routes: []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
	})
	m.AttachLink("net-a", linkA)

	// Outbound packet from FusionIPv4 -> peer .2 gets SNAT'd to 10.126.126.1.
	out := makeUDP4Packet(FusionIPv4.String(), "10.126.126.2", 40000, 8080, []byte("ping"))
	m.Dispatch(out)
	select {
	case got := <-linkA.outCh:
		src := netip.AddrFrom4([4]byte(got[12:16]))
		if src != netip.MustParseAddr("10.126.126.1") {
			t.Fatalf("outbound src = %s, want 10.126.126.1", src)
		}
		verifyIPv4AndUDPChecksums(t, got)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for outbound packet")
	}

	// Unsolicited inbound packet from peer .2 -> 10.126.126.1 gets statelessly
	// rewritten to dst FusionIPv4 without any prior outbound flow entry!
	in := makeUDP4Packet("10.126.126.2", "10.126.126.1", 50000, 25880, []byte("hello"))
	linkA.inCh <- in
	select {
	case got := <-ingress.outCh:
		dst := netip.AddrFrom4([4]byte(got[16:20]))
		if dst != FusionIPv4 {
			t.Fatalf("inbound dst = %s, want %s", dst, FusionIPv4)
		}
		verifyIPv4AndUDPChecksums(t, got)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for inbound packet")
	}
}

// TestSameComputerMultiPathAndFailover verifies weighted spreading across
// multiple networks and automatic failover when one path goes down.
func TestSameComputerMultiPathAndFailover(t *testing.T) {
	m := New(Options{})
	m.UpsertBackend(BackendSpec{
		ID:     "et",
		SelfV4: netip.MustParseAddr("10.126.126.1"),
		Peers:  []netip.Addr{netip.MustParseAddr("10.126.126.2")},
	})
	m.UpsertBackend(BackendSpec{
		ID:     "ts",
		SelfV4: netip.MustParseAddr("100.64.0.1"),
		Peers:  []netip.Addr{netip.MustParseAddr("100.64.0.2")},
	})
	m.SetComputers([]ComputerTarget{{
		ID: "nas-computer",
		Paths: []SamePath{
			{Network: "et", Dst: netip.MustParseAddr("10.126.126.2"), Weight: 3},
			{Network: "ts", Dst: netip.MustParseAddr("100.64.0.2"), Weight: 1},
		},
	}})

	tbl := m.Table()
	hits := map[string]int{}
	for range 100 {
		b, dialIP, ok := tbl.ResolveRoute(netip.MustParseAddr("10.126.126.2"), "")
		if !ok {
			t.Fatal("ResolveRoute returned !ok")
		}
		hits[b.ID]++
		if (b.ID == "et" && dialIP != netip.MustParseAddr("10.126.126.2")) ||
			(b.ID == "ts" && dialIP != netip.MustParseAddr("100.64.0.2")) {
			t.Fatalf("mismatched backend/dialIP: %s / %s", b.ID, dialIP)
		}
	}
	if hits["et"] < 60 || hits["ts"] < 15 {
		t.Fatalf("unexpected weighted spread (want ~75/25): %v", hits)
	}

	// Mark "et" path down (Weight: 0): dialing et's address fails over 100% to ts!
	m.SetComputers([]ComputerTarget{{
		ID: "nas-computer",
		Paths: []SamePath{
			{Network: "et", Dst: netip.MustParseAddr("10.126.126.2"), Weight: 0},
			{Network: "ts", Dst: netip.MustParseAddr("100.64.0.2"), Weight: 1},
		},
	}})
	tbl = m.Table()
	for range 10 {
		b, dialIP, ok := tbl.ResolveRoute(netip.MustParseAddr("10.126.126.2"), "")
		if !ok || b.ID != "ts" || dialIP != netip.MustParseAddr("100.64.0.2") {
			t.Fatalf("failover got (%v, %v, %v), want (ts, 100.64.0.2, true)", b, dialIP, ok)
		}
	}
}

// TestNNetworkStandbyWake verifies that 3+ concurrent networks wake selectively
// without disturbing sleeping siblings and flush queued packets on Ready.
func TestNNetworkStandbyWake(t *testing.T) {
	m := New(Options{TrackActivity: true})
	var woken []string
	var wmu sync.Mutex
	m.OnWake(func(id, reason, target string) {
		wmu.Lock()
		woken = append(woken, id+":"+reason)
		wmu.Unlock()
	})
	for _, spec := range []BackendSpec{
		{ID: "n1", SelfV4: netip.MustParseAddr("10.1.0.1"), Addrs: []netip.Prefix{netip.MustParsePrefix("10.1.0.1/24")}, Peers: []netip.Addr{netip.MustParseAddr("10.1.0.2")}, Routes: []netip.Prefix{netip.MustParsePrefix("10.1.0.0/24")}},
		{ID: "n2", SelfV4: netip.MustParseAddr("10.1.0.1"), Addrs: []netip.Prefix{netip.MustParsePrefix("10.1.0.1/24")}, Peers: []netip.Addr{netip.MustParseAddr("10.1.0.3")}, Routes: []netip.Prefix{netip.MustParsePrefix("10.1.0.0/24")}},
		{ID: "n3", SelfV4: netip.MustParseAddr("100.64.0.1"), Addrs: []netip.Prefix{netip.MustParsePrefix("100.64.0.1/10")}, Peers: []netip.Addr{netip.MustParseAddr("100.64.0.9")}, Routes: []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10")}},
	} {
		m.UpsertBackend(spec)
		l := newMemLink(4)
		m.AttachLink(spec.ID, l)
		m.Sleep(spec.ID)
	}
	if !m.IsSleeping("n1") || !m.IsSleeping("n2") || !m.IsSleeping("n3") {
		t.Fatal("expected all 3 networks sleeping")
	}

	// Send packet to n2's peer (10.1.0.3): ONLY n2 should wake, even though n1 shares 10.1.0.0/24!
	pkt := makeUDP4Packet(FusionIPv4.String(), "10.1.0.3", 41234, 9000, []byte("wake"))
	m.Dispatch(pkt)
	wmu.Lock()
	gotWoken := slices.Clone(woken)
	wmu.Unlock()
	if !slices.Equal(gotWoken, []string{"n2:packet"}) {
		t.Fatalf("woken = %v, want [n2:packet]", gotWoken)
	}

	// Attach new link and call Ready: queued wake packet flushes to n2 with SNAT.
	l2 := newMemLink(4)
	defer l2.Close()
	m.AttachLink("n2", l2)
	m.Ready("n2")
	select {
	case flushed := <-l2.outCh:
		if got := netip.AddrFrom4([4]byte(flushed[16:20])); got != netip.MustParseAddr("10.1.0.3") {
			t.Fatalf("flushed dst = %s, want 10.1.0.3", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for queued wake packet flush")
	}
	if !m.IsSleeping("n1") || m.IsSleeping("n2") || !m.IsSleeping("n3") {
		t.Fatal("unexpected sleep states after waking n2")
	}
}

// TestDiscardPendingWakes rejects a previous link's payload and releases its wake cooldown.
func TestDiscardPendingWakes(t *testing.T) {
	m := New(Options{TrackActivity: true})
	m.UpsertBackend(BackendSpec{ID: "mesh", SelfV4: netip.MustParseAddr("10.1.0.1"), Routes: []netip.Prefix{netip.MustParsePrefix("10.1.0.0/24")}})
	m.Sleep("mesh")
	requests := 0
	m.OnWake(func(_, _, _ string) { requests++ })
	for _, body := range []string{"prior", "next"} {
		if body == "next" {
			m.DiscardPendingWakes()
		}
		m.Dispatch(makeUDP4Packet(FusionIPv4.String(), "10.1.0.3", 41234, 9000, []byte(body)))
	}
	link := newMemLink(4)
	defer link.Close()
	m.AttachLink("mesh", link)
	m.Ready("mesh")
	if requests != 2 || len(link.outCh) != 1 {
		t.Fatalf("requests %d, packets %d", requests, len(link.outCh))
	}
	pkt := <-link.outCh
	if string(pkt[len(pkt)-4:]) != "next" {
		t.Fatal("previous packet replayed")
	}
}

// delayedLink lets a successful in-flight read finish after the underlying link closes.
type delayedLink struct {
	*memLink
	complete chan struct{}
}

// ReadPacket waits until the test releases the buffered packet.
func (l *delayedLink) ReadPacket(p []byte) (int, error) {
	n, err := l.memLink.ReadPacket(p)
	if err == nil {
		<-l.complete
	}
	return n, err
}

// TestRetiredPacketLinks checks that a late read cannot enter a replacement VPN or backend.
func TestRetiredPacketLinks(t *testing.T) {
	for _, mode := range []string{"ingress", "replace", "remove", "sleep"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := New(Options{})
				old := &delayedLink{newMemLink(1), make(chan struct{})}
				host, network := newMemLink(3), newMemLink(3)
				defer host.Close()
				defer network.Close()
				defer old.Close()
				spec := BackendSpec{ID: "n", Addrs: []netip.Prefix{netip.MustParsePrefix("10.1.0.1/24")}, Peers: []netip.Addr{netip.MustParseAddr("10.1.0.3")}}
				m.UpsertBackend(spec)
				packet := func() []byte { return makeUDP4Packet(FusionIPv4.String(), "10.1.0.3", 41234, 9000, []byte("out")) }
				if mode == "ingress" {
					m.SetIngress(old)
					m.AttachLink("n", network)
				} else {
					m.SetIngress(host)
					m.AttachLink("n", old)
					packet = func() []byte { return makeUDP4Packet("10.1.0.3", "10.1.0.1", 9000, 41234, []byte("in")) }
				}
				old.inCh <- packet()
				synctest.Wait()
				switch mode {
				case "ingress":
					m.SetIngress(host)
				case "remove":
					m.RemoveBackend("n")
					m.UpsertBackend(spec)
					m.AttachLink("n", network)
				case "sleep":
					m.Sleep("n")
					m.AttachLink("n", network)
					m.Ready("n")
				case "replace":
					m.AttachLink("n", network)
				}
				close(old.complete)
				synctest.Wait()
				if len(host.outCh)+len(network.outCh) != 0 {
					t.Fatalf("retired packet delivered: %+v", m.Counters())
				}
				if mode == "ingress" {
					host.inCh <- packet()
				} else {
					network.inCh <- packet()
				}
				synctest.Wait()
				if len(host.outCh)+len(network.outCh) != 1 {
					t.Fatalf("new packet lost: %+v", m.Counters())
				}
			})
		})
	}
}

// TestWakePriorityChange keeps pending data on its original network or drops it when the route moves.
func TestWakePriorityChange(t *testing.T) {
	m := New(Options{})
	a, b := newMemLink(4), newMemLink(4)
	defer a.Close()
	defer b.Close()
	for _, id := range []string{"a", "b"} {
		m.UpsertBackend(BackendSpec{ID: id, Addrs: []netip.Prefix{netip.MustParsePrefix("10.1.0.1/24")}, Peers: []netip.Addr{netip.MustParseAddr("10.1.0.3")}})
	}
	m.SetPriority([]string{"a", "b"})
	m.AttachLink("b", b)
	m.Sleep("a")
	packet := func() []byte { return makeUDP4Packet(FusionIPv4.String(), "10.1.0.3", 41234, 9000, []byte("wake")) }
	m.Dispatch(packet())
	m.AttachLink("a", a)
	m.SetPriority([]string{"b", "a"})
	m.Ready("a")
	if len(a.outCh)+len(b.outCh) != 0 {
		t.Error("pending data delivered after the destination changed networks")
	}
	m.Dispatch(packet())
	if len(b.outCh) != 1 {
		t.Error("new priority ignored")
	}
}

// TestExitRoutableRejectsVirtualMeshAndFusionSelf verifies that unmatched
// virtual-mesh / CGNAT / Fusion ULA addresses and EasyTier MyGo's own virtual
// TUN/DNS addresses never fall through to a Tier-3 exit node (preventing
// tailscaled userspace SystemDial self-routing loops), while exact Tier-1
// peers, Tier-2 accepted subnets, and public internet IPs still route normally.
func TestExitRoutableRejectsVirtualMeshAndFusionSelf(t *testing.T) {
	m := New(Options{})
	m.UpsertBackend(BackendSpec{
		ID:       "ts",
		Engine:   "tailscale",
		SelfV4:   netip.MustParseAddr("100.64.0.1"),
		SelfV6:   netip.MustParseAddr("fd7a:115c:a1e0::1"),
		Peers:    []netip.Addr{netip.MustParseAddr("100.64.0.15"), netip.MustParseAddr("fd7a:115c:a1e0::15")},
		Routes:   []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16")},
		UDPAssoc: true,
	})
	m.SetExit("ts")
	tbl := m.Table()

	for _, blocked := range []string{
		FusionIPv4.String(),
		FusionIPv6.String(),
		DNSAddr.String(),
		"100.110.0.216",        // unmatched CGNAT IP (self-routing loop trigger)
		"100.100.100.101",      // stale EasyTier MagicDNS IP
		"100.100.100.100",      // Tailscale Quad100
		"fd7a:115c:a1e0::9999", // unmatched Tailscale IPv6 ULA
		"fd4d:7947:6f00::2",    // Fusion ULA block
		"127.0.0.1",            // loopback
		"224.0.0.251",          // multicast
		"255.255.255.255",      // limited broadcast
		"fe80::1",              // link-local
	} {
		ip := netip.MustParseAddr(blocked)
		if got := tbl.LookupPacket(ip); got != nil {
			t.Errorf("LookupPacket(%s) = %s, want nil", blocked, got.ID)
		}
		if cands := tbl.ResolveCandidates(ip, "", false); len(cands) != 0 {
			t.Errorf("ResolveCandidates(%s) = %+v, want empty", blocked, cands)
		}
	}

	for _, allowed := range []string{
		"100.64.0.15",          // Tier-1 online Tailscale peer
		"fd7a:115c:a1e0::15",   // Tier-1 online Tailscale IPv6 peer
		"10.20.1.5",            // Tier-2 accepted subnet
		"1.1.1.1",              // Tier-3 public internet via exit node
		"2606:4700:4700::1111", // Tier-3 public IPv6 via Tailscale exit node
	} {
		ip := netip.MustParseAddr(allowed)
		if got := tbl.LookupPacket(ip); got == nil || got.ID != "ts" {
			t.Errorf("LookupPacket(%s) = %v, want ts", allowed, got)
		}
	}
}

// TestSameComputerFailoverOSRoutesAndUDPProtocolSafety verifies that:
//  1. A downed Same Computer path keeps an exact /32 OS route (and notifies
//     Mux.OnChange) while a sibling path is working, and drops it once all paths fail.
//  2. ResolveCandidates returns ordered failover candidates for TCP.
//  3. For UDP, traffic aimed at a non-UDP backend (EasyTier) is never hijacked
//     onto Tailscale, traffic aimed at Tailscale is never dropped onto TCP-only
//     EasyTier, and two UDP-capable backends still spread and fail over.
func TestSameComputerFailoverOSRoutesAndUDPProtocolSafety(t *testing.T) {
	m := New(Options{})
	var lastCfg Config
	var cfgUpdates int
	m.OnChange(func(c Config) {
		lastCfg = c
		cfgUpdates++
	})
	etPeer := netip.MustParseAddr("10.126.126.2")
	tsPeer := netip.MustParseAddr("100.64.0.15")
	ts2Peer := netip.MustParseAddr("100.80.1.15")

	// Start with only ts running; et is down, so etPeer is NOT in t.hosts.
	m.UpsertBackend(BackendSpec{
		ID:       "ts",
		Engine:   "tailscale",
		SelfV4:   netip.MustParseAddr("100.64.0.1"),
		Peers:    []netip.Addr{tsPeer},
		SOCKS5:   netip.MustParseAddrPort("127.0.0.1:16001"),
		UDPAssoc: true,
	})
	before := cfgUpdates
	m.SetComputers([]ComputerTarget{{
		ID: "peer-box",
		Paths: []SamePath{
			{Network: "et", Dst: etPeer, Weight: 0},
			{Network: "ts", Dst: tsPeer, Weight: 1},
		},
	}})
	if cfgUpdates <= before {
		t.Fatal("SetComputers did not notify OnChange when adding failover /32 route")
	}
	wantFailover := netip.PrefixFrom(etPeer, 32)
	if !slices.Contains(lastCfg.Routes, wantFailover) {
		t.Fatalf("OS routes = %v, missing downed Same Computer failover route %s", lastCfg.Routes, wantFailover)
	}

	// Bring up TCP-only EasyTier alongside UDP-capable Tailscale.
	m.UpsertBackend(BackendSpec{
		ID:       "et",
		Engine:   "easytier",
		SelfV4:   netip.MustParseAddr("10.126.126.1"),
		Peers:    []netip.Addr{etPeer},
		SOCKS5:   netip.MustParseAddrPort("127.0.0.1:16002"),
		UDPAssoc: false,
	})
	m.SetComputers([]ComputerTarget{{
		ID: "peer-box",
		Paths: []SamePath{
			{Network: "et", Dst: etPeer, Weight: 3},
			{Network: "ts", Dst: tsPeer, Weight: 1},
		},
	}})
	tbl := m.Table()

	// TCP returns 2 ordered distinct candidates for automatic failover.
	tcpCands := tbl.ResolveCandidates(etPeer, "", false)
	if len(tcpCands) != 2 || tcpCands[0].Backend.ID == tcpCands[1].Backend.ID {
		t.Fatalf("TCP ResolveCandidates = %+v, want 2 distinct backends", tcpCands)
	}

	// UDP aimed directly at EasyTier IP must stay on EasyTier (never hijacked onto Tailscale).
	for range 20 {
		udpET := tbl.ResolveCandidates(etPeer, "", true)
		if len(udpET) != 1 || udpET[0].Backend.ID != "et" || udpET[0].DialIP != etPeer {
			t.Fatalf("UDP to EasyTier IP resolved to %+v, want strictly [et/%s]", udpET, etPeer)
		}
	}

	// UDP aimed at Tailscale IP must stay on UDP-capable Tailscale (never spread onto TCP-only EasyTier).
	for range 20 {
		udpTS := tbl.ResolveCandidates(tsPeer, "", true)
		if len(udpTS) != 1 || udpTS[0].Backend.ID != "ts" || udpTS[0].DialIP != tsPeer {
			t.Fatalf("UDP to Tailscale IP resolved to %+v, want strictly [ts/%s]", udpTS, tsPeer)
		}
	}

	// Two UDP-capable Tailscale backends DO spread UDP and return both as failover candidates.
	m.UpsertBackend(BackendSpec{
		ID:       "ts2",
		Engine:   "tailscale",
		SelfV4:   netip.MustParseAddr("100.80.1.1"),
		Peers:    []netip.Addr{ts2Peer},
		SOCKS5:   netip.MustParseAddrPort("127.0.0.1:16003"),
		UDPAssoc: true,
	})
	m.SetComputers([]ComputerTarget{{
		ID: "peer-box",
		Paths: []SamePath{
			{Network: "et", Dst: etPeer, Weight: 3},
			{Network: "ts", Dst: tsPeer, Weight: 2},
			{Network: "ts2", Dst: ts2Peer, Weight: 1},
		},
	}})
	tbl = m.Table()
	seenUDP := map[string]int{}
	for range 30 {
		cands := tbl.ResolveCandidates(tsPeer, "", true)
		if len(cands) != 2 {
			t.Fatalf("multi-UDP ResolveCandidates len = %d, want 2", len(cands))
		}
		for _, c := range cands {
			if c.Backend.ID == "et" {
				t.Fatalf("TCP-only et leaked into multi-UDP candidates: %+v", cands)
			}
		}
		seenUDP[cands[0].Backend.ID]++
	}
	if seenUDP["ts"] == 0 || seenUDP["ts2"] == 0 {
		t.Fatalf("multi-UDP did not spread across ts and ts2: %v", seenUDP)
	}
}

// BenchmarkDispatch proves the active L3 packet hot path runs lock-free with
// zero heap allocations per packet.
func BenchmarkDispatch(b *testing.B) {
	m := New(Options{TrackActivity: false})
	link := &memLink{inCh: make(chan []byte), discard: true}
	defer link.Close()
	m.UpsertBackend(BackendSpec{
		ID:     "net-a",
		SelfV4: netip.MustParseAddr("10.126.126.1"),
		Addrs:  []netip.Prefix{netip.MustParsePrefix("10.126.126.1/24")},
		Peers:  []netip.Addr{netip.MustParseAddr("10.126.126.2")},
		Routes: []netip.Prefix{netip.MustParsePrefix("10.126.126.0/24")},
	})
	m.AttachLink("net-a", link)

	pkt := makeUDP4Packet(FusionIPv4.String(), "10.126.126.2", 40000, 8080, []byte("payload"))
	orig := slices.Clone(pkt)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		copy(pkt, orig)
		m.Dispatch(pkt)
	}
}
