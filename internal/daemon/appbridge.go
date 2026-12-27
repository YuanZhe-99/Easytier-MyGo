package daemon

import (
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/appbridge"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/configdoc"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/dnsmanager"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/MyGo-Helper/localipc"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

// initAppBridge initializes the App Network Assistant (mygo-netbridge/v1) hub
// and starts the desktop bridge.sock listener when BridgeSocketPath is set and
// Settings.AppBridge is enabled.
func (d *Daemon) initAppBridge(ctx context.Context) {
	perms := d.bridgePermissions()
	hub := appbridge.New(&daemonBridgeProvider{d: d}, perms, d.opts.Logf)
	d.mu.Lock()
	enabled := d.settings.AppBridgeEnabled()
	d.mu.Unlock()
	hub.SetEnabled(enabled)
	d.appBridge = hub
	if enabled && d.opts.BridgeSocketPath != "" && d.opts.Host != localapi.HostAndroid {
		if err := hub.StartListener(ctx, d.bridgeListenOptions(perms)); err != nil {
			d.opts.Logf("app bridge listener: %v", err)
		}
	}
	if d.opts.OnBridgeReady != nil {
		d.opts.OnBridgeReady(hub)
	}
}

// syncAppBridge applies Settings.AppBridge changes live without restarting the daemon.
func (d *Daemon) syncAppBridge() {
	if d.appBridge == nil {
		return
	}
	d.mu.Lock()
	enabled := d.settings.AppBridgeEnabled()
	d.mu.Unlock()
	d.appBridge.SetEnabled(enabled)
	d.syncAndroidServiceProxies()
	d.applyWatch()
	d.wakeSame()
	if d.opts.Host == localapi.HostAndroid || d.opts.BridgeSocketPath == "" {
		return
	}
	if enabled {
		if err := d.appBridge.StartListener(d.ctx, d.bridgeListenOptions(d.bridgePermissions())); err != nil {
			d.opts.Logf("app bridge listener: %v", err)
		}
	} else {
		d.appBridge.StopListener()
	}
}

// stopAppBridge closes the desktop bridge.sock listener during daemon shutdown.
func (d *Daemon) stopAppBridge() {
	if d.appBridge != nil {
		d.appBridge.SetEnabled(false)
		d.syncAndroidServiceProxies()
		d.appBridge.StopListener()
	}
}

// bridgePermissions builds least-privilege peer permissions for bridge.sock.
// In HostUser mode only the current user may connect. In HostHelper mode any
// non-sandboxed local desktop user (Medium+ integrity on Windows, known UID on
// Unix) may connect to bridge.sock so unprivileged sibling MyGo apps can share
// the helper's networks without elevation, while ctl.sock stays operator-only.
func (d *Daemon) bridgePermissions() localipc.Permissions {
	p := localipc.Permissions(d.opts.Authorizer)
	if d.opts.Host == localapi.HostHelper {
		p.Private = false
		p.AllowOthersRead = true
	}
	return p
}

// bridgeListenOptions builds desktop AF_UNIX listener options for bridge.sock.
func (d *Daemon) bridgeListenOptions(perms localipc.Permissions) bridge.ListenOptions {
	mode := os.FileMode(0o600)
	dirMode := os.FileMode(0o700)
	if d.opts.Host == localapi.HostHelper {
		mode = 0o666
		dirMode = 0o755
	}
	return bridge.ListenOptions{
		Path:        d.opts.BridgeSocketPath,
		Mode:        mode,
		DirMode:     dirMode,
		Group:       d.opts.SocketGroup,
		Permissions: perms,
	}
}

// appAssistantStatus returns the current App Network Assistant snapshot for
// Info, Push, and RequestAppAssistant.
func (d *Daemon) appAssistantStatus() *localapi.AppAssistantStatus {
	if d.appBridge != nil {
		st := d.appBridge.AssistantStatus()
		return &st
	}
	rt := (&daemonBridgeProvider{d: d}).RuntimeState()
	st := localapi.AppAssistantStatus{
		Enabled:             rt.Enabled,
		Ready:               rt.Enabled,
		Dataplane:           rt.Dataplane,
		AndroidUserspaceHub: rt.AndroidUserspaceHub,
		VPNRevokedFallback:  rt.VPNRevokedFallback,
		PowerTier:           rt.PowerTier,
	}
	return &st
}

// daemonBridgeProvider adapts Daemon's secret-free state and data-plane hooks
// to appbridge.Provider.
type daemonBridgeProvider struct {
	d *Daemon
}

// RuntimeState implements appbridge.Provider with the daemon's current mode and dataplane.
func (p *daemonBridgeProvider) RuntimeState() appbridge.RuntimeState {
	d := p.d
	d.mu.Lock()
	enabled := d.settings.AppBridgeEnabled()
	androidUserspace := d.settings.AndroidUserspaceHub
	d.mu.Unlock()

	rt := appbridge.RuntimeState{
		Enabled:                enabled,
		NodeID:                 d.localNodeID(),
		HelperEnabled:          d.opts.Host == localapi.HostHelper,
		NetworkMode:            string(d.effectiveNetworkMode()),
		AndroidUserspaceHub:    androidUserspace,
		SupportsInboundForward: d.opts.UserspaceStack != nil,
	}
	if !enabled {
		rt.Dataplane = localapi.DataplaneOff
		return rt
	}
	if d.opts.Host == localapi.HostAndroid {
		if d.opts.AndroidTrustedWiFi != nil {
			rt.TrustedWiFi = d.opts.AndroidTrustedWiFi()
		}
		if d.opts.AndroidDataplane != nil {
			rt.Dataplane, rt.VPNRevokedFallback = d.opts.AndroidDataplane()
		} else if androidUserspace {
			rt.Dataplane = localapi.DataplaneAndroidUserspace
		} else {
			rt.Dataplane = localapi.DataplaneAndroidVPN
		}
		if d.opts.AndroidPowerTier != nil {
			rt.PowerTier = d.opts.AndroidPowerTier()
		}
		if d.dnsActive() {
			rt.DNSAddr = netmux.DNSAddr.String()
			if m, ok := d.opts.Tun.(*netmux.Mux); ok && m != nil {
				rt.DNSAddr = m.Addresses().DNS.String()
			}
		}
		// Never publish a localhost TCP SOCKS5 port on Android; sibling APKs
		// dial bridge.proxy.socks5 over authenticated Binder Os.socketpair FDs.
		return rt
	}

	if d.isFusion() {
		fs := d.fusionStatus()
		if fs != nil && fs.Ingress == "tun" {
			rt.Dataplane = localapi.DataplaneTUN
		} else {
			rt.Dataplane = localapi.DataplaneUserspaceSOCKS5
			if fs != nil {
				rt.Socks5Addr = fs.ProxyAddr
			}
		}
	} else {
		if d.opts.Privileged && d.hasConnectedTUN() {
			rt.Dataplane = localapi.DataplaneTUN
		} else {
			rt.Dataplane = localapi.DataplaneUserspaceSOCKS5
		}
	}
	if d.dnsActive() {
		if addr := d.dns.Status().Listen; addr != "" {
			rt.DNSAddr = addr
		}
	}
	return rt
}

// hasConnectedTUN reports whether at least one connected Independent-mode network uses TUN.
func (d *Daemon) hasConnectedTUN() bool {
	if d.store == nil {
		return false
	}
	for _, prof := range d.store.List() {
		d.mu.Lock()
		e := d.workers[prof.ID]
		d.mu.Unlock()
		if e == nil {
			continue
		}
		st := e.w.Status()
		if st.State == localapi.StateConnected || st.State == localapi.StateDegraded {
			if d.routeDocOf(prof, st.Applied).tun {
				return true
			}
		}
	}
	return false
}

// Networks implements appbridge.Provider, returning secret-free network summaries with PublicNetID.
func (p *daemonBridgeProvider) Networks() []appbridge.NetworkSnapshot {
	d := p.d
	if d.store == nil {
		return nil
	}
	labels, _ := d.dnsLabels()
	var out []appbridge.NetworkSnapshot
	proxyOwners := make(map[netip.AddrPort]int)
	var registered []uint16
	if d.opts.Host == localapi.HostUser || d.opts.Host == localapi.HostHelper {
		registered = registeredTCPPorts(d.localServices())
	}
	for _, prof := range d.store.List() {
		d.mu.Lock()
		e := d.workers[prof.ID]
		d.mu.Unlock()
		if e == nil {
			continue
		}
		detail := e.w.Detail()
		st := detail.Status
		d.decorateDNS(&detail, prof.ID)
		connected := st.State == localapi.StateConnected || st.State == localapi.StateDegraded
		var selfV4, selfV6 string
		var localPeer *localapi.PeerInfo
		remotePeers := 0
		for i := range detail.Peers {
			peer := &detail.Peers[i]
			if peer.Local {
				if localPeer == nil {
					localPeer = peer
				}
				if a, ok := parsePeerAddr(peer.IPv4); ok {
					selfV4 = a.String()
				}
				if a, ok := parsePeerAddr(peer.IPv6); ok {
					selfV6 = a.String()
				}
				continue
			}
			if !peer.PublicServer && !peer.Offline {
				remotePeers++
			}
		}
		var pubID, magicDNS, scoped, tsSuffix string
		if prof.EngineKind() == profiles.EngineTailscale {
			if st.Tailscale != nil && st.Tailscale.Tailnet != "" {
				pubID = samehost.TailscaleKey(st.Tailscale.Tailnet).PublicID()
			}
			if detail.Tailnet != nil {
				tsSuffix = trimDNSName(detail.Tailnet.Suffix)
			}
			if connected {
				magicDNS = tailscaleLocalMagicDNS(localPeer, st, tsSuffix)
			}
		} else {
			if key, ok := d.easyTierKey(prof, st.Applied); ok {
				pubID = key.PublicID()
			}
			if connected {
				zone := ""
				if sum, ok := d.cachedDoc(prof); ok {
					zone = sum.magicDNSZone
				}
				if zone == "" && st.Applied != "" {
					zone = d.runningDoc(prof.ID, st.Applied).legacyZone
				}
				// Even when the local EasyTier profile leaves accept_dns off
				// because MyGo DNS handles local resolution, remote standalone
				// EasyTier peers still resolve this node under the default
				// EasyTier MagicDNS zone ("et.net").
				if zone == "" && (d.dns == nil || d.dns.Enabled()) {
					zone = configdoc.DefaultMagicDNSZone
				}
				magicDNS = easyTierLocalMagicDNS(localPeer, st, zone)
			}
		}
		if connected {
			scoped = d.localScopedDomain(prof.ID, labels[prof.ID], localPeer, st, tsSuffix)
		}
		scopedProxy, inbound, proxy := d.bridgeNetworkCapabilities(prof, st, connected)
		n := appbridge.NetworkSnapshot{
			CapabilitiesKnown: true,
			ScopedSOCKS5:      scopedProxy,
			InboundTCP:        inbound,
			ID:                prof.ID,
			Kind:              string(prof.EngineKind()),
			Name:              prof.Name,
			PublicNetID:       pubID,
			Connected:         connected,
			SelfIPv4:          selfV4,
			SelfIPv6:          selfV6,
			MagicDNSDomain:    magicDNS,
			ScopedDomain:      scoped,
			PeerCount:         remotePeers,
		}
		if scopedProxy && d.opts.Host != localapi.HostAndroid && proxy.IsValid() {
			if prof.EngineKind() == profiles.EngineEasyTier && !prof.Mini {
				n.LoopbackTCPPorts = e.loopbackTCPPorts(detail, proxy, registered)
			}
			claimBridgeProxy(proxyOwners, out, &n, proxy)
		}
		out = append(out, n)
	}
	return out
}

// trimDNSName canonicalizes a DNS name or zone suffix by trimming whitespace,
// leading/trailing dots, and lowercasing.
func trimDNSName(s string) string {
	return strings.Trim(strings.ToLower(strings.TrimSpace(s)), ".")
}

// validHostFQDN returns the canonical host FQDN when fqdn is a complete,
// connectable host domain name and never a bare zone suffix (such as "et.net",
// "<tailnet>.ts.net", "mygo.internal", or "<network>.mygo.internal").
func validHostFQDN(fqdn, zone string) string {
	name := trimDNSName(fqdn)
	if name == "" || !strings.Contains(name, ".") || !dnsmanager.ValidZone(name) {
		return ""
	}
	if z := trimDNSName(zone); z != "" && name == z {
		return ""
	}
	if name == "et.net" || name == dnsmanager.Zone {
		return ""
	}
	if strings.HasSuffix(name, ".ts.net") && strings.Count(name, ".") < 3 {
		return ""
	}
	if strings.HasSuffix(name, "."+dnsmanager.Zone) && strings.Count(name, ".") < 3 {
		return ""
	}
	return name
}

// localHostKey returns this node's hostname label for DNS lookup, avoiding
// extracting a zone prefix from a malformed bare-zone NodeName.
func localHostKey(localPeer *localapi.PeerInfo, st localapi.NetworkStatus, tsSuffix string) string {
	if localPeer != nil {
		if nn := strings.TrimSpace(localPeer.NodeName); nn != "" {
			if validHostFQDN(nn, tsSuffix) != "" || !strings.Contains(trimDNSName(nn), ".") {
				label, _, _ := strings.Cut(strings.Trim(nn, "."), ".")
				if label != "" {
					return label
				}
			}
		}
		if h := strings.TrimSpace(localPeer.Hostname); h != "" {
			return h
		}
	}
	if st.Tailscale != nil {
		if fqdn := validHostFQDN(st.Tailscale.NodeName, tsSuffix); fqdn != "" {
			label, _, _ := strings.Cut(fqdn, ".")
			return label
		}
	}
	return strings.TrimSpace(st.Hostname)
}

// tailscaleLocalMagicDNS returns this node's full Tailscale MagicDNS host FQDN
// (for example "workstation.tail12345.ts.net"), or "" when unavailable.
func tailscaleLocalMagicDNS(localPeer *localapi.PeerInfo, st localapi.NetworkStatus, suffix string) string {
	if localPeer != nil {
		if fqdn := validHostFQDN(localPeer.NodeName, suffix); fqdn != "" {
			return fqdn
		}
	}
	if st.Tailscale != nil {
		if fqdn := validHostFQDN(st.Tailscale.NodeName, suffix); fqdn != "" {
			return fqdn
		}
	}
	if suffix == "" || !dnsmanager.ValidZone(suffix) {
		return ""
	}
	if lbl := dnsmanager.Label(localHostKey(localPeer, st, suffix)); lbl != "" {
		return validHostFQDN(lbl+"."+suffix, suffix)
	}
	return ""
}

// easyTierLocalMagicDNS returns this node's full EasyTier MagicDNS host FQDN
// (for example "workstation.et.net") when MagicDNS is enabled for the network,
// or "" when off or when no valid single-label hostname exists.
func easyTierLocalMagicDNS(localPeer *localapi.PeerInfo, st localapi.NetworkStatus, zone string) string {
	z := trimDNSName(zone)
	if z == "" || !dnsmanager.ValidZone(z) {
		return ""
	}
	var host string
	if localPeer != nil {
		host = strings.TrimSpace(localPeer.Hostname)
	}
	if host == "" {
		host = strings.TrimSpace(st.Hostname)
	}
	if lbl := dnsmanager.LegacyLabel(host); lbl != "" {
		return validHostFQDN(lbl+"."+z, z)
	}
	return ""
}

// localScopedDomain returns this node's full MyGo DNS host FQDN
// (for example "workstation.home.mygo.internal"), or "" when MyGo DNS is
// disabled or no valid host and network labels are available.
func (d *Daemon) localScopedDomain(netID, netLabel string, localPeer *localapi.PeerInfo, st localapi.NetworkStatus, tsSuffix string) string {
	if d.dns != nil && !d.dns.Enabled() {
		return ""
	}
	netLabel = trimDNSName(netLabel)
	var zone string
	if netLabel != "" {
		zone = dnsmanager.NetworkZone(netLabel)
	}
	if localPeer != nil {
		if fqdn := validHostFQDN(localPeer.DNSName, zone); fqdn != "" {
			return fqdn
		}
	}
	host := localHostKey(localPeer, st, tsSuffix)
	if d.dns != nil && host != "" {
		if name := d.dns.Names(netID)[host]; name != "" {
			if fqdn := validHostFQDN(name, zone); fqdn != "" {
				return fqdn
			}
		}
	}
	if netLabel == "" {
		return ""
	}
	if hl := dnsmanager.Label(host); hl != "" {
		return validHostFQDN(hl+"."+zone, zone)
	}
	return ""
}

// Peers implements appbridge.Provider, merging live network peers with verified samehost metadata.
func (p *daemonBridgeProvider) Peers() []appbridge.PeerSnapshot {
	d := p.d
	if d.store == nil {
		return nil
	}
	compView := d.computers()
	compByPath := map[samePeerKey]localapi.ComputerInfo{}
	for _, c := range compView.Peers {
		for _, cp := range c.Paths {
			if a, err := netip.ParseAddr(cp.Addr); err == nil {
				compByPath[samePeerKey{cp.Network, a.Unmap()}] = c
			}
		}
	}

	netPubID := map[string]string{}
	for _, n := range p.Networks() {
		netPubID[n.ID] = n.PublicNetID
	}

	byGroup := map[string]*appbridge.PeerSnapshot{}
	var order []string
	for _, prof := range d.store.List() {
		d.mu.Lock()
		e := d.workers[prof.ID]
		d.mu.Unlock()
		if e == nil {
			continue
		}
		st := e.w.Status()
		if st.State != localapi.StateConnected && st.State != localapi.StateDegraded {
			continue
		}
		detail := e.w.Detail()
		d.decorateDNS(&detail, prof.ID)
		var dnsNames map[string]string
		if d.dns != nil && d.dns.Enabled() {
			dnsNames = d.dns.Names(prof.ID)
		}
		for _, peer := range detail.Peers {
			if peer.Local || peer.PublicServer || peer.Offline {
				continue
			}
			v4, hasV4 := parsePeerAddr(peer.IPv4)
			v6, hasV6 := parsePeerAddr(peer.IPv6)
			if !hasV4 && !hasV6 {
				continue
			}
			var comp localapi.ComputerInfo
			verified := false
			if hasV4 {
				if c, ok := compByPath[samePeerKey{prof.ID, v4}]; ok {
					comp, verified = c, true
				}
			}
			groupKey := prof.ID + "|" + peer.Hostname + "|" + v4.String() + "|" + v6.String()
			if verified {
				groupKey = "comp:" + comp.ID
			}
			rec := byGroup[groupKey]
			if rec == nil {
				name := strings.TrimSpace(peer.Name())
				if name == "" {
					name = strings.TrimSpace(peer.Hostname)
				}
				if verified && comp.DisplayName != "" {
					name = comp.DisplayName
				}
				rec = &appbridge.PeerSnapshot{
					DisplayName:      name,
					Hostname:         strings.TrimSpace(peer.Hostname),
					Platform:         normalizePeerPlatform(peer.OS, comp.Services),
					SameHostVerified: verified,
				}
				if verified {
					rec.ComputerID = comp.ID
					rec.NodeID = comp.NodeID
					rec.Services = cloneLocalServices(comp.Services)
				}
				byGroup[groupKey] = rec
				order = append(order, groupKey)
			}
			if rec.Hostname == "" && strings.TrimSpace(peer.Hostname) != "" {
				rec.Hostname = strings.TrimSpace(peer.Hostname)
			}
			if rec.Platform == "" {
				if plat := normalizePeerPlatform(peer.OS, nil); plat != "" {
					rec.Platform = plat
				}
			}
			if hasV4 && !slices.Contains(rec.IPv4s, v4.String()) {
				rec.IPv4s = append(rec.IPv4s, v4.String())
			}
			if hasV6 && !slices.Contains(rec.IPv6s, v6.String()) {
				rec.IPv6s = append(rec.IPv6s, v6.String())
			}
			scoped := peer.DNSName
			if scoped == "" {
				scoped = dnsNames[hostKey(peer)]
			}
			path := bridge.PeerPath{NetworkID: prof.ID, PublicNetID: netPubID[prof.ID], Hostname: peer.Hostname, ScopedDomain: validHostFQDN(scoped, ""), RTTMs: max(0, int(math.Round(peer.LatencyMS)))}
			if hasV4 {
				path.IPv4 = v4.String()
			}
			if hasV6 {
				path.IPv6 = v6.String()
			}
			if verified {
				path.Services = d.verifiedServices(samePeerKey{prof.ID, v4}, comp.ID)
			}
			rec.Paths = append(rec.Paths, path)
			if rec.ScopedDomain == "" {
				rec.ScopedDomain = path.ScopedDomain
			}
			if !slices.Contains(rec.NetworkIDs, prof.ID) {
				rec.NetworkIDs = append(rec.NetworkIDs, prof.ID)
			}
			if pub := netPubID[prof.ID]; pub != "" && !slices.Contains(rec.PublicNetIDs, pub) {
				rec.PublicNetIDs = append(rec.PublicNetIDs, pub)
			}
			if peer.LatencyMS > 0 {
				rtt := int(math.Round(peer.LatencyMS))
				if rtt > 0 && (rec.RTTMs == 0 || rtt < rec.RTTMs) {
					rec.RTTMs = rtt
				}
			}
		}
	}

	out := make([]appbridge.PeerSnapshot, 0, len(order))
	for _, k := range order {
		out = append(out, *byGroup[k])
	}
	return out
}

// CallerRouted implements appbridge.Provider, reporting whether caller traverses our active TUN/VPN.
func (p *daemonBridgeProvider) CallerRouted(caller bridge.Caller) bool {
	d := p.d
	if d.opts.Host == localapi.HostAndroid {
		if d.opts.AndroidCallerRouted != nil {
			return d.opts.AndroidCallerRouted(caller.AppID)
		}
		return false
	}
	if d.isFusion() {
		fs := d.fusionStatus()
		return fs != nil && fs.Ingress == "tun"
	}
	return d.opts.Privileged && d.hasConnectedTUN()
}

// ServeSOCKS5 implements appbridge.Provider, serving a hijacked SOCKS5 TCP+UDP stream over the active dataplane.
func (p *daemonBridgeProvider) ServeSOCKS5(ctx context.Context, _ bridge.Caller, conn net.Conn) error {
	d := p.d
	if d.opts.Host == localapi.HostAndroid {
		d.fusion.mu.Lock()
		mux := d.fusion.mux
		d.fusion.mu.Unlock()
		if mux == nil || d.opts.UserspaceStack == nil {
			return errors.ErrUnsupported
		}
		prx := &netmux.Proxy{
			Mux:           mux,
			Resolve:       d.dnsResolveHost,
			DNSGeneration: d.dns.ResolutionGeneration,
			DialTCP:       d.opts.UserspaceStack.DialTCP,
			OpenUDP:       d.opts.UserspaceStack.OpenUDP,
			Logf:          d.opts.Logf,
		}
		prx.ServeSOCKS5Stream(ctx, conn, true)
		return nil
	}
	if d.isFusion() {
		d.fusion.mu.Lock()
		mux := d.fusion.mux
		d.fusion.mu.Unlock()
		if mux == nil {
			return errors.ErrUnsupported
		}
		prx := &netmux.Proxy{
			Mux:           mux,
			Resolve:       d.dnsResolveHost,
			DNSGeneration: d.dns.ResolutionGeneration,
			Logf:          d.opts.Logf,
		}
		prx.ServeSOCKS5Stream(ctx, conn, true)
		return nil
	}
	// Independent Mode: route overlay destinations via the owning userspace
	// network's SOCKS5 proxy (when configured) or direct OS/TUN dial.
	prx := &netmux.Proxy{
		Resolve:       d.dnsResolveHost,
		DNSGeneration: d.dns.ResolutionGeneration,
		DirectDial:    d.independentBridgeDial,
		Logf:          d.opts.Logf,
	}
	prx.ServeSOCKS5Stream(ctx, conn, true)
	return nil
}

// independentBridgeDial dials addr in Independent Mode, checking whether dst
// belongs to a running userspace network with a configured SOCKS5 proxy before
// falling back to direct OS dialing (which covers Privileged TUN networks).
func (d *Daemon) independentBridgeDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if portNum, perr := strconv.ParseUint(portStr, 10, 16); perr == nil && portNum > 0 {
			if socksAddr, udpOK := d.independentSocksForPeer(ip); socksAddr.IsValid() {
				switch network {
				case "tcp", "tcp4", "tcp6":
					return netmux.DialSOCKS5TCP(ctx, socksAddr, ip.String(), uint16(portNum))
				case "udp", "udp4", "udp6":
					if udpOK {
						return netmux.DialSOCKS5UDP(ctx, socksAddr, netip.AddrPortFrom(ip, uint16(portNum)))
					}
				}
			}
		}
	}
	dialer := net.Dialer{Timeout: 15 * time.Second}
	return dialer.DialContext(ctx, network, addr)
}

// independentSocksForPeer returns the local SOCKS5 address and UDP support flag for a userspace network owning dst.
func (d *Daemon) independentSocksForPeer(dst netip.Addr) (netip.AddrPort, bool) {
	if d.store == nil {
		return netip.AddrPort{}, false
	}
	for _, prof := range d.store.List() {
		d.mu.Lock()
		e := d.workers[prof.ID]
		d.mu.Unlock()
		if e == nil {
			continue
		}
		st := e.w.Status()
		if st.State != localapi.StateConnected && st.State != localapi.StateDegraded {
			continue
		}
		rdoc := d.routeDocOf(prof, st.Applied)
		if rdoc.tun || !rdoc.socks5.IsValid() {
			continue
		}
		for _, peer := range e.w.Detail().Peers {
			if peer.Local || peer.Offline {
				continue
			}
			if a, ok := parsePeerAddr(peer.IPv4); ok && a == dst {
				return rdoc.socks5, prof.EngineKind() == profiles.EngineTailscale
			}
			if a, ok := parsePeerAddr(peer.IPv6); ok && a == dst {
				return rdoc.socks5, prof.EngineKind() == profiles.EngineTailscale
			}
		}
	}
	return netip.AddrPort{}, false
}

// BindInboundTCP implements appbridge.Provider, binding virtual inbound TCP ports on Android UserspaceStack.
func (p *daemonBridgeProvider) BindInboundTCP(port uint16, fn func(conn net.Conn, remote netip.AddrPort)) error {
	if p.d.opts.UserspaceStack == nil {
		return errors.ErrUnsupported
	}
	p.d.opts.UserspaceStack.SetInboundTCP(port, fn)
	return nil
}

// RefreshPeers implements appbridge.PeerRefresher, running a bounded on-demand
// samehost sweep across unverified online peers during Resolve.
func (p *daemonBridgeProvider) RefreshPeers(ctx context.Context, force bool) {
	p.d.RefreshPeers(ctx, force)
}

// OnStateChanged implements appbridge.Provider, syncing Android dynamic service
// inbound proxies, worker polling state, samehost, session pushers, and standby checks.
func (p *daemonBridgeProvider) OnStateChanged() {
	p.d.syncAndroidServiceProxies()
	p.d.applyWatch()
	p.d.wakeSame()
	p.d.notify()
	if p.d.opts.OnIntent != nil {
		p.d.opts.OnIntent()
	}
}

// normalizePeerPlatform canonicalizes a peer's OS string (from Tailscale
// PeerStatus.OS or verified service Meta["platform"]) into lowercase Go-style
// platform names ("android", "windows", "darwin", "linux", "ios").
func normalizePeerPlatform(rawOS string, services []localapi.PeerService) string {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		if head, _, ok := strings.Cut(s, "/"); ok {
			s = strings.TrimSpace(head)
		}
		switch s {
		case "macos", "osx", "darwin":
			return "darwin"
		case "windows", "win", "win32":
			return "windows"
		case "android":
			return "android"
		case "linux":
			return "linux"
		case "ios":
			return "ios"
		default:
			return s
		}
	}
	if p := norm(rawOS); p != "" {
		return p
	}
	for _, svc := range services {
		if p := norm(svc.Meta["platform"]); p != "" {
			return p
		}
	}
	return ""
}

// syncAndroidServiceProxies reconciles fallback loopback TCP forwarders on
// Android's UserspaceStack for all registered sibling app dynamic TCP ports.
// This ensures inbound connections over both EasyTier and Tailscale reach
// registered sibling services in Android Mode B (android_userspace) and for
// split-tunnel-excluded apps in Mode A without interfering with direct tun0
// delivery for VPN-routed Mode A apps or explicit OpListenAccept waiters.
func (d *Daemon) syncAndroidServiceProxies() {
	if d.opts.Host != localapi.HostAndroid || d.opts.UserspaceStack == nil || d.appBridge == nil {
		return
	}
	want := d.appBridge.ServiceProxyPorts()
	us := d.opts.UserspaceStack

	d.serviceProxiesMu.Lock()
	if d.serviceProxies == nil {
		d.serviceProxies = map[uint16]bool{}
	}
	for port := range d.serviceProxies {
		if _, ok := want[port]; !ok {
			us.SetServiceProxyTCP(port, false, nil)
			delete(d.serviceProxies, port)
		}
	}
	for port, tapModeA := range want {
		if prevTap, ok := d.serviceProxies[port]; ok && prevTap == tapModeA {
			continue
		}
		target := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port)))
		us.SetServiceProxyTCP(port, tapModeA, func(rc net.Conn, _ netip.AddrPort) {
			forwardToLocalTCP(d.ctx, rc, target)
		})
		d.serviceProxies[port] = tapModeA
	}
	d.serviceProxiesMu.Unlock()
}

// forwardToLocalTCP dials a local loopback TCP service and splices rc to it.
func forwardToLocalTCP(parent context.Context, rc net.Conn, target string) {
	defer rc.Close()
	if parent == nil {
		parent = context.Background()
	}
	dialCtx, cancel := context.WithTimeout(parent, 5*time.Second)
	lc, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(dialCtx, "tcp", target)
	cancel()
	if err != nil {
		return
	}
	defer lc.Close()

	stop := context.AfterFunc(parent, func() {
		_ = rc.Close()
		_ = lc.Close()
	})
	defer stop()

	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}
	go cp(lc, rc)
	go cp(rc, lc)
	<-done
	_ = lc.SetDeadline(time.Now().Add(2 * time.Second))
	_ = rc.SetDeadline(time.Now().Add(2 * time.Second))
	<-done
}
