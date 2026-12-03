package tailscaleadapter

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// CertTimeout bounds a certificate request: tailscaled may run a whole
// ACME order (a DNS challenge through the control server) before it
// answers.
const CertTimeout = 3 * time.Minute

// maxCertBody bounds a key and certificate chain.
const maxCertBody = 1 << 20

// CertPair returns this node's TLS certificate for domain, issued by
// Let's Encrypt through tailscaled's ACME support (`tailscale cert`).
// Inputs: domain is one of the node's CertDomains (its own
// "<host>.<tailnet>.ts.net"); minValidity asks for a certificate valid at
// least that long (0: tailscaled's cached one, renewed in the background
// when Let's Encrypt suggests, else after two thirds of its lifetime).
// Returns: the certificate chain (leaf first, then intermediates) and the
// private key, both PEM. Errors are *Error: Kind ErrRateLimited with
// RetryAfter when Let's Encrypt limits the account, ErrServer with
// tailscaled's text otherwise (HTTPS certificates off in the tailnet, a
// domain not this node's, an ACME failure).
// Side effects: tailscaled may order a new certificate, which Let's
// Encrypt publishes in the Certificate Transparency logs with its name.
// Notes: GET /localapi/v0/cert/<domain>?type=pair&min_validity=<duration>
// answers the key PEM followed by the certificate PEM, split where a PEM
// end line meets the next begin line, as Tailscale's own client does
// (verified against v1.106.3). The key never reaches an error or a log.
func (c *Client) CertPair(ctx context.Context, domain string, minValidity time.Duration) (certPEM, keyPEM []byte, err error) {
	const op = "cert"
	if minValidity < 0 {
		minValidity = 0
	}
	ctx, cancel := context.WithTimeout(ctx, max(c.timeout(), CertTimeout))
	defer cancel()
	path := "cert/" + url.PathEscape(domain) + "?type=pair&min_validity=" + url.QueryEscape(minValidity.String())
	resp, err := c.send(ctx, op, http.MethodGet, path, nil)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCertBody))
	if err != nil {
		return nil, nil, &Error{Kind: transportKind(ctx, err), Op: op, Status: resp.StatusCode, Err: err}
	}
	if resp.StatusCode != http.StatusOK {
		e := &Error{Kind: statusKind(resp.StatusCode), Op: op, Status: resp.StatusCode}
		if !bytes.Contains(data, []byte("PRIVATE KEY")) {
			e.Msg = message(data)
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			e.Kind = ErrRateLimited
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
				e.RetryAfter = time.Duration(s) * time.Second
			}
		}
		return nil, nil, e
	}
	keyPEM, certPEM, ok := splitPair(data)
	if !ok {
		return nil, nil, &Error{Kind: ErrParse, Op: op, Status: resp.StatusCode, Msg: "the answer is not a key followed by a certificate"}
	}
	return certPEM, keyPEM, nil
}

// splitPair separates tailscaled's "pair" answer into the key PEM and the
// certificate PEM.
// Returns: ok=false unless a key block comes first, at least one
// certificate follows, and no key is in the certificate part.
func splitPair(data []byte) (keyPEM, certPEM []byte, ok bool) {
	i := bytes.Index(data, []byte("--\n--"))
	if i < 0 {
		return nil, nil, false
	}
	i += len("--\n")
	keyPEM, certPEM = data[:i], data[i:]
	if !bytes.Contains(keyPEM, []byte(" PRIVATE KEY-----")) || bytes.Contains(certPEM, []byte(" PRIVATE KEY-----")) ||
		!bytes.HasPrefix(certPEM, []byte("-----BEGIN CERTIFICATE-----")) {
		return nil, nil, false
	}
	return keyPEM, certPEM, true
}
