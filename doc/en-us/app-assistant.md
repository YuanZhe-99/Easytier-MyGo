# App Network Assistant

**App Network Assistant** (`internal/appbridge`, protocol `mygo-netbridge/v1`) allows supported MyGo applications to share EasyTier MyGo's active EasyTier and Tailscale networks, unified `4x4` **Node ID**, MyGo DNS names, and peer service discovery without creating duplicate P2P meshes, requiring administrator elevation in the attached app, or conflicting with third-party Android VPN apps such as Clash.

## Overview

Sibling MyGo applications remain self-contained when EasyTier MyGo is not installed. When EasyTier MyGo is running on the same desktop or phone with **App Network Assistant** enabled (on by default, `Settings.AppBridge`):

- **Zero duplicate P2P networks**: Peer-to-peer MyGo apps match their configured EasyTier networks against `bridge.NetworkStatus.PublicNetID` (`MyGo-Network/arbitrator`) and suspend their embedded `no_tun` EasyTier engines automatically while EasyTier MyGo maintains that network — while simultaneously gaining access to every connected Tailscale tailnet and `<host>.<network>.mygo.internal` domain. Each connected `bridge.NetworkStatus` publishes this node's real overlay IPs (`SelfIPv4`/`SelfIPv6`) together with its complete connectable host FQDNs (`MagicDNSDomain` such as `<host>.<tailnet>.ts.net` or `<host>.et.net` for remote standalone Tailscale/EasyTier peers, and `ScopedDomain` `<host>.<network>.mygo.internal` for MyGo DNS peers — never bare zone suffixes).
- **Client-only app acceleration**: Pure client MyGo apps connect directly over IP/HTTPS URLs when standalone and automatically gain userspace or TUN access to private EasyTier and Tailscale servers when EasyTier MyGo is active, without embedding any P2P mesh engine of their own.
- **Service discovery** uses `service.register` for dynamic ports. The newest registration wins for each app and service. `samehost` advertises services over TCP 25880 to authenticated network members. Hostname and platform alone cannot establish `SameHostVerified`.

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
- **Least-privilege operations**: Connected apps can invoke read-only discovery (`status`, `peers`, `resolve`, `watch`), register their own session-scoped services (`service.register` / `service.unregister`), hold standby wake leases (`lease.acquire` / `lease.release`), and open application transport streams (`proxy.socks5`, `listen.accept`, `forward`). No bridge call can create, edit, or delete networks, alter routes or DNS settings, switch exit nodes, or manage certificates.

The initial `watch` event and later topology updates are full replacements (`Full=true`). An empty peer set clears the previous list. Each notification shares a common projection with caller-specific routing and detached path and service metadata. Updates coalesce over 500 ms and ignore RTT jitter and local app diagnostics. Send failure ends the subscription. When advertised, `watch.capabilities` delivers routing status alone, without fetching peers, clearing peer state or requesting active polling. Connected-app and lease diagnostics belong to the local management API.

`peers` can group records by verified computer. `PeerRecord.Paths` retains each network, address, domain and the services verified on that path. `resolve` matches paths individually to avoid pairing one path's services with another's addresses. Node ID or service misses can share an implicit sweep. Explicit `Refresh` requests share work by normalized target with a ten-second cooldown after completion and a 128-key limit. The daemon budgets 1.2 seconds per round subject to [recognition](same-computer.md) retry limits.

## Dataplanes and Android no-VPN coexistence

`loopback_tcp_ports` is an optional, comma-separated list of registered TCP ports eligible for native IPv4 loopback forwarding on that network. A host can use this evidence only while its registered listener accepts IPv4 loopback connections on the same port. A socket bound exclusively to a LAN address cannot receive this traffic. Replacing a listener or changing network policy requires a fresh decision. This field grants neither system routes nor virtual `listen.accept` support.

Service registration never adds ports to an explicit `tcp_whitelist`. On restricted networks, check the network's existing rules for the intended service port and TCP 25880 for same-computer recognition. Standard desktop EasyTier in `no_tun` mode can relay virtual IPv4 traffic to a local loopback service on the same port, subject to core protections and access rules. Registration and a working outbound proxy alone cannot confirm that a peer can reach this service. Keep application authentication enabled even for connections received from loopback.

`AppAssistantStatus.Dataplane` (`bridge.Status.Dataplane`) tells attached applications how to reach overlay peers across every run mode:

| Dataplane (`AppDataplane`) | Active When | Outbound Sibling App Traffic | Inbound Virtual Connections |
|---|---|---|---|
| `tun` | Desktop Follow GUI or Background service with active TUN (Independent or Fusion) | Direct OS kernel routing (or optional `proxy.socks5`) | Direct OS virtual interface routing to local listening port |
| `userspace_socks5` | Desktop No privileges or userspace-only networks | `proxy.socks5` with backend-dependent protocol support | Requires engine forwarding or another confirmed inbound path |
| `android_vpn` | Android Mode A (`MyGoVpnService` `tun0` active; official `com.yuanzhe.*` apps routed by default) | Direct kernel `tun0` routing when `CallerRouted` is `true`, or `proxy.socks5` when excluded by per-app VPN | Direct `tun0` delivery (plus local `UserspaceStack` tap for port 25880) |
| `android_userspace` | Android Mode B leaves the system VPN available to another app | Binder `Os.socketpair` carries `proxy.socks5` into `UserspaceStack` for TCP and in-band UDP | `listen.accept` or local TCP forwarding for registered ports |
| `standby` | Android on-demand standby | Matching traffic or an active lease can request wake under policy | Inbound access may be unavailable during sleep. See [Android](android.md) |
| `off` | App Network Assistant disabled or no networks connected | Sibling apps use their own standalone `no_tun` mesh or direct LAN/WAN endpoints | Handled directly by sibling app |

`Dataplane` and capabilities describe the hub as a whole. In Independent mode a network may still need a proxy alongside another network's TUN. Only hosts with `UserspaceStack` advertise `listen.accept` and `forward`. Registration alone cannot establish inbound reachability. A worker per port serializes bind and unbind across generations. Waiters receive a single stream or error. Cancellation, disconnect and bind failure retire affected waiters. `listen.accept` supports TCP only and reserves port 25880 for recognition.

The Fusion proxy caches UDP names per association, clearing on route-table replacement or at 64 entries. Success lasts five seconds and failure one second. Resolution retains the network hint and drops datagrams with no candidate on the specified network. TCP tries candidates in order with a 1.5-second limit on each non-final attempt. Ordinary public targets may use direct connections. Unresolved children of `.mygo.internal` and `.local` bypass system fallback.

On Android, **Mode B (`android_userspace`)** solves Android's single-`VpnService` limitation: you can keep Clash, Sing-box, or a corporate VPN active as the system VPN while supported MyGo apps simultaneously traverse all of EasyTier MyGo's EasyTier and Tailscale networks in pure userspace.

## Standby wake leases and service discovery

On Android the `android.trusted_wifi` capability signals a user-selected pause. A client with a matching EasyTier `PublicNetID` can suspend its own mesh while using existing system routes. This signal grants no access and makes no claim about reachability. A missing capability or unmatched network follows normal arbitration. Hosts with `wake.scoped` accept `service.register.scoped` and `lease.acquire.scoped` with a `wake_network_id` from the current status. Scoping limits wake demand only. Never retry a rejected scoped request as a global one.

- **Headless startup and battery guidance**. A `BIND_AUTO_CREATE` binding starts `BridgeService` without opening an Activity. Startup reconciles `MyGoIdentityConsensus.resolve` with a ten-minute cooldown. The binding can keep the process available to clients. The assistant recommends keeping battery optimization enabled unless background wake fails. See [Android](android.md#lifecycle) for device-specific settings.
- `watch` holds no wake lease, though a full watch affects background health polling. For passive listening, use `watch.capabilities` and service registration. Acquire a lease during active transfers and release it promptly. Disconnect clears registrations and leases. See [Android power policy](android.md).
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

1. Read the local Node ID with `nodeid.LocalNodeID()`. Use `nodeid.ParseTarget(input)` to distinguish `4x4` Node IDs, legacy numeric IDs and direct addresses.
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

For tiered dialing and Android identity provider setup, see `doc/en-us/app-assistant.md` in `MyGo-Network`.
