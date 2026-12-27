//go:build android

package daemon

import (
	"errors"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// validateFusionAdapter leaves Android VPN ownership with phonehost.
func validateFusionAdapter(s localapi.FusionAdapter) error {
	if s != (localapi.FusionAdapter{}) {
		return errors.New("Android uses the system VPN adapter")
	}
	return nil
}

// applyAdapter leaves VpnService reconciliation to phonehost.
func (*Daemon) applyAdapter(old, cur localapi.Settings) error { return nil }

// adapterStatusLocked exposes the current Android VPN address selection.
func (d *Daemon) adapterStatusLocked(st *localapi.FusionStatus) {
	if m := d.fusion.mux; m != nil && m.HasVPN() {
		a := m.Addresses()
		st.IPv4, st.IPv6 = a.IPv4.String(), a.IPv6.String()
	}
}

// fusionHooks and fusionTUN are unused on Android, where phonehost owns the
// single VpnService TUN descriptor directly at Layer 3 with zero gVisor overhead.
type fusionHooks struct{}
type fusionTUN struct{}

func (d *Daemon) startFusionTUNLocked()             {}
func (d *Daemon) detachFusionTUNLocked() *fusionTUN { return nil }
func closeFusionTUN(*fusionTUN)                     {}
func (d *Daemon) wakeFusionExit()                   {}
func (d *Daemon) syncFusionExit()                   {}
