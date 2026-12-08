// Portions of this file are copied from tailscale.com v1.104.7 (packages
// ipn, ipn/ipnstate, tailcfg, health, types/dnstype and
// client/tailscale/apitype), Copyright (c) 2020 Tailscale Inc &
// contributors, under the BSD 3-Clause License in LICENSE.tailscale beside
// this file. Only the fields this application reads or writes are kept, with
// simpler Go types where the JSON is the same. The Prefs field that carries
// the node's keys ("Config") is deliberately absent, so it is never decoded.

package tailscaleadapter

import (
	"net/netip"
	"time"
)

// BackendState is tailscaled's state as `status` reports it.
type BackendState string

// Backend states.
const (
	StateNoState          BackendState = "NoState"
	StateInUseOtherUser   BackendState = "InUseOtherUser"
	StateNeedsLogin       BackendState = "NeedsLogin"
	StateNeedsMachineAuth BackendState = "NeedsMachineAuth"
	StateStopped          BackendState = "Stopped"
	StateStarting         BackendState = "Starting"
	StateRunning          BackendState = "Running"
)

// State is the same state as a number, as the IPN bus sends it.
type State int

// String returns the state's name ("NeedsLogin").
func (s State) String() string {
	names := [...]BackendState{StateNoState, StateInUseOtherUser, StateNeedsLogin, StateNeedsMachineAuth,
		StateStopped, StateStarting, StateRunning}
	if s >= 0 && int(s) < len(names) {
		return string(names[s])
	}
	return "Unknown"
}

// Status is ipnstate.Status: the node, its tailnet and its peers.
type Status struct {
	Version      string
	TUN          bool
	BackendState BackendState
	HaveNodeKey  bool `json:",omitempty"`
	// AuthURL is the sign-in URL while one is pending. Whoever opens it can
	// add this node to their tailnet: it is shown to the signed-in user
	// only, never logged or stored.
	AuthURL        string
	TailscaleIPs   []netip.Addr
	Self           *PeerStatus
	ExitNodeStatus *ExitNodeStatus `json:",omitempty"`
	// Health are human-readable warnings.
	Health         []string
	MagicDNSSuffix string
	CurrentTailnet *TailnetStatus
	CertDomains    []string
	ExtraRecords   []DNSRecord
	// Peer is keyed by node public key.
	Peer map[string]*PeerStatus
	User map[int64]UserProfile
}

// TailnetStatus is ipnstate.TailnetStatus.
type TailnetStatus struct {
	Name            string
	MagicDNSSuffix  string
	MagicDNSEnabled bool
}

// ExitNodeStatus is ipnstate.ExitNodeStatus: the exit node in use.
type ExitNodeStatus struct {
	ID           string
	Online       bool
	TailscaleIPs []netip.Prefix
}

// PeerStatus is ipnstate.PeerStatus: one node (the local one as Self).
type PeerStatus struct {
	// ID is the stable node ID (the one ExitNodeID takes).
	ID           string
	NodeID       int64
	PublicKey    string
	HostName     string
	DNSName      string
	OS           string
	UserID       int64
	TailscaleIPs []netip.Addr
	AllowedIPs   []netip.Prefix `json:",omitempty"`
	Tags         []string       `json:",omitempty"`
	// PrimaryRoutes are the subnet routes this node serves now.
	PrimaryRoutes []netip.Prefix `json:",omitempty"`
	Addrs         []string
	// CurAddr is the direct UDP endpoint in use ("" when not direct);
	// Relay the home DERP region; PeerRelay a peer relay ("ip:port:vni").
	CurAddr       string
	Relay         string
	PeerRelay     string
	RxBytes       int64
	TxBytes       int64
	Created       time.Time
	LastWrite     time.Time
	LastSeen      time.Time
	LastHandshake time.Time
	// Online is the node's connection to the control server.
	Online         bool
	ExitNode       bool
	ExitNodeOption bool
	Active         bool
	ShareeNode     bool `json:",omitempty"`
	InNetworkMap   bool
	InMagicSock    bool
	InEngine       bool
	Expired        bool       `json:",omitempty"`
	KeyExpiry      *time.Time `json:",omitempty"`
	// PeerAPIURL are the node's peer API addresses ("http://ip:port"); an
	// exit node answers DNS at <url>/dns-query.
	PeerAPIURL []string `json:",omitempty"`
}

// UserProfile is tailcfg.UserProfile.
type UserProfile struct {
	ID          int64
	LoginName   string
	DisplayName string
}

// Prefs is the part of ipn.Prefs this application reads or sets.
type Prefs struct {
	ControlURL             string
	RouteAll               bool
	ExitNodeID             string
	ExitNodeIP             netip.Addr
	ExitNodeAllowLANAccess bool
	CorpDNS                bool
	RunSSH                 bool
	WantRunning            bool
	LoggedOut              bool
	ShieldsUp              bool
	// ForceDaemon is "unattended mode": on Windows, without it tailscaled
	// disconnects (and forgets an unsaved profile's preferences) whenever
	// no LocalAPI client is connected. No effect on other systems.
	ForceDaemon     bool
	AdvertiseTags   []string
	Hostname        string
	AdvertiseRoutes []netip.Prefix
	NoSNAT          bool
	AutoUpdate      AutoUpdatePrefs
}

// AutoUpdatePrefs is ipn.AutoUpdatePrefs; Apply is unset when nil.
type AutoUpdatePrefs struct {
	Check bool
	Apply *bool
}

// MaskedPrefs is ipn.MaskedPrefs: Prefs plus a Set flag for each field
// to change; fields without their flag are left alone.
type MaskedPrefs struct {
	Prefs
	ControlURLSet             bool                `json:",omitempty"`
	RouteAllSet               bool                `json:",omitempty"`
	ExitNodeIDSet             bool                `json:",omitempty"`
	ExitNodeIPSet             bool                `json:",omitempty"`
	ExitNodeAllowLANAccessSet bool                `json:",omitempty"`
	CorpDNSSet                bool                `json:",omitempty"`
	RunSSHSet                 bool                `json:",omitempty"`
	WantRunningSet            bool                `json:",omitempty"`
	ShieldsUpSet              bool                `json:",omitempty"`
	ForceDaemonSet            bool                `json:",omitempty"`
	AdvertiseTagsSet          bool                `json:",omitempty"`
	HostnameSet               bool                `json:",omitempty"`
	AdvertiseRoutesSet        bool                `json:",omitempty"`
	NoSNATSet                 bool                `json:",omitempty"`
	AutoUpdateSet             AutoUpdatePrefsMask `json:",omitzero"`
}

// AutoUpdatePrefsMask is ipn.AutoUpdatePrefsMask.
type AutoUpdatePrefsMask struct {
	CheckSet bool `json:",omitempty"`
	ApplySet bool `json:",omitempty"`
}

// Options is the part of ipn.Options this application sends to `start`.
// Notes: it never carries UpdatePrefs, which replaces every preference;
// preferences change through EditPrefs. AuthKey is a secret.
type Options struct {
	FrontendLogID string
	AuthKey       string `json:",omitempty"`
}

// WatchOpt is ipn.NotifyWatchOpt, the IPN bus subscription mask.
type WatchOpt uint64

// IPN bus subscription bits.
const (
	WatchEngineUpdates     WatchOpt = 1 << 0
	WatchInitialState      WatchOpt = 1 << 1
	WatchInitialPrefs      WatchOpt = 1 << 2
	WatchInitialHealth     WatchOpt = 1 << 7
	WatchNoNetMap          WatchOpt = 1 << 13
	WatchInitialStatus     WatchOpt = 1 << 14
	WatchSuspendWhenBehind WatchOpt = 1 << 19
)

// Notify is the part of ipn.Notify this application reads.
type Notify struct {
	Version       string
	SessionID     string
	ErrMessage    *string
	LoginFinished *struct{}
	State         *State
	Prefs         *Prefs
	InitialStatus *Status
	// BrowseToURL is a sign-in URL to open now (see Status.AuthURL).
	BrowseToURL *string
	Health      *HealthState
}

// HealthState is health.State.
type HealthState struct {
	Warnings map[string]Warning
}

// Warning is health.UnhealthyState.
type Warning struct {
	WarnableCode        string
	Severity            string
	Title               string
	Text                string
	BrokenSince         *time.Time `json:",omitempty"`
	ImpactsConnectivity bool       `json:",omitempty"`
}

// DNSConfig is tailcfg.DNSConfig, the tailnet's DNS settings as the
// control server sent them (the `dns-config` endpoint).
type DNSConfig struct {
	// Resolvers are the global servers ("Override local DNS").
	Resolvers []*Resolver `json:",omitempty"`
	// Routes are split DNS: suffix → servers; no servers means names
	// under the suffix are answered from ExtraRecords alone.
	Routes            map[string][]*Resolver `json:",omitempty"`
	FallbackResolvers []*Resolver            `json:",omitempty"`
	// Domains are search domains.
	Domains []string `json:",omitempty"`
	// Proxied is MagicDNS.
	Proxied             bool        `json:",omitzero"`
	CertDomains         []string    `json:",omitempty"`
	ExtraRecords        []DNSRecord `json:",omitempty"`
	ExitNodeFilteredSet []string    `json:",omitempty"`
}

// Resolver is dnstype.Resolver: an IP, "IP:port", a DoH URL, or an
// http:// URL of an exit node's DNS proxy.
type Resolver struct {
	Addr                string       `json:",omitempty"`
	BootstrapResolution []netip.Addr `json:",omitempty"`
	UseWithExitNode     bool         `json:",omitempty"`
}

// DNSRecord is tailcfg.DNSRecord; Type is "" for A/AAAA by address.
type DNSRecord struct {
	Name  string
	Type  string `json:",omitzero"`
	Value string
}

// DNSQueryResponse is apitype.DNSQueryResponse: a raw DNS answer.
type DNSQueryResponse struct {
	Bytes     []byte
	Resolvers []*Resolver
}

// DERPMap is tailcfg.DERPMap: the tailnet's DERP relay regions and nodes.
type DERPMap struct {
	Regions map[int64]*DERPRegion
}

// DERPRegion is tailcfg.DERPRegion: one geographic DERP region.
type DERPRegion struct {
	RegionID        int64
	RegionCode      string
	RegionName      string
	Avoid           bool `json:",omitempty"`
	NoMeasureNoHome bool `json:",omitempty"`
	Nodes           []*DERPNode
}

// DERPNode is tailcfg.DERPNode: one DERP relay server inside a region.
type DERPNode struct {
	Name     string
	RegionID int64
	HostName string
	IPv4     string `json:",omitempty"`
	IPv6     string `json:",omitempty"`
	STUNOnly bool   `json:",omitempty"`
}
