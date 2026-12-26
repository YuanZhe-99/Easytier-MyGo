package coreadapter

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

// unpack projects a bounded v2.7.2 message into field-number order (first argument is field 1).
// nil skips an unused field without copying it. Only slices of strings and messages may repeat.
// Nested messages are decoded explicitly by their callers, never by input-driven recursion.
func unpack(b []byte, fields ...any) bool {
	var seen uint32
	for len(b) > 0 {
		n, t, k := protowire.ConsumeTag(b)
		if k < 0 || n < 1 || int(n) > len(fields) {
			return false
		}
		b = b[k:]
		dst := fields[n-1]
		var v uint64
		var data []byte
		switch t {
		case protowire.VarintType:
			v, k = protowire.ConsumeVarint(b)
		case protowire.BytesType:
			data, k = protowire.ConsumeBytes(b)
		case protowire.Fixed32Type:
			var f uint32
			f, k = protowire.ConsumeFixed32(b)
			v = uint64(f)
		default:
			return false
		}
		if k < 0 {
			return false
		}
		b = b[k:]
		if dst == nil {
			continue
		}
		switch d := dst.(type) {
		case *[][]byte:
			if t != protowire.BytesType || len(*d) >= 16384 {
				return false
			}
			*d = append(*d, data)
			continue
		case *[]string:
			if t != protowire.BytesType || len(*d) >= 4096 || len(data) > 65536 || !utf8.Valid(data) {
				return false
			}
			*d = append(*d, string(data))
			continue
		}
		bit := uint32(1) << (n - 1)
		if seen&bit != 0 {
			return false
		}
		seen |= bit
		switch d := dst.(type) {
		case *[]byte:
			if t != protowire.BytesType {
				return false
			}
			*d = data
		case *string:
			if t != protowire.BytesType || len(data) > 65536 || !utf8.Valid(data) {
				return false
			}
			*d = string(data)
		case *float64:
			if t != protowire.Fixed32Type {
				return false
			}
			*d = float64(math.Float32frombits(uint32(v)))
			if math.IsNaN(*d) || math.IsInf(*d, 0) {
				return false
			}
		default:
			if t != protowire.VarintType {
				return false
			}
			switch d := dst.(type) {
			case *uint64:
				*d = v
			case *Uint64:
				*d = Uint64(v)
			case *bool:
				if v > 1 {
					return false
				}
				*d = v == 1
			case *uint32:
				if v > math.MaxUint32 {
					return false
				}
				*d = uint32(v)
			case *NatType:
				if v > math.MaxInt32 {
					return false
				}
				*d = NatType(v)
			case *SecureAuthLevel:
				if v > math.MaxUint32 {
					return false
				}
				*d = SecureAuthLevel(v)
			default:
				return false
			}
		}
	}
	return true
}

// decodeSTUN reads the shared node and route NAT projection.
func decodeSTUN(b []byte, s *STUNInfo) bool {
	return unpack(b, &s.UDPNATType, &s.TCPNATType, &s.LastUpdateTime, &s.PublicIP, &s.MinPort, &s.MaxPort)
}

// decodeFlags preserves the presence of the optional owner even when its value is zero.
func decodeFlags(b []byte, f *FeatureFlags) bool {
	names := [...]string{"is_public_server", "avoid_relay_data", "kcp_input", "no_relay_kcp", "support_conn_list_sync", "quic_input", "no_relay_quic", "is_credential_peer", "need_p2p", "disable_p2p", "ipv6_public_addr_provider", "", "disable_relay_data"}
	for len(b) > 0 {
		n, t, k := protowire.ConsumeTag(b)
		if k < 0 || t != protowire.VarintType || n < 1 || n > 14 || n == 12 {
			return false
		}
		b = b[k:]
		v, k := protowire.ConsumeVarint(b)
		if k < 0 {
			return false
		}
		b = b[k:]
		if n == 14 {
			if v > math.MaxUint32 || f.IsOverlay() {
				return false
			}
			id := uint32(v)
			f.OverlayOwnerPeerID = &id
			continue
		}
		name := names[n-1]
		if _, exists := f.Flags[name]; exists || v > 1 {
			return false
		}
		if f.Flags == nil {
			f.Flags = make(map[string]bool)
		}
		f.Flags[name] = v == 1
	}
	return true
}

// decodeIPv6 reads the four network-order words used by common.Ipv6Addr.
func decodeIPv6(b []byte, a *IPAddr6) bool { return unpack(b, &a.Part1, &a.Part2, &a.Part3, &a.Part4) }

// decodeIPList projects interface addresses and unwraps listener URLs.
func decodeIPList(b []byte, l *IPList) bool {
	var v4, v6 []byte
	var ips4, ips6, urls [][]byte
	if !unpack(b, &v4, &ips4, &v6, &ips6, &urls) || !unpack(v4, &l.PublicIPv4.Addr) || !decodeIPv6(v6, &l.PublicIPv6) {
		return false
	}
	for _, raw := range ips4 {
		var ip IPAddr
		if !unpack(raw, &ip.Addr) {
			return false
		}
		l.InterfaceIPv4s = append(l.InterfaceIPv4s, ip)
	}
	for _, raw := range ips6 {
		var ip IPAddr6
		if !decodeIPv6(raw, &ip) {
			return false
		}
		l.InterfaceIPv6s = append(l.InterfaceIPv6s, ip)
	}
	for _, raw := range urls {
		var url string
		if !unpack(raw, &url) {
			return false
		}
		l.Listeners = append(l.Listeners, url)
	}
	return true
}

var rpcVersion = regexp.MustCompile(`^2\.7\.2(-[0-9a-f]{7,40}(-[0-9]{8})?)?$`)

// decodeRPCNode never materializes NodeInfo field 8 (the full configuration).
func decodeRPCNode(b []byte) (*NodeInfo, error) {
	var raw, stun, flags, ips []byte
	var n NodeInfo
	if !unpack(b, &raw) || len(raw) == 0 ||
		!unpack(raw, &n.PeerID, &n.IPv4Addr, &n.ProxyCIDRs, &n.Hostname, &stun, &n.InstID, &n.Listeners, nil, &n.Version, &flags, &ips, nil, nil) ||
		n.Version == "" || !decodeSTUN(stun, &n.STUNInfo) || !decodeFlags(flags, &n.FeatureFlag) || !decodeIPList(ips, &n.IPList) {
		return nil, badRPC
	}
	if !rpcVersion.MatchString(n.Version) {
		return nil, ErrRPCVersion
	}
	return &n, nil
}

// decodeRoute retains both normal and latency-first routing decisions.
func decodeRoute(b []byte, r *PeerRoute) bool {
	var v4, v6, stun, flags []byte
	if !unpack(b, &r.PeerID, &v4, &r.NextHopPeerID, &r.Cost, &r.ProxyCIDRs, &r.Hostname, &stun, &r.InstID, &r.Version,
		&flags, &r.PathLatency, &r.NextHopPeerIDLatFirst, &r.CostLatencyFirst, &r.PathLatencyLatencyFirst, &v6, nil, nil) ||
		!decodeSTUN(stun, &r.STUNInfo) || !decodeFlags(flags, &r.FeatureFlag) {
		return false
	}
	var addr []byte
	var bits uint32
	if v4 != nil {
		r.IPv4Addr = &IPCIDR{}
		if !unpack(v4, &addr, &bits) || bits > 32 || !unpack(addr, &r.IPv4Addr.Address.Addr) {
			return false
		}
		r.IPv4Addr.NetworkLength = int(bits)
	}
	if v6 != nil {
		addr, bits = nil, 0
		r.IPv6Addr = &IPv6CIDR{}
		if !unpack(v6, &addr, &bits) || bits > 128 || !decodeIPv6(addr, &r.IPv6Addr.Address) {
			return false
		}
		r.IPv6Addr.NetworkLength = int(bits)
	}
	return true
}

// decodeConn reads raw counters without passing through floating point or CLI formatting.
func decodeConn(b []byte, c *PeerConn) bool {
	var tunnel, stats, local, remote, resolved []byte
	s, t := &c.Stats, &c.Tunnel
	if !unpack(b, &c.ConnID, &c.MyPeerID, &c.PeerID, nil, &tunnel, &stats, &c.LossRate, &c.IsClient, &c.NetworkName, &c.IsClosed, nil, nil, &c.SecureAuthLvl, nil, nil) ||
		!unpack(stats, &s.RxBytes, &s.TxBytes, &s.RxPackets, &s.TxPackets, &s.LatencyUS) ||
		!unpack(tunnel, &t.TunnelType, &local, &remote, &resolved) {
		return false
	}
	dst := [...]**URLBox{&t.LocalAddr, &t.RemoteAddr, &t.ResolvedRemoteAddr}
	for i, raw := range [][]byte{local, remote, resolved} {
		if raw != nil {
			u := &URLBox{}
			if !unpack(raw, &u.URL) {
				return false
			}
			*dst[i] = u
		}
	}
	return true
}

// decodeID reads a UUID in the CLI's four-part representation.
func decodeID(b []byte, id *ConnID) bool {
	return unpack(b, &id.Part1, &id.Part2, &id.Part3, &id.Part4)
}

// decodeRPCPeers indexes the first matching peer as the upstream CLI does.
func decodeRPCPeers(peerData []byte) (map[uint32]PeerConnInfo, error) {
	var peers [][]byte
	if !unpack(peerData, &peers, nil) {
		return nil, badRPC
	}
	byID := make(map[uint32]PeerConnInfo, len(peers))
	remaining := 32768
	for _, raw := range peers {
		var p PeerConnInfo
		var conns, direct [][]byte
		var id []byte
		if !unpack(raw, &p.PeerID, &conns, &id, &direct) || !decodeID(id, &p.DefaultConnID) {
			return nil, badRPC
		}
		remaining -= len(conns) + len(direct)
		if remaining < 0 {
			return nil, badRPC
		}
		for _, b := range conns {
			var c PeerConn
			if !decodeConn(b, &c) {
				return nil, badRPC
			}
			p.Conns = append(p.Conns, c)
		}
		for _, b := range direct {
			var d ConnID
			if !decodeID(b, &d) {
				return nil, badRPC
			}
			p.DirectlyConnectedConns = append(p.DirectlyConnectedConns, d)
		}
		if _, ok := byID[p.PeerID]; !ok {
			byID[p.PeerID] = p
		}
	}
	return byID, nil
}

// decodeRPCPairs preserves routes without peers and applies the CLI's stable ordering.
func decodeRPCPairs(byID map[uint32]PeerConnInfo, routeData []byte) ([]PeerRoutePair, error) {
	var routes [][]byte
	if !unpack(routeData, &routes) {
		return nil, badRPC
	}
	pairs := make([]PeerRoutePair, 0, len(routes))
	remaining := 32768
	for _, raw := range routes {
		var r PeerRoute
		if !decodeRoute(raw, &r) {
			return nil, badRPC
		}
		p := byID[r.PeerID]
		remaining -= len(p.Conns) + len(p.DirectlyConnectedConns) + len(r.ProxyCIDRs) + len(r.STUNInfo.PublicIP)
		if remaining < 0 {
			return nil, badRPC
		}
		pairs = append(pairs, PeerRoutePair{Route: r, Peer: p})
	}
	ip := func(r PeerRoute) uint32 {
		if r.IPv4Addr == nil {
			return 0
		}
		return r.IPv4Addr.Address.Addr
	}
	slices.SortStableFunc(pairs, func(a, b PeerRoutePair) int {
		x, y := a.Route.FeatureFlag.Bool("is_public_server"), b.Route.FeatureFlag.Bool("is_public_server")
		if x != y {
			if x {
				return -1
			}
			return 1
		}
		return cmp.Compare(ip(a.Route), ip(b.Route))
	})
	return pairs, nil
}
