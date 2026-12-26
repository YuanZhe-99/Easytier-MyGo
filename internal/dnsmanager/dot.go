package dnsmanager

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"strconv"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// ErrExitNeedsIP reports that an exit backend requires a literal IP address
// rather than a hostname (e.g. EasyTier's Fusion SOCKS5 bridge); the
// forwarder resolves the hostname over TCP DNS through the same exit.
var ErrExitNeedsIP = errors.New("exit backend requires literal IP")

// exitBootstrapResolvers are public IPv4 resolvers reached over TCP DNS
// through an IP-only exit backend when bootstrapping a hostname-based DoH/DoT
// server on that exit (never touching local ISP DNS).
var exitBootstrapResolvers = []netip.AddrPort{
	netip.MustParseAddrPort("1.1.1.1:53"),
	netip.MustParseAddrPort("8.8.8.8:53"),
}

type bootKey struct {
	host  string
	route string
}

type bootEntry struct {
	ip      netip.Addr
	expires time.Time
}

// tlsClientConfig builds a TLS 1.2+ config for serverName with session ticket
// caching (reusing f.TLSConfig as a template in tests).
func (f *Forwarder) tlsClientConfig(serverName string) *tls.Config {
	var cfg *tls.Config
	if f.TLSConfig != nil {
		cfg = f.TLSConfig.Clone()
	} else {
		cfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if cfg.MinVersion < tls.VersionTLS12 {
		cfg.MinVersion = tls.VersionTLS12
	}
	if serverName != "" {
		cfg.ServerName = serverName
	}
	if cfg.ClientSessionCache == nil {
		cfg.ClientSessionCache = f.sessionCache()
	}
	return cfg
}

func (f *Forwarder) sessionCache() tls.ClientSessionCache {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tlsCache == nil {
		f.tlsCache = tls.NewLRUClientSessionCache(64)
	}
	return f.tlsCache
}

// resolveBootstrapIP resolves a hostname-based DoH/DoT server's IP without
// ever calling the OS resolver (preventing recursion when Handle all DNS is on).
// Inputs: host is a domain name; routeKey namespaces the cache ("direct" or
// "exit:<net>:<node>"); bootstrap is an optional user-supplied IP override;
// exitDial, when non-nil, resolves over TCP DNS through that exit backend;
// otherwise direct system upstreams are queried via directDial.
func (f *Forwarder) resolveBootstrapIP(ctx context.Context, host, routeKey string, bootstrap netip.Addr, exitDial DialFunc) (netip.Addr, error) {
	if bootstrap.IsValid() {
		return bootstrap.Unmap(), nil
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap(), nil
	}
	key := bootKey{host: Canonical(host), route: routeKey}
	if protectedZone(key.host) != "" || InZone(key.host, Zone) {
		return netip.Addr{}, errors.New("local DNS endpoint requires a bootstrap IP")
	}
	now := timeNow()
	f.mu.Lock()
	generation := f.generation
	if e, ok := f.bootCache[key]; ok && now.Before(e.expires) {
		f.mu.Unlock()
		return e.ip, nil
	}
	f.mu.Unlock()

	qname, err := dnsmessage.NewName(Canonical(host) + ".")
	if err != nil {
		return netip.Addr{}, fmt.Errorf("bootstrap %q: %w", host, err)
	}
	var servers []netip.AddrPort
	var dial DialFunc
	tcpOnly := false
	if exitDial != nil {
		servers = exitBootstrapResolvers
		dial = exitDial
		tcpOnly = true
	} else {
		if f.BootstrapUpstreams != nil {
			servers = f.BootstrapUpstreams()
		}
		if len(servers) == 0 {
			return netip.Addr{}, fmt.Errorf("no system DNS server available to resolve %s (set a bootstrap IP)", host)
		}
		dial = f.directDialFn()
	}

	bctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	qtypes := []dnsmessage.Type{dnsmessage.TypeA}
	if !tcpOnly {
		qtypes = append(qtypes, dnsmessage.TypeAAAA)
	}
	var lastErr error
	for _, qt := range qtypes {
		q := dnsmessage.Message{
			Header:    dnsmessage.Header{ID: uint16(rand.Uint32()), RecursionDesired: true},
			Questions: []dnsmessage.Question{{Name: qname, Type: qt, Class: dnsmessage.ClassINET}},
		}
		ip, ttl, err := f.raceBootstrap(bctx, servers, dial, tcpOnly, q)
		if err == nil {
			ttl = max(30*time.Second, min(ttl, maxCacheTTL))
			f.mu.Lock()
			if generation != f.generation || ctx.Err() != nil {
				f.mu.Unlock()
				return ip, nil
			}
			if f.bootCache == nil {
				f.bootCache = map[bootKey]bootEntry{}
			}
			f.bootCache[key] = bootEntry{ip: ip, expires: timeNow().Add(ttl)}
			f.mu.Unlock()
			return ip, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return netip.Addr{}, fmt.Errorf("bootstrap %s: %w", host, lastErr)
	}
	return netip.Addr{}, fmt.Errorf("bootstrap %s: no address found", host)
}

// raceBootstrap queries bootstrap DNS servers in order with a stagger window
// so a single unresponsive or packet-dropping server does not burn the whole
// bootstrap timeout before trying the remaining servers.
func (f *Forwarder) raceBootstrap(ctx context.Context, servers []netip.AddrPort, dial DialFunc, tcpOnly bool, q dnsmessage.Message) (netip.Addr, time.Duration, error) {
	if len(servers) == 0 {
		return netip.Addr{}, 0, errNoUpstream
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type bootReply struct {
		ip  netip.Addr
		ttl time.Duration
		ok  bool
		err error
	}
	results := make(chan bootReply, len(servers))
	next, pending := 0, 0
	start := func() {
		srv := servers[next]
		next++
		pending++
		go func() {
			var m dnsmessage.Message
			var err error
			if tcpOnly {
				m, err = f.askTCPWith(ctx, dial, srv, q)
			} else {
				m, err = f.askWith(ctx, dial, srv, q)
			}
			if err != nil {
				results <- bootReply{err: err}
				return
			}
			ip, ttl, ok := firstAnswerIP(m)
			results <- bootReply{ip: ip, ttl: ttl, ok: ok}
		}()
	}
	start()
	timer := time.NewTimer(stagger)
	defer timer.Stop()
	var lastErr error
	for pending > 0 {
		select {
		case r := <-results:
			pending--
			if r.ok {
				return r.ip, r.ttl, nil
			}
			if r.err != nil {
				lastErr = r.err
			}
			if next < len(servers) {
				start()
				timer.Reset(stagger)
			}
		case <-timer.C:
			if next < len(servers) {
				start()
				timer.Reset(stagger)
			}
		case <-ctx.Done():
			return netip.Addr{}, 0, ctx.Err()
		}
	}
	if lastErr != nil {
		return netip.Addr{}, 0, lastErr
	}
	return netip.Addr{}, 0, errors.New("no address found")
}

func firstAnswerIP(m dnsmessage.Message) (netip.Addr, time.Duration, bool) {
	if m.Header.RCode != dnsmessage.RCodeSuccess {
		return netip.Addr{}, 0, false
	}
	for _, rr := range m.Answers {
		if ip, ok := addrOf(rr); ok {
			return ip.Unmap(), time.Duration(rr.Header.TTL) * time.Second, true
		}
	}
	return netip.Addr{}, 0, false
}

// askDoT sends one DNS query over DNS-over-TLS (RFC 7858, 2-byte length
// prefix) using dial to open the TCP connection to dialAddr and verifying the
// server certificate against serverName.
func (f *Forwarder) askDoT(ctx context.Context, dial DialFunc, serverName, dialAddr string, q dnsmessage.Message) (dnsmessage.Message, error) {
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	q.Header.ID = uint16(rand.Uint32())
	q.Header.RecursionDesired = true
	q.Header.Response = false
	packed, err := q.Pack()
	if err != nil {
		return dnsmessage.Message{}, err
	}

	rawConn, err := dial(ctx, "tcp", dialAddr)
	if err != nil {
		return dnsmessage.Message{}, err
	}
	tlsConn := tls.Client(rawConn, f.tlsClientConfig(serverName))
	defer tlsConn.Close()
	stop := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = tlsConn.SetDeadline(dl)
	}
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return dnsmessage.Message{}, err
	}
	frame := make([]byte, 2+len(packed))
	binary.BigEndian.PutUint16(frame, uint16(len(packed)))
	copy(frame[2:], packed)
	if _, err := tlsConn.Write(frame); err != nil {
		return dnsmessage.Message{}, err
	}
	f.sent(ctx)
	var lenBuf [2]byte
	if _, err := io.ReadFull(tlsConn, lenBuf[:]); err != nil {
		return dnsmessage.Message{}, err
	}
	body := make([]byte, binary.BigEndian.Uint16(lenBuf[:]))
	if _, err := io.ReadFull(tlsConn, body); err != nil {
		return dnsmessage.Message{}, err
	}
	return matchReply(body, q)
}

func joinHostPort(host string, port uint16) string {
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}
