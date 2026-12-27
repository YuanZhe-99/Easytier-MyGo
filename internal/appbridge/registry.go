package appbridge

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

// registeredService records one active service registration together with a
// monotonic registration sequence so newer sessions supersede stale ports for
// the same (AppID, Service).
type registeredService struct {
	wakeNetwork string
	reg         bridge.ServiceRegistration
	seq         uint64
}

// connState tracks the services and standby lease owned by one bridge connection.
type connState struct {
	id           string
	caller       bridge.Caller
	appID        string
	appName      string
	connectedAt  time.Time
	services     []registeredService
	lease        *bridge.LeaseRequest
	leaseNetwork string
}

// WakeDemand is the union of connections that need a network awake. An empty
// key denotes legacy, unscoped demand. The snapshot has no references to callers.
type WakeDemand struct {
	leases, services map[string]bool
}

// ForNetwork reports active lease and passive service demand for one network.
func (d WakeDemand) ForNetwork(id string) (lease, service bool) {
	return d.leases[""] || d.leases[id], d.services[""] || d.services[id]
}

// WakeDemand snapshots all standby requirements under one lock per policy pass.
func (h *Hub) WakeDemand() WakeDemand {
	var demand WakeDemand
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.enabled.Load() || len(h.conns) == 0 {
		return demand
	}
	for _, cs := range h.conns {
		if cs.lease != nil {
			if demand.leases == nil {
				demand.leases = make(map[string]bool)
			}
			demand.leases[cs.leaseNetwork] = true
		}
	}
	for _, svc := range h.latestServicesLocked() {
		if demand.services == nil {
			demand.services = make(map[string]bool)
		}
		demand.services[svc.wakeNetwork] = true
	}
	return demand
}

// HasActiveLeases reports whether at least one sibling application currently
// holds a standby keep-awake lease (prevents Android StateStandby sleep).
func (h *Hub) HasActiveLeases() bool {
	return h.ActiveLeaseCount() > 0
}

// HasRegisteredServices reports whether at least one sibling application
// currently advertises a registered local service (used for Android Tier-2
// PassiveInbound mode).
func (h *Hub) HasRegisteredServices() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.enabled.Load() {
		return false
	}
	for _, cs := range h.conns {
		if len(cs.services) > 0 {
			return true
		}
	}
	return false
}

// ServiceProxyPorts returns the currently registered dynamic TCP service ports
// mapped to whether Android Mode A (tun0 active) should also tap that port
// through UserspaceStack (true when the owning caller is not routed by tun0).
func (h *Hub) ServiceProxyPorts() map[uint16]bool {
	h.mu.Lock()
	if !h.enabled.Load() || len(h.conns) == 0 {
		h.mu.Unlock()
		return nil
	}
	type svcKey struct {
		appID   string
		service string
	}
	type latestEntry struct {
		reg    bridge.ServiceRegistration
		caller bridge.Caller
		seq    uint64
	}
	latest := map[svcKey]latestEntry{}
	for _, cs := range h.conns {
		for _, rs := range cs.services {
			k := svcKey{appID: rs.reg.AppID, service: rs.reg.Service}
			if prev, ok := latest[k]; !ok || rs.seq > prev.seq {
				latest[k] = latestEntry{reg: rs.reg, caller: cs.caller, seq: rs.seq}
			}
		}
	}
	h.mu.Unlock()

	var out map[uint16]bool
	for _, ent := range latest {
		if ent.reg.Port == 0 || ent.reg.Port == samehost.Port || !serviceUsesTCP(ent.reg.Protos) {
			continue
		}
		tapModeA := !h.provider.CallerRouted(ent.caller)
		if out == nil {
			out = map[uint16]bool{}
		}
		if prev, exists := out[ent.reg.Port]; !exists || tapModeA {
			out[ent.reg.Port] = prev || tapModeA
		}
	}
	return out
}

// serviceUsesTCP reports whether protos includes TCP (empty defaults to TCP).
func serviceUsesTCP(protos []string) bool {
	if len(protos) == 0 {
		return true
	}
	for _, p := range protos {
		if strings.EqualFold(strings.TrimSpace(p), "tcp") {
			return true
		}
	}
	return false
}

// ActiveLeaseCount returns the number of active standby keep-awake leases.
func (h *Hub) ActiveLeaseCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, cs := range h.conns {
		if cs.lease != nil {
			n++
		}
	}
	return n
}

// latestServicesLocked selects one registration per app and service for both
// wake decisions and advertisement. The caller holds h.mu.
func (h *Hub) latestServicesLocked() map[[2]string]registeredService {
	latest := map[[2]string]registeredService{}
	for _, cs := range h.conns {
		for _, rs := range cs.services {
			k := [2]string{rs.reg.AppID, rs.reg.Service}
			if prev, ok := latest[k]; !ok || rs.seq > prev.seq {
				latest[k] = rs
			}
		}
	}
	return latest
}

// RegisteredServices returns the newest registration per app and service for port 25880.
func (h *Hub) RegisteredServices() []samehost.ServiceInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.enabled.Load() || len(h.conns) == 0 {
		return nil
	}
	latest := h.latestServicesLocked()
	out := make([]samehost.ServiceInfo, 0, len(latest))
	for _, rs := range latest {
		reg := rs.reg
		out = append(out, samehost.ServiceInfo{
			AppID:   reg.AppID,
			AppName: reg.AppName,
			Service: reg.Service,
			Port:    reg.Port,
			Protos:  slices.Clone(reg.Protos),
			Meta:    maps.Clone(reg.Meta),
		})
	}
	slices.SortFunc(out, func(a, b samehost.ServiceInfo) int {
		if c := cmp.Compare(a.AppID, b.AppID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Service, b.Service); c != 0 {
			return c
		}
		return cmp.Compare(a.Port, b.Port)
	})
	return out
}

// connectedAppsLocked groups active connections by (AppID, PID, UID) into
// deterministic ConnectedApp summaries. Caller holds h.mu.
func (h *Hub) connectedAppsLocked() ([]bridge.ConnectedApp, int) {
	type appKey struct {
		appID string
		pid   uint32
		uid   uint32
	}
	type appEntry struct {
		app    *bridge.ConnectedApp
		latest map[string]registeredService
	}
	grouped := map[appKey]*appEntry{}
	leases := 0
	for _, cs := range h.conns {
		if cs.lease != nil {
			leases++
		}
		if cs.appID == "" && len(cs.services) == 0 && cs.lease == nil {
			continue
		}
		k := appKey{appID: cs.appID, pid: cs.caller.PID, uid: cs.caller.UID}
		ent := grouped[k]
		if ent == nil {
			ent = &appEntry{
				app: &bridge.ConnectedApp{
					AppID:       cs.appID,
					AppName:     cs.appName,
					PID:         cs.caller.PID,
					UID:         cs.caller.UID,
					ConnectedAt: cs.connectedAt.Unix(),
				},
				latest: map[string]registeredService{},
			}
			grouped[k] = ent
		}
		app := ent.app
		if app.AppName == "" && cs.appName != "" {
			app.AppName = cs.appName
		}
		if cs.connectedAt.Unix() > 0 && (app.ConnectedAt == 0 || cs.connectedAt.Unix() < app.ConnectedAt) {
			app.ConnectedAt = cs.connectedAt.Unix()
		}
		for _, rs := range cs.services {
			if prev, ok := ent.latest[rs.reg.Service]; !ok || rs.seq > prev.seq {
				ent.latest[rs.reg.Service] = rs
			}
		}
		if cs.lease != nil {
			app.ActiveLease = true
			if app.LeaseReason == "" {
				app.LeaseReason = cs.lease.Reason
			}
		}
	}
	out := make([]bridge.ConnectedApp, 0, len(grouped))
	for _, ent := range grouped {
		app := ent.app
		for _, rs := range ent.latest {
			app.Services = append(app.Services, cloneBridgeService(rs.reg))
		}
		slices.SortFunc(app.Services, func(a, b bridge.ServiceRegistration) int {
			if c := cmp.Compare(a.Service, b.Service); c != 0 {
				return c
			}
			return cmp.Compare(a.Port, b.Port)
		})
		out = append(out, *app)
	}
	slices.SortFunc(out, func(a, b bridge.ConnectedApp) int {
		if c := cmp.Compare(a.AppID, b.AppID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.UID, b.UID); c != 0 {
			return c
		}
		return cmp.Compare(a.PID, b.PID)
	})
	return out, leases
}

// RegisterService implements bridge.Handler.
func (h *Hub) RegisterService(_ context.Context, caller bridge.Caller, connID string, reg bridge.ServiceRegistration) error {
	return h.registerService(caller, connID, reg, "")
}

// checkWakeNetwork validates a scoped request against the same network list the caller sees.
func (h *Hub) checkWakeNetwork(network string) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	for _, n := range h.provider.Networks() {
		if network != "" && n.ID == network {
			return nil
		}
	}
	return &bridge.APIError{Code: bridge.CodeInvalid, Message: "unknown wake network"}
}

// RegisterServiceForNetwork limits only standby demand, leaving service access rules intact.
func (h *Hub) RegisterServiceForNetwork(_ context.Context, caller bridge.Caller, connID string, reg bridge.ServiceRegistration, network string) error {
	if err := h.checkWakeNetwork(network); err != nil {
		return err
	}
	return h.registerService(caller, connID, reg, network)
}

// registerService owns the registration and wake scope for one authenticated session.
func (h *Hub) registerService(caller bridge.Caller, connID string, reg bridge.ServiceRegistration, network string) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	if reg.Port == samehost.Port {
		return &bridge.APIError{Code: bridge.CodeForbidden, Message: fmt.Sprintf("port %d is reserved by EasyTier-MyGo", samehost.Port)}
	}
	if caller.TrustedAndroid && caller.AppID != "" && reg.AppID != caller.AppID {
		return &bridge.APIError{Code: bridge.CodeForbidden, Message: "app_id must match authenticated Android package"}
	}

	h.mu.Lock()
	cs := h.ensureConnLocked(connID, caller, reg.AppID, reg.AppName)
	h.regSeq++
	entry := registeredService{reg: cloneBridgeService(reg), seq: h.regSeq, wakeNetwork: network}
	updated := false
	for i, ex := range cs.services {
		if ex.reg.AppID == reg.AppID && ex.reg.Service == reg.Service {
			cs.services[i] = entry
			updated = true
			break
		}
	}
	if !updated {
		if len(cs.services) >= maxServicesPerConn {
			h.mu.Unlock()
			return &bridge.APIError{Code: bridge.CodeInvalid, Message: "too many services registered on one connection"}
		}
		cs.services = append(cs.services, entry)
	}
	h.mu.Unlock()

	h.Notify()
	h.provider.OnStateChanged()
	return nil
}

// UnregisterService implements bridge.Handler.
func (h *Hub) UnregisterService(_ context.Context, _ bridge.Caller, connID string, reg bridge.ServiceRegistration) error {
	h.mu.Lock()
	cs := h.conns[connID]
	changed := false
	if cs != nil {
		before := len(cs.services)
		cs.services = slices.DeleteFunc(cs.services, func(s registeredService) bool {
			return s.reg.Service == reg.Service && (reg.Port == 0 || s.reg.Port == reg.Port)
		})
		changed = len(cs.services) != before
	}
	h.mu.Unlock()
	if changed {
		h.Notify()
		h.provider.OnStateChanged()
	}
	return nil
}

// AcquireLease implements bridge.Handler.
func (h *Hub) AcquireLease(_ context.Context, caller bridge.Caller, connID string, req bridge.LeaseRequest) error {
	return h.acquireLease(caller, connID, req, "")
}

// AcquireLeaseForNetwork keeps just the requested network awake until release or EOF.
func (h *Hub) AcquireLeaseForNetwork(_ context.Context, caller bridge.Caller, connID string, req bridge.LeaseRequest, network string) error {
	if err := h.checkWakeNetwork(network); err != nil {
		return err
	}
	return h.acquireLease(caller, connID, req, network)
}

// acquireLease records the authenticated lease and its scope atomically.
func (h *Hub) acquireLease(caller bridge.Caller, connID string, req bridge.LeaseRequest, network string) error {
	if err := h.requireEnabled(); err != nil {
		return err
	}
	if caller.TrustedAndroid && caller.AppID != "" && req.AppID != caller.AppID {
		return &bridge.APIError{Code: bridge.CodeForbidden, Message: "app_id must match authenticated Android package"}
	}
	cp := req
	h.mu.Lock()
	cs := h.ensureConnLocked(connID, caller, req.AppID, req.AppName)
	cs.lease = &cp
	cs.leaseNetwork = network
	h.mu.Unlock()

	h.Notify()
	h.provider.OnStateChanged()
	return nil
}

// ReleaseLease implements bridge.Handler.
func (h *Hub) ReleaseLease(_ context.Context, _ bridge.Caller, connID string, _ string) error {
	h.mu.Lock()
	cs := h.conns[connID]
	changed := false
	if cs != nil && cs.lease != nil {
		cs.lease = nil
		cs.leaseNetwork = ""
		changed = true
	}
	h.mu.Unlock()
	if changed {
		h.Notify()
		h.provider.OnStateChanged()
	}
	return nil
}

// OnDisconnect implements bridge.Handler, releasing all services, leases, and
// pending inbound acceptors owned by connID.
func (h *Hub) OnDisconnect(connID string) {
	h.mu.Lock()
	cs, existed := h.conns[connID]
	delete(h.conns, connID)
	hadState := existed && (len(cs.services) > 0 || cs.lease != nil)
	h.disconnectWaitersLocked(connID)
	h.mu.Unlock()
	if hadState {
		h.Notify()
		h.provider.OnStateChanged()
	}
}

// ensureConnLocked returns or initializes the per-connection state entry for connID.
func (h *Hub) ensureConnLocked(connID string, caller bridge.Caller, appID, appName string) *connState {
	cs := h.conns[connID]
	if cs == nil {
		cs = &connState{
			id:          connID,
			caller:      caller,
			appID:       appID,
			appName:     appName,
			connectedAt: time.Now(),
		}
		h.conns[connID] = cs
	} else {
		if cs.appID == "" {
			cs.appID = appID
		}
		if cs.appName == "" && appName != "" {
			cs.appName = appName
		}
	}
	return cs
}

// cloneBridgeService returns a deep copy of a bridge.ServiceRegistration.
func cloneBridgeService(s bridge.ServiceRegistration) bridge.ServiceRegistration {
	return bridge.ServiceRegistration{
		AppID:   s.AppID,
		AppName: s.AppName,
		Service: s.Service,
		Port:    s.Port,
		Protos:  slices.Clone(s.Protos),
		Meta:    maps.Clone(s.Meta),
	}
}
