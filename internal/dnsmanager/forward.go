package dnsmanager

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Forwarder sends queries to upstream servers over UDP (TCP when the
// answer is truncated) and caches the answers. Safe for concurrent use.
type Forwarder struct {
	// Timeout bounds one server's attempt (default 2 s).
	Timeout time.Duration
	// MaxEntries bounds the cache (default 2048).
	MaxEntries int
	// Dial opens connections (tests); nil uses net.Dialer.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// HTTP is the DNS-over-HTTPS client (tests); nil uses one without
	// proxies.
	HTTP *http.Client

	mu    sync.Mutex
	cache map[cacheKey]cacheEntry
}

type cacheKey struct {
	name string
	typ  dnsmessage.Type
	srv  string
}

type cacheEntry struct {
	msg     dnsmessage.Message
	from    netip.AddrPort
	stored  time.Time
	expires time.Time
}

// maxCacheTTL and maxNegativeTTL bound how long answers are kept.
const (
	maxCacheTTL    = 300 * time.Second
	maxNegativeTTL = 60 * time.Second
)

// Exchange asks servers in order until one answers.
// Returns: the answer (from the cache when fresh, TTLs reduced by its age)
// and the server that gave it.
func (f *Forwarder) Exchange(ctx context.Context, servers []netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, netip.AddrPort, error) {
	if len(q.Questions) != 1 {
		return dnsmessage.Message{}, netip.AddrPort{}, errors.New("one question per query")
	}
	key := cacheKey{name: strings.ToLower(q.Questions[0].Name.String()), typ: q.Questions[0].Type, srv: fmt.Sprint(servers)}
	if m, from, ok := f.cached(key); ok {
		return m, from, nil
	}
	m, s, err := f.race(ctx, servers, q)
	if err != nil {
		return dnsmessage.Message{}, netip.AddrPort{}, err
	}
	f.store(key, m, s)
	return m, s, nil
}

// stagger is how long the forwarder waits for a server before it also
// asks the next one.
const stagger = 300 * time.Millisecond

type answerFrom struct {
	m   dnsmessage.Message
	s   netip.AddrPort
	err error
}

// race asks the servers in order, starting the next one when the previous
// has not answered within stagger (or failed), and returns the first
// answer. A dead first server therefore costs a fraction of a second.
func (f *Forwarder) race(ctx context.Context, servers []netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, netip.AddrPort, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan answerFrom, len(servers))
	next, pending := 0, 0
	start := func() {
		s := servers[next]
		next++
		pending++
		go func() {
			m, err := f.ask(ctx, s, q)
			results <- answerFrom{m, s, err}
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
			if r.err == nil {
				return r.m, r.s, nil
			}
			lastErr = r.err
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
			return dnsmessage.Message{}, netip.AddrPort{}, ctx.Err()
		}
	}
	if lastErr == nil {
		lastErr = errNoUpstream
	}
	return dnsmessage.Message{}, netip.AddrPort{}, lastErr
}

// Flush empties the cache.
func (f *Forwarder) Flush() {
	f.mu.Lock()
	f.cache = nil
	f.mu.Unlock()
}

func (f *Forwarder) cached(k cacheKey) (dnsmessage.Message, netip.AddrPort, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.cache[k]
	if !ok {
		return dnsmessage.Message{}, netip.AddrPort{}, false
	}
	now := timeNow()
	if !now.Before(e.expires) {
		delete(f.cache, k)
		return dnsmessage.Message{}, netip.AddrPort{}, false
	}
	age := uint32(now.Sub(e.stored) / time.Second)
	m := e.msg
	m.Answers = ageRRs(m.Answers, age)
	m.Authorities = ageRRs(m.Authorities, age)
	m.Additionals = ageRRs(m.Additionals, age)
	return m, e.from, true
}

func ageRRs(rrs []dnsmessage.Resource, age uint32) []dnsmessage.Resource {
	out := make([]dnsmessage.Resource, len(rrs))
	for i, r := range rrs {
		if r.Header.Type != dnsmessage.TypeOPT {
			if r.Header.TTL > age {
				r.Header.TTL -= age
			} else {
				r.Header.TTL = 0
			}
		}
		out[i] = r
	}
	return out
}

// store caches an answer for its lowest TTL (successes, up to 5 minutes)
// or its SOA minimum (no such name / no data, up to a minute). Failures
// and truncated answers are not cached.
func (f *Forwarder) store(k cacheKey, m dnsmessage.Message, from netip.AddrPort) {
	var ttl time.Duration
	switch {
	case m.Header.Truncated:
		return
	case m.Header.RCode == dnsmessage.RCodeSuccess && len(m.Answers) > 0:
		ttl = maxCacheTTL
		for _, a := range m.Answers {
			ttl = min(ttl, time.Duration(a.Header.TTL)*time.Second)
		}
	case m.Header.RCode == dnsmessage.RCodeSuccess || m.Header.RCode == dnsmessage.RCodeNameError:
		ttl = 0
		for _, a := range m.Authorities {
			if s, ok := a.Body.(*dnsmessage.SOAResource); ok {
				ttl = min(time.Duration(min(a.Header.TTL, s.MinTTL))*time.Second, maxNegativeTTL)
			}
		}
	default:
		return
	}
	if ttl <= 0 {
		return
	}
	max := f.MaxEntries
	if max <= 0 {
		max = 2048
	}
	now := timeNow()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cache == nil {
		f.cache = map[cacheKey]cacheEntry{}
	}
	if len(f.cache) >= max {
		for key, e := range f.cache {
			if !now.Before(e.expires) {
				delete(f.cache, key)
			}
		}
		for key := range f.cache {
			if len(f.cache) < max {
				break
			}
			delete(f.cache, key)
		}
	}
	f.cache[k] = cacheEntry{msg: m, from: from, stored: now, expires: now.Add(ttl)}
}

// ask sends one query to one server, retrying over TCP when truncated.
func (f *Forwarder) ask(ctx context.Context, s netip.AddrPort, q dnsmessage.Message) (dnsmessage.Message, error) {
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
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
	m, err := f.roundTrip(ctx, "udp", s, packed, q)
	if err == nil && m.Header.Truncated {
		m, err = f.roundTrip(ctx, "tcp", s, packed, q)
	}
	return m, err
}

func (f *Forwarder) roundTrip(ctx context.Context, network string, s netip.AddrPort, packed []byte, q dnsmessage.Message) (dnsmessage.Message, error) {
	dial := f.Dial
	if dial == nil {
		var d net.Dialer
		dial = d.DialContext
	}
	conn, err := dial(ctx, network, s.String())
	if err != nil {
		return dnsmessage.Message{}, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if network == "tcp" {
		buf := make([]byte, 2+len(packed))
		binary.BigEndian.PutUint16(buf, uint16(len(packed)))
		copy(buf[2:], packed)
		if _, err := conn.Write(buf); err != nil {
			return dnsmessage.Message{}, err
		}
		var lenBuf [2]byte
		if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
			return dnsmessage.Message{}, err
		}
		body := make([]byte, binary.BigEndian.Uint16(lenBuf[:]))
		if _, err := io.ReadFull(conn, body); err != nil {
			return dnsmessage.Message{}, err
		}
		return matchReply(body, q)
	}
	if _, err := conn.Write(packed); err != nil {
		return dnsmessage.Message{}, err
	}
	buf := make([]byte, 65535)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return dnsmessage.Message{}, err
		}
		if m, err := matchReply(buf[:n], q); err == nil {
			return m, nil
		}
		// A stray or spoofed datagram: keep waiting for ours.
	}
}

// matchReply parses an answer and checks it belongs to q.
func matchReply(b []byte, q dnsmessage.Message) (dnsmessage.Message, error) {
	var m dnsmessage.Message
	if err := m.Unpack(b); err != nil {
		return m, err
	}
	if !m.Header.Response || m.Header.ID != q.Header.ID || len(m.Questions) != 1 ||
		!strings.EqualFold(m.Questions[0].Name.String(), q.Questions[0].Name.String()) || m.Questions[0].Type != q.Questions[0].Type {
		return m, errors.New("mismatched reply")
	}
	return m, nil
}
