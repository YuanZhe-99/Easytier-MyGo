package supervisor

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/coreadapter"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
)

// EasyTierLib is EasyTier's library (easytier-ffi, internal/etffi), which
// runs networks inside the daemon's process on Android.
type EasyTierLib interface {
	// Parse checks a TOML document the way the library will load it.
	Parse(toml string) error
	// Run starts the instance the document names (instance_name).
	Run(toml string) error
	// Retain stops every instance but the named ones.
	Retain(names ...string) error
	// SetTunFD gives an instance its packet descriptor.
	SetTunFD(name string, fd int) error
	// Collect returns each instance's running info as JSON, by name.
	Collect() (map[string]string, error)
}

// TunHost carries the packets of networks that run inside this process:
// Android's VPN interface (internal/netmux).
type TunHost interface {
	// Attach takes over fd, the host's end of a network's packet socket.
	Attach(id string, fd int)
	// SetRanges sets the network's own addresses and the ranges routed to
	// it (each address with its network's prefix length).
	SetRanges(id string, addrs, routes []netip.Prefix)
	// Detach closes the network's socket and withdraws its ranges.
	Detach(id string)
}

// StandbyTunHost extends TunHost with on-demand standby transitions that
// close the engine socket while keeping VPN addresses and routes installed.
type StandbyTunHost interface {
	TunHost
	Sleep(id string)
	Ready(id string)
}

// LinkTunHost extends TunHost with zero-syscall in-memory PacketLink attachment
// (used by Android tsengine MemTun).
type LinkTunHost interface {
	AttachLink(id string, link netmux.PacketLink)
}

// PeerRangesTunHost extends TunHost to publish exact remote peer host IPs
// alongside subnets so netmux merges overlapping-subnet networks at O(1).
type PeerRangesTunHost interface {
	SetRangesWithPeers(id string, addrs, routes []netip.Prefix, peers []netip.Addr)
}

// libRunning is the set of instance names running in the library, which
// is one per process. Hold its lock across each native call, including
// registration or retention. Never acquire a runner lock while holding it.
var libRunning = struct {
	sync.Mutex
	names map[string]bool
}{names: map[string]bool{}}

// easyTierLib is the EasyTier engine on Android: the same documents,
// health mapping, peers and traffic as easyTier, with the library in
// place of easytier-core and easytier-cli, and the network's packets going
// through a socketpair to the VPN instead of a TUN device.
type easyTierLib struct {
	*easyTier
	lib EasyTierLib
	tun TunHost
	run *libRunner
}

// NewEasyTierLib builds the EasyTier engine for a network that runs in
// EasyTier's library inside this process.
// Inputs: cfg is the worker's configuration (ID, Dir, Logf); tun may be
// nil (the network runs without packets, for tests).
func NewEasyTierLib(cfg Config, lib EasyTierLib, tun TunHost) Engine {
	cfg.defaults()
	return &easyTierLib{easyTier: newEasyTier(cfg), lib: lib, tun: tun}
}

// Binary is empty: there is no executable.
func (e *easyTierLib) Binary() string { return "" }

// usesBinaries prevents a desktop binary selection from restarting the embedded library.
func (e *easyTierLib) usesBinaries(string, string) bool { return true }

// SetBinaries does nothing: the library ships with the app.
func (e *easyTierLib) SetBinaries(string, string) error { return nil }

// Preflight checks the document with configdoc and the library's parser.
func (e *easyTierLib) Preflight(_ context.Context, path string) error {
	return LibPreflight(e.lib, path)
}

// LibPreflight validates an EasyTier revision file using configdoc and lib.Parse
// for in-process library hosts (Android) that have no easytier-core executable.
// Inputs: lib is the loaded EasyTier library; path is the frozen TOML revision file.
// Returns: ConfigError if either configdoc.Parse or lib.Parse rejects the document,
// or any file read error.
func LibPreflight(lib EasyTierLib, path string) error {
	text, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if _, err := configdoc.Parse(string(text)); err != nil {
		return &ConfigError{Detail: ScrubDetail(err.Error())}
	}
	libRunning.Lock()
	defer libRunning.Unlock()
	if err := lib.Parse(string(text)); err != nil {
		return &ConfigError{Detail: ScrubDetail(firstLine(err.Error()))}
	}
	return nil
}

// Stopped withdraws the library's TUN attachment when the network disconnects.
func (e *easyTierLib) Stopped() {
	e.easyTier.Stopped()
	if e.tun != nil {
		e.tun.Detach(e.id)
	}
}

// Ready flushes queued wake packets once the library instance has attached a socket.
func (e *easyTierLib) Ready() bool {
	if e.run == nil || !e.run.isAttached() {
		return false
	}
	if st, ok := e.tun.(StandbyTunHost); ok {
		st.Ready(e.id)
	}
	return true
}

// Args are the run file alone.
func (e *easyTierLib) Args(path string) []string { return []string{path} }

// newRunner makes the runner that starts the instance in the library.
func (e *easyTierLib) newRunner(string) runner {
	e.run = &libRunner{lib: e.lib, tun: e.tun, id: e.id, name: "mygo-" + e.id, exited: make(chan struct{}, 1)}
	return e.run
}

// libInfo is the part of NetworkInstanceRunningInfo the engine reads.
type libInfo struct {
	MyNodeInfo *struct {
		VirtualIPv4 *coreadapter.IPCIDR  `json:"virtual_ipv4"`
		Hostname    string               `json:"hostname"`
		Version     string               `json:"version"`
		STUNInfo    coreadapter.STUNInfo `json:"stun_info"`
		PeerID      uint32               `json:"peer_id"`
	} `json:"my_node_info"`
	PeerRoutePairs []coreadapter.PeerRoutePair `json:"peer_route_pairs"`
	Running        bool                        `json:"running"`
	ErrorMsg       *string                     `json:"error_msg"`
}

// libError is a library round that found no answering instance.
func libError(kind coreadapter.ErrorKind, err error) error {
	return &coreadapter.CommandError{Kind: kind, Args: []string{"library"}, Err: err}
}

// Observe reads the instance's running info: the node, its peers and
// their connections, as easytier-cli's node and -v peer would. It gives
// the instance its packet socket once it has started.
// Notes: an instance that stopped with an error is reported as exited.
func (e *easyTierLib) Observe(ctx context.Context, starting bool) Round {
	return e.observe(ctx, starting, true)
}

// observe refreshes the library and packet socket even without chart demand.
func (e *easyTierLib) observe(_ context.Context, starting, traffic bool) Round {
	r := Round{
		Core:     health.Observation{Lifecycle: health.LifecycleRunning},
		Instance: health.Observation{Lifecycle: health.LifecycleRunning},
	}
	node, pairs, err := e.read()
	observeCore(&r.Core, &r.Instance, node, pairs, err, starting)
	r.Answered = node != nil
	r.Counted = traffic && node != nil
	if r.Counted {
		r.Conns = connSamples(pairs)
	}
	r.data = etRound{node: node, pairs: pairs}
	return r
}

// read collects the instance's info and maps it to the CLI's types.
func (e *easyTierLib) read() (*coreadapter.NodeInfo, []coreadapter.PeerRoutePair, error) {
	if e.run == nil {
		return nil, nil, libError(coreadapter.ErrNoInstances, errors.New("not started"))
	}
	libRunning.Lock()
	infos, err := e.lib.Collect()
	libRunning.Unlock()
	if err != nil {
		return nil, nil, libError(coreadapter.ErrUnknown, err)
	}
	raw, ok := infos[e.run.name]
	if !ok {
		return nil, nil, libError(coreadapter.ErrNoInstances, errors.New("no running instance"))
	}
	var info libInfo
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return nil, nil, libError(coreadapter.ErrParse, err)
	}
	if !info.Running && info.ErrorMsg != nil && *info.ErrorMsg != "" {
		if err := e.run.fail(*info.ErrorMsg); err != nil {
			return nil, nil, libError(coreadapter.ErrUnknown, err)
		}
		return nil, nil, libError(coreadapter.ErrNoInstances, errors.New(*info.ErrorMsg))
	}
	if info.MyNodeInfo == nil {
		return nil, nil, libError(coreadapter.ErrNoInstances, errors.New("instance starting"))
	}
	m := info.MyNodeInfo
	node := &coreadapter.NodeInfo{PeerID: m.PeerID, Hostname: m.Hostname, Version: m.Version, STUNInfo: m.STUNInfo}
	var self netip.Prefix
	if m.VirtualIPv4 != nil && m.VirtualIPv4.Address.Addr != 0 {
		node.IPv4Addr = m.VirtualIPv4.String()
		self, _ = netip.ParsePrefix(node.IPv4Addr)
	}
	e.run.attach(self, routesOf(self, info.PeerRoutePairs), peersOf(self, info.PeerRoutePairs), e.logf)
	return node, info.PeerRoutePairs, nil
}

// peersOf lists every remote non-public-server peer's virtual IPv4 address for
// Tier-1 exact host routing in Fusion mode.
func peersOf(self netip.Prefix, pairs []coreadapter.PeerRoutePair) []netip.Addr {
	var out []netip.Addr
	selfAddr := netip.Addr{}
	if self.IsValid() {
		selfAddr = self.Addr().Unmap()
	}
	for _, p := range pairs {
		if p.Route.IPv4Addr == nil || p.Route.IPv4Addr.Address.Addr == 0 {
			continue
		}
		if p.Route.FeatureFlag.Bool("is_public_server") || p.Route.FeatureFlag.IsOverlay() {
			continue
		}
		ip := p.Route.IPv4Addr.IPv4().Unmap()
		if ip.IsValid() && ip != selfAddr {
			out = append(out, ip)
		}
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return slices.Compact(out)
}

// routesOf lists the ranges a network routes: its own subnet, any peer
// IPv4 addresses outside its own subnet, and the subnets its peers proxy,
// sorted canonically and deduplicated.
func routesOf(self netip.Prefix, pairs []coreadapter.PeerRoutePair) []netip.Prefix {
	var out []netip.Prefix
	var selfNet netip.Prefix
	if self.IsValid() {
		selfNet = self.Masked()
		out = append(out, selfNet)
	}
	for _, p := range pairs {
		if p.Route.IPv4Addr != nil && p.Route.IPv4Addr.Address.Addr != 0 {
			ip := p.Route.IPv4Addr.IPv4()
			if ip.IsValid() && (!selfNet.IsValid() || !selfNet.Contains(ip)) {
				out = append(out, netip.PrefixFrom(ip, 32))
			}
		}
		for _, c := range p.Route.ProxyCIDRs {
			if pf, err := netip.ParsePrefix(c); err == nil {
				out = append(out, pf.Masked())
			}
		}
	}
	return sortPrefixes(out)
}

func sortPrefixes(in []netip.Prefix) []netip.Prefix {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.SortFunc(out, func(a, b netip.Prefix) int {
		if c := a.Addr().Compare(b.Addr()); c != 0 {
			return c
		}
		return cmp.Compare(a.Bits(), b.Bits())
	})
	return slices.Compact(out)
}

// libRunner runs one instance in the library.
type libRunner struct {
	lib  EasyTierLib
	tun  TunHost
	id   string
	name string

	mu        sync.Mutex
	running   bool
	why       string
	startedAt time.Time
	// tunFD is the library's end of the packet socket (-1: none yet);
	// the library never closes it, so the runner does after a stop.
	tunFD    int
	attached bool
	exited   chan struct{}
}

// Start runs the document at args[0] under the runner's instance name.
func (r *libRunner) Start(args []string) error {
	if len(args) == 0 {
		return errors.New("no configuration")
	}
	text, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	doc, err := configdoc.SetString(string(text), "instance_name", r.name)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		return errors.New("core already running")
	}
	libRunning.Lock()
	defer libRunning.Unlock()
	if err := r.lib.Run(doc); err != nil {
		return err
	}
	libRunning.names[r.name] = true
	r.running, r.why, r.startedAt, r.tunFD, r.attached = true, "", time.Now(), -1, false
	return nil
}

// Stop stops the instance and closes its packet socket.
func (r *libRunner) Stop(time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return nil
	}
	return r.stopLocked("stopped", false)
}

// Sleep stops the instance while leaving its VPN routes installed for wake.
func (r *libRunner) Sleep(time.Duration) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return nil
	}
	return r.stopLocked("standby", true)
}

func (r *libRunner) isAttached() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running && r.attached
}

// stopLocked removes the instance from the library (caller holds r.mu).
// Notes: retain may reject the stop while native code still borrows tunFD.
func (r *libRunner) stopLocked(why string, standby bool) error {
	libRunning.Lock()
	keep := make([]string, 0, len(libRunning.names))
	for n := range libRunning.names {
		if n != r.name {
			keep = append(keep, n)
		}
	}
	if err := r.lib.Retain(keep...); err != nil {
		libRunning.Unlock()
		return err
	}
	delete(libRunning.names, r.name)
	libRunning.Unlock()
	if r.tun != nil && r.attached {
		if st, ok := r.tun.(StandbyTunHost); ok && standby {
			st.Sleep(r.id)
		} else {
			r.tun.Detach(r.id)
		}
	}
	if r.tunFD >= 0 {
		closeFD(r.tunFD)
	}
	r.running, r.why, r.tunFD, r.attached = false, why, -1, false
	return nil
}

// fail records that the instance stopped by itself.
func (r *libRunner) fail(msg string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return nil
	}
	if err := r.stopLocked("exited: "+msg, false); err != nil {
		return err
	}
	select {
	case r.exited <- struct{}{}:
	default:
	}
	return nil
}

// attach gives the instance its packet socket once it has an address (an
// earlier descriptor is dropped when the instance finishes starting), and
// keeps the VPN's ranges for it current.
func (r *libRunner) attach(self netip.Prefix, routes []netip.Prefix, peers []netip.Addr, logf func(string, ...any)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running || r.tun == nil || !self.IsValid() {
		return
	}
	if !r.attached {
		mine, theirs, err := packetPair()
		if err != nil {
			logf("network %s: packet socket: %v", r.id, err)
			return
		}
		libRunning.Lock()
		err = r.lib.SetTunFD(r.name, theirs)
		libRunning.Unlock()
		if err != nil {
			closeFD(mine)
			closeFD(theirs)
			logf("network %s: attach packets: %v", r.id, err)
			return
		}
		r.tunFD, r.attached = theirs, true
		r.tun.Attach(r.id, mine)
	}
	if pt, ok := r.tun.(PeerRangesTunHost); ok {
		pt.SetRangesWithPeers(r.id, []netip.Prefix{self}, routes, peers)
	} else {
		r.tun.SetRanges(r.id, []netip.Prefix{self}, routes)
	}
}

// Alive reports whether the instance runs.
func (r *libRunner) Alive() (bool, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running {
		return true, ""
	}
	if r.why == "" {
		return false, "not started"
	}
	return false, r.why
}

// StartedAt is when the instance started (zero when none).
func (r *libRunner) StartedAt() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return time.Time{}
	}
	return r.startedAt
}

// Exited receives one value when the instance stops by itself.
func (r *libRunner) Exited() <-chan struct{} { return r.exited }
