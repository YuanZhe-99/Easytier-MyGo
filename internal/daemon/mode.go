package daemon

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/netmux"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/profiles"
)

// effectiveNetworkMode returns the active network management mode for this
// daemon: always ModeFusion on Android; on desktop ModeFusion when configured
// in Settings.NetworkMode, else ModeIndependent.
func (d *Daemon) effectiveNetworkMode() localapi.NetworkMode {
	if d.opts.Host == localapi.HostAndroid {
		return localapi.ModeFusion
	}
	d.mu.Lock()
	mode := d.settings.NetworkMode
	d.mu.Unlock()
	if mode == localapi.ModeFusion {
		return localapi.ModeFusion
	}
	return localapi.ModeIndependent
}

// isFusion reports whether the daemon currently runs in Fusion Mode.
func (d *Daemon) isFusion() bool {
	return d.effectiveNetworkMode() == localapi.ModeFusion
}

// effectiveFusionProxy returns the loopback listen address configured for
// Desktop No-Privileges Fusion Mode (defaulting to netmux.DefaultProxyAddr).
func (d *Daemon) effectiveFusionProxy() string {
	d.mu.Lock()
	addr := strings.TrimSpace(d.settings.FusionProxy)
	d.mu.Unlock()
	if addr == "" {
		return netmux.DefaultProxyAddr
	}
	return addr
}

// validateModeSettings checks NetworkMode, NetworkPriority, FusionAdapter and FusionProxy
// before persisting updated settings.
// Inputs: host is the daemon's Host kind; s is the candidate settings struct.
// Returns: an error when any field is invalid or unsafe.
func validateModeSettings(host localapi.Host, s *localapi.Settings) error {
	if err := validateFusionAdapter(s.FusionAdapter); err != nil {
		return err
	}
	switch s.NetworkMode {
	case "", localapi.ModeIndependent, localapi.ModeFusion:
	default:
		return fmt.Errorf("unknown network mode %q", s.NetworkMode)
	}
	if host == localapi.HostAndroid && s.NetworkMode == localapi.ModeIndependent {
		return fmt.Errorf("Android always runs in Fusion mode")
	}
	if addr := strings.TrimSpace(s.FusionProxy); addr != "" {
		ap, err := netip.ParseAddrPort(addr)
		if err != nil {
			return fmt.Errorf("fusion proxy address %q must be host:port", addr)
		}
		if !ap.Addr().IsLoopback() {
			return fmt.Errorf("fusion proxy address %q must use a loopback address (such as 127.0.0.1)", addr)
		}
		s.FusionProxy = ap.String()
	} else {
		s.FusionProxy = ""
	}
	// Deduplicate priority list while preserving user order.
	if len(s.NetworkPriority) > 0 {
		seen := map[string]bool{}
		clean := make([]string, 0, len(s.NetworkPriority))
		for _, id := range s.NetworkPriority {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			clean = append(clean, id)
		}
		s.NetworkPriority = clean
	}
	return nil
}

// checkPrivilege dispatches privilege and mode-specific pre-start checks to
// either Independent Mode or Fusion Mode.
func (d *Daemon) checkPrivilege(id string) error {
	text, _, err := d.store.Config(id)
	if err != nil {
		return err
	}
	if d.isFusion() {
		return d.fusionCheckPrivilege(id, text)
	}
	return d.independentCheckPrivilege(id, text)
}

// modeTailscaleExits returns exit candidates for a Tailscale network according
// to the active network mode (Independent vs Fusion).
func (d *Daemon) modeTailscaleExits(p profiles.Profile, st localapi.NetworkStatus, e *workerEntry) []localapi.ExitCandidate {
	if d.isFusion() {
		return d.fusionTailscaleExits(p, st, e)
	}
	return d.independentTailscaleExits(p, st, e)
}

// modeEasyTierExits returns exit candidates for an EasyTier network according
// to the active network mode (Independent vs Fusion).
func (d *Daemon) modeEasyTierExits(p profiles.Profile, st localapi.NetworkStatus, e *workerEntry) []localapi.ExitCandidate {
	if d.isFusion() {
		return d.fusionEasyTierExits(p, st, e)
	}
	return d.independentEasyTierExits(p, st, e)
}

// applyModeSettings reconciles Fusion/Independent mode transitions, priority
// reordering, and Fusion proxy address changes after settings are persisted.
func (d *Daemon) applyModeSettings(old, cur localapi.Settings) {
	oldMode := old.NetworkMode
	if oldMode == "" && d.opts.Host != localapi.HostAndroid {
		oldMode = localapi.ModeIndependent
	} else if d.opts.Host == localapi.HostAndroid {
		oldMode = localapi.ModeFusion
	}
	newMode := d.effectiveNetworkMode()

	if !slices.Equal(old.NetworkPriority, cur.NetworkPriority) {
		d.syncPriority(cur.NetworkPriority)
	}
	if oldMode != newMode {
		d.switchNetworkMode(newMode)
		return
	}
	if newMode == localapi.ModeFusion && old.FusionProxy != cur.FusionProxy {
		d.restartFusionIngress()
	}
}
