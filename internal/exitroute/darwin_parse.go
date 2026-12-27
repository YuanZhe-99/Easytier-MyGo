package exitroute

import (
	"net/netip"
	"strconv"
	"strings"
)

// parseDarwinIPv6Routes keeps named interface ownership for globally scoped IPv6 prefixes.
func parseDarwinIPv6Routes(output string) []OSRoute {
	var routes []OSRoute
	column := -1
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[0] == "Destination" {
			for i, v := range fields {
				if v == "Netif" {
					column = i
				}
			}
			continue
		}
		if column < 0 || len(fields) <= column {
			continue
		}
		p, err := netip.ParsePrefix(fields[0])
		if err != nil {
			ip, err := netip.ParseAddr(fields[0])
			if err != nil {
				continue
			}
			p = netip.PrefixFrom(ip, 128)
		}
		if p.Addr().Is6() && p.Addr().IsGlobalUnicast() {
			routes = append(routes, OSRoute{Prefix: p, IfName: fields[column]})
		}
	}
	return routes
}

// parseDarwinNetstatIPv4 parses `netstat -rn -f inet` output into OSRoute
// entries, resolving interface names via ifIndexes. Interface-scoped (I),
// blackhole (B), and reject (R) default routes are excluded so global physical
// gateway selection never picks a scoped link#N entry over en0.
func parseDarwinNetstatIPv4(output string, ifIndexes map[string]int) []OSRoute {
	var out []OSRoute
	netifCol := -1
	flagsCol := -1
	inTable := false
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == "Destination" && fields[1] == "Gateway" {
			netifCol = -1
			flagsCol = -1
			for i, f := range fields {
				switch f {
				case "Netif":
					netifCol = i
				case "Flags":
					flagsCol = i
				}
			}
			inTable = netifCol >= 0
			continue
		}
		if !inTable || len(fields) <= netifCol {
			continue
		}
		flags := ""
		if flagsCol >= 0 && flagsCol < len(fields) {
			flags = fields[flagsCol]
		}
		if strings.ContainsAny(flags, "BR") {
			continue
		}
		pfx, ok := parseDarwinIPv4Prefix(fields[0])
		if !ok {
			continue
		}
		if pfx.Bits() == 0 && strings.ContainsRune(flags, 'I') {
			// Skip interface-scoped default routes (RTF_IFSCOPE); they are not
			// the global physical default gateway.
			continue
		}
		ifName := fields[netifCol]
		if ifName == "lo0" {
			continue
		}
		gw, _ := netip.ParseAddr(fields[1])
		if !gw.Is4() {
			gw = netip.Addr{}
		}
		var metric uint32
		if pfx.Bits() == 0 && !gw.IsValid() {
			// Prefer global default routes with a real IPv4 gateway over link#N entries.
			metric = 100
		}
		out = append(out, OSRoute{
			Prefix:  pfx,
			Gateway: gw,
			IfIndex: ifIndexes[ifName],
			IfName:  ifName,
			Metric:  metric,
		})
	}
	return out
}

// parseDarwinIPv4Prefix converts macOS netstat destination tokens such as
// "default", "0/1", "128.0/1", "10.144.144/24", or "192.168.1.5" into a CIDR.
func parseDarwinIPv4Prefix(tok string) (netip.Prefix, bool) {
	if tok == "default" {
		return netip.MustParsePrefix("0.0.0.0/0"), true
	}
	addrStr, bitsStr, hasSlash := strings.Cut(tok, "/")
	if !hasSlash {
		if a, err := netip.ParseAddr(addrStr); err == nil && a.Is4() {
			return netip.PrefixFrom(a, 32), true
		}
		return netip.Prefix{}, false
	}
	bits, err := strconv.Atoi(bitsStr)
	if err != nil || bits < 0 || bits > 32 {
		return netip.Prefix{}, false
	}
	parts := strings.Split(addrStr, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Prefix{}, false
	}
	var octets [4]byte
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || v > 255 {
			return netip.Prefix{}, false
		}
		octets[i] = byte(v)
	}
	return netip.PrefixFrom(netip.AddrFrom4(octets), bits).Masked(), true
}

// parseDarwinIPv6HasDefault reports whether `netstat -rn -f inet6` contains
// a `default` route pointing to an interface other than tunIfName and lo0.
func parseDarwinIPv6HasDefault(output, tunIfName string) bool {
	netifCol := -1
	inTable := false
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == "Destination" && fields[1] == "Gateway" {
			netifCol = -1
			for i, f := range fields {
				if f == "Netif" {
					netifCol = i
					break
				}
			}
			inTable = netifCol >= 0
			continue
		}
		if !inTable || len(fields) <= netifCol {
			continue
		}
		if fields[0] != "default" {
			continue
		}
		ifName := fields[netifCol]
		if ifName != "lo0" && ifName != tunIfName {
			return true
		}
	}
	return false
}
