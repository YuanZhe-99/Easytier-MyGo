package supervisor

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
	"github.com/YuanZhe-99/MyGo-Helper/fsutil"
)

const (
	// DefaultCoreLogTailLines caps how many recent core.log lines are returned
	// per network in diagnostics bundles.
	DefaultCoreLogTailLines = 30
	// DefaultCoreLogTailBytes caps total redacted core.log bytes per network
	// in diagnostics bundles (4 KiB).
	DefaultCoreLogTailBytes = 4096
)

var (
	credentialURL = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^\s/@]+@`)
	// signInURL matches sign-in URLs tailscaled prints (Tailscale's /a/…,
	// Headscale's /register/…): whoever opens one can add the node to their
	// tailnet.
	signInURL = regexp.MustCompile(`https?://\S+/(a|register)/\S+`)
)

// ScrubDetail rejects config/credential-bearing lines before storage/transport.
// Notes: strips Tailscale auth/private keys, sign-in URLs, URL credentials,
// PEM blocks, and secret/token assignments before truncating to 300 bytes.
func ScrubDetail(text string) string {
	lower := strings.ToLower(text)
	for _, key := range []string{
		"network_secret",
		"private_key",
		"group_secret",
		"password",
		"token=",
		"token =",
		"secret=",
		"secret =",
		"auth_key",
		"authkey",
		"wg_secret",
		"-----begin ",
		"bearer ",
		"authorization:",
		"mkey:",
	} {
		if strings.Contains(lower, key) {
			return "sensitive diagnostic detail withheld"
		}
	}
	text = signInURL.ReplaceAllString(text, "[sign-in URL]")
	text = ts.Redact(text)
	text = credentialURL.ReplaceAllString(text, "${1}[redacted]@")
	text = strings.ReplaceAll(text, "\r", "")
	text = strings.ReplaceAll(text, "\n", " ")
	if len(text) > 300 {
		text = text[:300] + "…"
	}
	return text
}

// ReadCoreLogTail returns up to the last maxLines (default 30) non-empty lines
// from core.log at path, scrubbed through ScrubDetail and bounded to maxBytes
// (default 4096). Returns nil when path does not exist, is a symlink/reparse
// point, or has no lines.
func ReadCoreLogTail(path string, maxLines, maxBytes int) []string {
	if path == "" {
		return nil
	}
	if maxLines <= 0 {
		maxLines = DefaultCoreLogTailLines
	}
	if maxBytes <= 0 {
		maxBytes = DefaultCoreLogTailBytes
	}
	if rp, err := fsutil.IsReparseOrSymlink(path); err != nil || rp {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 {
		return nil
	}
	// Read a bounded tail window (32 KiB max) so a multi-megabyte log never
	// spikes memory during diagnostics export.
	const tailWindow int64 = 32 << 10
	start := max(fi.Size()-tailWindow, 0)
	if start > 0 {
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return nil
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, tailWindow))
	if err != nil || len(raw) == 0 {
		return nil
	}
	if start > 0 {
		if nl := bytes.IndexByte(raw, '\n'); nl >= 0 {
			raw = raw[nl+1:]
		} else {
			return nil
		}
	}

	rawLines := strings.Split(string(raw), "\n")
	var rev []string
	used := 0
	for i := len(rawLines) - 1; i >= 0 && len(rev) < maxLines; i-- {
		line := strings.TrimSpace(strings.TrimRight(rawLines[i], "\r"))
		if line == "" {
			continue
		}
		scrubbed := ScrubDetail(line)
		cost := len(scrubbed)
		if len(rev) > 0 {
			cost++ // newline accounting
		}
		if used+cost > maxBytes {
			if len(rev) == 0 && maxBytes > 0 {
				if len(scrubbed) > maxBytes {
					scrubbed = scrubbed[:maxBytes]
				}
				rev = append(rev, scrubbed)
			}
			break
		}
		used += cost
		rev = append(rev, scrubbed)
	}
	slices.Reverse(rev)
	return rev
}
