package appbridge

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

// AssistantStatus builds the localapi.AppAssistantStatus snapshot for Desktop,
// Tray, Android UI, and easytier-mygo-ctl.
func (h *Hub) AssistantStatus() localapi.AppAssistantStatus {
	rt := h.provider.RuntimeState()
	enabled := h.enabled.Load() && rt.Enabled

	h.mu.Lock()
	sockPath := h.socketPath
	listenErr := h.listenErr
	hasListener := h.ln != nil
	apps, leases := h.connectedAppsLocked()
	h.mu.Unlock()

	if !enabled {
		return localapi.AppAssistantStatus{
			Enabled:             false,
			Ready:               false,
			Dataplane:           localapi.DataplaneOff,
			AndroidUserspaceHub: rt.AndroidUserspaceHub,
		}
	}

	ready := listenErr == "" && (hasListener || rt.Dataplane == localapi.DataplaneAndroidVPN || rt.Dataplane == localapi.DataplaneAndroidUserspace || rt.Dataplane == localapi.DataplaneStandby || sockPath == "")
	localApps := make([]localapi.ConnectedApp, 0, len(apps))
	for _, app := range apps {
		svcs := make([]localapi.PeerService, 0, len(app.Services))
		for _, s := range app.Services {
			svcs = append(svcs, localapi.PeerService{
				AppID:   s.AppID,
				AppName: s.AppName,
				Service: s.Service,
				Port:    s.Port,
				Protos:  slices.Clone(s.Protos),
				Meta:    maps.Clone(s.Meta),
			})
		}
		var ts time.Time
		if app.ConnectedAt > 0 {
			ts = time.Unix(app.ConnectedAt, 0)
		}
		localApps = append(localApps, localapi.ConnectedApp{
			AppID:       app.AppID,
			AppName:     app.AppName,
			PID:         int(app.PID),
			UID:         app.UID,
			Services:    svcs,
			ActiveLease: app.ActiveLease,
			LeaseReason: app.LeaseReason,
			ConnectedAt: ts,
		})
	}
	return localapi.AppAssistantStatus{
		Enabled:             true,
		Ready:               ready,
		Dataplane:           rt.Dataplane,
		AndroidUserspaceHub: rt.AndroidUserspaceHub,
		VPNRevokedFallback:  rt.VPNRevokedFallback,
		PowerTier:           rt.PowerTier,
		SocketPath:          sockPath,
		Error:               listenErr,
		ConnectedCount:      len(localApps),
		ActiveLeases:        leases,
		Apps:                localApps,
	}
}

// Status implements bridge.Handler.
func (h *Hub) Status(_ context.Context, caller bridge.Caller) (bridge.Status, error) {
	st, err := h.commonStatus()
	if err != nil {
		return bridge.Status{}, err
	}
	st.CallerRouted = h.provider.CallerRouted(caller)
	h.mu.Lock()
	st.ConnectedApps, _ = h.connectedAppsLocked()
	h.mu.Unlock()
	return st, nil
}

// commonStatus builds the caller-independent routing view without app diagnostics.
func (h *Hub) commonStatus() (bridge.Status, error) {
	rt := h.provider.RuntimeState()
	if !h.enabled.Load() || !rt.Enabled {
		return bridge.Status{}, &bridge.APIError{Code: bridge.CodeDisabled, Message: "App Network Assistant is disabled"}
	}
	nid, _ := nodeid.Parse(rt.NodeID)

	rawNets := h.provider.Networks()
	nets := make([]bridge.NetworkStatus, 0, len(rawNets))
	_, scoped := h.provider.(bridge.ScopedSOCKS5Handler)
	for _, n := range rawNets {
		proxy := scoped && n.CapabilitiesKnown && n.Connected && n.ScopedSOCKS5
		if !proxy {
			n.LoopbackTCPPorts = ""
		}
		nets = append(nets, bridge.NetworkStatus{
			CapabilitiesKnown: n.CapabilitiesKnown,
			ScopedSOCKS5:      proxy,
			LoopbackTCPPorts:  n.LoopbackTCPPorts,
			InboundTCP:        n.CapabilitiesKnown && n.Connected && n.InboundTCP,
			ID:                n.ID,
			Kind:              n.Kind,
			Name:              n.Name,
			PublicNetID:       n.PublicNetID,
			Connected:         n.Connected,
			SelfIPv4:          n.SelfIPv4,
			SelfIPv6:          n.SelfIPv6,
			MagicDNSDomain:    n.MagicDNSDomain,
			ScopedDomain:      n.ScopedDomain,
			PeerCount:         n.PeerCount,
		})
	}
	caps := []string{
		string(bridge.OpStatus),
		string(bridge.OpPeers),
		string(bridge.OpResolve),
		string(bridge.OpWatch),
		bridge.CapabilityWatchCapabilities,
		string(bridge.OpServiceRegister),
		string(bridge.OpLeaseAcquire),
		string(bridge.OpProxySOCKS5),
		"udp_stream",
	}
	if scoped {
		caps = append(caps, bridge.CapabilityScopedSOCKS5)
	}
	if rt.TrustedWiFi {
		caps = append(caps, "android.trusted_wifi")
	}
	if rt.SupportsInboundForward {
		caps = append(caps, string(bridge.OpListenAccept), string(bridge.OpForward), bridge.CapabilityListenTCP)
	}
	return bridge.Status{
		Protocol:        bridge.Protocol,
		NodeID:          nid,
		NodeIDFormatted: nid.Format(),
		HelperEnabled:   rt.HelperEnabled,
		NetworkMode:     rt.NetworkMode,
		Dataplane:       bridge.Dataplane(rt.Dataplane),
		Socks5Addr:      rt.Socks5Addr,
		DNSAddr:         rt.DNSAddr,
		Networks:        nets,
		Capabilities:    caps,
	}, nil
}

// Peers implements bridge.Handler.
func (h *Hub) Peers(_ context.Context, _ bridge.Caller) ([]bridge.PeerRecord, error) {
	if err := h.requireEnabled(); err != nil {
		return nil, err
	}
	return h.buildPeerRecords(), nil
}

// buildPeerRecords converts provider peer snapshots into bridge.PeerRecord entries.
func (h *Hub) buildPeerRecords() []bridge.PeerRecord {
	raw := h.provider.Peers()
	out := make([]bridge.PeerRecord, 0, len(raw))
	for _, p := range raw {
		nid, _ := nodeid.Parse(p.NodeID)
		svcs := make([]bridge.ServiceRegistration, 0, len(p.Services))
		for _, s := range p.Services {
			svcs = append(svcs, bridge.ServiceRegistration{
				AppID:   s.AppID,
				AppName: s.AppName,
				Service: s.Service,
				Port:    s.Port,
				Protos:  slices.Clone(s.Protos),
				Meta:    maps.Clone(s.Meta),
			})
		}
		out = append(out, bridge.PeerRecord{
			Paths:            clonePaths(p.Paths),
			NodeID:           nid,
			NodeIDFormatted:  nid.Format(),
			ComputerID:       p.ComputerID,
			DisplayName:      p.DisplayName,
			Hostname:         p.Hostname,
			Platform:         p.Platform,
			SameHostVerified: p.SameHostVerified,
			IPv4s:            slices.Clone(p.IPv4s),
			IPv6s:            slices.Clone(p.IPv6s),
			ScopedDomain:     p.ScopedDomain,
			NetworkIDs:       slices.Clone(p.NetworkIDs),
			PublicNetIDs:     slices.Clone(p.PublicNetIDs),
			RTTMs:            p.RTTMs,
			Services:         svcs,
		})
	}
	return out
}

// clonePaths detaches nested service lists, protocols and metadata from their owner.
func clonePaths(in []bridge.PeerPath) []bridge.PeerPath {
	out := slices.Clone(in)
	for i := range out {
		out[i].Services = cloneServices(out[i].Services)
	}
	return out
}

// cloneServices isolates service metadata for a single consumer.
func cloneServices(in []bridge.ServiceRegistration) []bridge.ServiceRegistration {
	out := slices.Clone(in)
	for i, s := range in {
		out[i] = cloneBridgeService(s)
	}
	return out
}

// clonePeers keeps subscriber callbacks from modifying a shared view.
func clonePeers(in []bridge.PeerRecord) []bridge.PeerRecord {
	out := slices.Clone(in)
	for i := range out {
		p := &out[i]
		p.Paths = clonePaths(p.Paths)
		p.Services = cloneServices(p.Services)
		p.IPv4s = slices.Clone(p.IPv4s)
		p.IPv6s = slices.Clone(p.IPv6s)
		p.PublicNetIDs = slices.Clone(p.PublicNetIDs)
		p.NetworkIDs = slices.Clone(p.NetworkIDs)
	}
	return out
}
