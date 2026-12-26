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

	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/MyGo-Network/netaddr"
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
	scope *BackendRef
	// CurrentBackend supplies live independent-mode ownership without an OS route lookup.
	CurrentBackend func() *BackendRef
	Mux            *Mux
	Resolve        ResolverFunc
	// DNSGeneration changes when cached positive or negative name evidence expires early.
	DNSGeneration func() uint64
	DirectDial    DialFunc
	// DialTCP optionally overrides overlay TCP dialing (used on Android
	// UserspaceStack where backends are L3 PacketLinks rather than SOCKS5 servers).
	DialTCP func(ctx context.Context, addr netip.AddrPort) (net.Conn, error)
	// OpenUDP optionally overrides overlay UDP socket creation (used on Android
	// UserspaceStack for portless stream-framed SOCKS5 UDP ASSOCIATE).
	OpenUDP func(v6 bool) (net.PacketConn, error)
	Logf    func(string, ...any)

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

// ServeSOCKS5Stream serves a single pre-accepted or hijacked stream as an RFC
// 1928 SOCKS5 channel (used by bridge.proxy.socks5 over desktop bridge.sock and
// Android Binder Os.socketpair FDs without opening any localhost TCP/UDP ports).
// Inputs: ctx bounds the session; conn is the raw SOCKS5 stream; streamUDPOnly
// replies BND=0.0.0.0:0 to UDP ASSOCIATE and relays uint16-be length-prefixed
// RFC 1928 UDP frames directly over conn.
// Side effects: closes conn before returning.
func (p *Proxy) ServeSOCKS5Stream(ctx context.Context, conn net.Conn, streamUDPOnly bool) {
	defer conn.Close()
	if ctx == nil {
		ctx = p.baseCtx()
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	p.handleSOCKS5With(ctx, conn, bufio.NewReader(conn), streamUDPOnly)
}

func (p *Proxy) serveConn(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	if first[0] == 0x05 {
		p.handleSOCKS5With(p.baseCtx(), conn, br, false)
		return
	}
	p.handleHTTP(conn, br)
}

func (p *Proxy) handleSOCKS5With(ctx context.Context, conn net.Conn, br *bufio.Reader, streamUDPOnly bool) {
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
		dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		upstream, err := p.dialTarget(dctx, "tcp", host, port)
		cancel()
		if err != nil {
			writeSOCKS5Reply(conn, socks5ErrCode(err), netip.AddrPort{})
			return
		}
		defer upstream.Close()
		writeSOCKS5Reply(conn, 0x00, localAddrPort(upstream.LocalAddr()))
		splice(conn, br, upstream)

	case 0x03: // UDP ASSOCIATE
		if p.scope != nil && (!p.scopeUDP() || !streamUDPOnly) {
			writeSOCKS5Reply(conn, 0x07, netip.AddrPort{})
			return
		}
		if streamUDPOnly {
			p.handleSOCKS5StreamUDP(ctx, conn, br)
			return
		}
		p.handleSOCKS5UDP(conn)

	default:
		writeSOCKS5Reply(conn, 0x07, netip.AddrPort{})
	}
}

// handleSOCKS5StreamUDP serves portless in-band UDP ASSOCIATE over a hijacked
// Unix socket / Android Os.socketpair stream: replies BND=0.0.0.0:0 and relays
// uint16 big-endian length-prefixed RFC 1928 UDP frames with zero localhost ports.
func (p *Proxy) handleSOCKS5StreamUDP(ctx context.Context, conn net.Conn, br *bufio.Reader) {
	writeSOCKS5Reply(conn, 0x00, netip.AddrPort{})

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var writeMu sync.Mutex
	writeFrame := func(frame []byte) error {
		if len(frame) == 0 || len(frame) > 65535 {
			return nil
		}
		var lenBuf [2]byte
		binary.BigEndian.PutUint16(lenBuf[:], uint16(len(frame)))
		writeMu.Lock()
		defer writeMu.Unlock()
		if _, err := conn.Write(lenBuf[:]); err != nil {
			return err
		}
		_, err := conn.Write(frame)
		return err
	}

	type udpSession struct {
		socks  *SOCKS5UDPConn
		packet net.PacketConn
		direct *net.UDPConn
	}
	var mu sync.Mutex
	sessions := map[string]*udpSession{}
	defer func() {
		cancel()
		mu.Lock()
		for _, s := range sessions {
			if s.socks != nil {
				_ = s.socks.Close()
			}
			if s.packet != nil {
				_ = s.packet.Close()
			}
			if s.direct != nil {
				_ = s.direct.Close()
			}
		}
		mu.Unlock()
	}()

	names := newAssociationCache(p)
	open := p.OpenUDP
	if p.scope != nil {
		open = nil
		if p.scope.Link != nil {
			open = p.openScopedUDP
		}
	}
	for {
		var lenBuf [2]byte
		if _, err := io.ReadFull(br, lenBuf[:]); err != nil {
			return
		}
		n := int(binary.BigEndian.Uint16(lenBuf[:]))
		if n == 0 {
			continue
		}
		raw := make([]byte, n)
		if _, err := io.ReadFull(br, raw); err != nil {
			return
		}
		dstIP, dstHost, dstPort, payload, err := parseSOCKS5UDPFrame(raw)
		if err != nil {
			continue
		}
		var hintNet string
		if !dstIP.IsValid() && dstHost != "" {
			dstIP, hintNet = names.lookup(sctx, dstHost)
		}
		if !dstIP.IsValid() || dstPort == 0 {
			continue
		}
		var cands []RouteTarget
		if p.scope != nil {
			target, ok := p.scopedTarget(dstIP, hintNet, true)
			if !ok {
				continue
			}
			cands = []RouteTarget{target}
		} else if p.Mux != nil {
			cands = p.Mux.Table().ResolveCandidates(dstIP, hintNet, true)
		}
		if hintNet != "" && p.Mux != nil && len(cands) == 0 {
			continue
		}
		// Route overlay targets through OpenUDP (Android UserspaceStack) when set.
		if open != nil && len(cands) > 0 {
			openPacket := open
			dialIP := dstIP
			key := "_stack4"
			if dstIP.Is6() {
				key = "_stack6"
			}
			selected := cands[0]
			if p.scope == nil && selected.Backend.Link != nil {
				if selected.Backend.ownsTarget(selected.DialIP) {
					bound := &Proxy{Mux: p.Mux, scope: selected.Backend}
					openPacket = bound.openScopedUDP
					dialIP = selected.DialIP
					key += "/" + strconv.FormatUint(selected.Backend.attachment, 10)
					if dialIP != dstIP {
						key += "/" + dstIP.String() + "/" + dialIP.String()
					}
				} else if hintNet != "" || selected.DialIP != dstIP {
					continue
				}
			}
			mu.Lock()
			sess := sessions[key]
			if sess == nil && len(sessions) < 128 {
				if pc, err := openPacket(dialIP.Is6()); err == nil {
					sess = &udpSession{packet: pc}
					sessions[key] = sess
					go func(pc net.PacketConn) {
						rbuf := make([]byte, 65535)
						for {
							k, from, err := pc.ReadFrom(rbuf)
							if err != nil {
								return
							}
							var fromAP netip.AddrPort
							if ua, ok := from.(*net.UDPAddr); ok {
								if ip, ok := netip.AddrFromSlice(ua.IP); ok {
									fromAP = netip.AddrPortFrom(ip.Unmap(), uint16(ua.Port))
								}
							}
							if !fromAP.IsValid() {
								continue
							}
							replyIP := fromAP.Addr()
							if replyIP == dialIP {
								replyIP = dstIP
							}
							if frame, err := encodeSOCKS5UDPHeader(replyIP, "", fromAP.Port(), rbuf[:k]); err == nil {
								if writeFrame(frame) != nil {
									return
								}
							}
						}
					}(pc)
				}
			}
			mu.Unlock()
			if sess != nil && sess.packet != nil {
				_, _ = sess.packet.WriteTo(payload, net.UDPAddrFromAddrPort(netip.AddrPortFrom(dialIP, dstPort)))
			}
			continue
		}
		if len(cands) > 0 {
			b, dialIP := cands[0].Backend, cands[0].DialIP
			if !supportsUDP(b) {
				continue
			}
			mu.Lock()
			sess := sessions[b.ID]
			mu.Unlock()
			if sess == nil && b.Spec.SOCKS5.IsValid() {
				sc, err := b.dialSOCKS5UDP(sctx, netip.AddrPort{})
				if err != nil {
					continue
				}
				if p.scope != nil && (!sc.relay.AddrPort().Addr().IsLoopback() || sc.relay.Port == 0) {
					_ = sc.Close()
					return
				}
				sc.strictRelay = p.scope != nil
				sess = &udpSession{socks: sc}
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
						if frame, err := encodeSOCKS5UDPHeader(repAddr, "", from.Port(), rbuf[:k]); err == nil {
							if writeFrame(frame) != nil {
								return
							}
						}
					}
				}(sc, dstIP, dialIP)
			}
			if sess != nil && sess.socks != nil {
				_, _ = sess.socks.WriteToAddr(payload, netip.AddrPortFrom(dialIP, dstPort))
			}
			continue
		}
		// Direct UDP fallback when no overlay route covers dstIP.
		mu.Lock()
		ds := sessions["_direct"]
		if ds == nil {
			if u, err := net.ListenUDP("udp", nil); err == nil {
				ds = &udpSession{direct: u}
				sessions["_direct"] = ds
				go func(u *net.UDPConn) {
					rbuf := make([]byte, 65535)
					for {
						k, from, err := u.ReadFromUDPAddrPort(rbuf)
						if err != nil {
							return
						}
						if frame, err := encodeSOCKS5UDPHeader(from.Addr().Unmap(), "", from.Port(), rbuf[:k]); err == nil {
							if writeFrame(frame) != nil {
								return
							}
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
	names := newAssociationCache(p)
	buf := make([]byte, 65535)
	for {
		n, src, err := relay.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if peerClient == nil {
			peerClient = src
		} else if peerClient.AddrPort() != src.AddrPort() {
			continue
		}
		dstIP, dstHost, dstPort, payload, err := parseSOCKS5UDPFrame(buf[:n])
		if err != nil {
			continue
		}
		var hintNet string
		if !dstIP.IsValid() && dstHost != "" {
			dstIP, hintNet = names.lookup(ctx, dstHost)
		}
		if !dstIP.IsValid() {
			continue
		}
		cands := p.Mux.Table().ResolveCandidates(dstIP, hintNet, true)
		if hintNet != "" && len(cands) == 0 {
			continue
		}
		if len(cands) > 0 {
			b, dialIP := cands[0].Backend, cands[0].DialIP
			if !supportsUDP(b) {
				continue
			}
			mu.Lock()
			sess := sessions[b.ID]
			mu.Unlock()
			if sess == nil && b.Spec.SOCKS5.IsValid() {
				sc, err := b.dialSOCKS5UDP(ctx, netip.AddrPort{})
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
func (p *Proxy) dialCandidates(ctx context.Context, network string, candidates []RouteTarget, port uint16, hinted bool) (net.Conn, error) {
	var lastErr error
	for i, cand := range candidates {
		attemptCtx := ctx
		var cancel context.CancelFunc
		if len(candidates) > 1 && i < len(candidates)-1 {
			attemptCtx, cancel = context.WithTimeout(ctx, 1500*time.Millisecond)
		}
		var c net.Conn
		var err error
		if p.DialTCP != nil && (network == "tcp" || network == "tcp4" || network == "tcp6") {
			dst := netip.AddrPortFrom(cand.DialIP, port)
			switch {
			case cand.Backend.Link != nil && cand.Backend.ownsTarget(cand.DialIP):
				bound := &Proxy{Mux: p.Mux, scope: cand.Backend}
				c, err = bound.dialScopedTCP(attemptCtx, dst)
			case hinted || len(candidates) > 1:
				err = ErrNoRoute
			default:
				c, err = p.DialTCP(attemptCtx, dst)
			}
		} else {
			c, err = DialBackend(attemptCtx, cand.Backend, network, cand.DialIP.String(), port)
		}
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

func (p *Proxy) directDial(ctx context.Context, network, addr string) (net.Conn, error) {
	if p.DirectDial != nil {
		return p.DirectDial(ctx, network, addr)
	}
	var d net.Dialer
	d.Timeout = 15 * time.Second
	return d.DialContext(ctx, network, addr)
}

// dialTarget resolves host (via MyGo DNS with network-hint disambiguation when
// applicable) and connects through the winning Fusion backend, exit node, or
// direct underlay.
func (p *Proxy) dialTarget(ctx context.Context, network, host string, port uint16) (net.Conn, error) {
	if p.scope != nil {
		return p.dialScoped(ctx, network, host, port)
	}
	var tbl *RouteTable
	if p.Mux != nil {
		tbl = p.Mux.Table()
	}

	dialOverlay := func(ip netip.Addr, netID string) (net.Conn, error) {
		if netaddr.IsFakeIP(ip.AsSlice()) || netaddr.IsEasyTierSentinelIP(ip.AsSlice()) {
			return nil, ErrNoRoute
		}
		cands := tbl.ResolveCandidates(ip, netID, false)
		if len(cands) == 0 {
			if netID != "" && tbl != nil {
				return nil, ErrNoRoute
			}
			return p.directDial(ctx, network, net.JoinHostPort(ip.String(), strconv.Itoa(int(port))))
		}
		return p.dialCandidates(ctx, network, cands, port, netID != "")
	}

	// Case 1: literal IP address.
	if ip, err := netip.ParseAddr(host); err == nil {
		return dialOverlay(ip.Unmap(), "")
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
				c, err := dialOverlay(ip.Unmap(), netID)
				if err == nil {
					return c, nil
				}
				lastErr = err
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, ErrNoRoute
		}
	}

	if dnsmanager.BlocksFallback(host) {
		return nil, ErrNoRoute
	}
	// Case 3: external internet domain - if an exit node is active, forward the
	// raw domain through the exit backend's SOCKS5 proxy (or resolve + DialTCP
	// on Android UserspaceStack) so there is zero DNS leak.
	if tbl != nil && tbl.exit != nil {
		if p.DialTCP != nil && (network == "tcp" || network == "tcp4" || network == "tcp6") {
			ips, err := netaddr.LookupSystemIP(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ip := range ips {
				if addr, ok := netip.AddrFromSlice(ip); ok && !netaddr.IsInvalidProxyOrReservedIP(ip) {
					return p.DialTCP(ctx, netip.AddrPortFrom(addr.Unmap(), port))
				}
			}
			return nil, ErrNoRoute
		}
		return DialBackend(ctx, tbl.exit, network, host, port)
	}
	return p.directDial(ctx, network, net.JoinHostPort(host, strconv.Itoa(int(port))))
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
