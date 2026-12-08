package tailscaleadapter

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeAPI serves handler on a Unix socket the way tailscaled does: only
// with the LocalAPI host name.
func fakeAPI(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "ts.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != localAPIHost {
			http.Error(w, "invalid localapi request", http.StatusForbidden)
			return
		}
		handler(w, r)
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return &Client{Socket: sock, Timeout: time.Second}
}

func serve(body []byte, status int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write(body)
	}
}

// A node restarted in the same process listens anew: after SetDial the
// client reaches the new one, not the first it dialed (regression: the
// transport kept the first dialer and every status read failed).
func TestSetDialAfterUse(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) { w.Write(fixture(t, "status-needslogin.json")) }
	first, second := fakeAPI(t, handler), fakeAPI(t, handler)
	dialer := func(sock string) func(context.Context) (net.Conn, error) {
		return func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}
	}
	c := &Client{Dial: dialer(first.Socket), Timeout: time.Second}
	if _, err := c.Status(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(first.Socket); err != nil {
		t.Fatal(err)
	}
	c.SetDial(dialer(second.Socket))
	if _, err := c.Status(context.Background(), false); err != nil {
		t.Fatalf("after SetDial: %v", err)
	}
}

func TestStatusSignedOut(t *testing.T) {
	c := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/localapi/v0/status" || r.URL.Query().Get("peers") != "false" {
			http.NotFound(w, r)
			return
		}
		w.Write(fixture(t, "status-needslogin.json"))
	})
	st, err := c.Status(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if st.BackendState != StateNeedsLogin || st.Self == nil || st.Self.HostName != "fixture-host" ||
		st.CurrentTailnet != nil || len(st.Health) != 1 || st.TUN {
		t.Fatalf("unexpected status: %+v", st)
	}
}

// A signed-in node's status decodes with its tailnet, account and peers
// (a real capture, sanitized), and its DNS config with MagicDNS routes.
func TestSignedInFixtures(t *testing.T) {
	c := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/localapi/v0/status":
			w.Write(fixture(t, "status-signedin.json"))
		case "/localapi/v0/dns-config":
			w.Write(fixture(t, "dns-config-signedin.json"))
		}
	})
	st, err := c.Status(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if st.BackendState != StateRunning || st.Self == nil || st.CurrentTailnet == nil || !st.CurrentTailnet.MagicDNSEnabled ||
		len(st.TailscaleIPs) != 2 || st.Self.KeyExpiry == nil || st.Self.DNSName == "" {
		t.Fatalf("self: %+v", st)
	}
	if u, ok := st.User[st.Self.UserID]; !ok || !strings.HasSuffix(u.LoginName, "@example.com") {
		t.Fatalf("user of self: %+v", st.User)
	}
	online, exits := 0, 0
	for key, p := range st.Peer {
		if !strings.HasPrefix(key, "nodekey:") || p.HostName == "" || len(p.TailscaleIPs) == 0 {
			t.Fatalf("peer %s: %+v", key, p)
		}
		if p.Online {
			online++
		}
		if p.ExitNodeOption {
			exits++
		}
	}
	if len(st.Peer) != 16 || online != 10 || exits == 0 {
		t.Fatalf("peers %d, online %d, exit options %d", len(st.Peer), online, exits)
	}
	d, err := c.DNSConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !d.Proxied || len(d.Routes["ts.net."]) == 0 || len(d.CertDomains) != 1 {
		t.Fatalf("dns-config: %+v", d)
	}
}

// EditPrefs sends only what is marked, and the answer's key material is
// never decoded.
func TestEditPrefsSendsMask(t *testing.T) {
	var sent map[string]any
	c := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			http.Error(w, "want PATCH", http.StatusMethodNotAllowed)
			return
		}
		json.NewDecoder(r.Body).Decode(&sent)
		w.Write(fixture(t, "prefs.json"))
	})
	off := false
	p, err := c.EditPrefs(context.Background(), &MaskedPrefs{
		Prefs:         Prefs{CorpDNS: false, AutoUpdate: AutoUpdatePrefs{Check: false, Apply: &off}},
		CorpDNSSet:    true,
		AutoUpdateSet: AutoUpdatePrefsMask{CheckSet: true, ApplySet: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sent["CorpDNSSet"] != true || sent["WantRunningSet"] != nil || sent["Config"] != nil {
		t.Fatalf("mask sent: %v", sent)
	}
	if mask, _ := sent["AutoUpdateSet"].(map[string]any); mask["CheckSet"] != true || mask["ApplySet"] != true {
		t.Fatalf("auto-update mask sent: %v", sent["AutoUpdateSet"])
	}
	if p.CorpDNS || p.AutoUpdate.Check || p.AutoUpdate.Apply == nil || *p.AutoUpdate.Apply || p.Hostname != "etm-fixture" {
		t.Fatalf("prefs: %+v", p)
	}
}

func TestErrorKinds(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		call    func(*Client) error
		kind    ErrorKind
		msg     string
	}{
		{"no netmap", serve(fixture(t, "dns-config-nonetmap.txt"), 503),
			func(c *Client) error { _, err := c.DNSConfig(context.Background()); return err }, ErrNoNetmap, "no netmap"},
		{"rejected pref", serve(fixture(t, "prefs-rejected.json"), 400),
			func(c *Client) error { _, err := c.EditPrefs(context.Background(), &MaskedPrefs{}); return err },
			ErrRejected, "non-address bits"},
		{"denied", serve([]byte("access denied\n"), 403),
			func(c *Client) error { return c.Logout(context.Background()) }, ErrDenied, "access denied"},
		{"old tailscaled", serve([]byte("404 page not found\n"), 404),
			func(c *Client) error { _, err := c.DNSQuery(context.Background(), "x", ""); return err }, ErrNotFound, ""},
		{"server", serve([]byte("boom\n"), 500),
			func(c *Client) error { return c.LoginInteractive(context.Background()) }, ErrServer, "boom"},
		{"garbled", serve([]byte("{not json"), 200),
			func(c *Client) error { _, err := c.Status(context.Background(), true); return err }, ErrParse, ""},
		{"hung", func(w http.ResponseWriter, r *http.Request) { time.Sleep(3 * time.Second) },
			func(c *Client) error { _, err := c.Prefs(context.Background()); return err }, ErrTimeout, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := fakeAPI(t, tc.handler)
			c.Timeout = 300 * time.Millisecond
			err := tc.call(c)
			if KindOf(err) != tc.kind {
				t.Fatalf("kind %v (%v), want %v", KindOf(err), err, tc.kind)
			}
			if tc.msg != "" && !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("error %q lacks %q", err, tc.msg)
			}
		})
	}
}

func TestMissingSocketIsUnavailable(t *testing.T) {
	c := &Client{Socket: filepath.Join(t.TempDir(), "gone.sock")}
	if _, err := c.Status(context.Background(), false); KindOf(err) != ErrUnavailable {
		t.Fatalf("kind %v (%v), want unavailable", KindOf(err), err)
	}
}

// An auth key must not come back in an error, even when tailscaled echoes
// the request (secrets never travel).
func TestStartNeverLeaksAuthKey(t *testing.T) {
	// Made-up keys are split ("tskey-" + "auth-…") so secret scanners do not report them.
	const key = "tskey-" + "auth-kAbC123CNTRL-0123456789abcdef"
	c := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		http.Error(w, "bad start: "+string(body), http.StatusInternalServerError)
	})
	err := c.Start(context.Background(), Options{AuthKey: key})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "kAbC123") {
		t.Fatalf("error leaks the key: %v", err)
	}
	if got := Redact("x privkey:abcdef0123 y nlpriv:9f"); strings.Contains(got, "abcdef") || strings.Contains(got, "9f") {
		t.Fatalf("Redact left key material: %q", got)
	}
}

func TestWatchIPNBusInitial(t *testing.T) {
	c := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("mask") != "16518" {
			http.Error(w, "bad mask "+r.URL.RawQuery, http.StatusBadRequest)
			return
		}
		w.Write(fixture(t, "watch-initial.jsonl"))
	})
	wt, err := c.WatchIPNBus(context.Background(), WatchInitialState|WatchInitialPrefs|WatchInitialHealth|WatchInitialStatus)
	if err != nil {
		t.Fatal(err)
	}
	defer wt.Close()
	n, err := wt.Next()
	if err != nil {
		t.Fatal(err)
	}
	if n.State == nil || n.State.String() != string(StateNeedsLogin) || n.Prefs == nil || n.Prefs.Hostname != "etm-fixture" ||
		n.InitialStatus == nil || n.InitialStatus.BackendState != StateNeedsLogin || n.BrowseToURL != nil {
		t.Fatalf("notify: %+v", n)
	}
	if n.Health == nil || n.Health.Warnings["wantrunning-false"].Severity != "low" {
		t.Fatalf("health: %+v", n.Health)
	}
	if _, err := wt.Next(); KindOf(err) != ErrUnreachable {
		t.Fatalf("end of stream: %v", err)
	}
}

func TestDNSQueryRawAnswer(t *testing.T) {
	c := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "example.com" || r.URL.Query().Get("type") != "A" {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		w.Write(fixture(t, "dns-query.json"))
	})
	res, err := c.DNSQuery(context.Background(), "example.com", "A")
	if err != nil {
		t.Fatal(err)
	}
	var p dnsmessage.Parser
	if _, err := p.Start(res.Bytes); err != nil {
		t.Fatal(err)
	}
	q, err := p.Question()
	if err != nil || q.Name.String() != "example.com." || q.Type != dnsmessage.TypeA {
		t.Fatalf("question %+v, %v", q, err)
	}
}

func TestDERPMap(t *testing.T) {
	c := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/localapi/v0/derpmap" || r.Method != http.MethodGet {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		w.Write([]byte(`{"Regions":{"1":{"RegionID":1,"RegionCode":"nyc","RegionName":"New York","Nodes":[{"Name":"1a","RegionID":1,"HostName":"derp1a.tailscale.com","IPv4":"192.0.2.10"}]},"2":{"RegionID":2,"RegionCode":"tok","Nodes":[{"Name":"2a","RegionID":2,"HostName":"derp2a.tailscale.com","IPv4":"198.51.100.20"}]}}}`))
	})
	m, err := c.DERPMap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Regions) != 2 || m.Regions[1] == nil || m.Regions[1].RegionCode != "nyc" || len(m.Regions[1].Nodes) != 1 || m.Regions[1].Nodes[0].IPv4 != "192.0.2.10" {
		t.Fatalf("DERPMap: %+v", m)
	}
}
