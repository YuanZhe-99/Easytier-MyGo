package netmux

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Proxy is EasyTier-MyGo's unified Desktop No-Privileges Fusion ingress:
// a single loopback listener that auto-detects SOCKS5 (TCP CONNECT and UDP
// ASSOCIATE) and HTTP/HTTPS CONNECT on the same port with zero gVisor overhead.
//
// Routing consults MyGo DNS first (preserving DNS network hints so network-scoped
// domains like nas.office.mygo.internal reach shadowed IPs unambiguously),
// then netmux's lock-free RouteTable (Same Computer weighted spread -> Tier-1
// exact peers -> Tier-2 priority CIDRs -> Tier-3 exit node), falling back to
// direct underlay connections when no exit node is active.
type Proxy struct {
	Mux        *Mux
	Resolve    ResolverFunc
	DirectDial DialFunc
	Logf       func(string, ...any)

	mu     sync.Mutex
	ln     net.Listener
	addr   string
	closed bool
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// Start listens on addr (must be loopback, e.g. 127.0.0.1:10808) and begins
// accepting connections in the background.
// Returns: the actual bound host:port string, or any bind error.
func (p *Proxy) Start(addr string) (string, error) {
	if addr == "" {
		addr = DefaultProxyAddr
	}
	if p.Logf == nil {
		p.Logf = func(string, ...any) {}
	}
	if p.DirectDial == nil {
		var d net.Dialer
		d.Timeout = 15 * time.Second
		p.DirectDial = d.DialContext
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	p.ln = ln
	p.addr = ln.Addr().String()
	p.closed = false
	p.ctx, p.cancel = context.WithCancel(context.Background())
	p.mu.Unlock()

	p.wg.Add(1)
	go p.acceptLoop(ln)
	return ln.Addr().String(), nil
}

// Addr returns the listener's bound address ("" when stopped).
func (p *Proxy) Addr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.addr
}

// Close stops accepting new connections and waits briefly for the accept loop.
func (p *Proxy) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	ln := p.ln
	cancel := p.cancel
	p.ln = nil
	p.addr = ""
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var err error
	if ln != nil {
		err = ln.Close()
	}
	p.wg.Wait()
	return err
}

func (p *Proxy) acceptLoop(ln net.Listener) {
	defer p.wg.Done()
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go p.serveConn(c)
	}
}

func (p *Proxy) serveConn(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	if first[0] == 0x05 {
		p.handleSOCKS5(conn, br)
		return
	}
	p.handleHTTP(conn, br)
}

func (p *Proxy) handleSOCKS5(conn net.Conn, br *bufio.Reader) {
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(br, methods); err != nil {
		return
	}
	// Accept NO AUTH (0x00).
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return
	}

	var req [4]byte
	if _, err := io.ReadFull(br, req[:]); err != nil || req[0] != 0x05 {
		return
	}
	cmd, atyp := req[1], req[3]
	var host string
	switch atyp {
	case 0x01:
		var a [4]byte
		if _, err := io.ReadFull(br, a[:]); err != nil {
			return
		}
		host = netip.AddrFrom4(a).String()
	case 0x04:
		var a [16]byte
		if _, err := io.ReadFull(br, a[:]); err != nil {
			return
		}
		host = netip.AddrFrom16(a).String()
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(br, l[:]); err != nil {
			return
		}
		dom := make([]byte, int(l[0]))
		if _, err := io.ReadFull(br, dom); err != nil {
			return
		}
		host = string(dom)
	default:
		writeSOCKS5Reply(conn, 0x08, netip.AddrPort{})
		return
	}
	var pbuf [2]byte
	if _, err := io.ReadFull(br, pbuf[:]); err != nil {
		return
	}
	port := binary.BigEndian.Uint16(pbuf[:])
	_ = conn.SetReadDeadline(time.Time{})

	switch cmd {
	case 0x01: // CONNECT
		ctx, cancel := context.WithTimeout(p.baseCtx(), 20*time.Second)
		upstream, err := p.dialTarget(ctx, "tcp", host, port)
		cancel()
		if err != nil {
			writeSOCKS5Reply(conn, socks5ErrCode(err), netip.AddrPort{})
			return
		}
		defer upstream.Close()
		writeSOCKS5Reply(conn, 0x00, localAddrPort(upstream.LocalAddr()))
		splice(conn, br, upstream)

	case 0x03: // UDP ASSOCIATE
		p.handleSOCKS5UDP(conn)

	default:
		writeSOCKS5Reply(conn, 0x07, netip.AddrPort{})
	}
}

func (p *Proxy) handleSOCKS5UDP(ctrl net.Conn) {
	clientIP := netip.AddrFrom4([4]byte{127, 0, 0, 1})
	if ta, ok := ctrl.LocalAddr().(*net.TCPAddr); ok {
		if a, ok := netip.AddrFromSlice(ta.IP); ok {
			clientIP = a.Unmap()
		}
	}
	laddr := net.UDPAddrFromAddrPort(netip.AddrPortFrom(clientIP, 0))
	relay, err := net.ListenUDP("udp", laddr)
	if err != nil {
		writeSOCKS5Reply(ctrl, 0x01, netip.AddrPort{})
		return
	}
	defer relay.Close()
	bnd := relay.LocalAddr().(*net.UDPAddr).AddrPort()
	writeSOCKS5Reply(ctrl, 0x00, bnd)

	ctx, cancel := context.WithCancel(p.baseCtx())
	defer cancel()
	go func() {
		var b [1]byte
		_, _ = ctrl.Read(b[:])
		cancel()
		_ = relay.Close()
	}()

	type udpSession struct {
		backendID string
		socks     *SOCKS5UDPConn
		direct    *net.UDPConn
	}
	var mu sync.Mutex
	sessions := map[string]*udpSession{}
	defer func() {
		mu.Lock()
		for _, s := range sessions {
			if s.socks != nil {
				_ = s.socks.Close()
			}
			if s.direct != nil {
				_ = s.direct.Close()
			}
		}
		mu.Unlock()
	}()

	var peerClient *net.UDPAddr
	buf := make([]byte, 65535)
	for {
		n, src, err := relay.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if peerClient == nil {
			peerClient = src
		}
		dstIP, dstHost, dstPort, payload, err := parseSOCKS5UDPFrame(buf[:n])
		if err != nil {
			continue
		}
		var hintNet string
		if !dstIP.IsValid() && dstHost != "" {
			if p.Resolve != nil {
				addrs, nid, handled := p.Resolve(ctx, dstHost)
				if handled {
					if len(addrs) == 0 {
						continue
					}
					dstIP, hintNet = addrs[0], nid
				}
			}
			if !dstIP.IsValid() {
				if ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", dstHost); err == nil && len(ips) > 0 {
					dstIP = ips[0].Unmap()
				}
			}
		}
		if !dstIP.IsValid() {
			continue
		}
		cands := p.Mux.Table().ResolveCandidates(dstIP, hintNet, true)
		if len(cands) > 0 {
			b, dialIP := cands[0].Backend, cands[0].DialIP
			if !supportsUDP(b) {
				continue
			}
			mu.Lock()
			sess := sessions[b.ID]
			mu.Unlock()
			if sess == nil && b.Spec.SOCKS5.IsValid() {
				sc, err := DialSOCKS5UDP(ctx, b.Spec.SOCKS5, netip.AddrPort{})
				if err != nil {
					continue
				}
				sess = &udpSession{backendID: b.ID, socks: sc}
				mu.Lock()
				sessions[b.ID] = sess
				mu.Unlock()
				go func(sc *SOCKS5UDPConn, origDst, mappedDst netip.Addr) {
					rbuf := make([]byte, 65535)
					for {
						k, from, err := sc.ReadFromAddr(rbuf)
						if err != nil {
							return
						}
						repAddr := from.Addr()
						if repAddr == mappedDst && origDst.IsValid() {
							repAddr = origDst
						}
						frame, err := encodeSOCKS5UDPHeader(repAddr, "", from.Port(), rbuf[:k])
						if err == nil && peerClient != nil {
							_, _ = relay.WriteToUDP(frame, peerClient)
						}
					}
				}(sc, dstIP, dialIP)
			}
			if sess != nil && sess.socks != nil {
				_, _ = sess.socks.WriteToAddr(payload, netip.AddrPortFrom(dialIP, dstPort))
			}
			continue
		}
		// Direct UDP fallback when no exit node is active.
		mu.Lock()
		ds := sessions["_direct"]
		if ds == nil {
			if u, err := net.ListenUDP("udp", nil); err == nil {
				ds = &udpSession{backendID: "_direct", direct: u}
				sessions["_direct"] = ds
				go func(u *net.UDPConn) {
					rbuf := make([]byte, 65535)
					for {
						k, from, err := u.ReadFromUDPAddrPort(rbuf)
						if err != nil {
							return
						}
						frame, err := encodeSOCKS5UDPHeader(from.Addr().Unmap(), "", from.Port(), rbuf[:k])
						if err == nil && peerClient != nil {
							_, _ = relay.WriteToUDP(frame, peerClient)
						}
					}
				}(u)
			}
		}
		mu.Unlock()
		if ds != nil && ds.direct != nil {
			_, _ = ds.direct.WriteToUDPAddrPort(payload, netip.AddrPortFrom(dstIP, dstPort))
		}
	}
}

func (p *Proxy) handleHTTP(conn net.Conn, br *bufio.Reader) {
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	if strings.EqualFold(req.Method, http.MethodConnect) {
		host, portStr, err := net.SplitHostPort(req.Host)
		if err != nil {
			host, portStr = req.Host, "443"
		}
		port, err := strconv.ParseUint(portStr, 10, 16)
		if err != nil {
			_, _ = io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\n\r\n")
			return
		}
		ctx, cancel := context.WithTimeout(p.baseCtx(), 20*time.Second)
		upstream, err := p.dialTarget(ctx, "tcp", host, uint16(port))
		cancel()
		if err != nil {
			_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
			return
		}
		defer upstream.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		splice(conn, br, upstream)
		return
	}

	// Plain HTTP proxy request (e.g. GET http://nas.home.mygo.internal/status).
	targetHost := req.URL.Host
	if targetHost == "" {
		targetHost = req.Host
	}
	host, portStr, err := net.SplitHostPort(targetHost)
	if err != nil {
		host, portStr = targetHost, "80"
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		_, _ = io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\n\r\n")
		return
	}
	ctx, cancel := context.WithTimeout(p.baseCtx(), 20*time.Second)
	upstream, err := p.dialTarget(ctx, "tcp", host, uint16(port))
	cancel()
	if err != nil {
		_, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer upstream.Close()
	req.RequestURI = ""
	req.URL.Scheme = ""
	req.URL.Host = ""
	req.Header.Del("Proxy-Connection")
	req.Header.Del("Proxy-Authenticate")
	req.Header.Del("Proxy-Authorization")
	if err := req.Write(upstream); err != nil {
		return
	}
	splice(conn, br, upstream)
}

// dialCandidates tries each ordered RouteTarget until one succeeds so Same
// Computer connections automatically fail over when the primary path errors.
func (p *Proxy) dialCandidates(ctx context.Context, network string, candidates []RouteTarget, port uint16) (net.Conn, error) {
	var lastErr error
	for i, cand := range candidates {
		attemptCtx := ctx
		var cancel context.CancelFunc
		if len(candidates) > 1 && i < len(candidates)-1 {
			attemptCtx, cancel = context.WithTimeout(ctx, 5*time.Second)
		}
		c, err := DialBackend(attemptCtx, cand.Backend, network, cand.DialIP.String(), port)
		if cancel != nil {
			cancel()
		}
		if err == nil {
			return c, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrNoRoute
}

// dialTarget resolves host (via MyGo DNS with network-hint disambiguation when
// applicable) and connects through the winning Fusion backend, exit node, or
// direct underlay.
func (p *Proxy) dialTarget(ctx context.Context, network, host string, port uint16) (net.Conn, error) {
	tbl := p.Mux.Table()

	// Case 1: literal IP address.
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if cands := tbl.ResolveCandidates(ip, "", false); len(cands) > 0 {
			return p.dialCandidates(ctx, network, cands, port)
		}
		return p.DirectDial(ctx, network, net.JoinHostPort(ip.String(), strconv.Itoa(int(port))))
	}

	// Case 2: domain name — consult MyGo DNS first to get owning network hint
	// and ensure private names never leak to OS DNS or upstream.
	if p.Resolve != nil {
		addrs, netID, handled := p.Resolve(ctx, host)
		if handled {
			if len(addrs) == 0 {
				return nil, fmt.Errorf("domain %q not found in MyGo DNS", host)
			}
			var lastErr error
			for _, ip := range addrs {
				ip = ip.Unmap()
				if cands := tbl.ResolveCandidates(ip, netID, false); len(cands) > 0 {
					c, err := p.dialCandidates(ctx, network, cands, port)
					if err == nil {
						return c, nil
					}
					lastErr = err
				} else {
					c, err := p.DirectDial(ctx, network, net.JoinHostPort(ip.String(), strconv.Itoa(int(port))))
					if err == nil {
						return c, nil
					}
					lastErr = err
				}
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, ErrNoRoute
		}
	}

	// Case 3: external internet domain — if an exit node is active, forward the
	// raw domain through the exit backend's SOCKS5 proxy so there is zero DNS leak.
	if tbl != nil && tbl.exit != nil {
		return DialBackend(ctx, tbl.exit, network, host, port)
	}
	return p.DirectDial(ctx, network, net.JoinHostPort(host, strconv.Itoa(int(port))))
}

func (p *Proxy) baseCtx() context.Context {
	p.mu.Lock()
	ctx := p.ctx
	p.mu.Unlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func writeSOCKS5Reply(w io.Writer, rep byte, bnd netip.AddrPort) {
	if !bnd.IsValid() || !bnd.Addr().IsValid() {
		_, _ = w.Write([]byte{0x05, rep, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	ip := bnd.Addr().Unmap()
	if ip.Is4() {
		a4 := ip.As4()
		var out [10]byte
		out[0], out[1], out[3] = 0x05, rep, 0x01
		copy(out[4:8], a4[:])
		binary.BigEndian.PutUint16(out[8:10], bnd.Port())
		_, _ = w.Write(out[:])
		return
	}
	a16 := ip.As16()
	var out [22]byte
	out[0], out[1], out[3] = 0x05, rep, 0x04
	copy(out[4:20], a16[:])
	binary.BigEndian.PutUint16(out[20:22], bnd.Port())
	_, _ = w.Write(out[:])
}

func socks5ErrCode(err error) byte {
	if errors.Is(err, ErrNoRoute) {
		return 0x03 // Network unreachable
	}
	if errors.Is(err, ErrUDPNotSupported) {
		return 0x07 // Command not supported
	}
	return 0x05 // Connection refused / general failure
}

func localAddrPort(addr net.Addr) netip.AddrPort {
	if ta, ok := addr.(*net.TCPAddr); ok {
		if a, ok := netip.AddrFromSlice(ta.IP); ok {
			return netip.AddrPortFrom(a.Unmap(), uint16(ta.Port))
		}
	}
	return netip.AddrPort{}
}

// splice copies bidirectionally between client (with buffered reader br) and
// upstream with bounded post-FIN half-close drain.
func splice(client net.Conn, br *bufio.Reader, upstream net.Conn) {
	relayTCP(br, client, upstream)
}
