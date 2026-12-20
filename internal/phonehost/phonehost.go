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
)

// controlSocket locates the in-process daemon's control endpoint inside Android app storage.
func controlSocket(home string) string { return filepath.Join(home, "run", "ctl.sock") }

// Session is the VPN's name in Android's settings.
const Session = "EasyTier MyGo"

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
