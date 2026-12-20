// Package tailscaleadapter is a thin, bounded client of one tailscaled's
// LocalAPI: HTTP/1.1 and JSON over the instance's own socket. It does not
// import tailscale.com (about 550 modules); the few structs it needs are
// copied under Tailscale's BSD license (types.go, LICENSE.tailscale) and
// follow the LocalAPI contract described in doc/en-us/tailscale-upstream.md.
//
// Secrets: an auth key passed to Start and the sign-in URL in Status and
// Notify are never logged or put into errors; error messages pass through
// Redact. The node's private keys are never decoded.
package tailscaleadapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// localAPIHost is the Host header tailscaled accepts without a password.
const localAPIHost = "local-tailscaled.sock"

// LocalAPIVersion is the path segment used on every request, including tsnet.
const LocalAPIVersion = "v0"

// ReferenceVersion identifies the upstream implementation reviewed for this
// adapter. It is independent of the distribution pin and the running daemon.
const ReferenceVersion = "1.106.6"

// maxBody bounds one answer (a large tailnet's status is a few MiB).
const maxBody = 32 << 20

// Client talks to one tailscaled.
type Client struct {
	// Socket is the instance's LocalAPI socket: a Unix socket path, or a
	// named pipe on Windows.
	Socket string
	// Dial overrides how the socket is reached (tests, a node inside this
	// process). Set it before the first request; later, use SetDial.
	Dial func(ctx context.Context) (net.Conn, error)
	// Timeout bounds one request (default 5 s); WatchIPNBus is bounded by
	// its context only.
	Timeout time.Duration

	once   sync.Once
	hc     *http.Client
	dialMu sync.Mutex
}

// SetDial replaces how the LocalAPI is reached: a node restarted inside
// this process listens anew, and the next request must reach it.
func (c *Client) SetDial(f func(ctx context.Context) (net.Conn, error)) {
	c.dialMu.Lock()
	c.Dial = f
	c.dialMu.Unlock()
}

// dial opens one connection to the LocalAPI with the current dialer.
func (c *Client) dial(ctx context.Context) (net.Conn, error) {
	c.dialMu.Lock()
	f := c.Dial
	c.dialMu.Unlock()
	if f == nil {
		return dialSocket(ctx, c.Socket)
	}
	return f(ctx)
}

// http is the client's transport, built once; each connection asks dial.
func (c *Client) http() *http.Client {
	c.once.Do(func() {
		c.hc = &http.Client{Transport: &http.Transport{
			DialContext:       func(ctx context.Context, _, _ string) (net.Conn, error) { return c.dial(ctx) },
			DisableKeepAlives: true,
			// tailscaled speaks plain HTTP/1.1 on its socket.
			ForceAttemptHTTP2: false,
		}}
	})
	return c.hc
}

func (c *Client) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 5 * time.Second
}

// do sends one request and decodes a JSON answer into out (nil: no body).
func (c *Client) do(ctx context.Context, op, method, path string, body any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	resp, err := c.send(ctx, op, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return &Error{Kind: transportKind(ctx, err), Op: op, Status: resp.StatusCode, Err: err}
	}
	if resp.StatusCode >= 300 {
		return &Error{Kind: statusKind(resp.StatusCode), Op: op, Status: resp.StatusCode, Msg: message(data)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return &Error{Kind: ErrParse, Op: op, Status: resp.StatusCode, Err: err}
	}
	return nil
}

// send issues a request with the LocalAPI host header.
func (c *Client) send(ctx context.Context, op, method, path string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, &Error{Kind: ErrParse, Op: op, Err: err}
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+localAPIHost+"/localapi/"+LocalAPIVersion+"/"+path, rd)
	if err != nil {
		return nil, &Error{Kind: ErrUnknown, Op: op, Err: err}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return nil, &Error{Kind: transportKind(ctx, err), Op: op, Err: err}
	}
	return resp, nil
}

// message is tailscaled's error text: {"Error": …} or plain text.
func message(data []byte) string {
	var j struct{ Error string }
	if json.Unmarshal(data, &j) == nil && j.Error != "" {
		return Redact(j.Error)
	}
	s := strings.TrimSpace(string(data))
	if len(s) > 300 {
		s = s[:300]
	}
	return Redact(s)
}

// Status returns the node, its tailnet and, with peers, every peer.
func (c *Client) Status(ctx context.Context, peers bool) (*Status, error) {
	path := "status"
	if !peers {
		path += "?peers=false"
	}
	var st Status
	if err := c.do(ctx, "status", http.MethodGet, path, nil, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// Prefs returns the current preferences.
func (c *Client) Prefs(ctx context.Context) (*Prefs, error) {
	var p Prefs
	if err := c.do(ctx, "prefs", http.MethodGet, "prefs", nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// EditPrefs changes the preferences whose Set flag is on.
// Returns: the preferences after the change, or ErrRejected with
// tailscaled's reason.
func (c *Client) EditPrefs(ctx context.Context, mp *MaskedPrefs) (*Prefs, error) {
	var p Prefs
	if err := c.do(ctx, "prefs", http.MethodPatch, "prefs", mp, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// Start starts the backend, signing in with opts.AuthKey when it is set.
// Side effects: tailscaled contacts its control server.
// Notes: the key is used for this request only and never appears in an
// error.
func (c *Client) Start(ctx context.Context, opts Options) error {
	err := c.do(ctx, "start", http.MethodPost, "start", opts, nil)
	if e, ok := err.(*Error); ok && opts.AuthKey != "" {
		e.Msg = strings.ReplaceAll(e.Msg, opts.AuthKey, "[redacted]")
		if e.Err != nil && strings.Contains(e.Err.Error(), opts.AuthKey) {
			e.Err = fmt.Errorf("%s", strings.ReplaceAll(e.Err.Error(), opts.AuthKey, "[redacted]"))
		}
	}
	return err
}

// LoginInteractive asks for a sign-in URL; it arrives on the IPN bus as
// Notify.BrowseToURL (and in Status.AuthURL).
func (c *Client) LoginInteractive(ctx context.Context) error {
	return c.do(ctx, "login-interactive", http.MethodPost, "login-interactive", nil, nil)
}

// Logout signs the node out; its identity becomes invalid at the control
// server.
func (c *Client) Logout(ctx context.Context) error {
	return c.do(ctx, "logout", http.MethodPost, "logout", nil, nil)
}

// DNSConfig returns the tailnet's DNS settings as the control server sent
// them; ErrNoNetmap before the node has a network map.
func (c *Client) DNSConfig(ctx context.Context) (*DNSConfig, error) {
	var d DNSConfig
	if err := c.do(ctx, "dns-config", http.MethodGet, "dns-config", nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// DERPMap returns the tailnet's DERP relay map (regions and server IPv4s).
func (c *Client) DERPMap(ctx context.Context) (*DERPMap, error) {
	var m DERPMap
	if err := c.do(ctx, "derpmap", http.MethodGet, "derpmap", nil, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// DNSQuery resolves a name through the instance's own resolver.
// Inputs: qtype is "A", "AAAA", "PTR", … ("" means A).
// Returns: the raw DNS answer and the resolvers tailscaled chose.
func (c *Client) DNSQuery(ctx context.Context, name, qtype string) (*DNSQueryResponse, error) {
	q := url.Values{"name": {name}}
	if qtype != "" {
		q.Set("type", qtype)
	}
	var r DNSQueryResponse
	if err := c.do(ctx, "dns-query", http.MethodGet, "dns-query?"+q.Encode(), nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Watcher is an open IPN bus subscription.
type Watcher struct {
	body io.Closer
	dec  *json.Decoder
}

// WatchIPNBus subscribes to the IPN bus with mask. The connection stays
// open until ctx ends or Close is called.
func (c *Client) WatchIPNBus(ctx context.Context, mask WatchOpt) (*Watcher, error) {
	resp, err := c.send(ctx, "watch-ipn-bus", http.MethodGet, fmt.Sprintf("watch-ipn-bus?mask=%d", mask), nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, &Error{Kind: statusKind(resp.StatusCode), Op: "watch-ipn-bus", Status: resp.StatusCode, Msg: message(data)}
	}
	return &Watcher{body: resp.Body, dec: json.NewDecoder(bufio.NewReader(resp.Body))}, nil
}

// Next returns the next notification.
func (w *Watcher) Next() (*Notify, error) {
	var n Notify
	if err := w.dec.Decode(&n); err != nil {
		var se *json.SyntaxError
		var te *json.UnmarshalTypeError
		if errors.As(err, &se) || errors.As(err, &te) {
			return nil, &Error{Kind: ErrParse, Op: "watch-ipn-bus", Err: err}
		}
		// The stream ended: tailscaled went away or the watch was closed.
		return nil, &Error{Kind: ErrUnreachable, Op: "watch-ipn-bus", Err: err}
	}
	return &n, nil
}

// Close ends the subscription.
func (w *Watcher) Close() error { return w.body.Close() }
