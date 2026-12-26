package daemon

import (
	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/samehost"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// weight computes a path's share of new connections: faster paths take more,
// relayed ones less; a path that is down takes none.
func weight(sp *samePeer) float64 {
	if !sp.up {
		return 0
	}
	ms := float64(sp.rtt.Microseconds()) / 1000
	if ms <= 0 {
		ms = 50
	}
	w := 1000 / (ms + 10)
	if sp.relayed {
		w /= 2
	}
	return w
}

// setSameView rebuilds the computers snapshot (both multi-network List and
// all-verified Peers), records path-change events, and publishes the active
// weighted multi-path overlay into netmux strictly for Fusion Mode peers with
// >= 2 paths proven by the exact same Ed25519 public key.
func (d *Daemon) setSameView() {
	s := &d.same
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	d.mu.Lock()
	settings := d.settings
	d.mu.Unlock()

	selfNodeID := d.localNodeID()
	balance := d.balanceState(settings.NoBalance)

	s.mu.Lock()
	selfKeyID := ""
	if s.id != nil {
		selfKeyID = s.id.ID
	}
	view := localapi.Computers{Self: selfNodeID, KeyID: selfKeyID}
	var targets []netmux.ComputerTarget
	allMap := map[string]*localapi.ComputerInfo{}
	tgt := map[string]*netmux.ComputerTarget{}
	keys := make([]samePeerKey, 0, len(s.peers))
	count := map[string]int{}
	now := time.Now()
	for k, sp := range s.peers {
		if len(sp.found.Services) > 0 && !now.Before(sp.serviceUntil) {
			sp.clearServices()
			s.servicesChanged = true
		}
		count[sp.found.ID]++
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b samePeerKey) int {
		if c := strings.Compare(a.network, b.network); c != 0 {
			return c
		}
		return a.addr.Compare(b.addr)
	})
	excluded := map[string]bool{}
	aliased := map[string]bool{}
	for _, id := range settings.NoBalanceComputers {
		excluded[id] = true
		if norm := localapi.NormalizeNodeID(id); norm != "" {
			excluded[norm] = true
		}
	}
	for _, k := range keys {
		sp := s.peers[k]
		if sp.found.ID == "" || (selfKeyID != "" && sp.found.ID == selfKeyID) {
			continue
		}
		multi := count[sp.found.ID] >= 2
		if multi && (!sp.reportedKnown || sp.reported != sp.up) {
			if sp.reportedKnown || !sp.up {
				reason := "up"
				if !sp.up {
					reason = "down"
				}
				d.pathEvent(sp, k, reason)
			}
			sp.reported, sp.reportedKnown = sp.up, true
		}
		c := allMap[sp.found.ID]
		if c == nil {
			isExcl := excluded[sp.found.ID] || (sp.found.NodeID != "" && excluded[sp.found.NodeID])
			c = &localapi.ComputerInfo{
				ID:       sp.found.ID,
				NodeID:   sp.found.NodeID,
				Name:     sp.found.Name,
				Excluded: isExcl,
			}
			allMap[sp.found.ID] = c
			tgt[sp.found.ID] = &netmux.ComputerTarget{ID: sp.found.ID}
		} else {
			if c.NodeID == "" && sp.found.NodeID != "" {
				c.NodeID = sp.found.NodeID
			}
			if !c.Excluded && sp.found.NodeID != "" && excluded[sp.found.NodeID] {
				c.Excluded = true
			}
		}
		c.Services = mergePeerServices(c.Services, sp.liveServices(c.ID, now))
		// Iterate in stable path order. A chosen alias outranks an automatic
		// device name even when its path sorts last. Never name a group from a down path.
		if sp.up && sp.label != "" && (c.DisplayName == "" || sp.alias && !aliased[c.ID]) {
			c.DisplayName, aliased[c.ID] = sp.label, sp.alias
		}
		c.Paths = append(c.Paths, localapi.ComputerPath{
			Network: k.network, NetworkName: sp.networkName, Addr: k.addr.String(), Up: sp.up,
			RTTMS: float64(sp.rtt.Microseconds()) / 1000, Relayed: sp.relayed,
		})
		if multi {
			tgt[sp.found.ID].Paths = append(tgt[sp.found.ID].Paths, netmux.SamePath{
				Network: k.network, Dst: k.addr, Weight: weight(sp),
			})
		}
	}
	ids := make([]string, 0, len(allMap))
	for id := range allMap {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	activeBalance := balance == localapi.BalanceOn
	for _, id := range ids {
		c := allMap[id]
		if len(c.Paths) >= 2 {
			if activeBalance && !c.Excluded && hasWorkingPath(tgt[id].Paths) {
				targets = append(targets, *tgt[id])
				c.Balanced = true
			}
			view.List = append(view.List, *c)
		}
		view.Peers = append(view.Peers, *c)
	}
	servicesChanged := s.servicesChanged
	s.servicesChanged = false
	s.mu.Unlock()

	if activeBalance {
		d.setFusionComputers(targets)
	} else {
		d.setFusionComputers(nil)
	}

	s.mu.Lock()
	view.Balance = balance
	changed := servicesChanged || !sameViews(s.view, view)
	s.view = view
	s.mu.Unlock()
	if changed {
		d.notify()
	}
}

// mergePeerServices deduplicates and appends verified samehost services onto existing.
func mergePeerServices(existing []localapi.PeerService, incoming []samehost.ServiceInfo) []localapi.PeerService {
	out := existing
	for _, s := range incoming {
		dup := false
		for _, ex := range out {
			if ex.AppID == s.AppID && ex.Service == s.Service {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		out = append(out, localapi.PeerService{
			AppID:   s.AppID,
			AppName: s.AppName,
			Service: s.Service,
			Port:    s.Port,
			Protos:  slices.Clone(s.Protos),
			Meta:    maps.Clone(s.Meta),
		})
	}
	return out
}

// cloneLocalServices returns a deep copy of localapi.PeerService entries.
func cloneLocalServices(in []localapi.PeerService) []localapi.PeerService {
	if len(in) == 0 {
		return nil
	}
	out := make([]localapi.PeerService, len(in))
	for i, s := range in {
		out[i] = localapi.PeerService{
			AppID:   s.AppID,
			AppName: s.AppName,
			Service: s.Service,
			Port:    s.Port,
			Protos:  slices.Clone(s.Protos),
			Meta:    maps.Clone(s.Meta),
		}
	}
	return out
}

func hasWorkingPath(paths []netmux.SamePath) bool {
	if len(paths) < 2 {
		return false
	}
	for _, p := range paths {
		if p.Weight > 0 {
			return true
		}
	}
	return false
}

// balanceState returns the Balance field of localapi.Computers.
func (d *Daemon) balanceState(off bool) string {
	switch {
	case off:
		return localapi.BalanceOff
	case !d.balances():
		return localapi.BalanceNeedsFusion
	}
	return localapi.BalanceOn
}

// pathEvent records a path of a computer going up, down, or away.
func (d *Daemon) pathEvent(sp *samePeer, k samePeerKey, reason string) {
	ev := health.Event{
		Time:      time.Now(),
		Component: health.Component{Kind: health.KindComputer, ID: sp.found.ID},
		Kind:      health.EventPathChanged,
		Reason:    reason,
		Detail:    strings.Join([]string{sp.found.Name, sp.networkName, k.addr.String()}, " · "),
	}
	switch reason {
	case "up":
		ev.From, ev.To = health.LevelFailed, health.LevelHealthy
	case "down":
		ev.From, ev.To = health.LevelHealthy, health.LevelFailed
	default:
		ev.From, ev.To = health.LevelHealthy, health.LevelUnknown
	}
	d.events.appendEvent(ev)
}

// sameViews compares two computers snapshots, ignoring round-trip jitter.
func sameViews(a, b localapi.Computers) bool {
	if a.Self != b.Self || a.KeyID != b.KeyID || a.Balance != b.Balance || a.Error != b.Error || a.Open != b.Open {
		return false
	}
	return sameComputerSlice(a.List, b.List) && sameComputerSlice(a.Peers, b.Peers)
}

// sameComputerSlice compares two ComputerInfo slices, ignoring RTT jitter.
func sameComputerSlice(a, b []localapi.ComputerInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.ID != y.ID || x.NodeID != y.NodeID || x.Name != y.Name || x.DisplayName != y.DisplayName ||
			x.Balanced != y.Balanced || x.Excluded != y.Excluded || len(x.Paths) != len(y.Paths) || len(x.Services) != len(y.Services) {
			return false
		}
		for j := range x.Paths {
			p, q := x.Paths[j], y.Paths[j]
			if p.Network != q.Network || p.Addr != q.Addr || p.Up != q.Up || p.Relayed != q.Relayed || p.Connections != q.Connections {
				return false
			}
		}
		for j := range x.Services {
			if x.Services[j].Service != y.Services[j].Service || x.Services[j].Port != y.Services[j].Port || x.Services[j].AppID != y.Services[j].AppID || x.Services[j].AppName != y.Services[j].AppName || !slices.Equal(x.Services[j].Protos, y.Services[j].Protos) || !maps.Equal(x.Services[j].Meta, y.Services[j].Meta) {
				return false
			}
		}
	}
	return true
}

// computers answers RequestComputers.
func (d *Daemon) computers() *localapi.Computers {
	d.mu.Lock()
	off := d.settings.NoBalance
	d.mu.Unlock()
	nid, balance := d.localNodeID(), d.balanceState(off)
	s := &d.same
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.view
	v.Self = nid
	v.Balance = balance
	v.List = slices.Clone(v.List)
	v.Peers = slices.Clone(v.Peers)
	now := time.Now()
	for _, group := range [][]localapi.ComputerInfo{v.List, v.Peers} {
		for i := range group {
			c := &group[i]
			c.Services = nil
			for _, p := range c.Paths {
				addr, err := netip.ParseAddr(p.Addr)
				if err != nil {
					continue
				}
				sp := s.peers[samePeerKey{p.Network, addr.Unmap()}]
				c.Services = mergePeerServices(c.Services, sp.liveServices(c.ID, now))
			}
		}
	}
	return &v
}

// decorateSame marks every peer of one network that proved itself over port
// 25880 (both single-network verified peers with Others==nil and multi-network
// computers with sibling network names in Others).
func (d *Daemon) decorateSame(detail *localapi.NetworkDetail, network string) {
	v := d.computers()
	source := v.Peers
	if len(source) == 0 {
		source = v.List
	}
	for i := range detail.Peers {
		a, ok := peerIPv4(detail.Peers[i])
		if !ok || detail.Peers[i].Local {
			continue
		}
		for _, c := range source {
			mine := slices.ContainsFunc(c.Paths, func(p localapi.ComputerPath) bool {
				return p.Network == network && p.Addr == a.String()
			})
			if !mine {
				continue
			}
			pc := &localapi.PeerComputer{
				ID:       c.ID,
				NodeID:   c.NodeID,
				Name:     c.Name,
				Balanced: c.Balanced,
			}
			d.same.mu.Lock()
			services := d.same.peers[samePeerKey{network, a}].liveServices(c.ID, time.Now())
			d.same.mu.Unlock()
			pc.Services = mergePeerServices(nil, services)
			for _, p := range c.Paths {
				if p.Network != network && !slices.Contains(pc.Others, p.NetworkName) {
					pc.Others = append(pc.Others, p.NetworkName)
				}
			}
			detail.Peers[i].Computer = pc
		}
	}
}
