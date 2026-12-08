//go:build android

package daemon

// fusionTUN is unused on Android, where phonehost owns the single VpnService
// TUN descriptor directly at Layer 3 with zero gVisor overhead.
type fusionTUN struct{}

func (d *Daemon) startFusionTUNLocked()             {}
func (d *Daemon) detachFusionTUNLocked() *fusionTUN { return nil }
func closeFusionTUN(*fusionTUN)                     {}
func (d *Daemon) wakeFusionExit()                   {}
func (d *Daemon) syncFusionExit()                   {}
