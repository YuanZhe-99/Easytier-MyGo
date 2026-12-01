package dnsmanager

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Windows routes zones through the Name Resolution Policy Table (NRPT):
// one local rule per 50 names, under GUIDs of our own prefix, pointing at
// the resolver on a loopback address. Clear deletes every rule with that
// prefix, so rules a crashed daemon left are removed at the next start.
const (
	nrptLocal = `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig`
	nrptGP    = `SOFTWARE\Policies\Microsoft\Windows NT\DNSClient\DnsPolicyConfig`
	// nrptPrefix starts every rule key this app writes.
	nrptPrefix = "{6d3c8e1a-5b7f-4e2a-9c1d-e7a5"
	nrptMax    = 50
	winAddr    = "127.0.0.153"
)

type nrpt struct{ run runner }

// DefaultSystem is the platform's adapter (NRPT on Windows).
func DefaultSystem() System { return &nrpt{run: execRun} }

func (n *nrpt) Name() string { return "NRPT" }

// Supported refuses a computer whose NRPT group policy holds rules of its
// own: Windows then reads only the policy table, which this app does not
// write.
func (n *nrpt) Supported() error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, nrptGP, registry.READ)
	if err != nil {
		return nil
	}
	defer k.Close()
	names, _ := k.ReadSubKeyNames(-1)
	for _, s := range names {
		if !strings.HasPrefix(strings.ToLower(s), nrptPrefix) {
			return unsupported{"group policy manages DNS rules on this computer"}
		}
	}
	return nil
}

func (n *nrpt) Prepare() (string, error) { return winAddr + ":53", nil }

// Route writes the rules and makes the DNS Client reread them.
func (n *nrpt) Route(addr string, zones []string, all bool) error {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return err
	}
	if ap.Port() != 53 {
		return fmt.Errorf("the Windows DNS client only uses port 53")
	}
	names := make([]string, 0, len(zones)+1)
	for _, z := range zones {
		names = append(names, "."+z)
	}
	if all {
		names = append(names, ".")
	}
	want := map[string]bool{}
	for i := 0; len(names) > 0; i++ {
		chunk := names[:min(nrptMax, len(names))]
		names = names[len(chunk):]
		id := fmt.Sprintf("%s%08x}", nrptPrefix, i)
		want[id] = true
		k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, nrptLocal+`\`+id, registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("NRPT rule: %w", err)
		}
		err = firstErr(
			k.SetDWordValue("Version", 2),
			k.SetStringsValue("Name", chunk),
			k.SetStringValue("GenericDNSServers", ap.Addr().String()),
			k.SetDWordValue("ConfigOptions", 8),
			k.SetStringValue("IPSECCARestriction", ""),
			k.SetStringValue("Comment", "EasyTier MyGo"),
		)
		k.Close()
		if err != nil {
			return fmt.Errorf("NRPT rule: %w", err)
		}
	}
	if err := n.deleteRules(func(id string) bool { return !want[id] }); err != nil {
		return err
	}
	n.refresh()
	return nil
}

// Clear deletes every rule this app wrote.
func (n *nrpt) Clear() error {
	if err := n.deleteRules(func(string) bool { return true }); err != nil {
		return err
	}
	n.refresh()
	return nil
}

func (n *nrpt) deleteRules(match func(id string) bool) error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, nrptLocal, registry.READ)
	if err != nil {
		return nil
	}
	ids, _ := k.ReadSubKeyNames(-1)
	k.Close()
	for _, id := range ids {
		l := strings.ToLower(id)
		if strings.HasPrefix(l, nrptPrefix) && match(l) {
			if err := registry.DeleteKey(registry.LOCAL_MACHINE, nrptLocal+`\`+id); err != nil {
				return fmt.Errorf("remove NRPT rule: %w", err)
			}
		}
	}
	return nil
}

// refresh makes the DNS Client reread its policy and drop cached answers.
// Notes: the DNS Client rereads NRPT rules on a machine policy refresh;
// without one, rules written to the registry may never take effect
// (seen on a Surface Laptop: the rule was written, the effective policy
// lacked it). ipconfig alone does not reload them.
func (n *nrpt) refresh() {
	if procRefreshPolicyEx.Find() == nil {
		_, _, _ = procRefreshPolicyEx.Call(1, rpForce)
	}
	ctx := context.Background()
	_, _ = n.run(ctx, "ipconfig", "/registerdns")
	_, _ = n.run(ctx, "ipconfig", "/flushdns")
}

// RefreshPolicyEx (userenv.dll) refreshes machine policy; RP_FORCE
// reapplies it even when nothing changed.
var procRefreshPolicyEx = windows.NewLazySystemDLL("userenv.dll").NewProc("RefreshPolicyEx")

const rpForce = 1

// Upstreams are the DNS servers of the network adapters that are up.
func (n *nrpt) Upstreams() []netip.AddrPort {
	var size uint32 = 15000
	var buf []byte
	for range 3 {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST,
			0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return nil
		}
		break
	}
	var out []netip.AddrPort
	seen := map[netip.Addr]bool{}
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		if aa.OperStatus != windows.IfOperStatusUp || aa.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			continue
		}
		for d := aa.FirstDnsServerAddress; d != nil; d = d.Next {
			sa, err := d.Address.Sockaddr.Sockaddr()
			if err != nil {
				continue
			}
			var ad netip.Addr
			switch s := sa.(type) {
			case *syscall.SockaddrInet4:
				ad = netip.AddrFrom4(s.Addr)
			case *syscall.SockaddrInet6:
				ad = netip.AddrFrom16(s.Addr)
			default:
				continue
			}
			// fec0:0:0:ffff::1-3 are the obsolete site-local placeholders.
			if ad.Is6() && strings.HasPrefix(ad.String(), "fec0:0:0:ffff::") {
				continue
			}
			if !seen[ad] {
				seen[ad] = true
				out = append(out, netip.AddrPortFrom(ad, 53))
			}
		}
	}
	return withoutSelf(out, winAddr+":53")
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
