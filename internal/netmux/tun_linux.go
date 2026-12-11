//go:build linux && !android

package netmux

import (
	"fmt"
	"net/netip"
	"os/exec"
	"strings"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
)

type linuxTUNSystem struct{}

func newTUNSystem() tunSystem { return linuxTUNSystem{} }

func (linuxTUNSystem) adapterName() string { return "etmygo0" }

func ipCmd(args ...string) error {
	bin, err := fsutil.SystemBin("ip")
	if err != nil {
		return err
	}
	out, err := exec.Command(bin, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ip %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return nil
}

// cleanup removes any legacy v0.5.x Same-Computer balancer policy rules (table 5280).
func (linuxTUNSystem) cleanup() {
	for range 8 {
		if ipCmd("-4", "rule", "del", "priority", "5200", "lookup", "5280") != nil {
			break
		}
	}
	_ = ipCmd("-4", "route", "flush", "table", "5280")
}

// up assigns FusionIPv4/32 and FusionIPv6/128 to the single Fusion TUN device.
func (linuxTUNSystem) up(name string) error {
	if err := ipCmd("-4", "addr", "replace", FusionIPv4.String()+"/32", "dev", name); err != nil {
		return err
	}
	_ = ipCmd("-6", "addr", "replace", FusionIPv6.String()+"/128", "dev", name)
	return ipCmd("link", "set", "dev", name, "mtu", "1280", "up")
}

func (linuxTUNSystem) addRoute(name string, pfx netip.Prefix) error {
	fam := "-4"
	if pfx.Addr().Is6() {
		fam = "-6"
	}
	return ipCmd(fam, "route", "replace", pfx.Masked().String(), "dev", name)
}

func (linuxTUNSystem) delRoute(name string, pfx netip.Prefix) error {
	fam := "-4"
	if pfx.Addr().Is6() {
		fam = "-6"
	}
	err := ipCmd(fam, "route", "del", pfx.Masked().String(), "dev", name)
	if err != nil && strings.Contains(err.Error(), "No such process") {
		return nil
	}
	return err
}
