// Package localapi is the protocol between the GUI (and the control CLI)
// and the daemon. The daemon owns networks, cores, health and recovery; the
// clients read state and send commands.
//
// Transport: a Unix domain socket, newline-delimited JSON. A request names
// the protocol version; a mismatch fails instead of guessing. Most
// requests are one request and one response per connection; a session
// (RequestSessionAttach) keeps its connection open and receives pushed
// updates until either side closes it.
package localapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/certmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	ts "github.com/YuanZhe-99/Easytier-MyGo/internal/tailscaleadapter"
)

// ProtocolVersion is bumped when a request or response changes meaning.
// Version 2 replaced the inherited single/manifest protocol.
const ProtocolVersion = 2

// SocketEnv overrides the socket path (tests, development).
const SocketEnv = "EASYTIER_MYGO_SOCKET"

// UserSocketPath is the no-privileges daemon's per-user socket:
// $EASYTIER_MYGO_SOCKET, else a per-user runtime directory
// ($XDG_RUNTIME_DIR on Linux, the temporary directory on macOS,
// %LOCALAPPDATA% on Windows) + easytier-mygo/ctl.sock.
func UserSocketPath() string {
	if p := os.Getenv(SocketEnv); p != "" {
		return p
	}
	return filepath.Join(userRuntimeDir(), "easytier-mygo", "ctl.sock")
}

// RequestType enumerates the daemon's commands.
type RequestType string

const (
	RequestInfo           RequestType = "info"           // daemon identity and mode
	RequestNetworks       RequestType = "networks"       // every network's status
	RequestDetail         RequestType = "detail"         // one network: peers, routes
	RequestTraffic        RequestType = "traffic"        // one network's samples after Since
	RequestEvents         RequestType = "events"         // recent health events
	RequestConfigGet      RequestType = "config.get"     // raw document (holds the secret)
	RequestConfigSave     RequestType = "config.save"    // conflict-checked save
	RequestNetworkCreate  RequestType = "network.create" // Name + Text
	RequestNetworkDelete  RequestType = "network.delete"
	RequestNetworkRename  RequestType = "network.rename"
	RequestMiniCopy       RequestType = "network.mini-copy"       // a copy of Network for EasyTier mini
	RequestConnect        RequestType = "network.connect"         // run (applies the saved document if never applied)
	RequestDisconnect     RequestType = "network.disconnect"      // user stop
	RequestSleep          RequestType = "network.sleep"           // enter on-demand standby (engine off, routes kept)
	RequestWake           RequestType = "network.wake"            // wake from on-demand standby
	RequestApply          RequestType = "network.apply"           // restart with the saved document
	RequestRetry          RequestType = "network.retry"           // re-authorize automatic recovery
	RequestNetworkChanged RequestType = "network.changed"         // check active Android workers after a physical link change
	RequestVPNAccess      RequestType = "vpn.access"              // apply the host's current Android consent gate
	RequestNodeIDChanged  RequestType = "nodeid.changed"          // propagate converged Android NodeID across daemon, bridge, and GUI
	RequestRestore        RequestType = "network.restore"         // policy resume with the saved recovery budget
	RequestExitAutoRoute  RequestType = "network.exit-auto-route" // Network + AutoRoute
	RequestExitNodeTest   RequestType = "network.exit-test"       // Network: probe internet connectivity
	RequestNetworkCore    RequestType = "network.core"            // Network + Tag: the Tailscale version it runs on ("": newest installed)
	RequestIdentity       RequestType = "network.identity"        // Network: a stopped Tailscale network's identity, to move it (Response.Identity)
	RequestTSLogin        RequestType = "tailscale.login"         // Network + Login: sign a running Tailscale network in (Response.Login)
	RequestTSLogout       RequestType = "tailscale.logout"        // Network: sign out, or cancel a pending sign-in
	RequestExitList       RequestType = "exit.list"               // the computer's exit node and every candidate (Response.Exit)
	RequestExitSet        RequestType = "exit.set"                // Exit: choose the computer's exit node (Network "": none)
	RequestSettingsGet    RequestType = "settings.get"
	RequestSettingsSet    RequestType = "settings.set"
	RequestSessionAttach  RequestType = "session.attach" // streaming; see package doc
	RequestSessionWatch   RequestType = "session.watch"  // which networks a session displays
	RequestCores          RequestType = "cores"          // installed cores
	RequestReleases       RequestType = "cores.releases" // official releases (Pre: include pre-releases)
	RequestCoreInstall    RequestType = "cores.install"  // download and verify Tag
	RequestCoreRemove     RequestType = "cores.remove"
	RequestCoreUpdates    RequestType = "cores.updates" // what each engine's unattended update last did (Response.Updates)
	RequestCoreAdd        RequestType = "cores.add"     // custom build: Name, Text = directory (user daemon only)
	RequestShutdown       RequestType = "shutdown"
	RequestHelperUpdate   RequestType = "helper.update" // Text = app directory with a signed bundle

	// Certificates (internal/certmanager); every one is write tier.
	RequestCertStatus     RequestType = "cert.status"
	RequestCertCAGenerate RequestType = "cert.ca.generate" // Cert.CA, Cert.Replace; then every job is checked
	RequestCertCAImport   RequestType = "cert.ca.import"   // Cert.CertPEM + Cert.KeyPEM, Cert.Replace; same
	RequestCertCAExport   RequestType = "cert.ca.export"   // Cert.WithKey also returns the private key
	RequestCertJobSet     RequestType = "cert.job.set"     // Cert.Job (added, or replaced by ID), then checked
	RequestCertJobRemove  RequestType = "cert.job.remove"  // Cert.JobID; its files stay on disk
	RequestCertRenew      RequestType = "cert.renew"       // Cert.JobID ("": every job), Cert.Force

	// MyGo DNS (internal/dnsmanager); every one is write tier.
	RequestDNSStatus RequestType = "dns.status" // Response.DNS
	RequestDNSSet    RequestType = "dns.set"    // DNS.Settings; running networks restart when EasyTier's own DNS turns on or off
	RequestDNSQuery  RequestType = "dns.query"  // DNS.Name, DNS.Type: answered as the resolver would
	RequestDNSBind   RequestType = "dns.bind"   // DNS.Name (a legacy name) stays with Network
	RequestDNSLabel  RequestType = "dns.label"  // Network's names move to <DNS.Label>.mygo.internal ("": follow its name)

	// RequestComputers lists the MyGo computers seen on active networks, their
	// paths, advertised sibling services, and multi-path balancing status
	// (Response.Computers).
	RequestComputers RequestType = "computers"
	// RequestAppAssistant returns the live status of the App Network Assistant
	// bridge (Response.AppAssistant).
	RequestAppAssistant RequestType = "app.assistant"
	// RequestCoreLogs returns redacted core.log tails per network for
	// diagnostics export (Response.CoreLogs).
	RequestCoreLogs RequestType = "core.logs"
)

// ErrorCode classifies a failed request for clients that react to it.
type ErrorCode string

const (
	CodeNotFound      ErrorCode = "not-found"
	CodeConflict      ErrorCode = "conflict"       // the document changed since it was loaded
	CodeInvalidConfig ErrorCode = "invalid-config" // parse or --check-config failure
	CodeNeedsHelper   ErrorCode = "needs-helper"   // a TUN network without privileges
	CodeForbidden     ErrorCode = "forbidden"
	CodeBusy          ErrorCode = "busy"
	CodeNeedsAdmin    ErrorCode = "needs-admin" // the helper needs administrator approval (pkexec)
)

// Request is one command.
type Request struct {
	Version   int          `json:"version"`
	Type      RequestType  `json:"type"`
	Network   string       `json:"network,omitempty"`
	Name      string       `json:"name,omitempty"`
	Text      string       `json:"text,omitempty"`
	Expected  string       `json:"expected,omitempty"` // revision the edit started from
	Since     uint64       `json:"since,omitempty"`    // traffic sequence
	Session   string       `json:"session,omitempty"`
	Watch     []string     `json:"watch,omitempty"`      // network IDs on screen
	Hidden    bool         `json:"hidden,omitempty"`     // true while the client window is not visible; suppresses periodic pushes
	Tag       string       `json:"tag,omitempty"`        // core release tag
	Pre       bool         `json:"pre,omitempty"`        // include pre-releases
	Mini      bool         `json:"mini,omitempty"`       // releases and installs of EasyTier mini
	AutoRoute bool         `json:"auto_route,omitempty"` // network.exit-auto-route
	Settings  *Settings    `json:"settings,omitempty"`
	Cert      *CertRequest `json:"cert,omitempty"`
	DNS       *DNSRequest  `json:"dns,omitempty"`
	// Engine selects the engine of network.create ("": easytier) and the
	// cores.* requests ("tailscale": Tailscale cores, Tag a version).
	Engine string `json:"engine,omitempty"`
	// Build asks cores.install for a Tailscale version to be compiled on
	// this computer from Tailscale's tagged source instead of downloaded
	// (macOS and Linux; takes minutes). cores.add with Engine "tailscale"
	// copies in Homebrew's tailscaled instead of an EasyTier build.
	Build bool `json:"build,omitempty"`
	// Identity is a Tailscale network's tailscaled.state moved from the
	// other daemon with network.create (a run-mode change). It holds the
	// node's private keys: never logged, stored only as the identity.
	Identity []byte `json:"identity,omitempty"`
	// Login carries tailscale.login's arguments.
	Login *LoginRequest `json:"login,omitempty"`
	// Exit carries exit.set's choice (Network "" clears it).
	Exit *ExitChoice `json:"exit,omitempty"`
}

// DNSRequest carries the arguments of the dns.* requests.
type DNSRequest struct {
	Settings *dnsmanager.Settings `json:"settings,omitempty"`
	Name     string               `json:"name,omitempty"`
	Type     string               `json:"type,omitempty"` // A (default), AAAA, PTR, …
	Label    string               `json:"label,omitempty"`
}

// CertRequest carries the arguments of the cert.* requests.
type CertRequest struct {
	CA      *certmanager.CAOptions `json:"ca,omitempty"`
	CertPEM string                 `json:"cert_pem,omitempty"`
	KeyPEM  string                 `json:"key_pem,omitempty"` // a CA key: never logged
	// Replace allows a new CA when one exists (every certificate is re-issued).
	Replace bool             `json:"replace,omitempty"`
	WithKey bool             `json:"with_key,omitempty"`
	Job     *certmanager.Job `json:"job,omitempty"`
	JobID   string           `json:"job_id,omitempty"`
	Force   bool             `json:"force,omitempty"`
}

// Response is one answer, or one pushed frame of a session.
type Response struct {
	Version  int             `json:"version"`
	OK       bool            `json:"ok"`
	Error    string          `json:"error,omitempty"`
	Code     ErrorCode       `json:"code,omitempty"`
	Info     *Info           `json:"info,omitempty"`
	Networks []NetworkStatus `json:"networks,omitempty"`
	Detail   *NetworkDetail  `json:"detail,omitempty"`
	Config   *ConfigDoc      `json:"config,omitempty"`
	Traffic  []TrafficPoint  `json:"traffic,omitempty"`
	Events   []health.Event  `json:"events,omitempty"`
	Settings *Settings       `json:"settings,omitempty"`
	Cores    []CoreInfo      `json:"cores,omitempty"`
	Releases []ReleaseInfo   `json:"releases,omitempty"`
	// TailscaleAPI describes the daemon's adapter once, even for an empty core list.
	TailscaleAPI TailscaleAPI `json:"tailscale_api,omitzero"`
	// BuildTools is how many bytes Build here's kept tools use, with the
	// Tailscale cores list (0: none kept).
	BuildTools int64 `json:"build_tools,omitempty"`
	// Updates answers cores.updates.
	Updates []CoreUpdateStatus `json:"updates,omitempty"`
	Push    *Push              `json:"push,omitempty"`
	// Created and Removed answer RequestMiniCopy: the new network and the
	// settings left out of it (configdoc feature IDs).
	Created string   `json:"created,omitempty"`
	Removed []string `json:"removed,omitempty"`
	// Cert answers the cert.* requests; CertExport answers cert.ca.export.
	Cert       *certmanager.Status `json:"cert,omitempty"`
	CertExport *certmanager.Export `json:"cert_export,omitempty"`
	// ExitTest answers RequestExitNodeTest.
	ExitTest *ExitTestResult `json:"exit_test,omitempty"`
	// DNS answers the dns.* requests; DNSQuery answers dns.query.
	DNS      *dnsmanager.Status   `json:"dns,omitempty"`
	DNSQuery *dnsmanager.QueryLog `json:"dns_query,omitempty"`
	// Identity answers network.identity: a Tailscale network's
	// tailscaled.state (private keys; see Request.Identity).
	Identity []byte `json:"identity,omitempty"`
	// Login answers tailscale.login.
	Login *LoginResult `json:"login,omitempty"`
	// Exit answers exit.list and exit.set.
	Exit *ExitPage `json:"exit,omitempty"`
	// Computers answers computers.
	Computers *Computers `json:"computers,omitempty"`
	// AppAssistant answers app.assistant.
	AppAssistant *AppAssistantStatus `json:"app_assistant,omitempty"`
	// CoreLogs answers core.logs: network ID -> scrubbed core.log tail lines.
	CoreLogs map[string][]string `json:"core_logs,omitempty"`
}

// TailscaleAccount is the account and node of a Tailscale network.
type TailscaleAccount struct {
	// State is tailscaled's backend state ("NeedsLogin", "Running", …).
	State string `json:"state"`
	// LoginName and DisplayName name the signed-in user; Tailnet the
	// tailnet; NodeName the node's MagicDNS name (no trailing dot).
	LoginName   string `json:"login_name,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Tailnet     string `json:"tailnet,omitempty"`
	NodeName    string `json:"node_name,omitempty"`
	// CertDomain is NodeName while the tailnet offers HTTPS certificates
	// (Let's Encrypt through tailscaled); "" when they are off.
	CertDomain string `json:"cert_domain,omitempty"`
	// KeyExpiry is when the node key expires (nil: never, or not signed
	// in); Expired reports that it has.
	KeyExpiry *time.Time `json:"key_expiry,omitempty"`
	Expired   bool       `json:"expired,omitempty"`
	// ControlHost is the custom control server in use ("": Tailscale's
	// own). ControlChanged reports that the document names another one,
	// which takes effect at the next sign-in.
	ControlHost    string `json:"control_host,omitempty"`
	ControlChanged bool   `json:"control_changed,omitempty"`
}

// LoginRequest carries tailscale.login's arguments.
type LoginRequest struct {
	// AuthKey signs in without a browser: a secret, used once, never
	// stored or logged.
	AuthKey string `json:"auth_key,omitempty"`
	// Force asks for a new sign-in of a signed-in node.
	Force bool `json:"force,omitempty"`
}

// LoginResult answers tailscale.login. AuthURL goes only to the caller.
type LoginResult struct {
	State         string `json:"state"`
	AuthURL       string `json:"auth_url,omitempty"`
	NeedsApproval bool   `json:"needs_approval,omitempty"`
	Done          bool   `json:"done,omitempty"`
}

// TailscaleAPI distinguishes the HTTP interface version from its reference implementation.
type TailscaleAPI struct {
	Version   string `json:"version"`
	Reference string `json:"reference"`
}

// TailscaleContract reports the adapter compiled into this build.
func TailscaleContract() TailscaleAPI {
	return TailscaleAPI{Version: ts.LocalAPIVersion, Reference: ts.ReferenceVersion}
}

// CoreInfo describes an installed core. Only EasyTier reports a tested flag.
type CoreInfo struct {
	Tag      string `json:"tag"`    // release tag, "bundled", or a custom name
	Source   string `json:"source"` // bundled, official, custom
	Tested   *bool  `json:"tested,omitempty"`
	Pre      bool   `json:"pre,omitempty"`
	Selected bool   `json:"selected,omitempty"`
	// Mini marks an EasyTier mini core; networks made for mini run on the
	// newest one (InUse), never on the selected core.
	Mini  bool `json:"mini,omitempty"`
	InUse bool `json:"in_use,omitempty"`
	// Engine is "tailscale" for a Tailscale core (Tag is its version, Pre
	// marks the unstable track, InUse a network running on it).
	Engine string `json:"engine,omitempty"`
}

// IsTested reports the EasyTier compatibility flag, including older daemon responses.
func (c CoreInfo) IsTested() bool { return c.Tested != nil && *c.Tested }

// ReleaseInfo describes a release offered for installation or a local build.
type ReleaseInfo struct {
	Tag        string    `json:"tag"`
	Prerelease bool      `json:"prerelease"`
	Published  time.Time `json:"published"`
	Size       int64     `json:"size"`
	Installed  bool      `json:"installed"`
	Mini       bool      `json:"mini,omitempty"`
	Tested     *bool     `json:"tested,omitempty"` // EasyTier only
	// Engine is "tailscale" for a Tailscale version (no date or size).
	Engine string `json:"engine,omitempty"`
	// NotBuilt marks Tailscale's newest stable version on macOS while
	// EasyTier MyGo has not published its build: it can be built on this
	// Mac (cores.install with build) but not downloaded yet.
	NotBuilt bool `json:"not_built,omitempty"`
}

// IsTested reports the EasyTier release's compatibility flag.
func (r ReleaseInfo) IsTested() bool { return r.Tested != nil && *r.Tested }

// Host names where a daemon runs.
type Host string

const (
	// HostUser is the no-privileges daemon, a child of the GUI.
	HostUser Host = "user"
	// HostHelper is the privileged helper registered with the OS.
	HostHelper Host = "helper"
	// HostAndroid is the daemon inside the Android app, whose networks run in
	// the app's process under one VPN (doc/en-us/android.md).
	HostAndroid Host = "android"
)

// Info describes the daemon.
type Info struct {
	Version   string    `json:"version"`
	Host      Host      `json:"host"`
	Access    Access    `json:"access"`
	StartedAt time.Time `json:"started_at"`
	// CoreVersion is the easytier-cli version the daemon uses.
	CoreVersion string `json:"core_version,omitempty"`
	// Privileged reports whether TUN networks can run.
	Privileged bool `json:"privileged"`
	// NodeID is this device's unified canonical 16-hex NodeID (aligned across
	// HostUser, HostHelper, and HostAndroid; format with FormatNodeID).
	NodeID string `json:"node_id,omitempty"`
	// Fusion reports the Fusion multi-network multiplexer status (nil when not loaded).
	Fusion *FusionStatus `json:"fusion,omitempty"`
	// AppAssistant reports the live App Network Assistant (mygo-netbridge/v1) status.
	AppAssistant *AppAssistantStatus `json:"app_assistant,omitempty"`
}

// AppDataplane names the active transport mode through which sibling MyGo
// applications reach EasyTier-MyGo's shared networks.
type AppDataplane string

const (
	// DataplaneOff reports that the App Network Assistant is disabled.
	DataplaneOff AppDataplane = "off"
	// DataplaneTUN reports that desktop traffic flows through TUN interfaces.
	DataplaneTUN AppDataplane = "tun"
	// DataplaneUserspaceSOCKS5 reports desktop userspace SOCKS5 bridging (no privileges / no_tun).
	DataplaneUserspaceSOCKS5 AppDataplane = "userspace_socks5"
	// DataplaneAndroidVPN reports Android Mode A with VpnService tun0 active.
	DataplaneAndroidVPN AppDataplane = "android_vpn"
	// DataplaneAndroidUserspace reports Android Mode B pure userspace hub (coexists with third-party VPNs).
	DataplaneAndroidUserspace AppDataplane = "android_userspace"
	// DataplaneStandby reports that active networks are currently in on-demand standby.
	DataplaneStandby AppDataplane = "standby"
)

// PeerService describes a local application service advertised by a verified
// MyGo computer over port 25880 or registered by a local sibling application.
type PeerService struct {
	AppID   string            `json:"app_id,omitempty"`
	AppName string            `json:"app_name,omitempty"`
	Service string            `json:"service"`
	Port    uint16            `json:"port"`
	Protos  []string          `json:"protos,omitempty"`
	Meta    map[string]string `json:"meta,omitempty"`
}

// ConnectedApp describes one sibling MyGo application currently attached to
// the App Network Assistant bridge.
type ConnectedApp struct {
	AppID       string        `json:"app_id"`
	AppName     string        `json:"app_name,omitempty"`
	PID         int           `json:"pid,omitempty"`
	UID         uint32        `json:"uid,omitempty"`
	Services    []PeerService `json:"services,omitempty"`
	ActiveLease bool          `json:"active_lease,omitempty"`
	LeaseReason string        `json:"lease_reason,omitempty"`
	ConnectedAt time.Time     `json:"connected_at,omitzero"`
}

// PowerTier names the active tier in Android's 3-tier power saving model.
type PowerTier string

const (
	// PowerTierActive (Tier 1): active UI/session lease, exit route, or KeepAwake.
	PowerTierActive PowerTier = "active"
	// PowerTierPassiveInbound (Tier 2): background zero-polling mode keeping
	// overlay sockets open for unsolicited inbound connections to registered
	// sibling app services.
	PowerTierPassiveInbound PowerTier = "passive_inbound"
	// PowerTierStandby (Tier 3): no running overlay engine.
	PowerTierStandby PowerTier = "standby"
)

// AppAssistantStatus summarizes the live state of the App Network Assistant
// (mygo-netbridge/v1) server for Desktop, Tray, Android UI, and CLI.
type AppAssistantStatus struct {
	Enabled             bool           `json:"enabled"`
	Ready               bool           `json:"ready"`
	Dataplane           AppDataplane   `json:"dataplane"`
	AndroidUserspaceHub bool           `json:"android_userspace_hub,omitempty"`
	VPNRevokedFallback  bool           `json:"vpn_revoked_fallback,omitempty"`
	PowerTier           PowerTier      `json:"power_tier,omitempty"`
	SocketPath          string         `json:"socket_path,omitempty"`
	Error               string         `json:"error,omitempty"`
	ConnectedCount      int            `json:"connected_count"`
	ActiveLeases        int            `json:"active_leases,omitempty"`
	Apps                []ConnectedApp `json:"apps,omitempty"`
}

// NetworkMode selects how EasyTier-MyGo manages multiple networks.
type NetworkMode string

const (
	// ModeIndependent gives each network its own virtual device (TUN) or
	// userspace proxy (Desktop default).
	ModeIndependent NetworkMode = "independent"
	// ModeFusion runs all participating networks in userspace behind one
	// EasyTier-MyGo managed TUN (helper/Android) or loopback proxy (no privileges).
	ModeFusion NetworkMode = "fusion"
)

// RouteConflict reports an exact peer IP or equal-length shared CIDR claimed by
// more than one running network in Fusion mode, resolved by NetworkPriority.
type RouteConflict struct {
	Target        string   `json:"target"`
	Winner        string   `json:"winner"`
	WinnerName    string   `json:"winner_name,omitempty"`
	Shadowed      []string `json:"shadowed"`
	ShadowedNames []string `json:"shadowed_names,omitempty"`
}

// FusionAdapter selects the desktop helper's TUN implementation and optional host addresses.
// Empty fields retain the native gVisor bridge and automatic selection.
type FusionAdapter struct {
	Backend string `json:"fusion_tun_backend,omitempty"`
	Stack   string `json:"fusion_stack,omitempty"`
	IPv4    string `json:"fusion_ipv4,omitempty"`
	IPv6    string `json:"fusion_ipv6,omitempty"`
}

// FusionStatus summarizes the Fusion network multiplexer's live state.
type FusionStatus struct {
	FusionAdapter
	SingStacks []string        `json:"sing_stacks,omitempty"`
	Warning    string          `json:"warning,omitempty"`
	Active     bool            `json:"active"`
	Mode       NetworkMode     `json:"mode"`
	Ingress    string          `json:"ingress,omitempty"`
	Device     string          `json:"device,omitempty"`
	ProxyAddr  string          `json:"proxy_addr,omitempty"`
	Error      string          `json:"error,omitempty"`
	Conflicts  []RouteConflict `json:"conflicts,omitempty"`
}

// Settings are the daemon's persisted options.
type Settings struct {
	FusionAdapter
	// Background keeps networks running without a GUI session (helper
	// only). Off means Follow GUI.
	Background bool `json:"background"`
	// Core selects the EasyTier core by tag ("" or "bundled": the bundled one).
	Core string `json:"core,omitempty"`
	// EasyTierUpdates and TailscaleUpdates are each engine's core update
	// policy (PLAN.md D6); the zero value checks and notifies only.
	EasyTierUpdates  CoreUpdatePolicy `json:"easytier_updates,omitzero"`
	TailscaleUpdates CoreUpdatePolicy `json:"tailscale_updates,omitzero"`
	// KeepTailscaleBuild keeps Build here's Go toolchain, Tailscale's
	// source and the build cache for the next build (macOS and Linux);
	// switching it off deletes them.
	KeepTailscaleBuild bool `json:"keep_tailscale_build,omitempty"`
	// NoBalance stops spreading connections to a computer seen on several
	// networks over all of them (off by default while Beta, i.e. NoBalance
	// starts true); NoBalanceComputers leaves out single computers (their
	// IDs). NoBalance omits omitempty so an explicit false persists.
	NoBalance          bool     `json:"no_balance"`
	NoBalanceComputers []string `json:"no_balance_computers,omitempty"`
	// NetworkMode chooses between independent per-network devices and unified
	// Fusion mode (empty uses the platform default: independent on desktop,
	// fusion on Android).
	NetworkMode NetworkMode `json:"network_mode,omitempty"`
	// NetworkPriority orders network IDs from highest to lowest priority when
	// resolving IP or subnet route conflicts in Fusion mode (and reverse PTR ties).
	NetworkPriority []string `json:"network_priority,omitempty"`
	// FusionProxy is the listen address for Desktop No-Privileges Fusion mode
	// (empty defaults to 127.0.0.1:10808).
	FusionProxy string `json:"fusion_proxy,omitempty"`
	// AppBridge enables the App Network Assistant (mygo-netbridge/v1) server
	// for sibling MyGo applications. Nil defaults to true (enabled); read with
	// AppBridgeEnabled and write with SetAppBridge.
	AppBridge *bool `json:"app_bridge,omitempty"`
	// AndroidUserspaceHub runs Android exclusively as an App Network Assistant
	// in userspace mode without claiming system VpnService (coexists with
	// third-party VPN apps such as Clash or Sing-box).
	AndroidUserspaceHub bool `json:"android_userspace_hub,omitempty"`
}

// AppBridgeEnabled reports whether the App Network Assistant server is enabled
// (defaulting to true when AppBridge is nil).
func (s Settings) AppBridgeEnabled() bool { return s.AppBridge == nil || *s.AppBridge }

// SetAppBridge records an explicit enabled/disabled choice for AppBridge.
func (s *Settings) SetAppBridge(on bool) { s.AppBridge = &on }

// CoreUpdatePolicy is one engine's update channel and whether this
// daemon installs its updates by itself.
type CoreUpdatePolicy struct {
	// PreRelease follows pre-releases too (EasyTier's pre-releases,
	// Tailscale's unstable track); off is the stable channel.
	PreRelease bool `json:"pre_release,omitempty"`
	// Auto downloads, verifies and installs the channel's newest release
	// once a day, confirms every network it restarts and rolls back when
	// one fails. Off by default.
	Auto bool `json:"auto,omitempty"`
	// Daily limits Auto to Hour (0–23, the computer's local time); off, the
	// daily check runs at any time, a day after the last one.
	Daily bool `json:"daily,omitempty"`
	Hour  int  `json:"hour,omitempty"`
	// Build makes Auto compile the newest stable release on this computer
	// (Build here) instead of downloading it. Tailscale only, on macOS and
	// Linux; pre-releases have no tagged source, so only the stable
	// channel is followed.
	Build bool `json:"build,omitempty"`
}

// CoreUpdateStatus is what the unattended update of one engine last did
// (cores.updates).
type CoreUpdateStatus struct {
	// Engine is "easytier" or "tailscale".
	Engine string `json:"engine"`
	// Checked is the last unattended check (zero: none yet).
	Checked time.Time `json:"checked,omitzero"`
	// Installed is the last version installed unattended, at InstalledAt;
	// Untested applies only to EasyTier and EasyTier mini.
	Installed   string    `json:"installed,omitempty"`
	InstalledAt time.Time `json:"installed_at,omitzero"`
	Untested    bool      `json:"untested,omitempty"`
	// Failed is a version that was rolled back (it is not tried again
	// until a newer one appears); Error says why, scrubbed. Error without
	// Failed is a download or verification that failed (tried again the
	// next day).
	Failed string `json:"failed,omitempty"`
	Error  string `json:"error,omitempty"`
	// Skipped says why the last check installed nothing it could have
	// ("custom-core": a custom EasyTier build is selected).
	Skipped string `json:"skipped,omitempty"`
	// Running marks a check or install in progress; Next is when the next
	// check is due (zero: automatic installs are off; now or earlier: due).
	// The app's own automatic install waits for both.
	Running bool      `json:"running,omitempty"`
	Next    time.Time `json:"next,omitzero"`
}

// State is the plain-language summary a client shows for a network.
type State string

const (
	StateStopped    State = "stopped"
	StateStandby    State = "standby"
	StateStarting   State = "starting"
	StateConnecting State = "connecting" // running, no address or no peers yet
	StateConnected  State = "connected"
	StateDegraded   State = "degraded" // running with an external or collector problem
	StateFailed     State = "failed"   // a local fault; recovery may be running
	StateUnknown    State = "unknown"
)

// NetworkStatus is one network's summary.
type NetworkStatus struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Engine is the network's engine ("easytier", mini included, or
	// "tailscale"); empty from a daemon older than 0.4.0 means easytier.
	Engine string `json:"engine,omitempty"`
	Run    bool   `json:"run"`
	State  State  `json:"state"`

	Level     health.Level         `json:"level"`
	Cause     health.Cause         `json:"cause"`
	Reason    string               `json:"reason,omitempty"`
	Lifecycle health.Lifecycle     `json:"lifecycle"`
	Recovery  health.RecoveryState `json:"recovery"`

	NetworkName   string `json:"network_name,omitempty"`
	Hostname      string `json:"hostname,omitempty"`
	VirtualIPv4   string `json:"virtual_ipv4,omitempty"`
	PeerCount     int    `json:"peer_count"`
	NATType       string `json:"nat_type,omitempty"`
	CoreVersion   string `json:"core_version,omitempty"`
	NoTUN         bool   `json:"no_tun"`
	RelayDisabled bool   `json:"relay_disabled,omitempty"`
	// Mini marks a network that runs on EasyTier mini. CoreRelease is the
	// EasyTier release its core comes from ("v2.6.4"; empty for a custom
	// build or a missing mini core), which decides the settings it runs.
	Mini        bool   `json:"mini,omitempty"`
	CoreRelease string `json:"core_release,omitempty"`
	// CorePin is the Tailscale version the network is pinned to ("": the
	// newest installed one, which CoreRelease then names).
	CorePin string `json:"core_pin,omitempty"`
	// Tailscale is a Tailscale network's account, from its latest answer
	// (nil for EasyTier and while stopped). It never holds a sign-in URL.
	Tailscale *TailscaleAccount `json:"tailscale,omitempty"`
	// MagicDNSZone is the saved document's MagicDNS zone ("et.net"); empty
	// when accept_dns is off. Peers resolve as <hostname>.<zone>.
	MagicDNSZone string `json:"magic_dns_zone,omitempty"`
	// DNSZone is the network's zone in MyGo DNS ("home.mygo.internal")
	// while MyGo DNS answers its names; peers carry their own DNSName.
	DNSZone   string    `json:"dns_zone,omitempty"`
	StartedAt time.Time `json:"started_at,omitzero"`
	CheckedAt time.Time `json:"checked_at,omitzero"`

	RxRate  float64 `json:"rx_rate"` // bytes/s of the latest sample
	TxRate  float64 `json:"tx_rate"`
	LastSeq uint64  `json:"last_seq"`

	// Applied is the running revision; Saved the document's. They differ
	// when saved changes wait to be applied.
	Applied string `json:"applied,omitempty"`
	Saved   string `json:"saved,omitempty"`
	// Error is the last start/apply failure, scrubbed.
	Error string `json:"error,omitempty"`

	// ExitAutoRoute reports whether OS default-route management is enabled
	// when exit_nodes are configured on this network.
	ExitAutoRoute bool `json:"exit_auto_route,omitempty"`
	// ExitNode summarizes the running network's exit-node state and role.
	ExitNode *ExitNodeStatus `json:"exit_node,omitempty"`
	// Overlaps are ranges this running TUN network routes into the
	// computer that a local network or another running network also
	// covers (routemap.Find); empty for userspace and no_tun networks.
	Overlaps []RouteOverlap `json:"overlaps,omitempty"`
}

// RouteOverlap is one range of a network that overlaps another range:
// which of them this computer reaches depends on the system's route
// order, so it is reported, never changed.
type RouteOverlap struct {
	// Range is the network's range; Node the node that shares it (empty
	// for the network's own addresses).
	Range string `json:"range"`
	Node  string `json:"node,omitempty"`
	// Kind is "lan" (a local network of this computer) or "network"
	// (another running network's range).
	Kind string `json:"kind"`
	// With is the overlapping range; Other the interface (lan) or the
	// other network's name (network).
	With  string `json:"with"`
	Other string `json:"other,omitempty"`
}

// ExitNodeState describes whether a network's configured exit node is
// routing this computer's default IPv4 internet traffic.
type ExitNodeState string

const (
	ExitNodeNone        ExitNodeState = ""             // no exit_nodes configured
	ExitNodeActive      ExitNodeState = "active"       // exit peer online and system default routes point to TUN
	ExitNodePeerOffline ExitNodeState = "peer-offline" // configured exit_nodes are offline
	ExitNodeNoTUN       ExitNodeState = "no-tun"       // virtual device is disabled
	ExitNodeMini        ExitNodeState = "mini"         // EasyTier mini ignores exit_nodes
	ExitNodeNoRoute     ExitNodeState = "no-route"     // exit peer online, but system routes do not point to TUN
	ExitNodeRouteFailed ExitNodeState = "route-failed" // helper failed to manage system exit routes
	ExitNodeConflict    ExitNodeState = "conflict"     // another network owns the system exit route
)

// ExitNodeStatus reports a running network's exit-node state and role.
type ExitNodeStatus struct {
	Configured     []string      `json:"configured,omitempty"`
	ActingAsExit   bool          `json:"acting_as_exit,omitempty"`
	AutoRoute      bool          `json:"auto_route"`
	State          ExitNodeState `json:"state,omitempty"`
	ActiveIP       string        `json:"active_ip,omitempty"`
	ActiveHostname string        `json:"active_hostname,omitempty"`
	ActivePublicIP string        `json:"active_public_ip,omitempty"`
	SystemRouted   bool          `json:"system_routed,omitempty"`
	IPv6Bypassed   bool          `json:"ipv6_bypassed,omitempty"`
	Error          string        `json:"error,omitempty"`
}

// ExitChoice is the computer's one exit node (PLAN.md D7), kept in
// <state>/exit.json and never in a document.
type ExitChoice struct {
	// Network is the network the exit node belongs to ("": none).
	Network string `json:"network,omitempty"`
	// Node is a Tailscale node's stable ID, or an EasyTier peer's virtual
	// IPv4; "" with an EasyTier network means its document's exit_nodes
	// list (EasyTier tries them in order).
	Node string `json:"node,omitempty"`
	// Name is the node's name when it was chosen (for display).
	Name string `json:"name,omitempty"`
	// AllowLAN keeps this computer's local network reachable while a
	// Tailscale exit node is used.
	AllowLAN bool `json:"allow_lan,omitempty"`
}

// ExitCandidate is one possible exit node of a running network.
type ExitCandidate struct {
	Network     string `json:"network"`
	NetworkName string `json:"network_name"`
	Engine      string `json:"engine"`
	// Node is what exit.set takes (see ExitChoice.Node).
	Node     string `json:"node"`
	Hostname string `json:"hostname,omitempty"`
	Addr     string `json:"addr,omitempty"`
	Online   bool   `json:"online"`
	// Capability is "offered" (a Tailscale node advertising itself),
	// "unknown" (an EasyTier peer: EasyTier does not advertise it; the
	// exit test tells) or "list" (an EasyTier document's exit_nodes).
	Capability string `json:"capability"`
	// Selectable is false when this computer cannot route through it;
	// Reason says why ("proxy-only", "no-tun", "mini", "macos-fusion-required").
	Selectable bool   `json:"selectable"`
	Reason     string `json:"reason,omitempty"`
	Chosen     bool   `json:"chosen,omitempty"`
	Active     bool   `json:"active,omitempty"`
}

// ExitPage answers exit.list and exit.set.
type ExitPage struct {
	Choice     ExitChoice      `json:"choice"`
	Candidates []ExitCandidate `json:"candidates,omitempty"`
	// Notice explains a choice the daemon could not carry over (several
	// networks had exit nodes when exit.json was created).
	Notice string `json:"notice,omitempty"`
}

// ExitTestResult answers RequestExitNodeTest: the detected public IPv4
// address and round-trip latency from probing the internet.
type ExitTestResult struct {
	OK        bool      `json:"ok"`
	PublicIP  string    `json:"public_ip,omitempty"`
	LatencyMS float64   `json:"latency_ms,omitempty"`
	Error     string    `json:"error,omitempty"`
	TestedAt  time.Time `json:"tested_at"`
}

// NetworkDetail is one network's peers and routes.
type NetworkDetail struct {
	Status     NetworkStatus `json:"status"`
	Peers      []PeerInfo    `json:"peers"`
	Listeners  []string      `json:"listeners,omitempty"`
	ProxyCIDRs []string      `json:"proxy_cidrs,omitempty"`
	PublicIPs  []string      `json:"public_ips,omitempty"`
	SampledAt  time.Time     `json:"sampled_at,omitzero"`
	// Tailnet is a signed-in Tailscale network's DNS as its control server
	// sent it (nil otherwise).
	Tailnet *TailnetDNS `json:"tailnet,omitempty"`
}

// TailnetDNS is a tailnet's DNS settings.
type TailnetDNS struct {
	// Suffix is the MagicDNS suffix ("tail1234.ts.net"; "" with MagicDNS
	// off).
	Suffix string `json:"suffix,omitempty"`
	// Routes are split DNS: names under a suffix go to its servers ("ip",
	// "ip:port", a DoH URL); no servers means its extra records alone.
	Routes []TailnetRoute `json:"routes,omitempty"`
	// Resolvers are the tailnet's global servers ("Override local DNS").
	Resolvers []string `json:"resolvers,omitempty"`
	// Domains are search domains: shown, never applied to this computer.
	Domains      []string        `json:"domains,omitempty"`
	ExtraRecords []TailnetRecord `json:"extra_records,omitempty"`
	// ExitDNS is the exit node's DNS proxy (DNS-over-HTTP through the
	// tailnet) while this network's exit node carries the computer's
	// traffic: other names go there.
	ExitDNS []string `json:"exit_dns,omitempty"`
}

// TailnetRoute is one split DNS suffix.
type TailnetRoute struct {
	Suffix  string   `json:"suffix"`
	Servers []string `json:"servers,omitempty"`
}

// TailnetRecord is a record the tailnet's administrators added.
type TailnetRecord struct {
	Name  string `json:"name"`
	Type  string `json:"type,omitempty"`
	Value string `json:"value"`
}

// PeerInfo is one node of the network.
type PeerInfo struct {
	Hostname string `json:"hostname"`
	IPv4     string `json:"ipv4,omitempty"`
	IPv6     string `json:"ipv6,omitempty"`
	// DNSName is the node's name in MyGo DNS ("nas.home.mygo.internal"),
	// empty while MyGo DNS does not answer it (off, or a name two nodes
	// claim).
	DNSName   string  `json:"dns_name,omitempty"`
	Local     bool    `json:"local,omitempty"`
	Direct    bool    `json:"direct"` // p2p rather than relayed
	Cost      int     `json:"cost"`
	LatencyMS float64 `json:"latency_ms"`
	LossRate  float64 `json:"loss_rate"`
	Tunnel    string  `json:"tunnel,omitempty"`
	NATType   string  `json:"nat_type,omitempty"`
	Version   string  `json:"version,omitempty"`
	// PublicServer marks a shared relay server rather than a member.
	PublicServer bool `json:"public_server,omitempty"`
	// ExitNode marks the active or selected exit-node peer.
	ExitNode bool `json:"exit_node,omitempty"`
	// Subnets are the local networks the node shares.
	Subnets []string `json:"subnets,omitempty"`
	// Offline marks a Tailscale peer that is not connected to its control
	// server (EasyTier lists only reachable peers).
	Offline bool `json:"offline,omitempty"`
	// NodeName is a Tailscale node's MagicDNS name ("nas.tail1234.ts.net").
	NodeName string `json:"node_name,omitempty"`
	// NodeID is a Tailscale node's stable ID (what exit.set takes);
	// ExitOption marks a node that offers itself as an exit node.
	NodeID     string `json:"node_id,omitempty"`
	ExitOption bool   `json:"exit_option,omitempty"`
	// OS is the peer's operating system as Tailscale reports it.
	// Computer is the MyGo computer this peer proved to be, while it is
	// also seen on another running network (nil otherwise).
	Computer *PeerComputer `json:"computer,omitempty"`
	OS       string        `json:"os,omitempty"`
	RxBytes  uint64        `json:"rx_bytes"`
	TxBytes  uint64        `json:"tx_bytes"`
	Conns    []ConnInfo    `json:"conns,omitempty"`
}

// ConnInfo is one tunnel connection to a peer.
type ConnInfo struct {
	Tunnel    string  `json:"tunnel"`
	Local     string  `json:"local,omitempty"`
	Remote    string  `json:"remote,omitempty"`
	LatencyMS float64 `json:"latency_ms"`
	LossRate  float64 `json:"loss_rate"`
	RxBytes   uint64  `json:"rx_bytes"`
	TxBytes   uint64  `json:"tx_bytes"`
}

// ConfigDoc is a network's raw document.
type ConfigDoc struct {
	Text     string `json:"text"`
	Revision string `json:"revision"`
	Applied  string `json:"applied,omitempty"`
}

// TrafficPoint is one sample of a network's aggregate rate.
type TrafficPoint struct {
	Seq  uint64    `json:"seq"`
	Time time.Time `json:"time"`
	Rx   float64   `json:"rx"` // bytes/s
	Tx   float64   `json:"tx"`
	// Gap marks a sample without a trustworthy measurement.
	Gap bool `json:"gap,omitempty"`
}

// Push is one frame a session receives.
type Push struct {
	Session      string                    `json:"session,omitempty"` // first frame only
	NodeID       string                    `json:"node_id,omitempty"`
	Networks     []NetworkStatus           `json:"networks,omitempty"`
	Traffic      map[string][]TrafficPoint `json:"traffic,omitempty"`
	Events       []health.Event            `json:"events,omitempty"`
	Fusion       *FusionStatus             `json:"fusion,omitempty"`
	AppAssistant *AppAssistantStatus       `json:"app_assistant,omitempty"`
}

// ErrNotRunning is returned when no daemon answers on the socket.
var ErrNotRunning = errors.New("daemon not running")

// RequestError is a daemon-side failure with its code.
type RequestError struct {
	Code    ErrorCode
	Message string
}

func (e *RequestError) Error() string { return e.Message }

// CodeOf returns the code of a RequestError, or "".
func CodeOf(err error) ErrorCode {
	var re *RequestError
	if errors.As(err, &re) {
		return re.Code
	}
	return ""
}

// Client talks to one daemon socket. Safe for concurrent use.
type Client struct {
	SocketPath string
	// Timeout bounds one request; Apply and Connect may take longer and
	// get LongTimeout.
	Timeout, LongTimeout time.Duration
}

// BuildTimeout bounds a cores.install that builds Tailscale on this
// computer.
const BuildTimeout = 45 * time.Minute

// NewClient returns a client for path.
func NewClient(path string) *Client {
	return &Client{SocketPath: path, Timeout: 15 * time.Second, LongTimeout: 10 * time.Minute}
}

// timeoutFor chooses a deadline based on the work performed by a single request.
func (c *Client) timeoutFor(req Request) time.Duration {
	timeout := c.Timeout
	switch req.Type {
	case RequestApply, RequestConnect, RequestDisconnect, RequestSleep, RequestWake, RequestNetworkDelete, RequestShutdown, RequestCoreInstall, RequestSettingsSet,
		RequestVPNAccess, RequestRestore, // stop or launch Android workers
		RequestCertCAGenerate, RequestCertCAImport, RequestCertJobSet, RequestCertRenew, // key generation, hooks
		RequestDNSSet, RequestDNSLabel, // networks restart
		RequestNetworkCore, RequestTSLogin, // a restart; waiting for the control server
		RequestExitSet: // restarts the EasyTier networks involved
		timeout = c.LongTimeout
	}
	if req.Type == RequestCoreInstall && req.Build && timeout < BuildTimeout {
		timeout = BuildTimeout // a Go toolchain, the source and a compile
	}
	return timeout
}

// Do sends one request and returns the response.
// Returns: ErrNotRunning (wrapped) when nothing listens; a *RequestError
// when the daemon refused the request.
func (c *Client) Do(ctx context.Context, req Request) (*Response, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeoutFor(req))
	defer cancel()
	conn, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := writeRequest(conn, req); err != nil {
		return nil, err
	}
	resp, err := readResponse(bufio.NewReader(conn))
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return resp, err
}

// Attach opens a session. fn receives every pushed frame until ctx ends,
// the daemon goes away, or fn returns an error.
// Returns: the reason the session ended.
func (c *Client) Attach(ctx context.Context, watch []string, fn func(*Push) error) error {
	return c.AttachWith(ctx, watch, false, fn)
}

// AttachWith opens a session with an initial watch list and visibility hint.
// Inputs: watch names the network IDs displayed in detail view; hidden tells
// the daemon not to push periodic status frames until the session becomes visible.
// Returns: the reason the session ended.
func (c *Client) AttachWith(ctx context.Context, watch []string, hidden bool, fn func(*Push) error) error {
	conn, err := c.dial(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := writeRequest(conn, Request{Type: RequestSessionAttach, Watch: watch, Hidden: hidden}); err != nil {
		return err
	}
	r := bufio.NewReader(conn)
	for {
		resp, err := readResponse(r)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if resp.Push != nil {
			if err := fn(resp.Push); err != nil {
				return err
			}
		}
	}
}

func (c *Client) dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.SocketPath)
	if err != nil {
		var opErr *net.OpError
		if errors.Is(err, os.ErrNotExist) || (errors.As(err, &opErr) && opErr.Op == "dial") {
			return nil, fmt.Errorf("%w: %v", ErrNotRunning, err)
		}
		return nil, err
	}
	return conn, nil
}

// maxResponseSize bounds one response line (a detail with many peers).
const maxResponseSize = 8 << 20

func writeRequest(conn net.Conn, req Request) error {
	req.Version = ProtocolVersion
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	_, err = conn.Write(append(payload, '\n'))
	return err
}

// readFrame borrows a short line from r until its next read. Longer lines grow
// independently of the connection buffer, up to limit including the newline.
// A partial frame at EOF is never parsed. Callers close on any read error.
func readFrame(r *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		size := len(line) + len(part)
		if size > limit || size == limit && err == bufio.ErrBufferFull {
			return nil, bufio.ErrBufferFull
		}
		if err != nil && err != bufio.ErrBufferFull {
			return nil, err
		}
		if line == nil && err == nil {
			return part, nil
		}
		if size > cap(line) {
			buf := make([]byte, len(line), min(limit, max(size, 2*max(cap(line), len(part)))))
			copy(buf, line)
			line = buf
		}
		line = append(line, part...)
		if err == nil {
			return line, nil
		}
	}
}

// readResponse decodes a bounded frame and validates the daemon's protocol version.
func readResponse(r *bufio.Reader) (*Response, error) {
	line, err := readFrame(r, maxResponseSize)
	if err != nil {
		return nil, err
	}
	var resp Response
	if err := json.Unmarshal(bytes.TrimSpace(line), &resp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if resp.Version != ProtocolVersion {
		return nil, fmt.Errorf("protocol version mismatch: daemon %d, client %d", resp.Version, ProtocolVersion)
	}
	if !resp.OK {
		return &resp, &RequestError{Code: resp.Code, Message: resp.Error}
	}
	return &resp, nil
}

// Fail builds an error response.
func Fail(code ErrorCode, format string, args ...any) Response {
	return Response{OK: false, Code: code, Error: fmt.Sprintf(format, args...)}
}

// NormalizeNodeID canonicalizes a 16-hex NodeID string (accepting spaces,
// hyphens, or an optional "mg:" prefix) to 16 lowercase hex digits, or returns
// "" if raw is not a valid 64-bit NodeID.
func NormalizeNodeID(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 3 && strings.EqualFold(s[:3], "mg:") {
		s = s[3:]
	}
	var out [16]byte
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '-' || c == '\t' {
			continue
		}
		if c >= 'A' && c <= 'F' {
			c += 'a' - 'A'
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) || n >= 16 {
			return ""
		}
		out[n] = c
		n++
	}
	if n != 16 {
		return ""
	}
	return string(out[:])
}

// FormatNodeID formats a canonical 16-hex NodeID into 4x4 space-separated
// groups (e.g. "e4a9 1c08 7b3d 2f10"). Non-NodeID inputs are returned trimmed.
func FormatNodeID(raw string) string {
	norm := NormalizeNodeID(raw)
	if norm == "" {
		return strings.TrimSpace(raw)
	}
	return norm[0:4] + " " + norm[4:8] + " " + norm[8:12] + " " + norm[12:16]
}

// PeerComputer is the verified MyGo computer a peer proved to be over port
// 25880. Populated for both single-network verified peers (Others empty,
// Balanced false) and multi-network computers (Others non-empty).
type PeerComputer struct {
	ID     string `json:"id"`
	NodeID string `json:"node_id,omitempty"`
	Name   string `json:"name,omitempty"`
	// Others names the other running networks it is on.
	Others []string `json:"others,omitempty"`
	// Balanced reports that new connections to it are spread over its
	// networks now.
	Balanced bool `json:"balanced,omitempty"`
	// Services lists the sibling MyGo application services advertised by this peer.
	Services []PeerService `json:"services,omitempty"`
}

// Balance states of Computers.Balance.
const (
	BalanceOn          = "on"           // Fusion mode spreads new connections across working paths
	BalanceOff         = "off"          // switched off in the settings
	BalanceNeedsHelper = "needs-helper" // legacy: daemon runs without privileges
	BalanceNeedsFusion = "needs-fusion" // Same computer connection spreading requires Fusion mode
	BalanceUnsupported = "unsupported"  // not available on this system
	BalanceError       = "error"        // balancing could not start (Error says why)
)

// Computers answers RequestComputers.
type Computers struct {
	// Self is this device's unified canonical 16-hex NodeID (aligned across
	// HostUser, HostHelper, and HostAndroid; format with FormatNodeID).
	Self string `json:"self"`
	// KeyID is this daemon's Ed25519 computer key ID (16-hex) used for
	// cryptographic Same-computer multi-path verification.
	KeyID string `json:"key_id,omitempty"`
	// Balance is one of the Balance* states; Error says why for "error".
	Balance string `json:"balance"`
	Error   string `json:"error,omitempty"`
	// Open is how many balanced connections are open now.
	Open int64 `json:"open,omitempty"`
	// List holds computers seen on two or more running networks (candidates
	// for Fusion multi-path spreading).
	List []ComputerInfo `json:"list,omitempty"`
	// Peers holds all verified MyGo computers seen on at least one running
	// network (including single-network peers and their advertised services).
	Peers []ComputerInfo `json:"peers,omitempty"`
}

// ComputerInfo is one verified MyGo computer seen on one or more networks.
type ComputerInfo struct {
	ID     string `json:"id"`
	NodeID string `json:"node_id,omitempty"`
	Name   string `json:"name,omitempty"`
	// DisplayName is an existing peer alias or readable device name. It is
	// display-only and never replaces the reported hostname or computer ID.
	DisplayName string `json:"display_name,omitempty"`
	// Balanced: new connections to it are spread over its paths now;
	// Excluded: the user left it out of balancing.
	Balanced bool           `json:"balanced,omitempty"`
	Excluded bool           `json:"excluded,omitempty"`
	Paths    []ComputerPath `json:"paths"`
	Services []PeerService  `json:"services,omitempty"`
}

// ComputerPath is one network a computer is reached on.
type ComputerPath struct {
	Network     string  `json:"network"`
	NetworkName string  `json:"network_name"`
	Addr        string  `json:"addr"`
	Up          bool    `json:"up"`
	RTTMS       float64 `json:"rtt_ms,omitempty"`
	Relayed     bool    `json:"relayed,omitempty"`
	// Connections counts balanced connections opened over it since the
	// helper started.
	Connections uint64 `json:"connections,omitempty"`
}
