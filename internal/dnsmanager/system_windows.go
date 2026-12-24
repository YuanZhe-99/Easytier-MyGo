package dnsmanager

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Windows routes zones through the Name Resolution Policy Table (NRPT):
// one local rule per forward zone and one per 50 reverse zones, under GUIDs
// of our own prefix, pointing at the resolver on a loopback address. Clear
// deletes every rule with our current or legacy prefix, so rules a crashed
// daemon left are removed at the next start.
const (
	nrptLocal = `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig`
	nrptGP    = `SOFTWARE\Policies\Microsoft\Windows NT\DNSClient\DnsPolicyConfig`
	winAddr   = "127.0.0.153"
)

type nrpt struct {
	run  runner
	root registry.Key
}

var winUpstreamsCache cachedUpstreams

// DefaultSystem is the platform's adapter (NRPT on Windows).
func DefaultSystem() System { return &nrpt{run: execRun, root: registry.LOCAL_MACHINE} }

// DefaultUpstreams reads this computer's DNS servers without requiring
// administrator rights (used in No privileges mode and for system DNS display).
func DefaultUpstreams() []netip.AddrPort { return (&nrpt{run: execRun}).Upstreams() }

// InvalidateUpstreams drops the cached Windows adapter DNS scan so the next
// lookup reads live interface and routing state immediately.
func (*nrpt) InvalidateUpstreams() { winUpstreamsCache.invalidate() }

func (n *nrpt) Name() string { return "NRPT" }

// rules returns an empty set only for an absent or empty NRPT branch.
func (n *nrpt) rules(path string) ([]string, error) {
	k, err := registry.OpenKey(n.root, path, registry.ENUMERATE_SUB_KEYS)
	if errors.Is(err, registry.ErrNotExist) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open NRPT: %w", err)
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil, fmt.Errorf("enumerate NRPT: %w", err)
	}
	return names, nil
}

// Supported refuses a computer whose NRPT group policy holds rules of its
// own: Windows then reads only the policy table, which this app does not
// write.
func (n *nrpt) Supported() error {
	names, err := n.rules(nrptGP)
	if err != nil {
		return err
	}
	for _, s := range names {
		if !isOwnedNRPTKey(s) {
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
	rules := nrptRuleSets(zones, all)
	want := map[string]bool{}
	for i, chunk := range rules {
		id := fmt.Sprintf("%s%08x}", nrptPrefix, i)
		want[id] = true
		k, _, err := registry.CreateKey(n.root, nrptLocal+`\`+id, registry.SET_VALUE)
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
	winUpstreamsCache.invalidate()
	return nil
}

// Clear deletes every rule this app wrote.
func (n *nrpt) Clear() error {
	if err := n.deleteRules(func(string) bool { return true }); err != nil {
		return err
	}
	n.refresh()
	winUpstreamsCache.invalidate()
	return nil
}

func (n *nrpt) deleteRules(match func(id string) bool) error {
	ids, err := n.rules(nrptLocal)
	if err != nil {
		return err
	}
	for _, id := range ids {
		l := strings.ToLower(id)
		if isOwnedNRPTKey(l) && match(l) {
			if err := registry.DeleteKey(n.root, nrptLocal+`\`+id); err != nil {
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

const gaaFlagIncludeGateways = 0x0080

// defaultGatewayMetrics returns a map from interface index to the lowest
// IPv4/IPv6 default-route metric for adapters that currently own a default
// gateway.
func defaultGatewayMetrics() map[uint32]uint32 {
	out := map[uint32]uint32{}
	for _, family := range []uint16{windows.AF_INET, windows.AF_INET6} {
		var table *windows.MibIpForwardTable2
		if err := windows.GetIpForwardTable2(family, &table); err != nil {
			continue
		}
		for _, r := range table.Rows() {
			if r.Loopback != 0 || r.DestinationPrefix.PrefixLength != 0 {
				continue
			}
			idx := r.InterfaceIndex
			if prev, ok := out[idx]; !ok || r.Metric < prev {
				out[idx] = r.Metric
			}
		}
		windows.FreeMibTable(unsafe.Pointer(table))
	}
	return out
}

// Upstreams are the DNS servers of the network adapters that are up,
// preferring physical adapters with a default gateway over virtual or TUN
// adapters (issue #6). Results are cached for systemUpstreamsTTL and
// invalidated on network, settings, or upstream failure events.
func (n *nrpt) Upstreams() []netip.AddrPort {
	return winUpstreamsCache.get(readWindowsUpstreams)
}

func readWindowsUpstreams() []netip.AddrPort {
	var size uint32 = 15000
	var buf []byte
	flags := uint32(windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | gaaFlagIncludeGateways)
	for range 3 {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags,
			0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return nil
		}
		break
	}
	gwMetrics := defaultGatewayMetrics()
	var adapters []winAdapterInfo
	for aa := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); aa != nil; aa = aa.Next {
		if aa.OperStatus != windows.IfOperStatusUp || aa.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK {
			continue
		}
		var servers []netip.AddrPort
		seen := map[netip.Addr]bool{}
		for d := aa.FirstDnsServerAddress; d != nil; d = d.Next {
			sa, err := d.Address.Sockaddr.Sockaddr()
			if err != nil {
				continue
			}
			ad, ok := dnsServerAddr(sa)
			if ok && !seen[ad] {
				seen[ad] = true
				servers = append(servers, netip.AddrPortFrom(ad, 53))
			}
		}
		servers = withoutSelf(servers, winAddr+":53")
		if len(servers) == 0 {
			continue
		}
		routeMetric, hasRouteGW := gwMetrics[aa.IfIndex]
		hasGW := hasRouteGW || aa.FirstGatewayAddress != nil
		metric := aa.Ipv4Metric
		if hasRouteGW {
			metric += routeMetric
		}
		adapters = append(adapters, winAdapterInfo{
			Name:         windows.UTF16PtrToString(aa.FriendlyName),
			Desc:         windows.UTF16PtrToString(aa.Description),
			IfType:       aa.IfType,
			HasDefaultGW: hasGW,
			Metric:       metric,
			Servers:      servers,
		})
	}
	return selectWindowsUpstreams(adapters)
}

// dnsServerAddr is an adapter's DNS server address as the forwarder dials
// it: a link-local IPv6 server (a router's fe80::1, announced by
// router advertisements) keeps its interface as the zone, without which it
// cannot be reached.
// Returns: false for the obsolete site-local placeholders
// (fec0:0:0:ffff::1-3) and for other address families.
func dnsServerAddr(sa syscall.Sockaddr) (netip.Addr, bool) {
	switch s := sa.(type) {
	case *syscall.SockaddrInet4:
		return netip.AddrFrom4(s.Addr), true
	case *syscall.SockaddrInet6:
		ad := netip.AddrFrom16(s.Addr)
		if strings.HasPrefix(ad.String(), "fec0:0:0:ffff::") {
			return netip.Addr{}, false
		}
		if s.ZoneId != 0 && (ad.IsLinkLocalUnicast() || ad.IsLinkLocalMulticast()) {
			ad = ad.WithZone(strconv.FormatUint(uint64(s.ZoneId), 10))
		}
		return ad, true
	}
	return netip.Addr{}, false
}

// DnsQuery options of the system check: ask the servers (not the cache,
// the hosts file, NetBIOS or multicast), as the DNS Client routes it.
const (
	dnsQueryBypassCache  = 0x00000008
	dnsQueryNoHostsFile  = 0x00000040
	dnsQueryNoNetBT      = 0x00000080
	dnsQueryNoMulticast  = 0x00000800
	dnsFreeRecordList    = 1
	dnsProbeQueryOptions = dnsQueryBypassCache | dnsQueryNoHostsFile | dnsQueryNoNetBT | dnsQueryNoMulticast
)

// Probe asks the DNS Client, as programs do, for name: with the NRPT rules
// in effect the query goes to the resolver, which is how the manager
// knows they work. DnsQuery blocks until an answer or the client's own
// timeout, so the ctx only bounds how long the caller waits.
func (n *nrpt) Probe(_ context.Context, name string) {
	var rec *windows.DNSRecord
	_ = windows.DnsQuery(name, windows.DNS_TYPE_A, dnsProbeQueryOptions, nil, &rec, nil)
	if rec != nil {
		// A "no such name" answer can carry the zone's SOA record.
		windows.DnsRecordListFree(rec, dnsFreeRecordList)
	}
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
