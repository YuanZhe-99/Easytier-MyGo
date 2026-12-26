package dnsmanager

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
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
	nrptPolicy
	root registry.Key
}

var winUpstreamsCache cachedUpstreams

// DefaultSystem is the platform's adapter (NRPT on Windows).
func DefaultSystem() System { return &nrpt{root: registry.LOCAL_MACHINE} }

// DefaultUpstreams reads this computer's DNS servers without requiring
// administrator rights (used in No privileges mode and for system DNS display).
func DefaultUpstreams() []netip.AddrPort { return (&nrpt{}).Upstreams() }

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

// reconcilesStartup marks Route as able to prune stale owned keys on its first pass.
func (*nrpt) reconcilesStartup() {}

// Route writes the rules and makes the DNS Client reread them.
func (n *nrpt) Route(addr string, zones []string, all bool) error {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return err
	}
	if ap.Port() != 53 {
		return fmt.Errorf("the Windows DNS client only uses port 53")
	}
	for _, z := range zones {
		if !ValidZone(z) {
			return fmt.Errorf("invalid DNS zone %q", z)
		}
	}
	return n.apply(ap.Addr().String(), zones, all, func(string) bool { return true })
}

// Clear deletes every rule this app wrote.
func (n *nrpt) Clear() error {
	return n.deleteRules(func(string) bool { return true })
}

// deleteRules removes matching owned rules as one policy change.
func (n *nrpt) deleteRules(match func(id string) bool) error {
	return n.apply("", nil, false, match)
}

// apply snapshots owned values before touching the registry.
func (n *nrpt) apply(server string, zones []string, all bool, match func(string) bool) error {
	return n.applyWithRefresh(server, zones, all, match, n.refresh)
}

// applyWithRefresh keeps the registry transaction separate from the machine policy reload.
func (n *nrpt) applyWithRefresh(server string, zones []string, all bool, match func(string) bool, refresh func() error) error {
	ids, err := n.rules(nrptLocal)
	if err != nil {
		return err
	}
	current := map[string]nrptRule{}
	for _, id := range ids {
		l := strings.ToLower(id)
		if isOwnedNRPTKey(l) && match(l) {
			r, err := n.readRule(id)
			if err != nil {
				return err
			}
			current[l] = r
		}
	}
	return n.applyRules(current, server, zones, all, n.writeRule, refresh)
}

var nrptValues = []string{"Version", "Name", "GenericDNSServers", "ConfigOptions", "IPSECCARestriction", "Comment"}

// readRule distinguishes incomplete keys after a crash from access failures.
func (n *nrpt) readRule(id string) (nrptRule, error) {
	var r nrptRule
	k, err := registry.OpenKey(n.root, nrptLocal+`\`+id, registry.QUERY_VALUE)
	if err != nil {
		return r, err
	}
	defer k.Close()
	for _, field := range nrptValues {
		switch field {
		case "Name":
			r.Names, _, err = k.GetStringsValue(field)
		case "Version":
			r.Version, _, err = k.GetIntegerValue(field)
		case "ConfigOptions":
			r.Options, _, err = k.GetIntegerValue(field)
		case "GenericDNSServers":
			r.Server, _, err = k.GetStringValue(field)
		case "IPSECCARestriction":
			r.Restriction, _, err = k.GetStringValue(field)
		case "Comment":
			r.Comment, _, err = k.GetStringValue(field)
		}
		if errors.Is(err, registry.ErrNotExist) {
			r.Missing = append(r.Missing, field)
		} else if err != nil {
			return r, err
		}
	}
	return r, nil
}

// writeRule applies or restores a single owned key. Nil removes the key.
func (n *nrpt) writeRule(id string, r *nrptRule) error {
	path := nrptLocal + `\` + id
	if r == nil {
		err := registry.DeleteKey(n.root, path)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	k, _, err := registry.CreateKey(n.root, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	for _, field := range nrptValues {
		if slices.Contains(r.Missing, field) {
			if err := k.DeleteValue(field); err != nil && !errors.Is(err, registry.ErrNotExist) {
				return err
			}
			continue
		}
		switch field {
		case "Name":
			err = k.SetStringsValue(field, r.Names)
		case "Version":
			err = k.SetDWordValue(field, uint32(r.Version))
		case "ConfigOptions":
			err = k.SetDWordValue(field, uint32(r.Options))
		case "GenericDNSServers":
			err = k.SetStringValue(field, r.Server)
		case "IPSECCARestriction":
			err = k.SetStringValue(field, r.Restriction)
		case "Comment":
			err = k.SetStringValue(field, r.Comment)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// refresh requests a normal machine policy reload only after a real change.
func (n *nrpt) refresh() error {
	if err := procRefreshPolicyEx.Find(); err != nil {
		return err
	}
	if ok, _, err := procRefreshPolicyEx.Call(1, 0); ok == 0 {
		return fmt.Errorf("reload DNS policy: %w", err)
	}
	winUpstreamsCache.invalidate()
	return nil
}

var procRefreshPolicyEx = windows.NewLazySystemDLL("userenv.dll").NewProc("RefreshPolicyEx")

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
