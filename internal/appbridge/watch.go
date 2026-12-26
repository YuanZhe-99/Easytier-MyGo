package appbridge

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/YuanZhe-99/MyGo-Network/bridge"
)

// watchView computes each immutable projection at most once per notification.
type watchView struct {
	statusOnce, peersOnce    sync.Once
	status                   bridge.Status
	err                      error
	peers                    []bridge.PeerRecord
	statusDigest, fullDigest string
}

var _ bridge.CapabilityWatcher = (*Hub)(nil)

// Notify invalidates the shared view and coalesces pending subscription updates.
func (h *Hub) Notify() {
	h.mu.Lock()
	h.view = nil
	for _, group := range []map[uint64]chan struct{}{h.watchers, h.passive} {
		for _, ch := range group {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	h.mu.Unlock()
}

// HasWatchers reports whether at least one sibling application currently holds
// an active OpWatch stream.
func (h *Hub) HasWatchers() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.watchers) > 0
}

// Watch implements bridge.Handler, streaming coalesced status and peer updates.
func (h *Hub) Watch(ctx context.Context, caller bridge.Caller, send func(bridge.WatchEvent) error) error {
	return h.subscribe(ctx, caller, false, send)
}

// WatchCapabilities publishes routing changes without requesting active polling or peers.
func (h *Hub) WatchCapabilities(ctx context.Context, caller bridge.Caller, send func(bridge.Status) error) error {
	return h.subscribe(ctx, caller, true, func(ev bridge.WatchEvent) error { return send(*ev.Status) })
}

// subscribe projects the shared view for one caller and coalesces notifications.
func (h *Hub) subscribe(ctx context.Context, caller bridge.Caller, passive bool, send func(bridge.WatchEvent) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	group := h.watchers
	if passive {
		group = h.passive
	}
	h.watchSeq++
	id := h.watchSeq
	wasEmpty := !passive && len(group) == 0
	group[id] = ch
	h.mu.Unlock()
	if wasEmpty {
		h.provider.OnStateChanged()
	}
	defer func() {
		h.mu.Lock()
		delete(group, id)
		nowEmpty := !passive && len(group) == 0
		if len(h.watchers)+len(h.passive) == 0 {
			h.view = nil
		}
		h.mu.Unlock()
		if nowEmpty {
			h.provider.OnStateChanged()
		}
	}()

	var lastDigest string
	var lastRouted bool
	push := func(kind string, dedup bool) error {
		h.mu.Lock()
		if h.view == nil {
			h.view = &watchView{}
		}
		v := h.view
		h.mu.Unlock()
		v.statusOnce.Do(func() {
			v.status, v.err = h.commonStatus()
			v.statusDigest = watchDigest(v.status, nil)
		})
		if v.err != nil {
			return v.err
		}
		st := v.status
		st.CallerRouted = h.provider.CallerRouted(caller)
		dig := v.statusDigest
		var peers []bridge.PeerRecord
		if !passive {
			v.peersOnce.Do(func() {
				v.peers = h.buildPeerRecords()
				v.fullDigest = v.statusDigest + watchDigest(bridge.Status{}, v.peers)
			})
			dig = v.fullDigest
			peers = v.peers
			if len(peers) == 0 {
				kind = "snapshot"
			}
		}
		if dedup && dig == lastDigest && lastRouted == st.CallerRouted {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		st.Networks = slices.Clone(st.Networks)
		st.Capabilities = slices.Clone(st.Capabilities)
		lastRouted = st.CallerRouted
		if err := send(bridge.WatchEvent{Kind: kind, Status: &st, Peers: clonePeers(peers), Full: !passive}); err != nil {
			return err
		}
		lastDigest = dig
		return nil
	}
	if err := push("snapshot", false); err != nil {
		return err
	}

	h.mu.Lock()
	coalesce := h.watchCoalesce
	h.mu.Unlock()
	if coalesce <= 0 {
		coalesce = watchCoalesceInterval
	}

	var timer *time.Timer
	stopTimer := func() {
		if timer != nil {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
	defer stopTimer()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
			// Coalesce rapid updates over watchCoalesceInterval.
			if timer == nil {
				timer = time.NewTimer(coalesce)
			} else {
				stopTimer()
				timer.Reset(coalesce)
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
			// Drain any notification queued during the coalesce window.
			select {
			case <-ch:
			default:
			}
			if err := push("update", true); err != nil {
				return err
			}
		}
	}
}

// digestWriter appends length-prefixed canonical values to a hash writer.
type digestWriter struct {
	w io.Writer
}

// str writes a length-prefixed string.
func (d digestWriter) str(s string) {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(s)))
	_, _ = d.w.Write(n[:])
	_, _ = io.WriteString(d.w, s)
}

// bool writes a single flag byte.
func (d digestWriter) bool(v bool) {
	if v {
		_, _ = d.w.Write([]byte{1})
	} else {
		_, _ = d.w.Write([]byte{0})
	}
}

// int writes a platform-independent count.
func (d digestWriter) int(v int) {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(v))
	_, _ = d.w.Write(n[:])
}

// u16 writes a service port.
func (d digestWriter) u16(v uint16) {
	var n [2]byte
	binary.BigEndian.PutUint16(n[:], v)
	_, _ = d.w.Write(n[:])
}

// sortedStrs writes a canonical list while preserving the source order.
func (d digestWriter) sortedStrs(in []string) {
	cp := slices.Clone(in)
	slices.Sort(cp)
	d.int(len(cp))
	for _, s := range cp {
		d.str(s)
	}
}

// services includes ports, protocols and metadata in a stable order.
func (d digestWriter) services(in []bridge.ServiceRegistration) {
	cp := slices.Clone(in)
	slices.SortFunc(cp, func(a, b bridge.ServiceRegistration) int {
		if c := cmp.Compare(a.AppID, b.AppID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Service, b.Service); c != 0 {
			return c
		}
		return cmp.Compare(a.Port, b.Port)
	})
	d.int(len(cp))
	for _, s := range cp {
		d.str(s.AppID)
		d.str(s.AppName)
		d.str(s.Service)
		d.u16(s.Port)
		d.sortedStrs(s.Protos)
		keys := make([]string, 0, len(s.Meta))
		for k := range s.Meta {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		d.int(len(keys))
		for _, k := range keys {
			d.str(k)
			d.str(s.Meta[k])
		}
	}
}

// watchDigest computes a deterministic topological digest of st and peers for
// OpWatch deduplication, excluding RTT jitter and local app diagnostics.
func watchDigest(st bridge.Status, peers []bridge.PeerRecord) string {
	h := sha256.New()
	d := digestWriter{w: h}
	d.str(st.Protocol)
	d.str(st.NodeID.Hex())
	d.bool(st.HelperEnabled)
	d.str(st.NetworkMode)
	d.str(string(st.Dataplane))
	d.str(st.Socks5Addr)
	d.str(st.DNSAddr)
	d.bool(st.CallerRouted)
	d.sortedStrs(st.Capabilities)

	nets := slices.Clone(st.Networks)
	slices.SortFunc(nets, func(a, b bridge.NetworkStatus) int {
		if c := cmp.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	d.int(len(nets))
	for _, n := range nets {
		d.str(n.ID)
		d.str(n.Kind)
		d.str(n.Name)
		d.str(n.PublicNetID)
		d.bool(n.Connected)
		d.bool(n.CapabilitiesKnown)
		d.bool(n.ScopedSOCKS5)
		d.bool(n.InboundTCP)
		d.str(n.LoopbackTCPPorts)
		d.str(n.SelfIPv4)
		d.str(n.SelfIPv6)
		d.str(n.MagicDNSDomain)
		d.str(n.ScopedDomain)
		d.int(n.PeerCount)
	}

	ps := slices.Clone(peers)
	slices.SortFunc(ps, func(a, b bridge.PeerRecord) int {
		if c := cmp.Compare(a.NodeID.Hex(), b.NodeID.Hex()); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ComputerID, b.ComputerID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.DisplayName, b.DisplayName); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Hostname, b.Hostname); c != 0 {
			return c
		}
		return cmp.Compare(a.ScopedDomain, b.ScopedDomain)
	})
	d.int(len(ps))
	for _, p := range ps {
		d.str(p.NodeID.Hex())
		d.str(p.ComputerID)
		d.str(p.DisplayName)
		d.str(p.Hostname)
		d.str(p.Platform)
		d.bool(p.SameHostVerified)
		d.sortedStrs(p.IPv4s)
		d.sortedStrs(p.IPv6s)
		d.str(p.ScopedDomain)
		d.sortedStrs(p.NetworkIDs)
		d.sortedStrs(p.PublicNetIDs)
		d.services(p.Services)
		paths := make([]string, 0, len(p.Paths))
		for _, path := range p.Paths {
			ph := sha256.New()
			pd := digestWriter{w: ph}
			pd.str(path.NetworkID)
			pd.str(path.PublicNetID)
			pd.str(path.Hostname)
			pd.str(path.IPv4)
			pd.str(path.IPv6)
			pd.str(path.ScopedDomain)
			pd.services(path.Services)
			paths = append(paths, string(ph.Sum(nil)))
		}
		d.sortedStrs(paths)
	}
	return hex.EncodeToString(h.Sum(nil))
}
