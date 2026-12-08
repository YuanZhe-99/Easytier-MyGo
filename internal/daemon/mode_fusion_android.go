//go:build android

package daemon

// fusionTUN is unused on Android, where phonehost owns the single VpnService
// TUN descriptor directly at Layer 3 with zero gVisor overhead.
type fusionTUN struct{}

func (d *Daemon) startFusionTUNLocked() {}
func (d *Daemon) closeFusionTUNLocked() {}
func (d *Daemon) syncFusionExit()       {}
