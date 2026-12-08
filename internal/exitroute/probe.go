package exitroute

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

var defaultProbeURLs = []string{
	"https://api.ipify.org",
	"https://ifconfig.me/ip",
	"https://api.ip.sb/ip",
}

// ProbeResult is the result of a user-triggered internet IPv4 reachability
// check.
type ProbeResult struct {
	OK        bool
	PublicIP  string
	LatencyMS float64
	Error     string
	TestedAt  time.Time
}

// ProbeInternet performs a one-shot IPv4 HTTPS request to verify internet
// reachability through the current routing table and return the observed
// public IPv4 address.
// Notes: never called automatically in the background; only on explicit user
// request.
func ProbeInternet(ctx context.Context) ProbeResult {
	return probeWithURLs(ctx, defaultProbeURLs, nil)
}

// ProbeInternetWithDial performs a one-shot IPv4 HTTPS request using a custom
// dialer (such as a No-Privileges Fusion userspace backend) to verify internet
// reachability through that exit path and return the observed public IPv4.
func ProbeInternetWithDial(ctx context.Context, dial func(ctx context.Context, network, addr string) (net.Conn, error)) ProbeResult {
	return probeWithURLs(ctx, defaultProbeURLs, dial)
}

func probeWithURLs(ctx context.Context, urls []string, customDial func(ctx context.Context, network, addr string) (net.Conn, error)) ProbeResult {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	dialer := &net.Dialer{Timeout: 4 * time.Second}
	dialFn := customDial
	if dialFn == nil {
		dialFn = func(dctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(dctx, "tcp4", addr)
		}
	}
	tr := &http.Transport{
		DialContext: func(dctx context.Context, _, addr string) (net.Conn, error) {
			return dialFn(dctx, "tcp4", addr)
		},
		DisableKeepAlives: true,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}

	var lastErr error
	for _, rawURL := range urls {
		start := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "EasyTier-MyGo")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 128))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = errors.New(resp.Status)
			continue
		}
		addr, parseErr := netip.ParseAddr(strings.TrimSpace(string(body)))
		if parseErr != nil || !addr.Is4() {
			lastErr = errors.New("unexpected response")
			continue
		}
		return ProbeResult{
			OK:        true,
			PublicIP:  addr.String(),
			LatencyMS: float64(time.Since(start).Microseconds()) / 1000.0,
			TestedAt:  time.Now().UTC(),
		}
	}
	msg := "internet check failed"
	if lastErr != nil {
		msg = lastErr.Error()
	}
	return ProbeResult{OK: false, Error: msg, TestedAt: time.Now().UTC()}
}
