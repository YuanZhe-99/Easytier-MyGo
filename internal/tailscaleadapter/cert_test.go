package tailscaleadapter

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	testKeyPEM  = "-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIA==\n-----END EC PRIVATE KEY-----\n"
	testLeafPEM = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	testMidPEM  = "-----BEGIN CERTIFICATE-----\nMIIC\n-----END CERTIFICATE-----\n"
)

// The pair answer is split into the key and the whole chain, and the
// request names the domain, the pair type and the minimum validity.
func TestCertPairSplitsKeyAndChain(t *testing.T) {
	var got string
	c := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Path + "?" + r.URL.RawQuery
		w.Write([]byte(testKeyPEM + testLeafPEM + testMidPEM))
	})
	certPEM, keyPEM, err := c.CertPair(context.Background(), "node.tail1234.ts.net", 720*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if want := "/localapi/v0/cert/node.tail1234.ts.net?type=pair&min_validity=720h0m0s"; got != want {
		t.Fatalf("request %q, want %q", got, want)
	}
	if string(keyPEM) != testKeyPEM || string(certPEM) != testLeafPEM+testMidPEM {
		t.Fatalf("split wrong:\nkey %q\ncert %q", keyPEM, certPEM)
	}
}

// Errors carry tailscaled's text and a rate limit its wait; a malformed
// answer is a parse error that never repeats the key.
func TestCertPairErrors(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		header  string
		kind    ErrorKind
		retry   time.Duration
		message string
	}{
		{"https off", 500, "your Tailscale account does not support getting TLS certs\n", "", ErrServer, 0, "does not support getting TLS certs"},
		{"rate limited", 429, "too many certificates\n", "3600", ErrRateLimited, time.Hour, "too many certificates"},
		{"denied", 403, "cert access denied\n", "", ErrDenied, 0, "cert access denied"},
		{"no cert", 200, testKeyPEM, "", ErrParse, 0, "not a key followed by a certificate"},
		{"key in chain", 200, testKeyPEM + testLeafPEM + testKeyPEM, "", ErrParse, 0, "not a key followed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
				if tc.header != "" {
					w.Header().Set("Retry-After", tc.header)
				}
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			})
			_, _, err := c.CertPair(context.Background(), "node.tail1234.ts.net", 0)
			if err == nil {
				t.Fatal("no error")
			}
			e, _ := err.(*Error)
			if e == nil || e.Kind != tc.kind || e.RetryAfter != tc.retry {
				t.Fatalf("error %#v, want kind %v retry %v", err, tc.kind, tc.retry)
			}
			if !strings.Contains(err.Error(), tc.message) || strings.Contains(err.Error(), "MHcCAQEEIA") {
				t.Fatalf("message %q", err.Error())
			}
		})
	}
}
