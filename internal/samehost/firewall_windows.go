package samehost

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

// firewallRule names the helper's inbound rule for Port.
const firewallRule = "EasyTier MyGo - same computer"

func netsh(args ...string) error {
	bin, err := fsutil.SystemBin("netsh")
	if err != nil {
		return err
	}
	cmd := exec.Command(bin, args...)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("netsh: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// AllowInbound lets connections to Port reach program through Windows
// Firewall (the helper only; replaced on every start).
// Side effects: replaces the firewall rule named firewallRule.
func AllowInbound(program string) error {
	if !filepath.IsAbs(program) || strings.ContainsAny(program, "\"\r\n") {
		return fmt.Errorf("invalid firewall program path %q", program)
	}
	_ = netsh("advfirewall", "firewall", "delete", "rule", "name="+firewallRule)
	return netsh("advfirewall", "firewall", "add", "rule", "name="+firewallRule, "dir=in", "action=allow",
		"protocol=TCP", "localport="+strconv.Itoa(Port), "program="+program, "profile=any", "enable=yes")
}

// RemoveInbound removes the firewall rule (helper uninstall).
func RemoveInbound() error {
	return netsh("advfirewall", "firewall", "delete", "rule", "name="+firewallRule)
}
