// Package phonehost runs the daemon inside the Android app's process and
// ties it to the app's one VPN (doc/en-us/android.md): EasyTier networks
// run in EasyTier's library (internal/etffi), their packets go through the
// dispatcher (internal/vpnmux), and the VPN module (internal/androidvpn)
// builds the interface the dispatcher asks for and reports the system's
// events. On other platforms Start reports errors.ErrUnsupported.
package phonehost

import "strings"

// Session is the VPN's name in Android's settings.
const Session = "EasyTier MyGo"

// statusText is the notification's text: the connected networks' names.
func statusText(names []string) string { return strings.Join(names, " · ") }

// App is an app the VPN can leave out.
type App struct {
	Package string
	Label   string
}
