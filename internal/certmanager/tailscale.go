package certmanager

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"time"
)

// FetchFunc asks a Tailscale network's tailscaled for its certificate.
// Inputs: network is the job's network ID; domain the node's own ts.net
// name; minValidity 0 for tailscaled's cached certificate, else at least
// that much remaining lifetime (a synchronous renewal when needed).
// Returns: the chain PEM (leaf first) and the key PEM; a *RetryError when
// the issuer asks to wait.
type FetchFunc func(ctx context.Context, network, domain string, minValidity time.Duration) (certPEM, keyPEM []byte, err error)

// RetryError is a failure that says how long to wait before asking again
// (Let's Encrypt's rate limits).
type RetryError struct {
	After time.Duration
	Err   error
}

func (e *RetryError) Error() string { return e.Err.Error() }
func (e *RetryError) Unwrap() error { return e.Err }

// Backoff bounds for a failing Let's Encrypt job: the wait doubles from
// the first to the last, and a rate limit's own wait counts when longer.
const (
	firstBackoff = time.Hour
	maxBackoff   = 24 * time.Hour
)

// ErrNotRunning: the network's tailscaled does not answer yet (stopped,
// or still starting). A FetchFunc wraps it; a check is then not a failure.
var ErrNotRunning = errors.New("the network is not running; its Tailscale gives the certificate while it runs")

// ErrNoTLSDomain: the tailnet offers no HTTPS certificates to this node.
var ErrNoTLSDomain = errors.New("this tailnet has HTTPS certificates turned off; turn them on in the Tailscale admin console (DNS, HTTPS Certificates)")

// backoff is the wait after a job's n-th failure in a row (n ≥ 1).
func backoff(n int, err error) time.Duration {
	d := firstBackoff << min(max(n-1, 0), 5)
	d = min(d, maxBackoff)
	var re *RetryError
	if errors.As(err, &re) && re.After > d {
		d = re.After
	}
	return d
}

// fromTailscale gets the network's certificate from its tailscaled and
// says whether the files on disk need it.
// Inputs: want holds the node's own ts.net name alone; force rewrites the
// files (and runs the hook) even when they already hold this certificate.
// Returns: the certificate and why it is written, or ReasonNone; an error
// when tailscaled refuses or answers a certificate that is not this
// node's.
// Notes: Let's Encrypt renewal is tailscaled's (ARI, else two thirds of
// the lifetime, in the background on a request). Only if it is late, with
// less than a sixth of the lifetime left, is a certificate valid for at
// least a third asked for, which renews it at once. Forcing never orders
// a new certificate: Let's Encrypt limits duplicates.
func (m *Manager) fromTailscale(ctx context.Context, j Job, files Files, want SANs, force bool, now time.Time) (*Leaf, Reason, error) {
	if m.opts.Fetch == nil {
		return nil, "", errors.New("Let's Encrypt certificates are not available in this daemon")
	}
	if len(want.DNS) != 1 || len(want.IPs) != 0 {
		return nil, "", fmt.Errorf("a Let's Encrypt certificate needs exactly the node's own name, not %v", want.All())
	}
	domain := want.DNS[0]
	get := func(minValidity time.Duration) (*Leaf, error) {
		certPEM, keyPEM, err := m.opts.Fetch(ctx, j.Network, domain, minValidity)
		if err != nil {
			return nil, err
		}
		leaf, err := parsePair(certPEM, keyPEM, domain, now)
		if err != nil {
			return nil, fmt.Errorf("Tailscale's certificate for %s: %w", domain, err)
		}
		return leaf, nil
	}
	leaf, err := get(0)
	if err != nil {
		return nil, "", err
	}
	if life := leaf.Cert.NotAfter.Sub(leaf.Cert.NotBefore); leaf.Cert.NotAfter.Sub(now) < life/6 {
		if leaf, err = get(life / 3); err != nil {
			return nil, "", err
		}
	}
	disk := Inspect(files)
	switch {
	case force:
		return leaf, ReasonForced, nil
	case disk.Leaf == nil:
		if disk.Problem == "" {
			return leaf, ReasonMissing, nil
		}
		return leaf, disk.Problem, nil
	case disk.Leaf.Equal(leaf.Cert):
		return leaf, ReasonNone, nil
	case !certSANs(disk.Leaf).Equal(want):
		return leaf, ReasonSANChanged, nil
	}
	return leaf, ReasonRenewed, nil
}

// parsePair checks a certificate chain and key from tailscaled.
// Returns: the leaf (its chain the remaining certificates) unless the key
// does not belong to it, it does not cover domain, it carries IP
// addresses, it is not for TLS servers, or it is not valid at now.
func parsePair(certPEM, keyPEM []byte, domain string, now time.Time) (*Leaf, error) {
	certs, err := parseCerts(certPEM)
	if err != nil {
		return nil, err
	}
	leaf := certs[0]
	key, err := parseKey(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("key: %w", err)
	}
	if !publicKeysEqual(leaf.PublicKey, key.Public()) {
		return nil, errors.New("the key does not belong to the certificate")
	}
	if err := leaf.VerifyHostname(domain); err != nil || len(leaf.IPAddresses) > 0 {
		return nil, fmt.Errorf("it is not this node's certificate (names %v)", certSANs(leaf).All())
	}
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return nil, fmt.Errorf("it is valid only from %s to %s", leaf.NotBefore.UTC().Format(time.DateOnly), leaf.NotAfter.UTC().Format(time.DateOnly))
	}
	if len(leaf.ExtKeyUsage) > 0 && !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) {
		return nil, errors.New("it is not for TLS servers")
	}
	var chain []byte
	for _, c := range certs[1:] {
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	return &Leaf{
		Cert:    leaf,
		CertPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw}),
		KeyPEM:  keyPEM,
		Chain:   chain,
	}, nil
}
