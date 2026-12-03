package tailscaleadapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLogin is a tailscaled that answers a sign-in: its IPN bus sends the
// initial state, then, once asked, what the control server would.
type fakeLogin struct {
	mu       sync.Mutex
	status   Status
	calls    []string
	patch    MaskedPrefs
	startKey string
	// after are bus messages sent after login-interactive (start alone
	// only stores a key, as in tailscaled).
	after []string
	kick  chan struct{}
}

func (f *fakeLogin) handler(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.URL.Path, "/localapi/v0/")
	f.mu.Lock()
	f.calls = append(f.calls, op)
	f.mu.Unlock()
	switch op {
	case "status":
		f.mu.Lock()
		json.NewEncoder(w).Encode(f.status)
		f.mu.Unlock()
	case "prefs":
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		json.Unmarshal(b, &f.patch)
		f.mu.Unlock()
		w.Write([]byte(`{}`))
	case "start":
		var o Options
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &o)
		f.mu.Lock()
		f.startKey = o.AuthKey
		f.mu.Unlock()
	case "login-interactive":
		select {
		case f.kick <- struct{}{}:
		default:
		}
	case "watch-ipn-bus":
		fl := w.(http.Flusher)
		w.Write([]byte(`{"State":2}` + "\n"))
		fl.Flush()
		select {
		case <-f.kick:
		case <-r.Context().Done():
			return
		}
		for _, m := range f.after {
			w.Write([]byte(m + "\n"))
			fl.Flush()
		}
		<-r.Context().Done()
	default:
		http.NotFound(w, r)
	}
}

func newFakeLogin(t *testing.T, st Status, after ...string) (*fakeLogin, *Client) {
	f := &fakeLogin{status: st, after: after, kick: make(chan struct{}, 1)}
	c := fakeAPI(t, f.handler)
	return f, c
}

func TestSignInInteractive(t *testing.T) {
	f, c := newFakeLogin(t, Status{BackendState: StateNeedsLogin}, `{"BrowseToURL":"https://login.example/a/abc"}`)
	r, err := c.SignIn(context.Background(), SignInOptions{ControlURL: "https://hs.example", Wait: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if r.AuthURL != "https://login.example/a/abc" || r.Done {
		t.Fatalf("result: %+v", r)
	}
	if !f.patch.WantRunningSet || !f.patch.WantRunning || !f.patch.ControlURLSet || f.patch.ControlURL != "https://hs.example" {
		t.Fatalf("prefs before sign-in: %+v", f.patch)
	}
	if got := strings.Join(f.calls, ","); !strings.Contains(got, "watch-ipn-bus") || !strings.Contains(got, "start,login-interactive") {
		t.Fatalf("calls: %s", got)
	}
}

// Asking again while a URL is pending returns that URL and starts
// nothing, so a URL someone is opening is never replaced.
func TestSignInKeepsPendingURL(t *testing.T) {
	f, c := newFakeLogin(t, Status{BackendState: StateNeedsLogin, AuthURL: "https://login.example/a/old"})
	r, err := c.SignIn(context.Background(), SignInOptions{Wait: time.Second})
	if err != nil || r.AuthURL != "https://login.example/a/old" {
		t.Fatalf("%+v, %v", r, err)
	}
	if strings.Join(f.calls, ",") != "status" {
		t.Fatalf("calls: %v", f.calls)
	}
}

// A new node given a key is asked to log in after Start, as `tailscale up`
// does: Start alone only hands tailscaled the key (found against
// Headscale, where the node otherwise waited in NeedsLogin).
func TestSignInWithAuthKey(t *testing.T) {
	// Made-up keys are split ("tskey-" + "auth-…") so secret scanners do not report them.
	const key = "tskey-" + "auth-kAbCdE-0123456789"
	f, c := newFakeLogin(t, Status{BackendState: StateNeedsLogin}, `{"State":6}`)
	r, err := c.SignIn(context.Background(), SignInOptions{AuthKey: key, Wait: 3 * time.Second})
	if err != nil || !r.Done || r.State != StateRunning {
		t.Fatalf("%+v, %v", r, err)
	}
	if f.startKey != key || !strings.Contains(strings.Join(f.calls, ","), "start,login-interactive") {
		t.Fatalf("start key %q, calls %v", f.startKey, f.calls)
	}

	// tailscaled's refusal never carries the key back.
	_, c2 := newFakeLogin(t, Status{BackendState: StateNeedsLogin}, `{"ErrMessage":"invalid key: `+key+`"}`)
	_, err = c2.SignIn(context.Background(), SignInOptions{AuthKey: key, Wait: 3 * time.Second})
	if err == nil || strings.Contains(err.Error(), "0123456789") || KindOf(err) != ErrRejected {
		t.Fatalf("refusal: %v", err)
	}
	if _, err := c2.SignIn(context.Background(), SignInOptions{AuthKey: "tskey-" + "client-x-y"}); !errors.Is(err, ErrOAuthSecret) {
		t.Fatalf("OAuth secret: %v", err)
	}
}

func TestSignInNeedsApproval(t *testing.T) {
	_, c := newFakeLogin(t, Status{BackendState: StateNeedsLogin}, `{"State":3}`)
	r, err := c.SignIn(context.Background(), SignInOptions{AuthKey: "tskey-" + "auth-x", Wait: 3 * time.Second})
	if err != nil || !r.NeedsApproval || r.Done {
		t.Fatalf("%+v, %v", r, err)
	}
}

// A forced sign-in of a running node waits for the new URL, not for the
// state it is already in.
func TestSignInForceWaitsForURL(t *testing.T) {
	_, c := newFakeLogin(t, Status{BackendState: StateRunning}, `{"State":6}`, `{"BrowseToURL":"https://login.example/a/new"}`)
	r, err := c.SignIn(context.Background(), SignInOptions{Force: true, Wait: 3 * time.Second})
	if err != nil || r.AuthURL != "https://login.example/a/new" {
		t.Fatalf("%+v, %v", r, err)
	}
}
