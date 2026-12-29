# App Network Assistant

**App Network Assistant** (`internal/appbridge`, protocol `mygo-netbridge/v1`) allows supported MyGo applications to share EasyTier MyGo's active EasyTier and Tailscale networks, unified `4x4` **Node ID**, MyGo DNS names, and peer service discovery without creating duplicate P2P meshes, requiring administrator elevation in the attached app, or conflicting with third-party Android VPN apps such as Clash.

## Overview

Sibling MyGo applications remain self-contained when EasyTier MyGo is not installed. When EasyTier MyGo is running on the same desktop or phone with **App Network Assistant** enabled (on by default, `Settings.AppBridge`):

- **Zero duplicate P2P networks**: Peer-to-peer MyGo apps match their configured EasyTier networks against `bridge.NetworkStatus.PublicNetID` (`MyGo-Network/arbitrator`) and suspend their embedded `no_tun` EasyTier engines automatically while EasyTier MyGo maintains that network — while simultaneously gaining access to every connected Tailscale tailnet and `<host>.<network>.mygo.internal` domain. Each connected `bridge.NetworkStatus` publishes this node's real overlay IPs (`SelfIPv4`/`SelfIPv6`) together with its complete connectable host FQDNs (`MagicDNSDomain` such as `<host>.<tailnet>.ts.net` or `<host>.et.net` for remote standalone Tailscale/EasyTier peers, and `ScopedDomain` `<host>.<network>.mygo.internal` for MyGo DNS peers — never bare zone suffixes).
- **Client-only app acceleration**: Pure client MyGo apps connect directly over IP/HTTPS URLs when standalone and automatically gain userspace or TUN access to private EasyTier and Tailscale servers when EasyTier MyGo is active, without embedding any P2P mesh engine of their own.
- **Authenticated service discovery**: Attached apps register dynamic local service ports via `service.register` (newest registration wins per app and service). `samehost` advertises those services over TCP port `25880` exclusively to authenticated network members; display hostname or platform metadata alone never sets `SameHostVerified`.

## Unified 4x4 Node ID

EasyTier MyGo and every application built on `github.com/YuanZhe-99/MyGo-Network` compute the exact same 64-bit (`16`-hex) **Node ID**, formatted as four 4-character groups (`e4a9 1c08 7b3d 2f10`):

- **Desktop consistency across privilege modes**: Derived via `HMAC-SHA256("mygo/node-id/v1", ...)` from the OS installation fingerprint (`MachineGuid` + system boot volume serial on Windows, `/etc/machine-id` on Linux, `IOPlatformUUID` + APFS data volume UUID on macOS). Switching between **No privileges** (`HostUser`), **Follow GUI**, and **Background service** (`HostHelper`) preserves the exact same `Node ID`.
- **Android cross-APK consensus without changing signing keys**: Each official MyGo Android app exports a `MyGoIdentityProvider` (`${applicationId}.mygo.netid`) verified against the pre-populated official multi-keystore SHA-256 certificate allowlist (`PackageManager.GET_SIGNING_CERTIFICATES` active `apkContentsSigners`). Siblings are discovered via both `ACTION_IDENTITY_PROVIDER` intent lookup and installed `*.mygo.netid` provider scanning (working even on OEM ROMs that skip provider intent-filter indexing), exchanging `(caller_node_id, caller_created_at_ms)` bidirectionally with a `+5 min` clock-skew guard under **Earliest-Timestamp Wins** consensus bound to each app's own `ANDROID_ID` (`<filesDir>/mygo_node_id.json`, excluded from cloud backup). Whenever `BridgeService` verifies a sibling caller or `MyGoIdentityProvider` adopts an earlier timestamp, EasyTier MyGo hot-updates its live `Node ID` across the daemon, `BridgeService` `Status.NodeID` / `watch`, `samehost`, and the Android UI immediately without restarting the app.
- **Key separation**: `Node ID` is used strictly for addressing and device display. Cryptographic multi-path load balancing in Fusion mode (`<state>/computer.json` `Ed25519`) and each sibling app's own session authentication (`TLS 1.3`, `Ed25519 + ML-DSA-65`, ECDSA) always use independent CSPRNG private keys.

## Security and isolation boundary

`internal/appbridge` is physically and logically isolated from EasyTier MyGo's administrative control socket (`ctl.sock`):

- **Separate IPC endpoints**:
  - **Desktop**: Serves `bridge.sock` (`bridge.SystemSocketPath()` in helper modes, `bridge.UserSocketPath()` in No privileges mode), authenticated via `MyGo-Helper/localipc`. In helper modes, `bridge.sock` permits unprivileged local desktop processes (Medium+ integrity on Windows, local UID on macOS/Linux) to use shared networks while `ctl.sock` stays locked to the installing operator and administrators.
  - **Android**: Exports `com.yuanzhe.easytiermygo.BridgeService`. Callers are verified via `Binder.getCallingUid()` + `PackageManager.GET_SIGNING_CERTIFICATES` against the official MyGo SHA-256 certificate allowlist (plus same-signer debug builds), and communication runs exclusively over Binder-passed `Os.socketpair(AF_UNIX, SOCK_STREAM)` file descriptors — **never** exposing an unauthenticated `127.0.0.1` TCP port on Android.
- **Zero secret exposure**: `network_secret`, raw TOML configurations (`NodeInfo.Config`), `tailscaled.state`, `computer.json` private keys, auth keys, sign-in URLs, and raw `NetKey` HMAC material never cross `mygo-netbridge/v1`. Networks publish only `netkey.NetKey.PublicID()` (a non-reversible 32-hex SHA-256 digest under `"mygo-netkey-pub\x00"`).
- **Least-privilege operations**: Connected apps can invoke read-only discovery (`status`, `peers`, `resolve`, `watch`), register their own session-scoped services (`service.register` / `service.unregister`), hold standby wake leases (`lease.acquire` / `lease.release`), and open application transport streams (`proxy.socks5`, `listen.accept`, `forward`). No bridge call can create, edit, or delete networks, alter routes or DNS settings, switch exit nodes, or manage certificates; connected-app and lease diagnostics belong strictly to the local management API (`ctl.sock`).
- **Topology and capability streams (`watch` & `watch.capabilities`)**: Both the initial `watch` frame and subsequent updates deliver full replacements (`Full=true`, where an empty peer set clears prior entries). Notifications share a common projection enriched with caller-specific routing and detached path/service copies, coalescing updates over 500 ms while ignoring pure RTT jitter and local app diagnostic changes; any write failure terminates the subscription. Clients needing routing state without peer lists subscribe to `watch.capabilities` (when advertised), which avoids fetching peers, preserves client peer caches, and adds zero background polling demand.
- **Path-scoped peer resolution and refresh budgets (`peers` & `resolve`)**: `peers` groups verified multi-path computers while preserving per-path networks, addresses, domains, and path-verified services in `PeerRecord.Paths`. `resolve` matches paths individually so one path's services are never paired with another path's addresses. Cache misses on a `NodeID` or service share an implicit discovery sweep, while explicit `Refresh` calls coalesce by normalized target (10-second post-completion cooldown, up to 128 tracked keys, and a 1.2-second per-round daemon budget governed by [same-computer.md](same-computer.md) retry limits).

## Dataplanes and Android no-VPN coexistence

`AppAssistantStatus.Dataplane` (`bridge.Status.Dataplane`) tells attached applications how to reach overlay peers across every run mode:

| Dataplane (`AppDataplane`) | Active When | Outbound Sibling App Traffic | Inbound Virtual Connections |
|---|---|---|---|
| `tun` | Desktop Follow GUI or Background service with active TUN (Independent or Fusion) | Direct OS kernel routing (or optional `proxy.socks5`) | Direct OS virtual interface routing to local listening port |
| `userspace_socks5` | Desktop No privileges or userspace-only networks | `proxy.socks5` with backend-dependent protocol support | Requires engine forwarding or another confirmed inbound path |
| `android_vpn` | Android Mode A (`MyGoVpnService` `tun0` active; official `com.yuanzhe.*` apps routed by default) | Direct kernel `tun0` routing when `CallerRouted` is `true`, or `proxy.socks5` when excluded by per-app VPN | Direct `tun0` delivery (plus local `UserspaceStack` tap for port 25880) |
| `android_userspace` | Android Mode B leaves the system VPN available to another app | Binder `Os.socketpair` carries `proxy.socks5` into `UserspaceStack` for TCP and in-band UDP | `listen.accept` or local TCP forwarding for registered ports |
| `standby` | Android on-demand standby | Matching traffic or an active lease can request wake under policy | Inbound access may be unavailable during sleep. See [Android](android.md) |
| `off` | App Network Assistant disabled or no networks connected | Sibling apps use their own standalone `no_tun` mesh or direct LAN/WAN endpoints | Handled directly by sibling app |

- **Hub-wide vs. per-network transport capabilities**: `Dataplane` and top-level capabilities summarize the hub as a whole (in desktop Independent mode, a userspace network may still require `proxy.socks5` alongside another network's TUN). Only hosts running `UserspaceStack` advertise `listen.accept` and `forward` (`listen.accept` supports TCP only, reserves port `25880` for `samehost`, serializes bind/unbind per port across generations, and retires pending waiters cleanly on cancellation, disconnect, or bind failure).
- **Native loopback forwarding (`loopback_tcp_ports`) and `tcp_whitelist` rules**: Standard desktop EasyTier in `no_tun` mode can relay inbound virtual IPv4 TCP connections to a local loopback listener on the same port (`loopback_tcp_ports` lists registered TCP ports eligible on that network, valid only while the local service actually listens on IPv4 loopback rather than solely a physical LAN IP; listener replacement or policy changes require re-evaluation, and the field grants neither OS routes nor virtual `listen.accept`). Service registration never modifies an explicit EasyTier `tcp_whitelist`, so restricted networks must permit both the service port and TCP `25880`. Registration and outbound proxy success alone do not prove inbound reachability, and applications must enforce end-to-end authentication even for connections arriving from loopback.
- **Fusion proxy resolution and dial budgets**: Each UDP association caches up to 64 resolved hostnames (5-second positive TTL, 1-second negative TTL, flushed automatically on route-table replacement), preserving owning-network hints and dropping datagrams when the hinted network has no candidate. Outbound TCP tries candidates in order with a 1.5-second timeout on each non-final attempt; ordinary public destinations can connect directly, whereas unresolved `.mygo.internal` and `.local` subdomains never fall back to OS DNS.
- **Android coexistence alongside third-party VPNs**: **Mode B (`android_userspace`)** solves Android's single-`VpnService` limitation so Clash, Sing-box, or a corporate VPN can hold the system VPN slot while supported MyGo apps traverse all active EasyTier and Tailscale networks in pure userspace.

## Standby wake leases and service discovery

- **Headless startup and battery guidance**: Binding `BridgeService` with `BIND_AUTO_CREATE` starts the assistant without opening an Activity, reconciling `MyGoIdentityConsensus.resolve` on a 10-minute cooldown and keeping the process available to bound clients. Keep Android battery optimization enabled unless background wake or inbound delivery fails on your device ([android.md](android.md#lifecycle)).
- **Passive watching vs. active wake leases (`wake.scoped`)**: `watch` holds no wake lease (though a full `watch` maintains background health polling); passive listeners should combine `watch.capabilities` with service registration, acquire `lease.acquire` only during active transfers, and release leases promptly (session disconnect clears all registrations and leases). Hosts advertising `wake.scoped` accept `service.register.scoped` and `lease.acquire.scoped` carrying a `wake_network_id` from current status so wake demand stays restricted to that single network; clients must never retry a rejected scoped request as a global unscoped one.
- **Trusted Wi-Fi pause signaling (`android.trusted_wifi`)**: On Android, `android.trusted_wifi` indicates that the user paused local tunnels on a trusted Wi-Fi network. A client with a matching EasyTier `PublicNetID` may suspend its own embedded mesh and use existing system routes, while treating the capability strictly as a policy hint rather than a reachability guarantee or access grant (unmatched networks or absent capability follow normal arbitration).
- **Authenticated peer service discovery**: Local services registered via `service.register` are advertised in TCP port `25880` (`samehost`) responses **only** to callers presenting a valid `NetKey` membership HMAC, appearing as service badges on peer rows and in `bridge.Resolve` queries on authorized peers.

## UI and command-line controls

Manage the assistant graphically in **Settings › App Network Assistant** on desktop and Android (with quick status indicators in the desktop sidebar footer, collapsed icon rail, top tab bar, tray Quick panel when apps are connected, and Android home banner), or via `easytier-mygo-ctl`:

```bash
easytier-mygo-ctl assistant status                  # Show Node ID, assistant state, dataplane, socket, and connected apps
easytier-mygo-ctl assistant on                      # Enable App Network Assistant (default)
easytier-mygo-ctl assistant off                     # Disable App Network Assistant and close bridge.sock
easytier-mygo-ctl assistant android-userspace on    # Enable Android no-system-VPN coexistence policy
```

## Integrating a MyGo application

External and sibling MyGo applications integrate by importing `github.com/YuanZhe-99/MyGo-Network` (`MIT` license — never importing `Easytier-MyGo` internal packages):

1. Read the local Node ID with `nodeid.LocalNodeID()`. Use `nodeid.ParseTarget(input)` to distinguish `4x4` Node IDs, legacy numeric IDs, and direct addresses.
2. **Bridge discovery & deduplication (`bridge`, `arbitrator`, `etcores`)**: Connect `bridge.NewDefaultClient()` to query `Status`, `Resolve`, and `Watch`, register local services (`RegisterServiceSession`), acquire inbound wake leases (`AcquireLease`) when needed, and run `arbitrator.Arbitrator` so P2P apps pause standalone `no_tun` EasyTier whenever `DelegatedToHub` is returned (downloading official `v2.7.2` cores via `etcores` only on demand for `RunStandalone`). Client-only apps omit standalone EasyTier completely.
3. **Proxy-clean 3-tier dialing (`netaddr`, `endpoints`, `dialer`)**: Strip proxy TUNs, virtual switches, `198.18.0.0/15` Fake-IPs, bare DNS zone suffixes, and Fusion sentinels (`100.100.100.1`, `100.100.100.2`, `100.100.100.53`, `fd4d:7947:6f00::/48`, `169.254.53.53`, `127.0.0.153`), rank Tier 1 > Tier 2 > Tier 3 endpoints, and dial TCP/UDP seamlessly across TUN or `client.OpenSOCKS5`:

```go
package appnet

import (
	"context"
	"net"

	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"github.com/YuanZhe-99/MyGo-Network/dialer"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

func DialPeerService(ctx context.Context, targetNodeID string, service string) (net.Conn, error) {
	id, err := nodeid.Parse(targetNodeID)
	if err != nil {
		return nil, err
	}
	client := bridge.NewDefaultClient()
	st, err := client.Status(ctx)
	if err != nil {
		return nil, err
	}
	peers, err := client.Resolve(ctx, bridge.ResolveQuery{
		NodeID:  id,
		Service: service,
	})
	if err != nil || len(peers) == 0 {
		return nil, bridge.ErrUnavailable
	}

	var opener dialer.ProxyConnOpener
	if st.Dataplane == bridge.DataplaneUserspaceSOCKS5 ||
		st.Dataplane == bridge.DataplaneAndroidUserspace ||
		(st.Dataplane == bridge.DataplaneAndroidVPN && !st.CallerRouted) {
		opener = client.OpenSOCKS5
	}
	d := dialer.New(dialer.Config{
		Bridge:        client,
		OpenProxyConn: opener,
		HubDNSAddr:    st.DNSAddr,
	})
	host := peers[0].ScopedDomain
	if host == "" && len(peers[0].IPv4s) > 0 {
		host = peers[0].IPv4s[0]
	}
	return d.DialContext(ctx, "tcp", net.JoinHostPort(host, "443"))
}
```

For tiered dialing and Android identity provider setup, see `doc/en-us/app-integration.md` in `MyGo-Network`.
