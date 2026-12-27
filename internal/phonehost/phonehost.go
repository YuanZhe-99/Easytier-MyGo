// Package phonehost runs the daemon inside the Android app's process and
// ties it to the app's one VPN (doc/en-us/android.md): EasyTier networks
// run in EasyTier's library (internal/etffi), their packets go through the
// dispatcher (internal/netmux), and the VPN module (internal/androidvpn)
// builds the interface the dispatcher asks for and reports the system's
// events. On other platforms Start reports errors.ErrUnsupported.
package phonehost

import (
	"path/filepath"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/androidvpn"
)

// controlSocket locates the in-process daemon's control endpoint inside Android app storage.
func controlSocket(home string) string { return filepath.Join(home, "run", "ctl.sock") }

// Session is the VPN's name in Android's settings.
const Session = "EasyTier MyGo"

// PowerStats combines process-lifetime totals with device-boot UID traffic
// only when requested. Local L3 counters exclude engine transport traffic.
type PowerStats struct {
	UIDTraffic     androidvpn.TrafficTotals `json:"uid_traffic"`
	LinkRefreshes  uint64                   `json:"link_refreshes"`
	IdleSleeps     uint64                   `json:"idle_sleeps"`
	BridgeWakes    uint64                   `json:"app_wakes"`
	PacketWakes    uint64                   `json:"packet_wakes"`
	DNSWakes       uint64                   `json:"dns_wakes"`
	BlockedWakes   uint64                   `json:"suppressed_wakes"`
	PacketsIn      uint64                   `json:"packets_in"`
	PacketsOut     uint64                   `json:"packets_out"`
	PacketsDropped uint64                   `json:"packets_dropped"`
	DNSQueries     uint64                   `json:"dns_queries"`
}

// statusText is the notification's text: active and standby networks.
func statusText(active, standby []string) string {
	switch {
	case len(active) > 0 && len(standby) > 0:
		return strings.Join(active, " · ") + " · " + strings.Join(standby, " · ") + " (standby)"
	case len(active) > 0:
		return strings.Join(active, " · ")
	case len(standby) > 0:
		return strings.Join(standby, " · ") + " (standby)"
	default:
		return ""
	}
}

// App is an app the VPN can leave out.
type App struct {
	Package string
	Label   string
}
