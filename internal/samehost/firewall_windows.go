package samehost

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"
)

// firewallRule names the helper's inbound rule for Port.
const firewallRule = "EasyTier MyGo - same computer"

func netsh(args ...string) error {
	cmd := exec.Command("netsh", args...)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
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
	_ = netsh("advfirewall", "firewall", "delete", "rule", "name="+firewallRule)
	return netsh("advfirewall", "firewall", "add", "rule", "name="+firewallRule, "dir=in", "action=allow",
		"protocol=TCP", "localport="+strconv.Itoa(Port), "program="+program, "profile=any", "enable=yes")
}

// RemoveInbound removes the firewall rule (helper uninstall).
func RemoveInbound() error {
	return netsh("advfirewall", "firewall", "delete", "rule", "name="+firewallRule)
}
