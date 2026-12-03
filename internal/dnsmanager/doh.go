package dnsmanager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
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
	key := cacheKey{name: strings.ToLower(q.Questions[0].Name.String()), typ: q.Questions[0].Type, srv: "doh " + strings.Join(urls, " ")}
	if m, _, ok := f.cached(key); ok {
		return m, key.srv[4:], nil
	}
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
		f.store(key, m, netip.AddrPort{})
		return m, u, nil
	}
	return dnsmessage.Message{}, "", lastErr
}

// maxDoHAnswer bounds one DNS-over-HTTPS answer (a DNS message is at most
// 64 KiB).
const maxDoHAnswer = 64 << 10

func (f *Forwarder) askDoH(ctx context.Context, url string, packed []byte) (dnsmessage.Message, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(packed))
	if err != nil {
		return dnsmessage.Message{}, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	client := dohClient()
	if f.HTTP != nil {
		client = f.HTTP
	}
	resp, err := client.Do(req)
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
