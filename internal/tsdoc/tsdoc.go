// Package tsdoc reads the raw TOML document of a Tailscale network: how its
// tailscaled runs (userspace or TUN, port, proxies) and the preferences
// the daemon enforces on it (name, routes, exit-node offer, shields).
//
// Like EasyTier documents (internal/configdoc), the text is the source of
// truth and is never re-serialized; this package only validates it and
// projects it into Settings. Unknown keys are refused, so a typo never
// silently does nothing. Exit-node choice, sign-in and DNS are not here:
// they live in the daemon (PLAN.md D3, D5, D7).
package tsdoc

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
)

// Mode is how a tailscaled reaches the computer's network stack.
type Mode string

const (
	// ModeUserspace runs without privileges (--tun=userspace-networking):
	// programs reach the tailnet through the instance's proxies.
	ModeUserspace Mode = "userspace"
	// ModeTUN creates a virtual network device for the whole computer; only
	// the privileged helper runs it, one per computer.
	ModeTUN Mode = "tun"
)

// Settings is a validated Tailscale document.
type Settings struct {
	Mode Mode
	// Hostname is the node's name in the tailnet ("": the computer's name).
	Hostname string
	// Port is the UDP port for direct connections (0: any free one).
	Port uint16
	// SOCKS5 and HTTPProxy are loopback listen addresses for programs
	// (userspace mode; invalid zero value: none).
	SOCKS5, HTTPProxy netip.AddrPort
	AcceptRoutes      bool
	AdvertiseRoutes   []netip.Prefix
	AdvertiseExitNode bool
	ShieldsUp         bool
	// ControlURL is a custom control server such as Headscale ("":
	// Tailscale's own); it takes effect at the next sign-in (PLAN.md D9).
	ControlURL string
}

// raw mirrors the document; pointers tell a missing key from a zero value.
type raw struct {
	Mode              *string  `toml:"mode"`
	Hostname          string   `toml:"hostname"`
	Port              *int64   `toml:"port"`
	SOCKS5            string   `toml:"socks5"`
	HTTPProxy         string   `toml:"http_proxy"`
	AcceptRoutes      bool     `toml:"accept_routes"`
	AdvertiseRoutes   []string `toml:"advertise_routes"`
	AdvertiseExitNode bool     `toml:"advertise_exit_node"`
	ShieldsUp         bool     `toml:"shields_up"`
	ControlURL        string   `toml:"control_url"`
}

// Parse validates a Tailscale document.
// Returns: the settings, or a *configdoc.ValidateError naming the key (or
// the TOML position) that is wrong.
func Parse(text string) (Settings, error) {
	var r raw
	dec := toml.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) && len(strict.Errors) > 0 {
			key := strings.Join(strict.Errors[0].Key(), ".")
			return Settings{}, &configdoc.ValidateError{Field: key, Err: errors.New("is not a Tailscale network setting")}
		}
		return Settings{}, &configdoc.ValidateError{Err: err}
	}
	s := Settings{Mode: ModeUserspace, AcceptRoutes: r.AcceptRoutes, AdvertiseExitNode: r.AdvertiseExitNode, ShieldsUp: r.ShieldsUp}
	if r.Mode != nil {
		s.Mode = Mode(*r.Mode)
		if s.Mode != ModeUserspace && s.Mode != ModeTUN {
			return Settings{}, invalid("mode", `must be "userspace" or "tun"`)
		}
	}
	if err := checkHostname(r.Hostname); err != nil {
		return Settings{}, invalid("hostname", err.Error())
	}
	s.Hostname = r.Hostname
	if r.Port != nil {
		if *r.Port < 0 || *r.Port > 65535 {
			return Settings{}, invalid("port", "must be between 0 and 65535")
		}
		s.Port = uint16(*r.Port)
	}
	var err error
	if s.SOCKS5, err = proxyAddr(r.SOCKS5, s.Mode); err != nil {
		return Settings{}, invalid("socks5", err.Error())
	}
	if s.HTTPProxy, err = proxyAddr(r.HTTPProxy, s.Mode); err != nil {
		return Settings{}, invalid("http_proxy", err.Error())
	}
	if s.SOCKS5.IsValid() && s.SOCKS5 == s.HTTPProxy {
		return Settings{}, invalid("http_proxy", "must not use the same address as socks5")
	}
	for _, v := range r.AdvertiseRoutes {
		p, err := netip.ParsePrefix(strings.TrimSpace(v))
		switch {
		case err != nil:
			return Settings{}, invalid("advertise_routes", fmt.Sprintf("%q is not a network such as 192.168.1.0/24", v))
		case p.Bits() == 0:
			return Settings{}, invalid("advertise_routes", "use advertise_exit_node to offer all traffic")
		case p != p.Masked():
			return Settings{}, invalid("advertise_routes", fmt.Sprintf("%q has host bits set; did you mean %s?", v, p.Masked()))
		}
		if !slices.Contains(s.AdvertiseRoutes, p) {
			s.AdvertiseRoutes = append(s.AdvertiseRoutes, p)
		}
	}
	if s.ControlURL, err = controlURL(r.ControlURL); err != nil {
		return Settings{}, invalid("control_url", err.Error())
	}
	return s, nil
}

// controlURL validates a custom control server: HTTPS (plain HTTP only on
// this computer), no user name or password in it, no query. Tailscale's
// own server names normalize to "".
func controlURL(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return "", errors.New(`must be a URL such as "https://headscale.example.com"`)
	}
	switch {
	case u.User != nil:
		return "", errors.New("must not contain a user name or password")
	case u.RawQuery != "" || u.Fragment != "":
		return "", errors.New("must not have a query or fragment")
	case u.Scheme == "https":
	case u.Scheme == "http" && isLoopbackHost(u.Hostname()):
	case u.Scheme == "http":
		return "", errors.New("must use https (http only for a server on this computer)")
	default:
		return "", errors.New("must start with https://")
	}
	out := strings.TrimRight(u.String(), "/")
	if IsDefaultControl(out) {
		return "", nil
	}
	return out, nil
}

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.IsLoopback()
}

// defaultControls are Tailscale's own control server names.
var defaultControls = []string{"https://controlplane.tailscale.com", "https://login.tailscale.com"}

// IsDefaultControl reports whether a control URL from tailscaled's
// preferences (or a document) means Tailscale's own server.
func IsDefaultControl(u string) bool {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	return u == "" || slices.Contains(defaultControls, u)
}

// SameControl reports whether two control URLs name the same server.
func SameControl(a, b string) bool {
	if IsDefaultControl(a) || IsDefaultControl(b) {
		return IsDefaultControl(a) && IsDefaultControl(b)
	}
	return strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

// ControlHost is the host a control URL names ("" for Tailscale's own).
func ControlHost(u string) string {
	if IsDefaultControl(u) {
		return ""
	}
	if p, err := url.Parse(u); err == nil {
		return p.Host
	}
	return u
}

func invalid(field, msg string) error {
	return &configdoc.ValidateError{Field: field, Err: errors.New(msg)}
}

// checkHostname accepts what tailscaled would turn into a node name: any
// printable text up to 63 bytes (tailscaled shortens and sanitizes it).
func checkHostname(h string) error {
	if !utf8.ValidString(h) || len(h) > 63 {
		return errors.New("must be at most 63 bytes of text")
	}
	for _, r := range h {
		if unicode.IsControl(r) {
			return errors.New("must not contain control characters")
		}
	}
	return nil
}

// proxyAddr validates a proxy listen address: loopback only, so a proxy
// into the tailnet is never offered to the local network, and only in
// userspace mode, where programs need it.
func proxyAddr(v string, mode Mode) (netip.AddrPort, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return netip.AddrPort{}, nil
	}
	ap, err := netip.ParseAddrPort(v)
	switch {
	case err != nil:
		return netip.AddrPort{}, errors.New(`must be an address and port such as "127.0.0.1:1055"`)
	case !ap.Addr().IsLoopback():
		return netip.AddrPort{}, errors.New("must be a loopback address (127.0.0.1 or ::1), so only this computer can use it")
	case ap.Port() == 0:
		return netip.AddrPort{}, errors.New("needs a port")
	case mode != ModeUserspace:
		return netip.AddrPort{}, errors.New(`is only used in "userspace" mode`)
	}
	return ap, nil
}

// SetHostname sets the node's name in a document ("": the computer's
// name), rewriting only that value (or adding the key) so the rest of the
// text stays as it is.
// Returns: the new text, or a *configdoc.ValidateError for a name
// tailscaled would not take (the document is left unchanged).
func SetHostname(text, name string) (string, error) {
	out, err := configdoc.SetString(text, "hostname", strings.TrimSpace(name))
	if err != nil {
		return "", err
	}
	if _, err := Parse(out); err != nil {
		return "", err
	}
	return out, nil
}

// exitRoutes are the routes that offer this node as an exit node.
var exitRoutes = []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0")}

// Prefs are the preferences the daemon enforces on the network's
// tailscaled.
// Returns: only the fields the document decides, plus the managed ones:
// MagicDNS answers inside tailscaled only in userspace mode (CorpDNS; the
// TUN instance leaves DNS to MyGo DNS, PLAN.md D5), Tailscale's own
// updater is off (the core manager updates managed instances), and
// unattended mode is on (ForceDaemon: on Windows tailscaled otherwise
// disconnects whenever the daemon has no request open; no effect
// elsewhere).
// Notes: WantRunning, the exit node and the control server are not
// document settings; the engine and the sign-in flow set them.
func Prefs(s Settings) tailscaleadapter.MaskedPrefs {
	routes := slices.Clone(s.AdvertiseRoutes)
	if s.AdvertiseExitNode {
		routes = append(routes, exitRoutes...)
	}
	if routes == nil {
		routes = []netip.Prefix{}
	}
	off := false
	return tailscaleadapter.MaskedPrefs{
		Prefs: tailscaleadapter.Prefs{
			Hostname:        s.Hostname,
			RouteAll:        s.AcceptRoutes,
			AdvertiseRoutes: routes,
			ShieldsUp:       s.ShieldsUp,
			CorpDNS:         s.Mode == ModeUserspace,
			ForceDaemon:     true,
			AutoUpdate:      tailscaleadapter.AutoUpdatePrefs{Check: false, Apply: &off},
		},
		HostnameSet:        true,
		RouteAllSet:        true,
		AdvertiseRoutesSet: true,
		ShieldsUpSet:       true,
		CorpDNSSet:         true,
		ForceDaemonSet:     true,
		AutoUpdateSet:      tailscaleadapter.AutoUpdatePrefsMask{CheckSet: true, ApplySet: true},
	}
}

// Holds reports whether prefs already carry every enforced value of want
// (so no PATCH is needed).
func Holds(have tailscaleadapter.Prefs, want tailscaleadapter.MaskedPrefs) bool {
	w := want.Prefs
	apply := have.AutoUpdate.Apply != nil && !*have.AutoUpdate.Apply
	return have.Hostname == w.Hostname && have.RouteAll == w.RouteAll && have.ShieldsUp == w.ShieldsUp &&
		have.CorpDNS == w.CorpDNS && have.ForceDaemon && !have.AutoUpdate.Check && apply &&
		sameRoutes(have.AdvertiseRoutes, w.AdvertiseRoutes)
}

func sameRoutes(a, b []netip.Prefix) bool {
	if len(a) != len(b) {
		return false
	}
	for _, p := range a {
		if !slices.Contains(b, p) {
			return false
		}
	}
	return true
}

// Template is the document a new Tailscale network starts with; the user
// edits it as raw text like any other.
func Template() string {
	return `# A Tailscale network: this computer joins a tailnet with an identity of
# its own. Signing in happens after the first connect.

# "userspace" needs no administrator rights: programs reach the tailnet
# through the proxies below. "tun" gives the whole computer a virtual
# network device (privileged helper only, one such network per computer).
mode = "userspace"

# This computer's name in the tailnet ("" uses the computer's name).
hostname = ""

# UDP port for direct connections (0 picks a free one at each start).
port = 0

# Proxies for programs on this computer, userspace mode only
# (for example "127.0.0.1:1055"; "" for none).
socks5 = ""
http_proxy = ""

# Use the subnet routes other nodes share.
accept_routes = false
# Share local networks with the tailnet, for example ["192.168.1.0/24"].
advertise_routes = []
# Offer this computer as an exit node.
advertise_exit_node = false
# Refuse every incoming connection.
shields_up = false

# Advanced: a control server of your own, such as Headscale
# ("https://headscale.example.com"; "" is Tailscale's own). Whoever runs it
# decides which devices this computer can reach. Takes effect at the next
# sign-in.
control_url = ""
`
}
