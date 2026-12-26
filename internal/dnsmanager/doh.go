package dnsmanager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// dohClient is the HTTP client for DNS-over-HTTPS; it ignores proxy
// settings (a query must not leave through a proxy the user set for
// browsing).
var dohClient = sync.OnceValue(func() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	return &http.Client{Transport: tr, Timeout: 4 * time.Second}
})

// ExchangeDoH asks DNS-over-HTTPS servers (RFC 8484, POST) in order until
// one answers; answers are cached like plain ones.
// Notes: a plain http:// URL is accepted for an exit node's DNS proxy,
// which is reached through the tailnet's own encryption; routes never
// pass one (splitServers leaves them out).
// Returns: the answer and the URL that gave it.
func (f *Forwarder) ExchangeDoH(ctx context.Context, urls []string, q dnsmessage.Message) (dnsmessage.Message, string, error) {
	if len(q.Questions) != 1 || len(urls) == 0 {
		return dnsmessage.Message{}, "", errors.New("one question and one server needed")
	}
	res, err := f.shared(ctx, q, fmt.Sprintf("doh %q", urls), func(ctx context.Context) (ExchangeResult, error) {
		m, u, err := f.exchangeDoH(ctx, urls, q)
		return ExchangeResult{Msg: m, Upstream: u}, err
	})
	return res.Msg, res.Upstream, err
}

// exchangeDoH sends one uncached query to the ordered URL list.
func (f *Forwarder) exchangeDoH(ctx context.Context, urls []string, q dnsmessage.Message) (dnsmessage.Message, string, error) {
	wire := q
	wire.Header.ID = 0 // RFC 8484 §4.1: cache-friendly
	packed, err := wire.Pack()
	if err != nil {
		return dnsmessage.Message{}, "", err
	}
	var lastErr error
	for _, u := range urls {
		m, err := f.askDoH(ctx, u, packed)
		if err != nil {
			lastErr = err
			continue
		}
		return m, u, nil
	}
	return dnsmessage.Message{}, "", lastErr
}

// maxDoHAnswer bounds one DNS-over-HTTPS answer (a DNS message is at most
// 64 KiB).
const maxDoHAnswer = 64 << 10

func (f *Forwarder) askDoH(ctx context.Context, url string, packed []byte) (dnsmessage.Message, error) {
	client := dohClient()
	if f.HTTP != nil {
		client = f.HTTP
	}
	return f.askDoHWith(ctx, client, url, packed)
}

func (f *Forwarder) askDoHWith(ctx context.Context, client *http.Client, url string, packed []byte) (dnsmessage.Message, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(packed))
	if err != nil {
		return dnsmessage.Message{}, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err == nil {
			f.sent(ctx)
		}
	}}
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	if err != nil {
		return dnsmessage.Message{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return dnsmessage.Message{}, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDoHAnswer))
	if err != nil {
		return dnsmessage.Message{}, err
	}
	var m dnsmessage.Message
	if err := m.Unpack(body); err != nil {
		return dnsmessage.Message{}, fmt.Errorf("%s: %w", url, err)
	}
	if !m.Header.Response {
		return dnsmessage.Message{}, fmt.Errorf("%s: not a DNS answer", url)
	}
	return m, nil
}

type dohPoolEntry struct {
	client      *http.Client
	mu          sync.Mutex
	resolvedNet string
}

func (e *dohPoolEntry) setResolvedNet(id string) {
	if id == "" {
		return
	}
	e.mu.Lock()
	e.resolvedNet = id
	e.mu.Unlock()
}

func (e *dohPoolEntry) lastResolvedNet() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.resolvedNet
}

// askDoHTarget sends one RFC 8484 DoH query to target over a pooled HTTP/2
// client whose DialContext uses our loop-free direct or exit dialer (never
// Go's OS resolver).
// Returns: the DNS reply and the resolved exit network ID (for exit-routed
// queries, preserved across pooled HTTP/2 stream reuse).
func (f *Forwarder) askDoHTarget(ctx context.Context, target ResolvedTarget, routeKey string, dial DialFunc, exitNet, dialTargetAddr string, q dnsmessage.Message) (dnsmessage.Message, string, error) {
	wire := q
	wire.Header.ID = 0
	packed, err := wire.Pack()
	if err != nil {
		return dnsmessage.Message{}, "", err
	}
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, max(timeout, 3*time.Second))
	defer cancel()
	poolKey := routeKey + "|" + target.Parsed.Host + "|" + dialTargetAddr
	entry := f.dohClientFor(poolKey, target.Parsed.Host, dialTargetAddr, exitNet, dial)
	m, err := f.askDoHWith(ctx, entry.client, target.Parsed.URL, packed)
	if err != nil {
		if errors.Is(err, ErrExitNeedsIP) {
			f.evictDoHClient(poolKey, entry)
		}
		return dnsmessage.Message{}, entry.lastResolvedNet(), err
	}
	return m, entry.lastResolvedNet(), nil
}

const maxPooledDoHClients = 64

func (f *Forwarder) evictDoHClient(poolKey string, entry *dohPoolEntry) {
	f.mu.Lock()
	if f.dohClients[poolKey] == entry {
		delete(f.dohClients, poolKey)
	}
	f.mu.Unlock()
	entry.client.CloseIdleConnections()
}

// dohClientFor returns a pooled HTTP/2 client pinned to dialTargetAddr with
// TLS ServerName set to serverName. When exitNet != "" or f.ExitDial is used,
// the returned entry retains the resolved exit network ID across reused HTTP/2
// connections.
func (f *Forwarder) dohClientFor(poolKey, serverName, dialTargetAddr, exitNet string, dial DialFunc) *dohPoolEntry {
	if f.HTTP != nil && dial == nil {
		return &dohPoolEntry{client: f.HTTP, resolvedNet: exitNet}
	}
	f.mu.Lock()
	if e, ok := f.dohClients[poolKey]; ok {
		f.mu.Unlock()
		return e
	}
	f.mu.Unlock()

	// Build TLS config outside f.mu because tlsClientConfig accesses sessionCache.
	tlsCfg := f.tlsClientConfig(serverName)
	entry := &dohPoolEntry{resolvedNet: exitNet}
	tr := &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   4 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       tlsCfg,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dial(ctx, "tcp", dialTargetAddr)
		},
	}
	entry.client = &http.Client{Transport: tr}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dohClients == nil {
		f.dohClients = map[string]*dohPoolEntry{}
	}
	if existing, ok := f.dohClients[poolKey]; ok {
		tr.CloseIdleConnections()
		return existing
	}
	if len(f.dohClients) >= maxPooledDoHClients {
		for k, old := range f.dohClients {
			old.client.CloseIdleConnections()
			delete(f.dohClients, k)
		}
	}
	f.dohClients[poolKey] = entry
	return entry
}

// dohExitClientFor returns a pooled HTTP/2 client bound to an exit route,
// invoking f.ExitDial directly on each new TCP dial (never closing over a
// single query's local state) and updating entry.resolvedNet on dial success.
func (f *Forwarder) dohExitClientFor(poolKey, serverName, dialTargetAddr, exitNet, exitNode string) *dohPoolEntry {
	f.mu.Lock()
	if e, ok := f.dohClients[poolKey]; ok {
		f.mu.Unlock()
		return e
	}
	f.mu.Unlock()

	tlsCfg := f.tlsClientConfig(serverName)
	entry := &dohPoolEntry{resolvedNet: exitNet}
	tr := &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   4 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       tlsCfg,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			c, netID, err := f.ExitDial.DialExit(ctx, exitNet, exitNode, "tcp", dialTargetAddr)
			if netID != "" {
				entry.setResolvedNet(netID)
			}
			return c, err
		},
	}
	entry.client = &http.Client{Transport: tr}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dohClients == nil {
		f.dohClients = map[string]*dohPoolEntry{}
	}
	if existing, ok := f.dohClients[poolKey]; ok {
		tr.CloseIdleConnections()
		return existing
	}
	if len(f.dohClients) >= maxPooledDoHClients {
		for k, old := range f.dohClients {
			old.client.CloseIdleConnections()
			delete(f.dohClients, k)
		}
	}
	f.dohClients[poolKey] = entry
	return entry
}

// askDoHExitTarget sends one RFC 8484 DoH query to target over a pooled HTTP/2
// client dialed through (exitNet, exitNode).
func (f *Forwarder) askDoHExitTarget(ctx context.Context, target ResolvedTarget, routeKey, exitNet, exitNode, dialTargetAddr string, q dnsmessage.Message) (dnsmessage.Message, string, error) {
	wire := q
	wire.Header.ID = 0
	packed, err := wire.Pack()
	if err != nil {
		return dnsmessage.Message{}, "", err
	}
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, max(timeout, 3*time.Second))
	defer cancel()
	poolKey := routeKey + "|" + target.Parsed.Host + "|" + dialTargetAddr
	entry := f.dohExitClientFor(poolKey, target.Parsed.Host, dialTargetAddr, exitNet, exitNode)
	m, err := f.askDoHWith(ctx, entry.client, target.Parsed.URL, packed)
	if err != nil {
		if errors.Is(err, ErrExitNeedsIP) {
			f.evictDoHClient(poolKey, entry)
		}
		return dnsmessage.Message{}, entry.lastResolvedNet(), err
	}
	return m, entry.lastResolvedNet(), nil
}
