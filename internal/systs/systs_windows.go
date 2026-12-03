package systs

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// detect asks the service manager about the "Tailscale" service (query
// rights only, so it works without administrator rights) and reads the
// version from the installer's uninstall entry.
func detect() Info {
	var i Info
	if scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT); err == nil {
		name, _ := windows.UTF16PtrFromString("Tailscale")
		if h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS); err == nil {
			i.Installed = true
			var q windows.SERVICE_STATUS
			if windows.QueryServiceStatus(h, &q) == nil {
				i.Running = q.CurrentState == windows.SERVICE_RUNNING
			}
			windows.CloseServiceHandle(h)
		}
		windows.CloseServiceHandle(scm)
	}
	if v := uninstallVersion(); v != "" {
		i.Installed, i.Version = true, v
	}
	return i
}

// uninstallVersion finds DisplayVersion of the uninstall entry named
// "Tailscale" ("" when none).
func uninstallVersion() string {
	const path = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return ""
	}
	defer k.Close()
	names, _ := k.ReadSubKeyNames(-1)
	for _, n := range names {
		sk, err := registry.OpenKey(registry.LOCAL_MACHINE, path+`\`+n, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		dn, _, _ := sk.GetStringValue("DisplayName")
		dv, _, _ := sk.GetStringValue("DisplayVersion")
		sk.Close()
		if dn == "Tailscale" && dv != "" {
			return dv
		}
	}
	return ""
}

// homebrew: Homebrew's Tailscale is looked for on macOS only.
func homebrew() (string, string, bool) { return "", "", false }
