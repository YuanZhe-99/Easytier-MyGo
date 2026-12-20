// Package helper installs, removes and inspects the privileged helper: the
// daemon registered once with the operating system so that networks which
// need a virtual network device can run without asking for administrator
// rights again (doc/en-us/run-modes.md).
//
// Install and Uninstall run as root (the GUI starts them through pkexec);
// Inspect runs as anyone.
package helper

import (
	"errors"
	"path/filepath"
	"runtime"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/bundlesig"
	"github.com/YuanZhe-99/MyGo-Helper/service"
)

// Layout of an installed helper (BinDir and StateDir are per platform, in
// paths_*.go). The binaries are administrator-owned copies, so a user
// cannot swap what the helper executes.
const (
	// Group may control the helper in addition to the operator (Linux).
	Group = "easytier-mygo"
	// Unit is the systemd service; Unit+".socket" starts it on demand.
	Unit = "easytier-mygo"
	// IdleExit ends an on-demand helper nobody uses.
	IdleExit = "60s"
)

// Binaries are the files the helper needs, copied from the app bundle;
// Optional ones are copied when present (upx unpacks downloaded cores);
// WindowsDrivers are the Windows TUN/capture driver companions.
var (
	Binaries       = []string{"easytier-mygo-svc", "easytier-core", "easytier-cli"}
	Optional       = []string{"upx", "upx-COPYING"}
	WindowsDrivers = []string{"wintun.dll", "Packet.dll", "WinDivert64.sys"}
)

// ErrUnsupported reports a platform without a helper backend yet.
var ErrUnsupported = errors.New("the privileged helper is not available on this platform yet")

// Status describes the helper as installed on this machine.
type Status = service.Status

// InstallOptions describes an installation.
type InstallOptions struct {
	// From is the directory holding the bundle's binaries.
	From string
	// Operator is the uid allowed to control the helper (Linux, macOS).
	Operator uint32
	// OperatorSID is the operator on Windows.
	OperatorSID string
	// AllowUnsigned allows installing from an unsigned development directory
	// when neither bundle.json nor bundle.sig is present and the build was not
	// linked with bundlesig.RequireSigned(). Ignored on signed release builds.
	AllowUnsigned bool
}

// SvcPath is the installed administrator-owned daemon binary path.
func SvcPath() string { return svcPath() }

// svcPath is the installed daemon binary.
func svcPath() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(BinDir, "easytier-mygo-svc.exe")
	}
	return filepath.Join(BinDir, "easytier-mygo-svc")
}

// helperSpec binds paths, service identity, components and independent release keys.
func helperSpec() service.Spec {
	key, keyErr := bundlesig.PublicKey()
	verifier, err := bundlesig.Verifier(key)
	if err != nil {
		keyErr = err
	}
	s := service.Spec{Name: Unit, Description: "EasyTier MyGo privileged helper", DisplayName: "EasyTier MyGo helper",
		Documentation: "https://github.com/YuanZhe-99/Easytier-MyGo", Label: "com.yuanzhe.easytiermygo.helper",
		Executable: filepath.Base(svcPath()), BinDir: BinDir, StateDir: StateDir, Required: requiredBundleFiles(),
		Optional: []string{exeName("upx"), "upx-COPYING"}, Socket: "/run/easytier-mygo/ctl.sock", IdleExit: IdleExit, ExecStopPost: "dns-cleanup",
		Verifier: verifier, KeyError: keyErr, RequireSigned: bundlesig.RequireSigned()}
	if runtime.GOOS == "windows" {
		s.Name = "EasyTierMyGoHelper"
		s.Description = "Runs EasyTier networks for EasyTier MyGo."
		s.Drivers = WindowsDrivers
	}
	return s
}

// manager holds the update lock until the service manager restarts the daemon.
var manager = service.Manager{Spec: helperSpec()}

// SocketUnit describes on-demand systemd activation.
func SocketUnit() string { return manager.Spec.SocketUnit() }

// ServiceUnit includes the idle timeout and post-stop DNS cleanup.
func ServiceUnit() string { return manager.Spec.ServiceUnit() }
