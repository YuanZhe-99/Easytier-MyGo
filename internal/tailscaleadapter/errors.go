package tailscaleadapter

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"regexp"
	"syscall"
	"time"
)

// ErrorKind classifies a failed LocalAPI request, so callers can tell a
// local fault from a collector problem or a refusal.
type ErrorKind int

const (
	// ErrUnknown is an error of no known class.
	ErrUnknown ErrorKind = iota
	// ErrUnavailable: the socket does not exist (tailscaled not started,
	// or gone).
	ErrUnavailable
	// ErrUnreachable: the socket exists but nothing accepts connections.
	ErrUnreachable
	// ErrTimeout: tailscaled accepted but did not answer in time.
	ErrTimeout
	// ErrDenied: tailscaled refused the caller (HTTP 403).
	ErrDenied
	// ErrNotFound: the endpoint does not exist in this tailscaled (404).
	ErrNotFound
	// ErrNoNetmap: the node has no network map yet (503, e.g. dns-config
	// before sign-in).
	ErrNoNetmap
	// ErrRejected: tailscaled refused the request's content (other 4xx),
	// for example an invalid preference.
	ErrRejected
	// ErrServer: tailscaled failed the request (5xx).
	ErrServer
	// ErrParse: the answer could not be decoded.
	ErrParse
	// ErrRateLimited: Let's Encrypt limits the account for now (429);
	// Error.RetryAfter says how long.
	ErrRateLimited
)

// String names the kind for logs and health reasons.
func (k ErrorKind) String() string {
	switch k {
	case ErrUnavailable:
		return "unavailable"
	case ErrUnreachable:
		return "unreachable"
	case ErrTimeout:
		return "timeout"
	case ErrDenied:
		return "denied"
	case ErrNotFound:
		return "not-found"
	case ErrNoNetmap:
		return "no-netmap"
	case ErrRejected:
		return "rejected"
	case ErrServer:
		return "server"
	case ErrParse:
		return "parse"
	case ErrRateLimited:
		return "rate-limited"
	default:
		return "unknown"
	}
}

// Error is a failed LocalAPI request.
type Error struct {
	Kind ErrorKind
	// Op is the endpoint ("status", "prefs").
	Op string
	// Status is the HTTP status (0 when no answer arrived).
	Status int
	// Msg is tailscaled's message, with anything shaped like a Tailscale
	// key removed.
	Msg string
	// RetryAfter is how long to wait before asking again (ErrRateLimited).
	RetryAfter time.Duration
	Err        error
}

func (e *Error) Error() string {
	s := "tailscaled " + e.Op + ": " + e.Kind.String()
	if e.Msg != "" {
		s += ": " + e.Msg
	} else if e.Err != nil {
		s += ": " + Redact(e.Err.Error())
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// KindOf returns the kind of a LocalAPI error (ErrUnknown for others).
func KindOf(err error) ErrorKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ErrUnknown
}

// keyPattern matches Tailscale secrets that could be echoed in a message:
// auth keys and OAuth client secrets (tskey-…), and private keys
// (privkey:…, nlpriv:…).
var keyPattern = regexp.MustCompile(`(tskey-|privkey:|nlpriv:)[A-Za-z0-9_\-:?=&]+`)

// Redact removes anything shaped like a Tailscale key from s.
func Redact(s string) string {
	return keyPattern.ReplaceAllString(s, "${1}[redacted]")
}

// transportKind classifies an error that happened before an answer.
func transportKind(ctx context.Context, err error) ErrorKind {
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), ctx.Err() == context.DeadlineExceeded,
		errors.As(err, &ne) && ne.Timeout():
		return ErrTimeout
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ENOENT):
		return ErrUnavailable
	case errors.Is(err, syscall.ECONNREFUSED):
		return ErrUnreachable
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return ErrUnreachable
	}
	return ErrUnknown
}

// statusKind classifies an HTTP error status.
func statusKind(status int) ErrorKind {
	switch {
	case status == 403:
		return ErrDenied
	case status == 404:
		return ErrNotFound
	case status == 503:
		return ErrNoNetmap
	case status >= 400 && status < 500:
		return ErrRejected
	case status >= 500:
		return ErrServer
	}
	return ErrUnknown
}
