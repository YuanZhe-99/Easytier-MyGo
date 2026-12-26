package netmux

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"
)

var (
	// ErrUDPNotSupported is returned when a backend's SOCKS5 bridge only
	// supports TCP CONNECT (e.g. easytier-core socks5_proxy).
	ErrUDPNotSupported = errors.New("UDP is not supported by this network's userspace bridge")
	// ErrNoRoute is returned when no backend or exit node covers the destination.
	ErrNoRoute = errors.New("no network route for destination")
)

// DialBackend opens a TCP or UDP connection to (host, port) through a specific
// Fusion backend using its Dial hook or loopback SOCKS5 bridge.
// Inputs: b is the BackendRef; network is "tcp"/"tcp4"/"tcp6"/"udp"/"udp4"/"udp6";
// host is an IP literal or domain name; port is the destination port.
// Returns: a connected net.Conn (or *SOCKS5UDPConn for UDP), or an error.
func DialBackend(ctx context.Context, b *BackendRef, network, host string, port uint16) (net.Conn, error) {
	if b == nil {
		return nil, ErrNoRoute
	}
	if b.Spec.ReceiveOnly {
		return nil, fmt.Errorf("network %s is receive-only in Fusion mode", b.ID)
	}
	if b.Spec.Dial == nil && !b.Spec.SOCKS5.IsValid() {
		return nil, fmt.Errorf("network %s has no userspace proxy bridge", b.ID)
	}
	udp := network == "udp" || network == "udp4" || network == "udp6"
	if udp && b.Spec.Dial == nil {
		if !b.Spec.UDPAssoc {
			return nil, ErrUDPNotSupported
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return nil, fmt.Errorf("UDP target %q must be an IP address", host)
		}
		c, err := b.dialSOCKS5UDP(ctx, netip.AddrPortFrom(ip.Unmap(), port))
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	var ip netip.Addr
	var clock *computerClock
	if port != 0 && port != 53 && (udp && !isChatterUDPPort(port) || !udp && port != samehostTCPPort) {
		ip, _ = netip.ParseAddr(host)
		clock = b.computerAt(ip)
	}
	var conn net.Conn
	var err error
	switch {
	case b.Spec.Dial != nil:
		conn, err = b.Spec.Dial(ctx, network, net.JoinHostPort(host, strconv.Itoa(int(port))))
	case network == "tcp" || network == "tcp4" || network == "tcp6":
		conn, err = DialSOCKS5TCP(ctx, b.Spec.SOCKS5, host, port)
	default:
		return nil, fmt.Errorf("unsupported network %q", network)
	}
	if err != nil || conn == nil || clock == nil {
		return conn, err
	}
	return &computerConn{Conn: conn, backend: b, remote: ip, clock: clock, udp: udp}, nil
}

// DialBackend opens a connection through a specific named backend in Mux
// (used by Same Computer discovery, probing, and diagnostics).
func (m *Mux) DialBackend(ctx context.Context, networkID, network, addr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	p, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("invalid port %q: %w", portStr, err)
	}
	b := m.Table().Backend(networkID)
	if b == nil {
		return nil, fmt.Errorf("backend %q not active in Fusion mode", networkID)
	}
	return DialBackend(ctx, b, network, host, uint16(p))
}

// DialSOCKS5TCP establishes a TCP tunnel to (host, port) via an unauthenticated
// loopback SOCKS5 server (RFC 1928 CMD=CONNECT).
func DialSOCKS5TCP(ctx context.Context, proxyAddr netip.AddrPort, host string, port uint16) (net.Conn, error) {
	d := net.Dialer{KeepAlive: 30 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", proxyAddr.String())
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	if err := socks5Handshake(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if _, err := socks5Request(conn, 0x01, host, port); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

// SOCKS5UDPConn wraps a SOCKS5 UDP ASSOCIATE relay (RFC 1928 CMD=0x03) as a
// net.Conn bound to a default remote destination while also exposing
// WriteToAddr / ReadFromAddr for multiplexed UDP forwarding.
type SOCKS5UDPConn struct {
	backend     *BackendRef
	activityMu  sync.Mutex
	activity    map[netip.AddrPort]udpActivity
	strictRelay bool
	ctrl        net.Conn
	udp         *net.UDPConn
	relay       *net.UDPAddr
	defaultDst  netip.AddrPort
	once        sync.Once
}

// udpActivity pins a reply to the device that received the original datagram.
type udpActivity struct {
	clock   *computerClock
	expires time.Time
}

// dialSOCKS5UDP binds connected and multi-target relays to the actual backend.
// Direct underlay sessions keep using DialSOCKS5UDP without an activity owner.
func (b *BackendRef) dialSOCKS5UDP(ctx context.Context, target netip.AddrPort) (*SOCKS5UDPConn, error) {
	c, err := DialSOCKS5UDP(ctx, b.Spec.SOCKS5, target)
	if err != nil {
		return nil, err
	}
	c.backend = b
	return c, nil
}

// observeUDP bounds reply tracking per association and rejects unsolicited,
// expired or reassigned endpoints. Call only after successful payload I/O.
func (c *SOCKS5UDPConn) observeUDP(peer netip.AddrPort, clock *computerClock, outbound bool) {
	if clock == nil || c.backend.computerAt(peer.Addr()) != clock {
		return
	}
	peer = netip.AddrPortFrom(peer.Addr().Unmap(), peer.Port())
	now := time.Now()
	c.activityMu.Lock()
	prev, ok := c.activity[peer]
	if !outbound && (prev.clock != clock || !now.Before(prev.expires)) {
		c.activityMu.Unlock()
		return
	}
	if c.activity == nil {
		c.activity = make(map[netip.AddrPort]udpActivity)
	}
	if !ok && len(c.activity) >= flowMaxEntries {
		for key, v := range c.activity {
			if !now.Before(v.expires) {
				delete(c.activity, key)
			}
		}
		if len(c.activity) >= flowMaxEntries {
			for key := range c.activity {
				delete(c.activity, key)
				if len(c.activity) <= flowMaxEntries/2 {
					break
				}
			}
		}
	}
	c.activity[peer] = udpActivity{clock: clock, expires: now.Add(flowTTL)}
	c.activityMu.Unlock()
	c.backend.mux.touchComputer(clock)
}

// DialSOCKS5UDP opens a SOCKS5 UDP ASSOCIATE session through proxyAddr.
// Inputs: proxyAddr is the loopback SOCKS5 server; target is the default peer
// address for Read/Write (may be invalid for multi-target relay sessions).
func DialSOCKS5UDP(ctx context.Context, proxyAddr netip.AddrPort, target netip.AddrPort) (*SOCKS5UDPConn, error) {
	var d net.Dialer
	ctrl, err := d.DialContext(ctx, "tcp", proxyAddr.String())
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = ctrl.Close() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = ctrl.SetDeadline(dl)
	}
	if err := socks5Handshake(ctrl); err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	bnd, err := socks5Request(ctrl, 0x03, "0.0.0.0", 0)
	if err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	_ = ctrl.SetDeadline(time.Time{})

	relayIP := bnd.Addr()
	if !relayIP.IsValid() || relayIP.IsUnspecified() {
		relayIP = proxyAddr.Addr()
	}
	relayAddr := net.UDPAddrFromAddrPort(netip.AddrPortFrom(relayIP, bnd.Port()))
	laddr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0}
	if relayIP.Is6() {
		laddr = &net.UDPAddr{IP: net.IPv6loopback, Port: 0}
	}
	udp, err := net.ListenUDP("udp", laddr)
	if err != nil {
		_ = ctrl.Close()
		return nil, err
	}
	c := &SOCKS5UDPConn{
		ctrl:       ctrl,
		udp:        udp,
		relay:      relayAddr,
		defaultDst: target,
	}
	// RFC 1928: when the TCP control connection closes, the UDP association ends.
	go func() {
		var tmp [1]byte
		_, _ = ctrl.Read(tmp[:])
		_ = c.Close()
	}()
	return c, nil
}

// WriteToAddr sends one UDP payload to dst through the SOCKS5 UDP relay.
func (c *SOCKS5UDPConn) WriteToAddr(payload []byte, dst netip.AddrPort) (int, error) {
	frame, err := encodeSOCKS5UDPHeader(dst.Addr(), "", dst.Port(), payload)
	if err != nil {
		return 0, err
	}
	var clock *computerClock
	if len(payload) > 0 && dst.Port() != 53 && !isChatterUDPPort(dst.Port()) {
		clock = c.backend.computerAt(dst.Addr())
	}
	if _, err := c.udp.WriteToUDP(frame, c.relay); err != nil {
		return 0, err
	}
	c.observeUDP(dst, clock, true)
	return len(payload), nil
}

// ReadFromAddr receives one UDP payload and its original sender address from
// the SOCKS5 UDP relay.
func (c *SOCKS5UDPConn) ReadFromAddr(buf []byte) (int, netip.AddrPort, error) {
	raw := make([]byte, len(buf)+262)
	var n int
	var fromRelay bool
	for {
		k, src, err := c.udp.ReadFromUDP(raw)
		if err != nil {
			return 0, netip.AddrPort{}, err
		}
		if c.strictRelay && src.AddrPort() != c.relay.AddrPort() {
			continue
		}
		fromRelay = src.Port == c.relay.Port && src.IP.Equal(c.relay.IP) && src.Zone == c.relay.Zone
		n = k
		break
	}
	ip, _, port, payload, err := parseSOCKS5UDPFrame(raw[:n])
	if err != nil {
		return 0, netip.AddrPort{}, err
	}
	k := copy(buf, payload)
	peer := netip.AddrPortFrom(ip, port)
	if k > 0 && fromRelay {
		c.observeUDP(peer, c.backend.computerAt(ip), false)
	}
	return k, peer, nil
}

// Read reads one datagram payload into b (implements net.Conn).
func (c *SOCKS5UDPConn) Read(b []byte) (int, error) {
	n, _, err := c.ReadFromAddr(b)
	return n, err
}

// Write sends one datagram payload to defaultDst (implements net.Conn).
func (c *SOCKS5UDPConn) Write(b []byte) (int, error) {
	if !c.defaultDst.IsValid() {
		return 0, errors.New("no default UDP destination")
	}
	return c.WriteToAddr(b, c.defaultDst)
}

// Close terminates both the UDP socket and the SOCKS5 TCP control connection.
func (c *SOCKS5UDPConn) Close() error {
	var err error
	c.once.Do(func() {
		err1 := c.udp.Close()
		err2 := c.ctrl.Close()
		if err1 != nil {
			err = err1
		} else {
			err = err2
		}
	})
	return err
}

func (c *SOCKS5UDPConn) LocalAddr() net.Addr                { return c.udp.LocalAddr() }
func (c *SOCKS5UDPConn) RemoteAddr() net.Addr               { return net.UDPAddrFromAddrPort(c.defaultDst) }
func (c *SOCKS5UDPConn) SetDeadline(t time.Time) error      { return c.udp.SetDeadline(t) }
func (c *SOCKS5UDPConn) SetReadDeadline(t time.Time) error  { return c.udp.SetReadDeadline(t) }
func (c *SOCKS5UDPConn) SetWriteDeadline(t time.Time) error { return c.udp.SetWriteDeadline(t) }

func socks5Handshake(conn net.Conn) error {
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return err
	}
	var resp [2]byte
	if _, err := io.ReadFull(conn, resp[:]); err != nil {
		return err
	}
	if resp[0] != 0x05 || resp[1] != 0x00 {
		return fmt.Errorf("socks5 auth rejected: %x", resp)
	}
	return nil
}

func socks5Request(conn net.Conn, cmd byte, host string, port uint16) (netip.AddrPort, error) {
	req := make([]byte, 0, 4+len(host)+3)
	req = append(req, 0x05, cmd, 0x00)
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.Is4() {
			a4 := ip.As4()
			req = append(req, 0x01)
			req = append(req, a4[:]...)
		} else {
			a16 := ip.As16()
			req = append(req, 0x04)
			req = append(req, a16[:]...)
		}
	} else {
		if len(host) == 0 || len(host) > 255 {
			return netip.AddrPort{}, fmt.Errorf("invalid socks5 host %q", host)
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	req = binary.BigEndian.AppendUint16(req, port)
	if _, err := conn.Write(req); err != nil {
		return netip.AddrPort{}, err
	}
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return netip.AddrPort{}, err
	}
	if hdr[0] != 0x05 {
		return netip.AddrPort{}, fmt.Errorf("unexpected socks5 version %d", hdr[0])
	}
	if hdr[1] != 0x00 {
		return netip.AddrPort{}, fmt.Errorf("socks5 reply error code 0x%02x", hdr[1])
	}
	var bndIP netip.Addr
	switch hdr[3] {
	case 0x01:
		var a [4]byte
		if _, err := io.ReadFull(conn, a[:]); err != nil {
			return netip.AddrPort{}, err
		}
		bndIP = netip.AddrFrom4(a)
	case 0x04:
		var a [16]byte
		if _, err := io.ReadFull(conn, a[:]); err != nil {
			return netip.AddrPort{}, err
		}
		bndIP = netip.AddrFrom16(a)
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return netip.AddrPort{}, err
		}
		dom := make([]byte, int(l[0]))
		if _, err := io.ReadFull(conn, dom); err != nil {
			return netip.AddrPort{}, err
		}
	default:
		return netip.AddrPort{}, fmt.Errorf("unknown socks5 atyp %d", hdr[3])
	}
	var pbuf [2]byte
	if _, err := io.ReadFull(conn, pbuf[:]); err != nil {
		return netip.AddrPort{}, err
	}
	return netip.AddrPortFrom(bndIP, binary.BigEndian.Uint16(pbuf[:])), nil
}

func encodeSOCKS5UDPHeader(ip netip.Addr, host string, port uint16, payload []byte) ([]byte, error) {
	if ip.IsValid() {
		ip = ip.Unmap()
		if ip.Is4() {
			a4 := ip.As4()
			out := make([]byte, 10+len(payload))
			out[3] = 0x01
			copy(out[4:8], a4[:])
			binary.BigEndian.PutUint16(out[8:10], port)
			copy(out[10:], payload)
			return out, nil
		}
		a16 := ip.As16()
		out := make([]byte, 22+len(payload))
		out[3] = 0x04
		copy(out[4:20], a16[:])
		binary.BigEndian.PutUint16(out[20:22], port)
		copy(out[22:], payload)
		return out, nil
	}
	if len(host) == 0 || len(host) > 255 {
		return nil, fmt.Errorf("invalid UDP host %q", host)
	}
	out := make([]byte, 7+len(host)+len(payload))
	out[3] = 0x03
	out[4] = byte(len(host))
	copy(out[5:5+len(host)], host)
	binary.BigEndian.PutUint16(out[5+len(host):7+len(host)], port)
	copy(out[7+len(host):], payload)
	return out, nil
}

func parseSOCKS5UDPFrame(pkt []byte) (ip netip.Addr, host string, port uint16, payload []byte, err error) {
	if len(pkt) < 7 {
		return netip.Addr{}, "", 0, nil, errors.New("truncated socks5 UDP frame")
	}
	if pkt[2] != 0x00 {
		return netip.Addr{}, "", 0, nil, errors.New("fragmented socks5 UDP unsupported")
	}
	switch pkt[3] {
	case 0x01:
		if len(pkt) < 10 {
			return netip.Addr{}, "", 0, nil, errors.New("truncated IPv4 socks5 UDP")
		}
		ip = netip.AddrFrom4([4]byte(pkt[4:8]))
		port = binary.BigEndian.Uint16(pkt[8:10])
		payload = pkt[10:]
	case 0x04:
		if len(pkt) < 22 {
			return netip.Addr{}, "", 0, nil, errors.New("truncated IPv6 socks5 UDP")
		}
		ip = netip.AddrFrom16([16]byte(pkt[4:20]))
		port = binary.BigEndian.Uint16(pkt[20:22])
		payload = pkt[22:]
	case 0x03:
		n := int(pkt[4])
		if len(pkt) < 7+n {
			return netip.Addr{}, "", 0, nil, errors.New("truncated domain socks5 UDP")
		}
		host = string(pkt[5 : 5+n])
		port = binary.BigEndian.Uint16(pkt[5+n : 7+n])
		payload = pkt[7+n:]
	default:
		return netip.Addr{}, "", 0, nil, fmt.Errorf("unsupported socks5 UDP atyp %d", pkt[3])
	}
	return ip, host, port, payload, nil
}
