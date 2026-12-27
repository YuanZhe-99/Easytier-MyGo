//go:build !android

package daemon

import (
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/exitroute"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/routemap"
	sing "github.com/sagernet/sing-tun"
	"github.com/sagernet/sing/common/logger"
)

// validateFusionAdapter checks the service's actual build capabilities before any OS mutation.
func validateFusionAdapter(s localapi.FusionAdapter) error {
	if err := netmux.ValidateAdapter(s.Backend, s.Stack); err != nil {
		return err
	}
	if s.IPv4 == "" && s.IPv6 == "" {
		return nil
	}
	_, err := netmux.SelectAddresses(netmux.Addresses{}, s.IPv4, s.IPv6, s.Stack == "system" || s.Stack == "mixed", nil)
	return err
}

// normalizedAdapter expands the legacy zero value without forcing a device restart.
func normalizedAdapter(s localapi.FusionAdapter) localapi.FusionAdapter {
	if s.Backend == "" {
		s.Backend = "native"
	}
	if s.Stack == "" {
		s.Stack = "gvisor"
	}
	return s
}

// adapterStatusLocked returns actual settings instead of projecting pending changes as active.
func (d *Daemon) adapterStatusLocked(st *localapi.FusionStatus) {
	if !d.opts.Privileged {
		return
	}
	st.SingStacks = netmux.SingStacks()
	if ft := d.fusion.tun; ft != nil {
		st.FusionAdapter = normalizedAdapter(ft.adapter)
		st.IPv4, st.IPv6 = ft.addresses.IPv4.String(), ft.addresses.IPv6.String()
	}
}

// chooseFusionAddresses excludes only the adapter being replaced, never another VPN using the same address.
func (d *Daemon) chooseFusionAddresses(s localapi.FusionAdapter, last netmux.Addresses, m *netmux.Mux, own string) (netmux.Addresses, error) {
	if err := validateFusionAdapter(s); err != nil {
		return netmux.Addresses{}, err
	}
	var claims []netip.Prefix
	if m != nil {
		claims = m.AddressClaims()
	}
	for _, lan := range routemap.LocalNetworks(nil) {
		if lan.Interface != own {
			claims = append(claims, lan.Prefix)
		}
	}
	if d.exitBackend != nil {
		routes, err := d.exitBackend.ListIPv4Routes()
		if err != nil {
			return netmux.Addresses{}, err
		}
		if v6, ok := d.exitBackend.(interface {
			ListIPv6Routes() ([]exitroute.OSRoute, error)
		}); ok {
			extra, err := v6.ListIPv6Routes()
			if err != nil {
				return netmux.Addresses{}, err
			}
			routes = append(routes, extra...)
		}
		var idx int
		if own != "" {
			if nic, err := net.InterfaceByName(own); err == nil {
				idx = nic.Index
			}
		}
		for _, r := range routes {
			if r.Prefix.Bits() <= 1 || (idx > 0 && r.IfIndex == idx) || (own != "" && r.IfName == own) {
				continue
			}
			// BSD exposes the local host address through lo0 as well as utun.
			if own != "" && r.IfName == "lo0" && r.Prefix.IsSingleIP() && last.Contains(r.Prefix.Addr()) {
				continue
			}
			claims = append(claims, r.Prefix)
		}
	}
	return netmux.SelectAddresses(last, s.IPv4, s.IPv6, s.Stack == "system" || s.Stack == "mixed", claims)
}

// addressWatch coalesces OS notifications and peer updates without periodic polling.
type addressWatch struct {
	mu      sync.Mutex
	monitor sing.NetworkUpdateMonitor
	timer   *time.Timer
	refresh func()
}

// watchAddresses attaches a read-only route monitor. Peer changes still trigger checks if unavailable.
func (d *Daemon) watchAddresses(ft *fusionTUN) *addressWatch {
	w := &addressWatch{refresh: func() {
		d.lifecycle.Lock()
		defer d.lifecycle.Unlock()
		if d.ctx != nil && d.ctx.Err() != nil {
			return
		}
		d.fusion.mu.Lock()
		active := d.fusion.tun == ft
		d.fusion.mu.Unlock()
		if !active {
			return
		}
		err := d.replaceAdapter(ft.adapter)
		d.fusion.mu.Lock()
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		changed := d.fusion.warning != msg
		d.fusion.warning = msg
		d.fusion.mu.Unlock()
		if changed {
			d.notify()
		}
	}}
	if d.fusion.hooks.openBridge != nil {
		return w
	}
	m, err := sing.NewNetworkUpdateMonitor(logger.NOP())
	if err == nil {
		m.RegisterCallback(w.schedule)
		err = m.Start()
		if err == nil {
			w.monitor = m
		}
	}
	if err != nil {
		d.opts.Logf("fusion interface monitor: %v", err)
	}
	return w
}

// schedule bounds reconciliation frequency during bursts without extending the first deadline.
func (w *addressWatch) schedule() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.refresh == nil || w.timer != nil {
		return
	}
	w.timer = time.AfterFunc(500*time.Millisecond, func() {
		w.mu.Lock()
		fn := w.refresh
		w.timer = nil
		w.mu.Unlock()
		if fn != nil {
			fn()
		}
	})
}

// stop retires pending work before the old adapter is destroyed.
func (w *addressWatch) stop() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.refresh = nil
	if w.timer != nil {
		w.timer.Stop()
	}
	w.mu.Unlock()
	if w.monitor != nil {
		_ = w.monitor.Close()
	}
}

// replaceAdapter rebuilds only the helper ingress, preserving workers, identities and the mux.
// Caller holds lifecycle. Wait for the exit loop outside fusion.mu before replacing its routes.
func (d *Daemon) replaceAdapter(s localapi.FusionAdapter) error {
	d.fusion.mu.Lock()
	old, m := d.fusion.tun, d.fusion.mux
	d.fusion.mu.Unlock()
	if m == nil {
		return errors.New("Fusion is not running")
	}
	var last netmux.Addresses
	var name string
	if old != nil {
		last = old.addresses
		name = old.bridge.Name()
	} else {
		last = netmux.SavedAddresses(d.opts.StateDir)
	}
	a, err := d.chooseFusionAddresses(s, last, m, name)
	if err != nil {
		return err
	}
	if old != nil && normalizedAdapter(old.adapter) == normalizedAdapter(s) && a == last {
		return nil
	}
	d.fusion.mu.Lock()
	if d.fusion.tun != old || d.fusion.mux != m {
		d.fusion.mu.Unlock()
		return errors.New("Fusion changed during adapter selection")
	}
	d.detachFusionTUNLocked()
	d.fusion.mu.Unlock()
	err = closeFusionTUN(old)
	d.fusion.mu.Lock()
	if err == nil {
		err = d.openFusionLocked(s, a)
	}
	if err != nil && old != nil {
		// Never reclaim a conflicting address from a newly connected network.
		restore, restoreErr := d.chooseFusionAddresses(old.adapter, last, m, "")
		if restoreErr == nil {
			restoreErr = d.openFusionLocked(old.adapter, restore)
		}
		err = errors.Join(err, restoreErr)
	}
	if err != nil && d.fusion.tun == nil {
		d.fusion.err = err.Error()
	} else {
		d.fusion.warning = ""
	}
	d.fusion.mu.Unlock()
	d.wakeFusionExit()
	if d.dns != nil {
		d.dns.NotifyNetworkChange()
	}
	d.notify()
	return err
}

// applyAdapter activates a helper selection before committing the mode switch to running workers.
func (d *Daemon) applyAdapter(old, cur localapi.Settings) error {
	if !d.opts.Privileged || cur.NetworkMode != localapi.ModeFusion {
		return nil
	}
	if old.NetworkMode != localapi.ModeFusion {
		d.ensureFusionMux(cur.NetworkPriority)
		d.fusion.mu.Lock()
		msg := d.fusion.err
		d.fusion.mu.Unlock()
		if msg != "" {
			d.stopFusion()
			return errors.New(msg)
		}
	} else if old.FusionAdapter != cur.FusionAdapter {
		return d.replaceAdapter(cur.FusionAdapter)
	}
	return nil
}
