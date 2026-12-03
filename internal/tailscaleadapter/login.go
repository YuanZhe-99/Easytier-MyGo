package tailscaleadapter

import (
	"context"
	"errors"
	"strings"
	"time"
)

// SignInOptions describes one sign-in.
type SignInOptions struct {
	// AuthKey signs in without a browser (a secret: used for this sign-in
	// only, never stored, logged or put into an error).
	AuthKey string
	// ControlURL is the control server ("": Tailscale's own); it is set
	// before signing in.
	ControlURL string
	// Force asks for a new sign-in even when the node is signed in (to
	// re-authenticate before or after its key expires).
	Force bool
	// Wait bounds how long SignIn waits for a sign-in URL or the result
	// (default 20 s).
	Wait time.Duration
}

// SignInResult is where a sign-in stands when SignIn returns.
type SignInResult struct {
	// State is the backend state ("NeedsLogin", "Running", …).
	State BackendState
	// AuthURL is the sign-in URL to open ("" when none is pending). Whoever
	// opens it can add this node to their tailnet: it goes only to the
	// person signing in, never into a log or a status.
	AuthURL string
	// NeedsApproval reports that an administrator of the tailnet must
	// approve the device.
	NeedsApproval bool
	// Done reports a running, signed-in node.
	Done bool
}

// ErrOAuthSecret refuses an OAuth client secret: turning one into an auth
// key needs Tailscale's API, which only its own CLI does.
var ErrOAuthSecret = errors.New("an OAuth client secret cannot sign in here; create an auth key (tskey-auth-…) in the admin console")

// SignIn signs the node in, as `tailscale up` does: it subscribes to the
// IPN bus, turns the backend on with the control server, starts it (with
// the auth key, if any) and asks it to log in: with the key when there is
// one (a node already holding a node key needs no asking), else for a
// sign-in URL.
// Returns: once a URL arrives, the node runs or waits for approval, or
// Wait passes (with the state then); an error carries tailscaled's reason
// with any key removed.
// Notes: without Force a pending URL is returned as it is, so asking again
// never replaces a URL someone may be opening.
func (c *Client) SignIn(ctx context.Context, o SignInOptions) (SignInResult, error) {
	if strings.HasPrefix(o.AuthKey, "tskey-client-") {
		return SignInResult{}, ErrOAuthSecret
	}
	if o.Wait <= 0 {
		o.Wait = 20 * time.Second
	}
	st, err := c.Status(ctx, false)
	if err != nil {
		return SignInResult{}, err
	}
	if o.AuthKey == "" && !o.Force {
		switch {
		case st.AuthURL != "":
			return SignInResult{State: st.BackendState, AuthURL: st.AuthURL}, nil
		case st.BackendState == StateRunning:
			return SignInResult{State: st.BackendState, Done: true}, nil
		case st.BackendState == StateNeedsMachineAuth:
			return SignInResult{State: st.BackendState, NeedsApproval: true}, nil
		}
	}
	wctx, cancel := context.WithTimeout(ctx, o.Wait)
	defer cancel()
	// Subscribe first, or the URL could pass before anyone listens.
	w, err := c.WatchIPNBus(wctx, WatchInitialState)
	if err != nil {
		return SignInResult{}, err
	}
	defer w.Close()
	if _, err := c.EditPrefs(ctx, &MaskedPrefs{
		Prefs:          Prefs{WantRunning: true, ControlURL: o.ControlURL},
		WantRunningSet: true, ControlURLSet: true,
	}); err != nil {
		return SignInResult{}, err
	}
	if err := c.Start(ctx, Options{AuthKey: o.AuthKey}); err != nil {
		return SignInResult{}, err
	}
	// As `tailscale up`: Start only hands tailscaled the key; a node without
	// a node key logs in (with that key, else for a URL) only when asked.
	if o.AuthKey == "" || o.Force || !st.HaveNodeKey {
		if err := c.LoginInteractive(ctx); err != nil {
			return SignInResult{}, err
		}
	}
	res := SignInResult{State: st.BackendState}
	// A forced sign-in of a running node is done only with a new URL.
	ignoreRunning := o.Force && o.AuthKey == ""
	for {
		n, err := w.Next()
		if err != nil {
			if wctx.Err() != nil {
				break // waited long enough: report where it stands
			}
			return SignInResult{}, err
		}
		if n.ErrMessage != nil {
			msg := *n.ErrMessage
			if o.AuthKey != "" {
				msg = strings.ReplaceAll(msg, o.AuthKey, "[redacted]")
			}
			return SignInResult{}, &Error{Kind: ErrRejected, Op: "sign-in", Msg: Redact(msg)}
		}
		if n.State != nil {
			res.State = BackendState(n.State.String())
			switch res.State {
			case StateNeedsMachineAuth:
				res.NeedsApproval = true
				return res, nil
			case StateRunning:
				if !ignoreRunning {
					res.Done = true
					return res, nil
				}
			}
		}
		if n.BrowseToURL != nil && *n.BrowseToURL != "" {
			res.AuthURL = *n.BrowseToURL
			return res, nil
		}
	}
	// Report the state as it is now.
	if st, err := c.Status(ctx, false); err == nil {
		res.State, res.AuthURL = st.BackendState, st.AuthURL
		res.NeedsApproval = st.BackendState == StateNeedsMachineAuth
		res.Done = st.BackendState == StateRunning && !ignoreRunning
	}
	return res, nil
}
