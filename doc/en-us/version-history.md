# Version history

The project restarted from 0.1.0 on 2026-10-16. The earlier, inherited history (versions up to
0.10.80) is preserved under the git tag `archive/v0.10.80` and is not continued.

## 0.11.0 (2026-12-27)

- On Android, Trusted Wi-Fi pauses local engines during background startup and VPN handoff. If your router already connects to EasyTier and Tailscale, the phone can use the router's existing routes. Compatible apps can recognize the pause and avoid starting a duplicate mesh.
- Choose **Keep available for apps** on each network to control passive incoming connections. The assistant supports network-specific wake requests. Background discovery pauses without demand, and a link change discards old wake packets. EasyTier clients establish peer links on demand by default where the profile permits. The first connection may take longer.
- **Copy activity counters** shows app traffic and wake activity without periodic sampling. Local control requests allocate buffers as needed. Battery optimization remains recommended unless background connectivity fails.
- Updated MyGo-Network to `v0.4.0`. Checked Go `1.27.5`, MyGo `v1.0.0-beta.17`, MyGo-UI `v0.3.1`, MyGo-Helper `v0.1.2`, EasyTier `v2.7.2` and Tailscale `1.106.6`, unchanged.

## 0.10.1 (2026-12-27)

- Fixed an issue where hovering over Maximize after closing Settings could stop showing Windows Snap Layouts.
- Updated MyGo-UI to `v0.3.1`. Checked Go `1.27.5`, MyGo `v1.0.0-beta.17`, MyGo-Helper `v0.1.2`, MyGo-Network `v0.3.2`, EasyTier `v2.7.2` and Tailscale `1.106.6`.

## 0.10.0 (2026-12-26)

- Open Settings from the keyboard, move the window from above the panel and search the directory in narrow windows. Language, appearance and navigation share one layout. Review setup under About & updates.
- See network rates and devices first. Expand the traffic chart for history. An expired connection hides old readings. Creation and configuration keep their separate actions, and the certificate export that includes a private key has its own warning.
- The tray explains whether quitting disconnects networks. Android separates appearance, VPN, networks and notifications. Updated MyGo-UI to `v0.3.0`. Checked MyGo-Network `v0.3.2`, MyGo-Helper `v0.1.2`, Go `1.27.5`, MyGo `v1.0.0-beta.17`, EasyTier `v2.7.2` and Tailscale `1.106.6`.

## 0.9.1 (2026-12-26)

- Fixed the Windows duplicate-name error when switching Fusion between the default backend and sing-tun. Both backends now use the same verified Wintun DLL. Update the app and privileged helper together. You can keep your computer name, workgroup and existing network settings.
- Pinned sing-tun to upstream commit `ff57fbc3f01b` for its Windows DLL loader. Checked MyGo `v1.0.0-beta.17`, EasyTier `v2.7.2` and stable Tailscale `1.106.6`, unchanged.

## 0.9.0 (2026-12-26)

- Fusion on desktop and Android reuses local addresses and selects new ones when they conflict with other networks. A reconnect can interrupt active connections. EasyTier and Tailscale keep their own node addresses.
- In **Settings › Run mode › Fusion adapter**, desktop helper users can choose automatic or manual addresses and try sing-tun. The native adapter and gVisor remain the defaults. Windows uses Wintun with either backend. Linux and macOS also offer System and Mixed. Independent mode and the unprivileged proxy are unchanged.
- `easytier-mygo-ctl fusion status` reports the active prefixes and supported stacks. `fusion adapter native gvisor auto` restores the defaults.
- Added sing-tun `v0.9.6` and updated MyGo-Network to `v0.3.2` to keep local Fusion addresses out of endpoint discovery. Checked Go `1.27.5`, MyGo `v1.0.0-beta.17`, MyGo-UI `v0.2.0`, MyGo-Helper `v0.1.2`, EasyTier `v2.7.2` and stable Tailscale `1.106.6`, unchanged.

## 0.8.6 (2026-12-26)

- The supervisor batches filtered log lines. After a partial write, the next write or close resumes at the first unwritten byte, including during rotation. Upstream log and audit settings are unchanged.
- Certificate approval failures clean up their temporary files. Full address lists preserve manual choices and alternative networks.
- Updated MyGo-Network to `v0.3.1` and MyGo to `v1.0.0-beta.17`. Checked Go `1.27.5`, MyGo-Helper `v0.1.2`, MyGo-UI `v0.2.0`, EasyTier `v2.7.2` and the stable Tailscale distribution `1.106.6`, unchanged.

## 0.8.5 (2026-12-26)

- **DNS privacy and caching.** [MyGo DNS](dns.md) keeps unmatched `.local` and local reverse lookups away from public upstreams. You can still delegate specific subdomains and reverse zones. Equivalent queries share work within the same network and policy. The UDP proxy discards cached answers when the connection, DNS settings, names or routes change.
- **Desktop network status.** Recognized official EasyTier v2.7.2 full and mini cores reuse a read-only local RPC connection for status checks, reducing CLI launches. Other builds use their paired CLI. If the node responds but peer or route collection fails, the affected network shows an unknown health state. That failure alone won’t restart the core.
- **Background power use.** Closing a chart releases its traffic subscription. Hidden desktops check healthy networks less often. On [Android](android.md), idle networks can pause polling while remaining available for permitted incoming connections. Watching capabilities alone no longer keeps polling active.
- **Per-network app connections.** The [App Network Assistant](app-assistant.md) keeps each verified service with its network and address. When an app selects a network for a proxy connection, losing that path prevents fallback to another network, even if both use the same address.
- **Access rules and Windows drivers.** Service registration and device recognition no longer add ports to an explicit EasyTier `tcp_whitelist`. On restricted networks, check the intended service port and TCP `25880` for recognition. Keep app authentication enabled for loopback connections. Windows now reports Wintun setup failures and leaves adapters and shared drivers installed during retries.
- **Dependency versions.** Updated MyGo-UI to v0.2.0, MyGo-Helper to v0.1.2 and MyGo-Network to v0.3.0. Checked the release pins on 2026-12-26. MyGo v1.0.0-beta.16, EasyTier v2.7.2 and Tailscale 1.106.6 are unchanged.

## 0.8.4 (2026-12-26)

- **Windows graceful core stop, Fusion self-update drain, and Wintun PnP / DriverStore self-healing** ([platform-notes.md](platform-notes.md#windows)): fixed the Windows 15-second `WinTun: Failed to setup adapter (problem code: 0x1F, ntstatus: 0xC00002F0)` crash loop across both Independent Mode and Desktop Privileged Fusion Mode. Child core processes on Windows now launch with `CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP` and receive a graceful `CTRL_BREAK_EVENT` (with Session 0 `AttachConsole` fallback) before falling back to `TerminateProcess` so `easytier-core` and `tailscaled` close Wintun adapters cleanly; `RequestHelperUpdate`'s `drain()` callback now closes Desktop Fusion's in-process `"EasyTier MyGo"` Wintun adapter (`stopFusion`) cleanly before `SelfUpdate` exits (and restores Fusion on rollback); and `supervisor.HealBrokenWintun` scans `GUID_DEVCLASS_NET` via Win32 `setupapi.dll` + `cfgmgr32.dll` (matching Hardware ID `Wintun` and `SWD\WINTUN\`) to remove broken/phantom Wintun nodes without disturbing healthy active adapters, plus invokes locale-independent System32 `pnputil.exe` cleanup strictly for `WireGuard LLC` `wintun.inf` DriverStore packages when the `wintun` service `ImagePath` is missing or a fresh Wintun setup error (`0x1F` / `0xC00002F0` / `0x00000002`) occurs with zero healthy Wintun adapters active — invoked at privileged startup, before EasyTier/Tailscale TUN starts, and before/retrying Desktop Fusion TUN creation.
- **Redacted `core.log` tails in diagnostics exports** ([platform-notes.md](platform-notes.md#windows)): added `supervisor.ReadCoreLogTail` (enhanced `ScrubDetail` covering `network_secret`, Tailscale `tskey-`/`privkey:`/`nlpriv:` keys, sign-in URLs, PEM blocks, bearer tokens, and credential URLs, bounded to 30 lines / 4 KiB per network), `localapi.RequestCoreLogs`, top-level `core_logs` in GUI exported `easytier-mygo-diagnostics-*.json` bundles, and `easytier-mygo-ctl diagnostics`.
- **Android background inbound power policy & live 3-tier power status UI** ([android.md](android.md#lifecycle), [app-assistant.md](app-assistant.md#standby-wake-leases-and-service-discovery)): added `Policy.InboundPower` (`wifi_or_charging` default, `always`, `sleep`) with zero-polling live charging detection (`BatteryManager.isCharging` + `ACTION_POWER_CONNECTED` / `ACTION_POWER_DISCONNECTED`) so Tier-2 `PassiveInbound` automatically sleeps into Tier-3 `StateStandby` on unplugged cellular data and wakes back to Tier-2 when Wi-Fi connects or power is plugged in (never waking Trusted Wi-Fi dormant networks); added the live 3-tier power status card (`Tier 1 · Active` / `Tier 2 · Passive Inbound` / `Tier 3 · Deep Standby` with plain-language reason) and **Background inbound power** policy selector sheet in Android **Settings › App Network Assistant** (and linked from **Settings › VPN › Power saving**) across all four locales (`en`, `zh-Hans`, `zh-Hant`, `ja`).
- Checked 2026-12-26: MyGo v1.0.0-beta.16 (checked, unchanged) / EasyTier v2.7.2 (checked, unchanged) / Tailscale 1.106.6 (checked, unchanged).

## 0.8.3 (2026-12-25)

- **EasyTier & Android inbound port `25880` and dynamic registered service reachability** ([same-computer.md](same-computer.md#recognition), [android.md](android.md#engines), [app-assistant.md](app-assistant.md#dataplanes-and-android-no-vpn-coexistence)): projected `flags.no_tun = false` and `flags.use_smoltcp = false` onto Android EasyTier started copies so `libeasytier_ffi` always routes inbound packets through `SetTunFD` into `netmux` / `UserspaceStack` (even for profiles imported from desktop `no_tun` setups); enabled `flags.use_smoltcp = true` for Desktop Independent `no_tun` profiles; automatically merged port `25880` and dynamically registered TCP sibling service ports into any explicitly configured non-empty EasyTier `tcp_whitelist`; added `UserspaceStack.SetServiceProxyTCP` so Android Mode B (`android_userspace`) and split-tunnel-excluded Mode A sibling apps automatically receive inbound overlay TCP connections on their dynamic registered ports (while preserving direct `tun0` delivery and `listen.accept` precedence, and preventing server reply ports from lingering in `UserspaceStack.outFlows`); and added `easyTierKey` / `sameNets` startup fallbacks so EasyTier peers verify cleanly on first connect.
- **Fast progressive discovery, on-demand `ResolveQuery.Refresh`, `Hostname`/`Platform` exposure, and service deduplication** ([same-computer.md](same-computer.md#recognition), [app-assistant.md](app-assistant.md#overview)): replaced the fixed 5-minute unverified peer retry interval with progressive backoff (`5 s → 15 s → 45 s`) that stops periodic re-asking after 3 retries (resetting on reconnect or direct-path upgrade); added `Daemon.RefreshPeers` (`1.2 s` bounded parallel sweep) wired to `bridge.Resolve` (`ResolveQuery.Refresh` and cache misses on `NodeID`/`Service`); exposed raw overlay `Hostname` and normalized `Platform` on `bridge.PeerRecord` without ever spoofing `SameHostVerified`; and deduplicated `(AppID, Service)` registrations in `internal/appbridge` so newer dynamic ports immediately replace stale ones.
- **Android 3-tier power saving (`Active` / `PassiveInbound` / `StateStandby`) & Binder cooldown** ([android.md](android.md#lifecycle), [app-assistant.md](app-assistant.md#standby-wake-leases-and-service-discovery)): added Tier-2 `PassiveInbound` (`Policy.ShouldSleepFor`, `Hub.HasRegisteredServices`, `Worker.SetPausePoll`) so backgrounded Android hubs with registered inbound services and zero active wake leases keep overlay sockets open for unsolicited PC connections while disarming all outbound `samehost` timers and periodic supervisor `Collect()` / status polls (`nextWake == 0`); excluded internal TCP port `25880` traffic from `netmux` `TrackActivity` and standby wake classification; and moved `BridgeService.kt` `NodeID` consensus reconciliation to startup-only with a 10-minute cooldown in `MyGoIdentityProvider.kt`.
- Upgraded `github.com/YuanZhe-99/MyGo-UI` to `v0.1.3` (fixing responsive row wrapping inside split settings panes) and `github.com/YuanZhe-99/MyGo-Network` to `v0.2.1`.
- Checked 2026-12-25: MyGo v1.0.0-beta.16 (checked, unchanged) / EasyTier v2.7.2 (checked, unchanged) / Tailscale 1.106.6 (checked, unchanged).

## 0.8.2 (2026-12-25)

- **App Network Assistant full local host FQDNs & MyGo DNS `Names` fix** ([app-assistant.md](app-assistant.md#overview)): fixed `daemonBridgeProvider.Networks()` (`internal/daemon/appbridge.go`) to invoke `decorateDNS` and populate `MagicDNSDomain` and `ScopedDomain` with this node's (`peer.Local`) complete connectable host FQDNs alongside `SelfIPv4`/`SelfIPv6` — `<host>.<tailnet>.ts.net` on Tailscale (from `peer.NodeName`, falling back to `<label(host)>.<suffix>` when `NodeName` is empty), `<host>.<zone>` (custom `tld_dns_zone` or default `<host>.et.net` when EasyTier `accept_dns` or MyGo DNS serves the network's host) on EasyTier so remote standalone Tailscale/EasyTier peers can always connect directly, and `<host>.<network>.mygo.internal` for MyGo DNS — returning `""` when disconnected or when no valid host label is available so bare zone suffixes (`et.net`, `<tailnet>.ts.net`, `<network>.mygo.internal`) are never advertised; also fixed `dnsmanager.Manager.Names()` (`internal/dnsmanager/manager.go`) to exclude Tailscale `Tailnet` records so MyGo DNS `peer.DNSName` and `ScopedDomain` are never overwritten by `.ts.net` names.
- Upgraded `github.com/YuanZhe-99/MyGo-Network` to `v0.1.4`.
- Checked 2026-12-25: MyGo v1.0.0-beta.16 (checked, unchanged) / EasyTier v2.7.2 (checked, unchanged) / Tailscale 1.106.6 (checked, unchanged).

## 0.8.1 (2026-12-25)

- **Android official APK signing allowlist & bidirectional live `Node ID` convergence** ([android.md](android.md#shape), [app-assistant.md](app-assistant.md#unified-4x4-node-id)): pre-populated `MyGoCertAllowlist.kt` (`DEFAULT_OFFICIAL_SHA256`) with the verified official release APK X.509 signing certificate SHA-256 fingerprints (`apkContentsSigners`); upgraded `MyGoIdentityProvider.kt` to dual sibling discovery (`queryIntentContentProviders` + `getInstalledPackages(GET_PROVIDERS)` scanning `*.mygo.netid` authorities) and bidirectional **Earliest-Timestamp Wins** sync (`caller_node_id` / `caller_created_at_ms` with `+5 min` clock-skew protection, always binding persisted `self_android_id` to local `ANDROID_ID`); triggered asynchronous non-blocking `MyGoIdentityConsensus.resolve` reconciliation from `BridgeService.onTransact` after caller verification; and wired live `Node ID` hot-updates (`Event("nodeid")`, `RequestNodeIDChanged`, `Push.NodeID`) across `phonehost`, `daemon`, `samehost`, `appbridge` (`Status.NodeID` / `watch`), and the Android UI without requiring an app restart.
- **Android battery optimization exemption & OEM associated-launch guidance** ([android.md](android.md#lifecycle), [app-assistant.md](app-assistant.md#standby-wake-leases-and-service-discovery)): declared `REQUEST_IGNORE_BATTERY_OPTIMIZATIONS` in `mygo.json` and `AndroidManifest.xml`, added `VPN.BatteryOptimizationIgnored()` and `VPN.RequestIgnoreBatteryOptimizations()` (with `FLAG_ACTIVITY_NEW_TASK` and OEM ROM fallbacks to `ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS` and `ACTION_APPLICATION_DETAILS_SETTINGS`), refreshed status automatically on app resume and when opening **App Network Assistant**, and added prominent restricted-battery warnings with a one-tap exemption button plus OEM **Auto-start / Associated launch** guidance across all four locales (`en`, `zh-Hans`, `zh-Hant`, `ja`).
- Upgraded `github.com/YuanZhe-99/MyGo-Network` to `v0.1.3`.
- Checked 2026-12-25: MyGo v1.0.0-beta.16 (checked, unchanged) / EasyTier v2.7.2 (checked, unchanged) / Tailscale 1.106.6 (checked, unchanged).

## 0.8.0 (2026-12-24)

- **Unified `4x4` Node ID across desktop and Android** ([same-computer.md](same-computer.md#computer-id), [app-assistant.md](app-assistant.md#unified-4x4-node-id)): integrated `github.com/YuanZhe-99/MyGo-Network@v0.1.0` (`nodeid`) so No privileges (`HostUser`), the privileged helper (`HostHelper`), and Android (`HostAndroid`, via `MyGoIdentityProvider` `Earliest-Timestamp Wins` multi-APK consensus bound to `ANDROID_ID` with active-signer SHA-256 allowlist verification) compute and display one consistent `4x4` **Node ID** (`Info.NodeID`, `Computers.Self`, one-click **Copy** across Desktop and Phone settings), while keeping `<state>/computer.json` CSPRNG `Ed25519` keys strictly separate for Fusion multi-path ownership signatures.
- **Cross-mode node and service recognition** ([same-computer.md](same-computer.md#recognition), [gui.md](gui.md#peer-rows)): extended backward-compatible TCP port `25880` (`samehost`) discovery across Independent mode, Fusion mode, single-network peers, and Android (disarmed at zero timers when idle or in `StateStandby`), disclosing signed `NodeID` and local registered `Services[]` (`mygo-same-ext/2`) only when `reqAuth` proves `NetKey` membership, and surfacing verified peer `Node ID`s and service badges on peer rows and under **Settings › Same computer** (**Recognized MyGo devices**) while keeping connection spreading restricted to Fusion mode (`>= 2` paths verified by the same `Ed25519` public key).
- **App Network Assistant (`mygo-netbridge/v1`)** ([app-assistant.md](app-assistant.md), [gui.md](gui.md#settings), [user-guide.md](user-guide.md)): added `internal/appbridge` serving `bridge.sock` on desktop and `BridgeService` (`Os.socketpair` FDs with zero localhost TCP ports) on Android — strictly isolated from `ctl.sock` with zero secret exposure (publishing only non-reversible `netkey.NetKey.PublicID()` digests for duplicate-network arbitration), supporting read-only status/peer/DNS discovery, session-bound `service.register` and standby `lease.acquire` keep-awake leases, stream-hijacked SOCKS5 (`CONNECT` + portless stream-framed `UDP ASSOCIATE`), **Settings › App Network Assistant**, sidebar/rail/top-tab/tray Quick panel indicators, and `easytier-mygo-ctl assistant`.
- **Android no-system-VPN coexistence mode** ([android.md](android.md#no-system-vpn-coexistence-mode-mode-b), [app-assistant.md](app-assistant.md#dataplanes-and-android-no-vpn-coexistence)): added persistent in-memory gVisor `netmux.UserspaceStack` (`Mux.SetLocalStack`) and `Proxy.ServeSOCKS5Stream` with inbound virtual port forwarding (`listen.accept`) so EasyTier MyGo seamlessly coexists with Clash and other third-party VPNs in pure userspace (`android_userspace`), transitioning automatically on `VpnService.onRevoke` or via the explicit **No-system-VPN coexistence mode** toggle (`Settings.AndroidUserspaceHub`) and waking `StateStandby` networks immediately when a connected app acquires a keep-awake lease.
- Upgraded `github.com/egoist/mygo` to `v1.0.0-beta.16` and added `github.com/YuanZhe-99/MyGo-Network` `v0.1.0`.
- Checked 2026-12-24: MyGo v1.0.0-beta.16 (updated from v1.0.0-beta.15) / EasyTier v2.7.2 (checked, unchanged) / Tailscale 1.106.6 (checked, unchanged).

## 0.7.3 (2026-12-23)

- **Desktop Fusion Mode self-routing loop fix and concurrency limits** ([run-modes.md](run-modes.md#network-modes-independent-vs-fusion)): fixed a severe self-routing amplification loop across Windows, macOS, and Linux Desktop Privileged Fusion Mode where installing blanket `100.64.0.0/10`, `fd7a:115c:a1e0::/48`, unaccepted Tailscale `PrimaryRoutes`, and local EasyTier `/24` subnets onto the Fusion TUN caused userspace engines (`tailscaled --tun=userspace-networking`, `easytier-core` `socks5_proxy`) to fall back to OS `SystemDial` for unmatched IPs and loop traffic back into the Fusion TUN with new ephemeral source ports until ephemeral ports and CPU were exhausted. Desktop Fusion now installs only exact online remote peer `/32` and `/128` host routes, downed Same computer failover host routes, and explicitly accepted shared subnets (honoring `accept_routes` on Tailscale and withdrawing backends on `StateFailed`), excludes unmatched CGNAT/ULA and Fusion self-addresses from Tier-3 exit fallthrough (`netmux.RouteTable.LookupPacket`, `isExitRoutable`), drops non-DNS UDP synchronously on TCP-only backends, enforces bounded global and per-destination UDP flow and TCP dial caps in `TUNBridge`, cancels active UDP relays promptly on `TUNBridge.Close`, and aligns Fusion overlap detection (`routeNetwork` / `decorateOverlaps`) with the exact installed routes.
- **Same computer TCP failover and UDP protocol safety** ([same-computer.md](same-computer.md#spreading-connections)): added `RouteTable.ResolveCandidates` so both `TUNBridge` and `Proxy` automatically fail over TCP across remaining working Same computer paths when the weighted primary path fails, ensured `Mux.SetComputers` emits `/32` and `/128` OS failover routes for downed paths via `OnChange`, prevented UDP aimed at an active non-UDP EasyTier backend from being redirected onto Tailscale, and excluded TCP-only backends when spreading UDP across sibling networks.
- **Windows and macOS Fusion TUN route fixes** ([platform-notes.md](platform-notes.md)): replaced per-route `netsh.exe` process spawning and locale-dependent error text matching in `internal/netmux/tun_windows.go` with direct Win32 `iphlpapi.dll` IPv4/IPv6 calls (`CreateIpForwardEntry2` / `DeleteIpForwardEntry2`), added IPv6 `mtu=1280` and `metric=1` setup on Windows, and updated macOS `internal/netmux/tun_darwin.go` to pass `-host` to `/sbin/route` for single-IP `/32` and `/128` routes.
- **DNS upstream caching, TCP server cap, and Windows handle fix** ([dns.md](dns.md#upstream-servers-secure-dns-and-strategies)): added a short-TTL (2 s) serialized cache for OS DNS upstream discovery across Windows, macOS, and Linux (invalidated immediately on route/settings/network changes and upstream `SERVFAIL`), capped concurrent accepted TCP connections in `dnsmanager.Server` (`maxTCPConns = 128`) with shutdown-aware semaphore acquisition, and released the Win32 process handle in `supervisor.killGroup` on Windows.
- Checked 2026-12-23: MyGo v1.0.0-beta.15 (checked, unchanged) / EasyTier v2.7.2 (checked, unchanged) / Tailscale 1.106.6 (checked, unchanged).

## 0.7.2 (2026-12-23)

- **EasyTier v2.7.2 bundled default and protocol support** ([easytier-upstream.md](easytier-upstream.md), [configuration.md](configuration.md)): updated the bundled default EasyTier core across desktop and Android from `v2.6.4` (desktop) / `v2.7.1` (Android) to stable `v2.7.2`, recaptured bundled `internal/coreadapter/testdata` fixtures on `v2.7.2` (retaining `v2.6.4`, `v2.7.0`, and `v2.7.1` fixtures), and marked both `v2.7.2` and `easytier-mini` `v2.7.2` tested after live peering and operator checks.
- **EasyTier 2.7.2 DERP overlay peers and port-forward comments** ([easytier-upstream.md](easytier-upstream.md)): added `coreadapter.FeatureFlags` so non-boolean `PeerFeatureFlag` fields such as `overlay_owner_peer_id` (`uint32`) decode cleanly without failing node or peer queries, excluded synthetic addressless overlay peers from device counts and peer lists while keeping their tunnel counters in traffic charts, and preserved optional `comment` strings on `[[port_forward]]` blocks across lossless form edits (`configdoc.PortForward.Comment`) while stripping `derp://` peers and port forwards cleanly for EasyTier mini.
- **Peer row trailing alignment & remote EasyTier version display** ([gui.md](gui.md#peer-rows)): moved EasyTier packet-loss readouts (`≥ 2%`) to the left of `peerPathChip` so every remote path/latency capsule aligns flush right with the local **Acting as exit** badge without shifting when loss changes; added remote peer EasyTier version display (omitting commit hashes, e.g. `v2.7.2`) on peer rows and path tooltips, toggleable via **Sort ▾ › Show EasyTier version**, desktop **Settings › General**, and Android **Settings › App** (`Prefs.ShowPeerVersion`).
- **Mobile navigation fix**: guarded the Android latency badge layout sheet when navigating back (`internal/gui/phone.go`).
- Upgraded `golang.org/x/crypto` to `v0.62.0`.
- Checked 2026-12-23: MyGo v1.0.0-beta.15 (checked, unchanged) / EasyTier v2.7.2 (updated from v2.6.4 desktop & v2.7.1 Android) / Tailscale 1.106.6 (checked, unchanged).

## 0.7.1 (2026-12-23)

- **Symmetric content pane margins** ([issue #11](https://github.com/YuanZhe-99/Easytier-MyGo/issues/11), [gui.md](gui.md#window)): on macOS, sidebar top controls and Top tabs stay aligned to the traffic lights' centerline while the floating content pane (`App.pane`, including the first-run tour) now keeps symmetric 8 pt top, right, and bottom margins across all platforms with `paneHeader` controls vertically centered inside the 44 pt header.
- **Latency badge layout & live preview** ([issue #11](https://github.com/YuanZhe-99/Easytier-MyGo/issues/11), [gui.md](gui.md#peer-rows), [gui.md](gui.md#settings)): peer path and latency capsules (`peerPathChip`) now default to a single-line **Horizontal** layout while keeping the two-line **Stacked** layout available (`Prefs.PathBadge`), configurable with a live preview in **Settings › General** on desktop and **Settings › App** on Android; both layouts preserve fixed-width slots so values update without shifting adjacent controls or blinking tooltips.
- Upgraded `github.com/egoist/mygo` to `v1.0.0-beta.15` and `github.com/YuanZhe-99/MyGo-UI` to `v0.1.1`.
- Checked 2026-12-23: MyGo v1.0.0-beta.15 (updated) / EasyTier v2.6.4 (desktop) & v2.7.1 (Android) (checked, unchanged) / Tailscale 1.106.6 (checked, unchanged).

## 0.7.0 (2026-12-19)

- [Same computer](same-computer.md) prefers a peer's existing alias or readable device name. Machine names such as `Mac-mini.local` and `MacBook-Pro.local` display as **Mac mini** and **MacBook Pro**. A path address distinguishes namesakes. Recognition and routing are unchanged.
- Tailscale graduates from Beta. Settings, Android About and the CLI identify [LocalAPI v0](tailscale-upstream.md#localapi-contract) and its reference implementation, Tailscale 1.106.6. Desktop first install picks the newest downloadable stable release. Compatibility depends on the required calls and behavior. EasyTier and mini retain their version labels.
- Shared controls and local service utilities use MyGo-UI and MyGo-Helper v0.1.0 with Go 1.27.5. EasyTier keeps its authorization, recovery, routing and VPN policies.
- Checked 2026-12-19. MyGo moved to v1.0.0-beta.14 and Tailscale to 1.106.6 for desktop installs and the Android engine. EasyTier stayed at v2.6.4 for desktop and v2.7.1 for Android.
- [Exit routes](architecture.md) now move peer bypasses in the same check after a gateway or adapter change. A pre-existing single half of a split default raises a conflict. Replacing a TUN retires its old route record even when the new TUN is already configured. Linux cleanup keeps parallel routes with different metrics.
- [Android standby DNS](android.md#dns) keeps `mygo.internal` and matching network names off the underlying network if the local listener cannot resume. Other names can still resolve through the phone's DNS.
- [MyGo DNS](dns.md) retries incomplete cleanup and checks ownership before changing an interface or resolver file. Fusion discards late packets from retired links and queued packets whose destination changed networks. [Certificate renewal](certificates.md) checks for cancellation and job replacement before publishing results.
- [Android](android.md) checks saved intent, consent and link policy before restoring a VPN after boot, app replacement or process loss. Manual stops take priority. Hiding network names keeps the foreground service and its Disconnect action.

## 0.6.8 (2026-12-14)

- **Main window responsiveness after tray Quick panel** ([gui.md](gui.md#tray)): fixed a bug
  introduced in 0.6.6 where opening and closing the desktop tray Quick panel (`App.trayPanelView`)
  called `App.initSignals()`, overwriting `App.sig`/`App.uiCtx` and clearing them to `nil` on close
  so every button and toast in the main window stopped responding until restart. The Quick panel now
  binds its own lightweight signal subset (`trayPanelSignals`, `App.initTraySignals`) synced
  alongside `App.sig`, snapshots fresh state on frame 1 even after the main window was hidden, and
  cancels copy-feedback timers on close.
- MyGo v1.0.0-beta.13 / EasyTier v2.6.4 (desktop) & v2.7.1 (Android) / Tailscale 1.106.5 (checked
  2026-12-14, unchanged).

## 0.6.7 (2026-12-14)

- **Windows elevated helper peer identity** ([run-modes.md](run-modes.md#authorization),
  [certificates.md](certificates.md#privileged-helper)): fixed `localapi` peer credential lookup on
  Windows (`internal/localapi/peercred_windows.go`) where calling `CheckTokenMembership`
  (`tok.IsMember`) on a primary process token failed with `ERROR_NO_IMPERSONATION_TOKEN` and caused
  UAC-elevated `helper renew-cert` / `helper approve-cert -renew` calls to be rejected as non-admin;
  now checks `BUILTIN\Administrators` (`SE_GROUP_ENABLED` and not `SE_GROUP_USE_FOR_DENY_ONLY`) via
  `GetTokenGroups` alongside `IsElevated`.
- **Windows privileged PowerShell hook environment** ([certificates.md](certificates.md#hooks)):
  `restrictedHookPlatformEnv` now populates Win32-derived `SystemDrive`, `ProgramData`,
  `ProgramFiles`, and `PSModulePath` with `<System32>\WindowsPowerShell\v1.0\Modules` listed before
  `<ProgramFiles>\WindowsPowerShell\Modules` (preventing PowerShell 5.1 from searching user-writable
  module folders, creating literal `%SystemDrive%` directories, or spending >30 s scanning
  third-party SDK modules before finding built-in cmdlets), preserves a safe host
  `PSModuleAnalysisCachePath` (or `LOCALAPPDATA`), and passes `-NoLogo -InputFormat None` to
  `powershell.exe`.
- MyGo v1.0.0-beta.13 / EasyTier v2.6.4 (desktop) & v2.7.1 (Android) / Tailscale 1.106.5 (checked
  2026-12-14, unchanged).

## 0.6.6 (2026-12-14)

- **Corners at the window's** ([gui.md](gui.md#window)): on Windows and Linux every corner of the
  pane, the first run's tour included, takes 4 points instead of 14 (`paneCorner`,
  `paneTightRadius`), so the corner meeting the window's no longer bulges past its curve and the
  left and right corners match; macOS keeps 14, and the Settings sheet and dialogs over the dimmed
  window are unchanged.
- **Desktop tray Quick panel & double-click to open** ([gui.md](gui.md#tray)): clicking the desktop
  tray/menu-bar icon now toggles a native floating Quick panel (`App.trayPanelView`, `mygo.NewFlyout`,
  `NSPopover` on macOS, DWM-rounded flyout on Windows 11) with run-mode status, aggregate live
  rates, quick exit-node turn-off and Fusion proxy copy, per-network switches and IP copy, and
  Open / Disconnect all / Quit actions; double-clicking the tray icon (`trayClickRouter`) opens and
  focuses the main window without flashing the panel; right-clicking (or Control-clicking on macOS)
  still opens the native menu.
- **Android VPN status notification switch with auto-restore** ([android.md](android.md#lifecycle),
  [gui.md](gui.md#phones)): added Settings › App › **VPN status notification**
  (`Policy.HideStatusNotification`, `VPN.SetStatusNotification`, persisted in `SharedPreferences`
  for cold/boot starts). When on (default), clearing or swiping the status notification (including
  "Clear all" on Android 14+) triggers `ACTION_RESTORE_NOTIFICATION` to restore it automatically;
  when off, the ongoing status notification is hidden.
- **Android Always-on VPN + Trusted Wi-Fi dormant sleep** ([android.md](android.md#lifecycle)):
  when Always-on VPN is on and the phone joins a trusted Wi-Fi, active networks now enter standby
  (`RequestSleep` / `Policy.DecideFor` / `Policy.Slept`) while the system VPN stays open as a
  zero-route, zero-DNS dormant shell (`100.100.100.53/32` only) so zero packets, DNS queries, or
  keepalives wake the app; leaving the trusted Wi-Fi wakes remembered networks and restores routes
  and DNS. Without Always-on VPN, trusted Wi-Fi still disconnects networks and stops the VPN as
  before.
- **EasyTier v2.7.1 on Android and tested on macOS & Linux**
  ([easytier-upstream.md](easytier-upstream.md), [ci-cd.md](ci-cd.md)): added `android_bundled` /
  `android_source` (`v2.7.1`) and `tested_by_os` (`darwin`, `linux`, `android`) in
  `third_party/easytier.json` (`Manifest.BundledFor`, `Manifest.IsTested`), updating `release.yml`'s
  Android `libeasytier_ffi.so` build and Android About to `v2.7.1` while keeping Windows on `v2.6.4`
  (with `v2.7.1` still untested on Windows); added flexible enum decoding for `SecureAuthLevel` in
  `internal/coreadapter`.
- **Certificate renewal hooks & privileged helper UX**
  ([certificates.md](certificates.md#privileged-helper), [gui.md](gui.md#settings)):
  - Added two-way hook choice in Add / Edit certificate (**Command** vs. inline **PowerShell
    script** on Windows / **Shell script** on macOS and Linux, `Hook.Script`).
  - `certmanager.Approve` now stores immutable administrator-owned snapshots under
    `<state>/certs/hooks/<job-id>/` (`ApprovedFile.Snapshot`) for inline scripts and user-owned
    hook scripts, eliminating TOCTOU without requiring users to move scripts out of home folders
    (while still checking the original script's SHA-256 and rejecting user-owned native binaries).
  - Included `System32\WindowsPowerShell\v1.0` in Windows `fsutil.TrustedPATH` so restricted hooks
    invoking `powershell.exe` resolve cleanly; added `ErrNetworkMissing` detection for jobs bound to
    deleted networks, `JobStatus.NeedsApproval` with one-click **Approve & renew** (`helper
    approve-cert -renew`), accurate renewal failure toasts in `renewCertJob`, and single-use Windows
    named-pipe error reporting (`-err-pipe`) for elevated helper prompts.
- Upgraded MyGo from `v1.0.0-beta.12` to `v1.0.0-beta.13`; `mygo migrate-ui` flagged only the same
  bound signal read in `internal/gui/style.go`, so nothing changed.
- MyGo v1.0.0-beta.13 / EasyTier v2.6.4 (desktop) & v2.7.1 (Android) / Tailscale 1.106.5 (checked
  2026-12-14; desktop EasyTier and Tailscale unchanged).

## 0.6.5 (2026-12-12)

- **New Tailscale versions show on macOS before MyGo builds them**
  ([tailscale-upstream.md](tailscale-upstream.md#macos), [gui.md](gui.md)): checking for releases
  left out Tailscale's newest stable version until its MyGo build was published, so a new
  version did not appear, not even with Build new versions on this Mac. It is now listed
  (`ReleaseInfo.NotBuilt`) with Build here only and a note that Install follows the build;
  `TailscaleLatest` keeps the version with `ErrNotBuilt`. A first install skips it.
- **Tailscale nodes go by the name chosen in the admin console** ([gui.md](gui.md)): a node renamed
  there shows that machine name (`PeerInfo.Name`, `TailnetName`) in the node list, its sorting
  and the exit-node choices; a node with its automatic name still shows its hostname.
- Upgraded MyGo from `v1.0.0-beta.11` to `v1.0.0-beta.12`; `mygo migrate-ui` flagged one
  signal read in `internal/gui/style.go` that is already inside a binding, so nothing changed.
- Tailscale pinned to 1.106.5 (the Android engine's `tailscale.com` too): fixtures re-captured,
  `TestLiveLocalAPI` and the MSI and tarball installs pass; not in `tested` until a signed-in
  network has moved to it.
- MyGo v1.0.0-beta.12 / EasyTier v2.6.4 / Tailscale 1.106.5 (checked 2026-12-12; EasyTier unchanged).

## 0.6.4 (2026-12-11)

- **Privileged helper security hardening** ([run-modes.md](run-modes.md#safety-rules-for-the-helper),
  [certificates.md](certificates.md#privileged-helper), [dns.md](dns.md#system-dns)):
  - **IPC authorization & peer identity:** replaced the local API denylist with a default-deny
    operation allowlist (`localapi.IsKnownRequest`, `Access.Allows`); refused Windows Low/Untrusted
    integrity, Restricted, AppContainer, and unelevated Administrator tokens even when sharing the
    operator's SID, and natively locked down the Windows helper socket DACL via Win32
    `SetNamedSecurityInfo` to `SYSTEM`, `Administrators`, and the operator SID; verified Linux
    `/proc/<pid>/status` UID/GID against `SO_PEERCRED` to prevent PID-reuse group spoofing;
    restricted `shutdown` on the privileged helper to root/`SYSTEM`/elevated Administrators and
    bound session watch updates to the owning account.
  - **Windows & Unix filesystem hardening:** eliminated `icacls` subprocesses in favor of native
    Win32 `fsutil.LockDownAdminDir` (taking ownership via `SeTakeOwnershipPrivilege` and applying
    recursive Protected Explicit DACLs so pre-created folders under `%ProgramData%` cannot retain
    non-admin ownership/permissions); resolved Windows `ProgramFiles`/`ProgramData`/`System32` via
    Win32 Known Folders and `GetSystemDirectory` instead of `os.Getenv`; refused NTFS junctions and
    symlinks across helper directories, socket creation, uninstall (`removeWithParent`), and
    `certmanager` output writes (`os.OpenRoot`, `fsutil.ResolveRealPath` via
    `GetFinalPathNameByHandleW`); added exclusive state locks (`lockState`) on macOS and Windows;
    hardened archive extraction (Zip Slip backslashes, symlinks, size bounds) and profile/core ID
    validation.
  - **Code execution & DNS safety:** disabled `PATH` fallback for helper companion binaries
    (`easytier-core`, `easytier-cli`, `upx`); resolved all privileged OS tools from fixed system
    directories (`fsutil.SystemBin`), hardened Windows DLL search order (`SetDllDirectory("")`),
    and built Tailscale with `-buildvcs=false` and a sanitized `PATH`; made `checkHelperSafety`
    fail closed and block `netns`, nested unsafe keys, Unix `rpc_portal`, traversal `dev_name`, and
    invalid `tld_dns_zone` (also re-checked on frozen revisions at worker start); closed a macOS
    `/etc/resolver` path-traversal risk by validating zones with `ValidZone`, writing via
    `os.OpenRoot`, and piping `/usr/sbin/scutil` directly on stdin; elevated GUI helper commands
    now prefer the installed administrator-owned `helper.SvcPath()`.
  - **Certificate hooks:** `helper approve-cert` now SHA-256-pins every referenced hook binary and
    script (`Approval.Files`), refuses relative/missing/non-admin-writable scripts, and expires
    unclaimed pending approvals after 15 minutes (`PendingApprovalTTL`); approvals are re-verified
    before writes and immediately before hook launch, auto-revoked on job downgrade/removal, and
    explicitly revocable via `helper revoke-cert`; unprivileged `cert.renew -force` on hooked
    helper jobs now requires administrator approval (`helper renew-cert`, seamlessly prompted by the
    GUI) and non-admin hook runs are cooldown-limited (`DefaultHookCooldown`); restricted hooks run
    with sanitized system `PATH`/env and never use a user-writable `out_dir` as CWD; non-executable
    `cert_mode`/`key_mode` enforced.
  - **Install & self-update integrity:** extended `bundlesig.Files` to cover Windows drivers/DLLs
    (`wintun.dll`, `Packet.dll`, `WinDivert64.sys`); enforced bundle/code-signature verification
    during initial `helper install` (`bundlesig.RequireSigned()` linked into signed release builds;
    `--allow-unsigned` for unsigned dev builds); enforced strictly newer SemVer (`version.Newer`),
    serialized updates, ELF/PE/Mach-O platform checks (`VerifyExecutablePlatform`), `os.OpenRoot`
    reads, and transactional Windows rollback on partial update failure.
- Added cross-platform security regression tests across `fsutil`, `localapi`, `bundlesig`,
  `certmanager`, `helper`, `daemon`, `dnsmanager`, `cores`, `profiles`, and `version` (verified on
  Windows 11 ARM64 and WSL Linux ARM64, and cross-compiled/vetted for Linux/macOS/Windows
  amd64/arm64).
- MyGo v1.0.0-beta.11 / EasyTier v2.6.4 / Tailscale 1.106.4 (checked 2026-12-11; unchanged).

## 0.6.3 (2026-12-11)

- **A passing message floats above Settings** ([gui.md](gui.md#window)): the toast was drawn at
  the pane's foot, where the Settings sheet that asked for it dimmed and covered it. Now each
  message is a card in an overlay of its own at the window's foot, centred, at most 520 points
  wide, with rounded corners and a shadow; clicks pass around it (`App.toastView`).
- **Tooltips no longer blink** ([gui.md](gui.md#top-tabs)): the sidebar's rows, the rail's tiles
  and the top tabs were keyed by the whole network status and made again with every frame of
  rates; the node list was rebuilt wholesale. Rows are now made once by identity (`navItem`,
  `App.peerList`) and their state, words, colors and tooltips follow each frame in place.
- **Nothing jumps as numbers change** ([gui.md](gui.md#visual-language)): the rates, a peer's
  latency and loss, the status pill and the run mode's word sit in slots as wide as the widest
  they may say, numbers in tabular figures (`textSlot`); loss keeps its slot whether it shows or
  not. Latency reads in seconds from one second on (`formatLatency`).
- **A peer's path is a light and a short word** ([gui.md](gui.md#peer-rows)): green Direct,
  orange Relay, red Offline, grey Idle, over the latency, with the text in neutral colors; the
  hops, DERP region or peer relay, latency and loss are in the chip's tooltip (`peerPathChip`).
- Dependabot: `golang.org/x/sys` 0.51.0 (#8); `actions/setup-java` and `actions/cache` v6 (#7).
- Go 1.27.5 and `golang.org/x/net` v0.65.0 (with `x/crypto` v0.61.0, `x/term` v0.49.0, `x/text`
  v0.45.0), clearing Go advisories GO-2026-7038, -7049, -7051 and -7052.
- Upgraded MyGo from `v1.0.0-beta.10` to `v1.0.0-beta.11`; `mygo migrate-ui` changed nothing.
- MyGo v1.0.0-beta.11 / EasyTier v2.6.4 / Tailscale 1.106.4 (checked 2026-12-11; EasyTier and
  Tailscale unchanged).

## 0.6.2 (2026-12-10)

- **Windows DNS no longer fails for the whole computer** ([issue #6](https://github.com/YuanZhe-99/Easytier-MyGo/issues/6), [dns.md](dns.md#system-dns)):
  with Handle all DNS on, every other name is routed to the resolver only after pre-route and
  post-route checks pass (`Manager.checkAllPre`, `Manager.checkAllPost`) — the DNS Client's own
  lookups reach it (`Prober`, through `DnsQuery`), the servers for other names answer, and an
  immediate post-route nonce query confirms no forwarding loop with another VPN or DNS proxy
  (`PauseLoop`, without 1-minute flapping) — and only while it keeps passing; otherwise only MyGo
  DNS's own zones are routed, other names go to this computer's servers as without MyGo DNS, and
  Settings › DNS and `dns status` say why (`Status.AllPaused`). Forwarded names failing three times
  in a row check again; connecting a network or exit node wakes paused checks promptly
  (`Manager.NotifyNetworkChange`).
- Windows: adapter upstream selection (`selectWindowsUpstreams`) excludes EasyTier MyGo's own TUNs
  and prefers physical default-gateway adapters by metric over virtual/TUN adapters (such as
  third-party proxy TUNs); link-local IPv6 DNS servers (a router's `fe80::1`) keep their interface
  (`dnsServerAddr`).
- **Ordered custom DNS, Secure DNS (DoH & DoT), independent exit routing and query strategies**
  ([dns.md](dns.md#upstream-servers-secure-dns-and-strategies), [gui.md](gui.md)):
  - Ordered upstream list (`Settings.UpstreamList`) keeping **System default DNS** (`kind: "system"`)
    first by default as a dynamic placeholder that follows network switches automatically, with
    reordering, removal/restoration, and backward compatibility with legacy `Settings.Upstreams`.
  - Custom servers support plain UDP/TCP, **DNS-over-TLS** (`tls://`, RFC 7858) and
    **DNS-over-HTTPS** (`https://`, RFC 8484 over pooled HTTP/2) with loop-free bootstrap and
    optional manual Bootstrap IP.
  - Per-server connection route: **Direct** (default, socket-bound to the physical default-route
    interface via `BindDirectDial` so it bypasses active global exit nodes without touching OS
    routes) or **Exit node** (choose any available exit node independently of the global exit in
    Fusion mode, Android Tailscale, or userspace Tailscale with SOCKS5, or follow the active global
    exit; automatically falls back to direct when unavailable with visible warning status).
  - Four query strategies (`Settings.UpstreamStrategy`): `fallback` (Ordered, default, also failing
    over past `SERVFAIL`/`REFUSED`), `strict` (Strict order), `parallel` (Parallel race), and
    `fastest` (EWMA RTT).
  - Run modes: read-only system DNS discovery (`DefaultUpstreams`) now works in **No privileges**
    mode too without modifying OS DNS; in No privileges Fusion mode, enabling Handle all DNS applies
    the upstream list, Secure DNS, strategies and independent exit routing inside the unified Fusion
    proxy (`ResolveHost`).
- MyGo v1.0.0-beta.10 / EasyTier v2.6.4 / Tailscale 1.106.4 (checked 2026-12-10; unchanged).

## 0.6.1 (2026-12-10)

- **macOS traffic lights** ([gui.md](gui.md)): the window uses `TitleBarHiddenInset` with no
  hard-coded `TrafficLightPosition`, so AppKit places the traffic lights at the system's inset and
  rounds the window to match. The sidebar's top row, the rail, the top tab bar, the first run's
  strip and the pane's header follow the reported title bar (`titleBarMetrics`): centred on the
  lights' centre line (`Bottom` − 7), heights from `Bottom` rather than the 67-point `Height`
  macOS 26 and 27 report, the rail `Left` + 4 wide; nothing is kept for them in full screen.
- **Window buttons on Linux:** as on Windows, the desktop's are hidden and the view draws
  minimize, maximize and close, which no longer cover the pane's or the tab bar's controls.
- **Top tabs** ([gui.md](gui.md)): Settings › General › Navigation chooses Sidebar or Top tabs
  (`Prefs.NavLayout`): a pill per network with its state's dot, + Add network, and Activity, the
  appearance, Settings and the run mode on the right; every empty part of the bar moves the window.
- **Network order:** networks are reordered by dragging a pill, a sidebar row or a rail tile, with
  an insertion bar on the side they would go; the order is saved in `gui.json`
  (`Prefs.NetworkOrder`) and shared by the sidebar, the rail and the tabs.
- **Tests on Windows:** the GUI tests no longer write the user's real `gui.json` or custom tray
  icon; they used `%AppData%`, which setting `HOME` and `XDG_CONFIG_HOME` does not move.
- Upgraded MyGo from `v1.0.0-beta.8` to `v1.0.0-beta.10`; `mygo migrate-ui` changed nothing.
- MyGo v1.0.0-beta.10 / EasyTier v2.6.4 / Tailscale 1.106.4 (checked 2026-12-10; EasyTier and Tailscale unchanged).

## 0.6.0 (2026-12-08)

- **Fusion multi-network mode** ([run-modes.md](run-modes.md), [android.md](android.md)): added a cleanly separated **Fusion mode** (`Settings.NetworkMode = "fusion"`) alongside Desktop's default **Independent mode** (`"independent"`), and made **Fusion mode the default on Android**. EasyTier-MyGo owns one managed virtual network (`internal/netmux`: a single TUN `etmygo0` / `utun` / `EasyTier MyGo` on Desktop helper or `tun0` on Android, or a single loopback auto-detecting SOCKS5 TCP+UDP + HTTP CONNECT proxy on `127.0.0.1:10808` in No privileges) and forces participating EasyTier and Tailscale engines into userspace behind it without mutating saved documents. Arbitrary EasyTier and Tailscale networks — including identical subnets such as two `10.126.126.0/24` EasyTier networks or multiple `100.64.0.0/10` tailnets — merge cleanly via Tier-1 O(1) exact remote peer `/32`+`/128` host routing (`50.56 ns/op, 0 B/op, 0 allocs/op` lock-free `atomic.Pointer` `RouteTable`), Tier-2 longest-prefix CIDR routing with user-ordered `Settings.NetworkPriority`, visible `RouteConflict` reporting, and DNS-network-hint disambiguation (`Manager.ResolveHost` + priority-aware `PTR`). Added Desktop Settings › Run mode › Network mode / Fusion proxy / Network priority / Address conflicts, Android arbitrary N-network Home list (lifting the 1+1 cap) + conflict banner + Settings › Network priority, and `easytier-mygo-ctl fusion status|mode|proxy|priority`.
- **macOS Tailscale exit-node crash fix** ([tailscale-upstream.md](tailscale-upstream.md), [run-modes.md](run-modes.md)): diagnosed standalone `tailscaled` TUN exit-node network failure on macOS (`userspaceBSDRouter` deletes `en0`'s global default and LAN routes on disable/reconfig). Blocked selecting a Tailscale TUN exit node in macOS Independent mode (`macos-fusion-required`, enforced in both daemon and supervisor); in Fusion mode, `tailscaled` runs in userspace with `ExitNodeID` enabled while `internal/exitroute` safely manages split default routes (`0.0.0.0/1` + `128.0.0.0/1`) + `/32` underlay bypasses + MyGo DNS `ExitDNS`.
- **Same computer (Beta) folded into Fusion mode** ([same-computer.md](same-computer.md)): moved Same computer discovery and weighted multi-path spreading exclusively into Fusion mode (`netmux.DialBackend` + `netmux.SetComputers`), enabling it in both Privileged TUN and No privileges proxy modes, retiring `internal/balancer`'s separate `mygobal0` sidecar TUN, and reporting `BalanceNeedsFusion` in Independent mode.
- **Power efficiency & Android `MemTun`:** replaced `tsengine`'s kernel `AF_UNIX` `pairTun` with zero-syscall in-memory `tsengine.MemTun` and superseded `internal/vpnmux` with `internal/netmux` (fixed `FusionIPv4`/`FusionIPv6` + stateless RFC 1624 NAT + N-network zero-rebuild standby); disarmed idle 2 s `same.go` and 60 s `dnsmanager` retry timers; added push-based `WatchIPNBus` for Desktop Tailscale and `IdleInterval` (30 s) slow polling when desktop sessions are hidden in the tray.
- **Fusion mode (Beta) & Exit node (Beta) stability** ([run-modes.md](run-modes.md), [easytier-upstream.md](easytier-upstream.md), [health-monitoring.md](health-monitoring.md), [gui.md](gui.md)): labeled **Fusion (Beta)** and **Exit node (Beta)** across all interface languages; serialized Fusion exit-route sync and added locking to `exitroute.Manager` (preventing concurrent map crashes on rapid exit switches), stopped non-public peer `Addrs` from getting physical `/32` bypasses over mesh routes, added `supervisor.CleanupOrphans` on daemon startup and `helper uninstall` so macOS crashes never leave root cores holding ports or `tailscaled.sock`, fixed `Worker.recover()` target retry, explicitly raised child `RLIMIT_NOFILE` (`supervisor.RaiseFileLimit`, plus `SoftResourceLimits` in macOS LaunchDaemon and `LimitNOFILE=65536` in Linux systemd) so `easytier-core` no longer inherits launchd's 256-FD cap, bounded post-FIN half-close drain in `netmux.relayTCP` to 5 s (preventing EasyTier SOCKS5 `CLOSE-WAIT`/`FIN-WAIT-2` FD exhaustion, upstream issue #2930), filtered non-routable destinations (`isExitRoutable` and EasyTier IPv6 exit) out of Tier-3 exit routing, retained `/32` underlay bypass routes during transient `StateStarting`/`StateFailed` states (`Daemon.underlayFor`), cancelled scheduled recovery timers once a core recovers to healthy (`health.Engine.BeginRecovery` + `Worker.check`), and displayed `core-not-answering` as unreachable rather than stopped.
- Upgraded MyGo from `v1.0.0-beta.4` to `v1.0.0-beta.8`, applied `mygo migrate-ui`, and updated `tools/deps update` (`mygoUpdateTarget`) to track pre-release MyGo pins instead of downgrading to older stable tags.
- MyGo v1.0.0-beta.8 / EasyTier v2.6.4 / Tailscale 1.106.4 (checked 2026-12-08; EasyTier and Tailscale unchanged).

## 0.5.2 (2026-12-07)

- Upgraded MyGo from `v0.11.1` to `v1.0.0-beta.4` ([gui.md](gui.md)): migrated `internal/gui` to
  retained signal-based views (`appSignals`, `App.initSignals`, `App.syncSignals`,
  `ui.Show`/`ui.For`/`ui.Dynamic`/`ui.DynamicOn`, `style.Palette`/`style.LightDark`,
  `dialogOverlay`/`phoneSheetOverlay`/`phoneActionSheetOverlay`), and regenerated
  `locales/catalog_gen.go` (`i18n.Say`) for live language updates.
- Updated `tools/deps` SemVer 2.0.0 pre-release comparison (`newerTag`) and refreshed Go module
  dependencies (`golang.org/x/crypto` `v0.60.0`, `github.com/ProtonMail/go-crypto` `v1.5.2`,
  `github.com/cloudflare/circl` `v1.6.5`, `github.com/klauspost/compress` `v1.20.5`,
  `github.com/ulikunitz/xz` `v0.5.18`, `golang.org/x/oauth2` `v0.38.0`).
- MyGo v1.0.0-beta.4 / EasyTier v2.6.4 / Tailscale 1.106.4 (checked 2026-12-07; EasyTier and Tailscale unchanged).

## 0.5.1 (2026-12-06)

- Menu bar / tray icon styles ([gui.md](gui.md), GitHub issue #5): Settings › General › Language
  and look adds a tray icon selector with **Color**, **Monochrome** (template tinted by the bar
  appearance), **White** (pure white glyph with cut-out warning badges), and **Custom** (choose a
  PNG/JPEG/GIF file, normalized cleanly to a 64×64 transparent icon and optionally tinted as a
  template icon), persisted in `gui.json` / `tray-icon.png` and falling back cleanly to Color when
  missing or unreadable.
- Same computer ([same-computer.md](same-computer.md)): now defaults to off (`Settings.NoBalance`
  starts `true`, serialized without `omitempty` so turning it on persists across restarts) while
  the feature remains in Beta.
- Same computer on macOS ([same-computer.md](same-computer.md), [platform-notes.md](platform-notes.md)):
  implemented native macOS connection spreading in `internal/balancer` using the helper's own
  `utun`, interface-scoped (`-ifscope`) host routes per network, `SOCK_RAW` + `IP_HDRINCL` +
  `IP_BOUND_IF` passthrough for inbound replies (`Balancer.passthrough`, `prepareRawIPv4`), and
  routing-socket output checking so macOS `/sbin/route` exit-0 `File exists` errors are caught.
  Verified live as root on macOS 27.2.1 arm64 (`TestDarwinLiveBalancer`: 7/13 outbound TCP spread,
  inbound reply passthrough preserving peer IP, outbound ICMP echo, 0/10 failover, and clean
  route teardown).
- MyGo v0.11.1 / EasyTier v2.6.4 / Tailscale 1.106.4 (checked 2026-12-06, unchanged).

## 0.5.0 (2026-12-06)

- Android app (Beta, [android.md](android.md)), arm64, Android 10 and later: one process with the
  GUI, the daemon, EasyTier's library and Tailscale's engine; one EasyTier and one Tailscale
  network under one VPN, a dispatcher routing by destination, MyGo DNS at `100.100.100.53`,
  consent, notification with Disconnect, Quick Settings tile, Always-on VPN, revoke, trusted
  Wi-Fi, Wi-Fi only, apps outside the VPN. Local API host kind `android` (added, version 2
  unchanged). Go 1.27.4 (tsnet).
- Android screens: Add network (Join, Import with Paste and Open file, Sign in to Tailscale),
  the sign-in, and Settings › DNS, Exit node, Appearance, Navigation, Language and About open
  full screen or as a sheet; sheets no longer freeze the window; signing a Tailscale network in
  reaches the node inside the app.
- Android: a Tailscale network starts on phones that deny apps netlink (it failed with
  "netlinkrib: permission denied" and never offered its sign-in), and a failed start no longer
  closes its packet socket twice.
- Android screens: a switch on the VPN card turns all networks on or off; Settings › App has
  the connection notifications switch; trusted Wi-Fi takes a typed name, has Reconnect when
  leaving, and explains why the VPN stays under Always-on VPN; Import a configuration keeps
  Create on screen with a long document.
- Android cold-start rendering & config preflight: create the Android window shown so
  `SurfaceWindow` attaches before first draw while starting `App.SetVisible(false)` for zero-idle
  headless launches; wire `Power.OnResume`/`Power.OnSuspend` and phone multi-engine status
  watches; validate EasyTier revisions with `libeasytier_ffi` `parse_config` (`LibPreflight`)
  instead of spawning a desktop CLI, fixing `exec: no command` on Save/Apply.
- Android power saving, no-relay default & on-demand standby: project `flags.disable_relay_data =
  true` and `flags.relay_network_whitelist = ""` by default for non-mini Android EasyTier networks
  (with a prominent toggle on the network card, `NetworkStatus.RelayDisabled`); sleep idle networks
  (`network.sleep` / `network.wake`, `StateStandby`, `Policy.IdleMinutes` default 5 min, 30 s on
  screen-off, immediate on Doze) using stateful flow tracking (`internal/vpnmux/wake.go`) that
  ignores unsolicited inbound probes (such as desktop `samehost`), TCP teardowns/pure ACKs, and
  discovery chatter while waking selectively on outbound user packets or matching DNS queries and
  relaying unrelated queries via underlying DNS servers; idle workers disarm timers (`nextWake ==
  0`), hidden daemon sessions suppress 500 ms pushes, GUI redraws/detail polling pause in
  background, `applyLoop` coalesces bursts with `UpdateStatus`, engines sort routes canonically and
  start in parallel, `tsengine` wires `NetMon.InjectEvent()` and caps logs, and trusted Wi-Fi
  gains `FLAG_INCLUDE_LOCATION_INFO`, `ACCESS_BACKGROUND_LOCATION` prompt, and the `TrustedStayOff`
  poke fix; shared screens use "this phone" phrasing.
- Android concurrent EasyTier + Tailscale connectivity & wake reliability: narrow VPN addresses to
  host prefixes (`/32` IPv4, `/128` IPv6) so Android keeps `table main` clean; add per-network
  source NAT (`internal/vpnmux/nat.go`) across IPv4, IPv6, and ICMPv4 errors; use non-blocking
  datagram writes (`MSG_DONTWAIT`); drop non-UDP/53 traffic to `100.100.100.53`; add cross-subnet
  EasyTier peer `/32` routes and omit unrouted EasyTier IPv6 addresses from Android DNS; preserve
  saved routes while waking, wait for a real non-relay EasyTier peer before signalling wake/DNS
  ready, and retry transient post-wake `NXDOMAIN`/`SERVFAIL`.
- Release packaging & documentation: added Android Beta APK (`easytier-mygo-<version>-android-arm64.apk`)
  build and signing job to `.github/workflows/release.yml`, updated `README.md` with Beta status for
  Android, Tailscale, and Same computer, and updated APK license/attribution notices.
- Settings: the Same computer page is labelled Beta, like Tailscale.
- Settings forms: below 600 px wide, a row's control moves under its label when the two do not
  fit side by side.
- MyGo v0.11.1 / EasyTier v2.6.4 / Tailscale 1.106.4 (checked 2026-12-06, unchanged; Tailscale moved
  from 1.106.3 to 1.106.4 on 2026-12-04: LocalAPI unchanged, fixtures re-captured, live checks
  passed, added to tested).

## 0.4.2 (2026-12-03)

- Same computer ([same-computer.md](same-computer.md)): when another computer running EasyTier
  MyGo is on two of this computer's networks, it is recognized as one computer, with no pairing.
  Each daemon has a computer ID and answers on port 25880 of its virtual addresses with a
  signature for the address asked and a tag only that network's members can make. The
  privileged helper asks its TUN networks' peers, probes each path every 10 s, and spreads this
  computer's new connections to either address over the working paths (its own adapter, a
  user-space TCP/IP stack and a connection re-opened over the chosen network; Linux and Windows;
  macOS shows only). A stopped network's address keeps working over the other path. New:
  Settings › Same computer, the peer list's "Same computer as on …", `path-changed` events,
  `easytier-mygo-ctl computers`; local API `computers`, `PeerInfo.Computer`,
  `Settings.NoBalance` and `NoBalanceComputers`. Verified on Linux in network namespaces
  ([platform-notes.md](platform-notes.md)); Windows unit-tested only.
- Windows: the pipe check also accepts a pipe owned by the Administrators group while the
  process itself runs as a full administrator (elevated, or with UAC off as on CI runners, where
  the default-owner check of 0.4.1 still refused the test pipe). Administrators can already
  control such a process, so no one new gets in; a limited token never accepts it. Unit-tested;
  the administrator case runs on CI.
- `helper uninstall --purge` ran on a real helper (WSL, [platform-notes.md](platform-notes.md)): it names
  the networks whose identity it would delete and goes on only with `yes` or `--yes`. Fixed:
  input from `/dev/null` counted as a terminal, so the purge asked instead of saying to use
  `--yes` (it still refused); on Linux the empty socket folder under `/run` is now removed too.
- Tailscale on macOS ([tailscale-upstream.md](tailscale-upstream.md)): "Keep the build tools" keeps
  Build here's Go toolchain, Tailscale's source and the build cache, so later builds download and
  compile only what changed (the toolchain is replaced when go.dev has a newer stable Go; switching
  the option off deletes them; the page shows their size). "Build new versions on this Mac" makes
  automatic installs compile the newest stable version here instead of downloading MyGo's build.
  This switch now decides: automatic updates no longer build here just because the newest
  installed version was built here. Local API: `Settings.KeepTailscaleBuild`,
  `CoreUpdatePolicy.Build`, `Response.BuildTools`; CLI: `ts-keep-tools`, `ts-auto-build`.
- MyGo v0.11.1 / EasyTier v2.6.4 / Tailscale 1.106.3 (checked 2026-12-03, unchanged).

## 0.4.1 (2026-12-03)

- Tailscale (Beta) settings: when Tailscale's own app is installed on this computer, a read-only
  row shows its version, whether it runs and whether its network device is up (`internal/systs`:
  the Windows service and its uninstall entry, the Linux package, binary and default socket, the
  macOS app, its network extension and Homebrew's tailscaled; nothing is run, started or changed).
  Releases older than the version in use state the limit of a downgrade. The detectors' parsing
  is unit-tested and the row renders in all languages; run on Windows 11 and WSL Debian, where no
  Tailscale of its own is installed, it correctly reports none (the helper's `MyGo Tailscale`
  adapter is not taken for it); the macOS detection is cross-compiled, not run.
- CI: the Windows pipe check accepts a pipe owned by the account's default owner (the
  Administrators group for an elevated process, as on CI runners); the daemon tests keep their
  state in a short directory so macOS's socket limit holds; the smoke test reads the state
  column after the ENGINE column added in 0.4.0. The user-mode smoke test passed on WSL.
- Tailscale on macOS (PLAN.md D1): Tailscale publishes no standalone tailscaled for macOS, so a
  core now comes from one of three places ([tailscale-upstream.md](tailscale-upstream.md)):
  MyGo's build (the workflow `tailscale-macos.yml` builds the pinned and newest stable version
  daily from Tailscale's tagged source, codesigns it and signs the package with the release key;
  Install downloads and verifies it), Build here (the same source compiled on the Mac by
  `internal/tsbuild` with a Go toolchain it downloads; everything is kept in one scratch
  directory and removed afterwards) and Homebrew's tailscaled copied in (the helper only through
  `easytier-mygo-svc helper add-tailscale` with an administrator). Automatic updates follow the
  source in use. Local API: `Request.Build`, `cores.add` for Tailscale; CLI: `ts-cores`,
  `ts-releases`, `ts-install`, `ts-build`, `ts-homebrew`, `ts-remove`. Verified: unit tests
  (signatures, unbuilt versions, sources, isolated environment); `tools/tsbuild` built 1.106.3 for
  both Mac architectures on WSL, and the packages, signed with a throwaway key, installed through
  the core manager as macOS would while another key was refused; Build here ran through a
  scratch Linux daemon's API (3 to 4.5 minutes, Go downloaded by the daemon, `tailscale version`
  1.106.3 with Tailscale's commit, no scratch directory left, nothing written outside the
  daemon's state); the macOS page renders with each source. Not run on a Mac yet, and the
  workflow has not run on GitHub yet.
- Add network with Tailscale when no Tailscale core is installed (M2.8): run in WSL against a
  scratch daemon with no core; Create downloaded 1.106.3, verified it and started the network at
  "Sign-in needed". Fixed: an empty name on the Tailscale tab asked for "a network name", which
  that tab does not have; it now asks for a name.
- Tests write their made-up Tailscale keys in two parts so secret scanners do not report them;
  GitHub's four reports about them were closed as used in tests.
- MyGo v0.11.1 / EasyTier v2.6.4 / Tailscale 1.106.3 (checked 2026-12-03, unchanged).

## 0.4.0 (2026-12-03)

- Settings: the engine pages are named EasyTier and Tailscale (Beta). Automatic core updates can
  run within a chosen hour (Install at, like the app's own) or at any time; when both engines and
  the app share an hour, EasyTier goes first, then Tailscale, and the app's automatic install
  waits until no core update runs or is due (`cores.updates` reports `running` and `next`;
  `easytier-mygo-ctl auto-update … [any|HOUR]`) ([architecture.md](architecture.md)). Schedule
  and hold unit-tested; rendered by the view tests; on a scratch WSL daemon the CLI set an hour,
  `cores.updates` reported the next check at it and nothing was downloaded outside it.
- Engine model: each network records its engine (`profiles.Profile.Engine`, EasyTier for
  existing networks), the worker drives it through `supervisor.Engine`, and the local API reports
  it (`NetworkStatus.Engine`). EasyTier networks behave as before.
- `internal/tailscaleadapter`: a LocalAPI client for tailscaled, verified against tailscaled
  1.104.7 ([tailscale-upstream.md](tailscale-upstream.md)); Tailscale's BSD notice in
  `resources/NOTICE`.
- Tailscale cores in the core manager: install a version from pkgs.tailscale.com, verified by its
  published SHA-256 and its distribution signature (root keys pinned in
  `third_party/tailscale.json`); Linux tarball, Windows MSI unpacked with `msiexec /a`; versions
  kept side by side for rollback. Verified with 1.104.7 on Windows (arm64 MSI) and Linux (arm64
  tarball). `tools/deps check` reports Tailscale.
- Tailscale networks (engine `tailscale`): a tailscaled of each network's own
  with its own state, socket or pipe and port, userspace mode without privileges, TUN mode in the
  helper only (one per computer, not beside Tailscale's own app); a small TOML document
  (`internal/tsdoc`) whose preferences the daemon enforces, with apply and rollback; health per
  backend state (signing in never restarts anything). The identity is protected
  (`internal/tsstate`): never encrypted with the TPM, backed up after sign-in and key changes and
  before core changes, restored from a backup instead of becoming a new node, moved (not copied)
  on a run-mode change. Networks run on a pinned or the newest Tailscale version; core requests
  per engine; `easytier-mygo-ctl tailscale …`. Windows uses unattended mode, without which
  tailscaled drops its preferences between requests. Verified on WSL Debian 13 and Windows 11
  (arm64), signed out.
- Tailscale sign-in and accounts: `tailscale.login` (a sign-in URL, or an auth key read from
  standard input; a pending URL is never replaced; forced re-authentication; waiting for an
  administrator's approval) and `tailscale.logout` (also cancels a pending sign-in, and deletes
  the identity backups). The URL and the key never enter a status, log or event; OAuth client
  secrets are refused. Each network's account (state, login, tailnet, node name, key expiry,
  control server) is in its status. A custom control server such as Headscale (`control_url`,
  HTTPS only) takes effect at the next sign-in. `easytier-mygo-ctl tailscale login | logout |
  accounts | hostname`. Verified on WSL Debian 13 signed in to the maintainer's tailnet;
  sanitized signed-in fixtures.
- Tailnets in MyGo DNS: a signed-in Tailscale network's nodes get `mygo.internal` names, its
  MagicDNS names and extra records are answered by MyGo DNS, its split DNS is forwarded (a
  userspace network through its own tailscaled, the TUN network straight to the servers,
  DNS-over-HTTPS included), never through `100.100.100.100`; user rules win, a suffix two
  tailnets claim is a conflict, nothing under `mygo.internal` can be taken. One tailnet may be
  picked for all other names (`tailnet_upstream`, off by default). Sign-in and sign-out update
  names at once. Verified with a signed-in userspace network on WSL.
- One exit node for the whole computer, across engines: the choice lives in `<state>/exit.json`,
  never in a document. Tailscale networks get it through the exit-node preference (TUN network
  only), EasyTier networks through the copy their core starts with (every other network starts
  without `exit_nodes`); only the chosen network may own exit routes. A 0.3.x setup where exactly
  one network routed through exit nodes keeps it; several leave the choice to the user with a
  notice. While a tailnet exit node carries the traffic, other names go through its DNS proxy.
  `exit.list` / `exit.set`, `easytier-mygo-ctl exit list | use | off`; the GUI's "Use as exit
  node" sets the choice. Verified on WSL with the signed-in userspace network (candidates listed,
  choosing one refused as proxy-only, clearing it); routing through an exit node not yet run.
- The GUI for Tailscale networks ([gui.md](gui.md)): Add network chooses EasyTier or Tailscale
  (downloading a tested Tailscale version when none is installed, then connecting and signing
  in); a sign-in dialog (device name, browser or auth key, the control-server warning, the link
  with Copy and Open); callouts for signing in, a custom control server and a key that expires
  soon; the Tailscale form and stopped summary; tailnet peers with direct, peer relay and DERP;
  Settings › Tailscale (accounts with Sign in and Sign out, versions) and Settings › Exit node
  (the computer's one exit node across networks). Rendered in all four languages and both themes
  by the view tests; not yet driven against a live daemon.
- Core updates per engine (PLAN.md D6): a channel (stable or pre-releases) and an unattended
  install, off by default, for EasyTier and for Tailscale. On, the daemon installs the channel's
  newest release once a day, confirms every network it restarts and rolls back when one fails
  (Tailscale: every moved network, identity included, and the new version removed); a rolled-back
  version is skipped until a newer one. Off, the GUI's daily check follows the channel and now
  tells about a newer Tailscale too. Settings › EasyTier core and Settings › Tailscale show the
  policy and the last automatic update; `cores.updates`, `easytier-mygo-ctl updates | auto-update`.
  Verified with a scratch daemon on WSL (Tailscale 1.104.7 → 1.106.3, EasyTier v2.7.1 from the
  pre-release channel); a real rollback too (M2.10, below).
- Tailscale follows its stable releases like MyGo and EasyTier: `tools/deps check` fails
  `-strict` on a newer one and `tools/deps update` pins it. Moved to 1.106.3 (tested: LocalAPI
  fixtures re-captured, adapter and install live tests on Linux and Windows, the signed-in test
  network moved to it).
- Phase 2 acceptance (M2.10) on WSL Debian 13 and Windows 11 arm64: two Tailscale networks
  signed in to two different tailnets beside two EasyTier networks, all connected; separate state,
  sockets or pipes and ports; DNS names per tailnet not mixed; killed tailscaled processes and a
  daemon restart keep the accounts; routes unchanged. A real failed update rolls back both
  engines (Tailscale with its identity). Fix: after a failed core update the previous version now
  starts at once even when the failed one had exited; before, the network stayed failed until a
  recovery restart, which also used up one of its attempts. In the helper on WSL: Tailscale in
  TUN mode, identities moved in and back out, one TUN per computer enforced, routing and DNS
  through a tailnet exit node, an EasyTier TUN network and its unattended update; uninstalling
  left nothing behind. TUN on Windows is still to run ([platform-notes.md](platform-notes.md)).
  `run-modes.md` no longer claims an `etm` prefix for EasyTier devices: the core names them
  unless the document sets `dev_name`.
- Let's Encrypt certificates through Tailscale (M3.1): a certificate job with `issuer`
  `tailscale` takes the node's own `<host>.<tailnet>.ts.net` certificate from the network's
  tailscaled (`tailscaleadapter.Client.CertPair`) and writes it with Let's Encrypt's chain; only
  Tailscale networks on Tailscale's control server, only the name their status offers
  (`tailscale.cert_domain`); renewal follows tailscaled, with bounded retries after failures;
  `cert job-set -issuer tailscale` prints the public-log notice ([certificates.md](certificates.md)).
  Run against Let's Encrypt on a WSL test node: issued in about half a minute by Let's Encrypt
  for the node's own name only, with a full chain that verifies and a key that matches; an
  unchanged check left the files alone, a forced one rewrote them and ran the command; another
  network's job and extra names were refused. The run found two faults, now fixed with regression
  tests: after a daemon restart a network still starting counted as a failure and waited an hour,
  and a requested check waited out that wait too. Now only automatic checks back off, and a
  stopped or starting network is not a failure.
- Certificates for Tailscale networks in the GUI (M3.2): the certificate dialog offers Issued by,
  Let's Encrypt (Tailscale) by default or this computer's authority; with Let's Encrypt it shows
  the name Tailscale gives and the public-log notice instead of names, addresses and lifetime.
  Add certificate works without an authority while a Tailscale network exists; each certificate
  shows its issuer and, after a failure, when it tries again. `tailscale accounts` shows whether
  HTTPS certificates are on ([gui.md](gui.md)).
- Headscale (M2.5, 2026-12-03): two test nodes signed in to Headscale 0.29.8 in a WSL container,
  one with an auth key, one through the sign-in URL; a Let's Encrypt certificate is refused there.
  Fixed: an auth key alone never signed a new node in; the sign-in now asks tailscaled to log in
  after handing it the key, as `tailscale up` does ([tailscale-upstream.md](tailscale-upstream.md)).
  `tailscale accounts` no longer says HTTPS certificates are off on a custom control server.
  Driven in the GUI too (create, control server, sign-in by browser and by auth key, sign-out);
  fixed there: the sign-in title right after Add network, "Signed in" before the account is
  known (now Finishing sign-in), key-expiry advice for a key that does not expire, and the
  control-server field now says loopback is allowed without HTTPS.
- Node list: a Sort menu (name, status, address, EasyTier latency) and, for Tailscale networks,
  Hide offline nodes; remembered across networks ([gui.md](gui.md)). Fixed: a click outside a
  dialog with a form (a certificate, Add network, DNS, sign-in) closed it and lost what was typed;
  only ×, Cancel and Escape close it now. A long tailnet name ran out of its tile, and a long
  header subtitle cut the network's name: text that does not fit now ends in "…". Rendered by the
  view tests; ordering unit-tested.
- Fixed on Windows: a Tailscale network moved between run modes came back signed out, because
  tailscaled hides a profile another account owns. Each start now hands the signed-in profile to
  the daemon's account, so the same node returns, and a network left signed out by 0.3.9 recovers
  on its next start ([run-modes.md](run-modes.md)). Unit-tested on state files; not yet run
  against an installed helper.
- Certificates in No privileges mode: Settings › Certificates shows the helper's authority and
  certificates read-only, saying they are not renewed in this mode; their authority can still be
  exported. The helper now renews only while its daemon is in use, not while it merely keeps
  running ([certificates.md](certificates.md)). Rendered by the view tests; renewal gating
  unit-tested.
- Underlay bypass across networks (M3.3): while an EasyTier exit node routes the computer, the
  other running networks' peers and direct connections keep the physical path, like the exit
  network's own ([configuration.md](configuration.md)). Unit-tested; not run (needs an EasyTier
  exit node).
- Route overlaps (M3.3): a running TUN network's ranges (its own, Tailscale's, subnets other nodes
  share) that overlap a local network or another running network are reported in its status
  (`NetworkStatus.Overlaps`), on the network page and by `easytier-mygo-ctl list`; nothing is
  refused or changed ([configuration.md](configuration.md)). Run on WSL with a scratch root
  daemon.
- Fixed: switching back to No privileges left Tailscale networks, identities included, in the
  helper when the user daemon still had the EasyTier networks an earlier move had left there;
  removing the helper with `--purge` would then have deleted those devices. They now always move
  ([run-modes.md](run-modes.md)). Regression test; not run with an installed helper.
- `helper uninstall --purge` names the networks whose Tailscale identity it would delete and asks
  for `yes` (or `--yes`; without a terminal it refuses otherwise) (M2.4,
  [run-modes.md](run-modes.md)). Unit-tested; not run against an installed helper.
- MyGo v0.11.1 / EasyTier v2.6.4 / Tailscale 1.106.3 (checked 2026-12-02; MyGo updated, its UI
  migration had no changes; checked again 2026-12-03, unchanged).

## 0.3.7 (2026-12-01)

- Windows: MyGo DNS no longer loses `.mygo.internal` and reverse zones when another NRPT rule (such
  as a leftover EasyTier MagicDNS rule for `.et.net`) sorts ahead of MyGo's key in
  `DnsPolicyConfig`. Each forward zone and `.` (Handle all DNS) now get their own NRPT rule key,
  reverse zones are chunked separately (at most 50 per key), and keys use the leading-zero prefix
  `{00000000-5b7f-4e2a-9c1d-e7a5…}` while still cleaning up legacy `{6d3c8e1a-5b7f-4e2a-9c1d-e7a5…}`
  keys. Verified on a Surface Laptop (Windows 11) beside a leftover EasyTier MagicDNS rule.
- MyGo v0.11.0 / EasyTier v2.6.4 (checked 2026-12-01).

## 0.3.6 (2026-12-01)

- Windows: MyGo DNS rules now take effect. The helper wrote its NRPT rule, but the DNS Client
  did not reread it (`ipconfig` does not reload NRPT), so names resolved only inside the app on
  some computers. The helper now refreshes machine policy after every change
  (`RefreshPolicyEx`).
- A network's label in MyGo DNS follows its name by default, so renaming a network moves its
  names. A label set in Settings › DNS or with `dns label` stays; clearing it follows the name
  again. Labels 0.3.5 stored from the name are cleared at start.
- Tests: the DNS listener picks random ports after the first try, since Windows reserves blocks
  of TCP ports.
- MyGo v0.10.0 / EasyTier v2.6.4 (checked 2026-12-01, unchanged).
## 0.3.5 (2026-11-30)

- MyGo DNS (`internal/dnsmanager`, [dns.md](dns.md)): one resolver for every running network.
  Each computer gets `<host>.<network>.mygo.internal` (a per-network label, unique and kept
  across renames), plus reverse records for the virtual addresses. Networks whose document turns
  `accept_dns` on keep their `<host>.et.net` names, answered record by record, while other
  `et.net` names (`www.et.net`) are still forwarded upstream. A name that two nodes claim is not
  answered and shows as a conflict. A legacy name stays bound to its network. Aliases, forwarding
  rules, custom upstream servers and "Handle all DNS" are optional. Forwarded answers are cached,
  servers are asked in turn with a 300 ms stagger, and rebinding answers are dropped.
- System DNS routing in the privileged helper only: systemd-resolved through a dummy interface
  `etmdns` (Linux), NRPT rules (Windows), `/etc/resolver` files (macOS). It is applied while a
  network runs and removed when the daemon stops, at the next start after a crash, by the Linux
  unit's `ExecStopPost=… dns-cleanup`, and on `helper uninstall`.
- While MyGo DNS takes over, cores start with `accept_dns = false` from a projected copy
  (`supervisor.Config.Project`, `<state>/run/<id>/core.toml`). The user's document is unchanged.
  Turning MyGo DNS on or off restarts the affected networks once. Certificates add the MyGo name
  and keep the legacy one.
- Local API (still version 2): `dns.status`, `dns.set`, `dns.query`, `dns.bind` and `dns.label`
  (write tier); `NetworkStatus.DNSZone`, `PeerInfo.DNSName` and `PeerInfo.IPv6`;
  `easytier-mygo-ctl dns …`. The adapter reads a route's virtual IPv6 (`ipv6_addr`) and now
  decodes `interface_ipv6s`.
- GUI: Settings › DNS (state, switches, networks and their names with Rename, conflicts,
  servers and rules, Look up); peer rows copy the MyGo name (`en`, `zh-Hans`, `zh-Hant`, `ja`).
- Phase 0 of the multi-engine plan: upstream research (EasyTier `accept_dns`, Tailscale
  multi-instance, LocalAPI, releases, OS split DNS) recorded in `PLAN.md`.
- Verified: on an Intel NUC with Debian 13 and systemd-resolved, with a real TUN network; on
  Windows 11 ARM64 with the NRPT adapter ([platform-notes.md](platform-notes.md)).
- MyGo v0.10.0 / EasyTier v2.6.4 (checked 2026-11-30, unchanged); UPX v5.3.1.
## 0.3.4 (2026-11-28)

- Fix Linux exit-node route parsing (`internal/exitroute`): `parseNetlinkRoute` now passes `Header.Type = unix.RTM_NEWROUTE` to `syscall.ParseNetlinkRouteAttr`, preventing `EINVAL` from silently dropping all dumped IPv4/IPv6 routes and keeping exit-node split/bypass routes from being installed on Linux. Added a netlink message regression test (`TestParseNetlinkRoute`) and tightened `TestDefaultBackendListSmoke` to require at least one IPv4 route on Linux.
- MyGo v0.10.0 / EasyTier v2.6.4 (checked 2026-11-28, unchanged); UPX v5.3.1.

## 0.3.3 (2026-11-28)

- Exit-node OS route management (`internal/exitroute`): when `exit_nodes` is configured on a TUN
  network and auto-route is enabled (default on, toggleable per network), the privileged helper
  manages split default routes (`0.0.0.0/1` and `128.0.0.0/1`) through the virtual device and
  `/32` physical-gateway bypass routes for underlay peers, keeping the existing `0.0.0.0/0` route
  and peer `proxy_cidrs` intact. Includes an 8 s fail-open offline grace period, single-network
  exit-route ownership (`daemonExitLease`), and startup orphan route cleanup via persisted
  `exitroute.json`, with pure-Go backends for Windows (`iphlpapi.dll`), Linux (`NETLINK_ROUTE`),
  and macOS (`netstat`/`route`).
- Config validation, local API & CLI: `configdoc.ParseExitNodes` rejects `/prefix` CIDR notation
  and non-IP entries in `exit_nodes`; `profiles.Store.SetExitAutoRoute` persists the per-network
  opt-out (`ExitAutoRouteOff`); `localapi` adds `ExitNodeStatus`, `ExitTestResult`,
  `PeerInfo.ExitNode`, `network.exit-auto-route`, and `network.exit-test` (plus
  `easytier-mygo-ctl exit-auto-route` and `exit-test`).
- GUI & translations: added exit-node status callouts (`active` with **Test** and **Edit**, plus
  diagnostic banners for `peer-offline`, `no-tun`, `mini`, `no-route`, `conflict`, and
  `route-failed`), IPv6-bypass and acting-as-exit notes, peer badges (**Exit node** / **Acting as
  exit**) and right-click **Use as exit node** / **Stop using as exit node**, disconnected
  exit-node summary, sidebar `Exit` tag, and editor auto-route switch with inline validation (`en`,
  `zh-Hans`, `zh-Hant`, `ja`).
- MyGo v0.10.0 / EasyTier v2.6.4 (checked 2026-11-28, unchanged); UPX v5.3.1.

## 0.3.2 (2026-11-28)

- Windows run-mode switching (#4): replaced the hidden PowerShell `Start-Process` elevation path
  with direct Win32 `ShellExecuteExW` (`runas`) attached to the GUI window so the UAC prompt opens
  in the foreground, cancellation is detected via `ERROR_CANCELLED` on every system language,
  non-zero helper exit codes are never swallowed, and elevation respects a timeout instead of
  spinning indefinitely.
- User daemon shutdown & switch coordination: `userDaemon.stop` now sends `RequestShutdown` over
  the local socket (fixing Windows, where `--parent-pid` does not use a lifeline pipe) with a
  process-kill fallback; `connectLoop` pauses while a mode switch is in progress and reconnects
  immediately once done.
- Windows privileged helper installation & startup: `switchMode` installs/repairs the helper when
  it is installed but stopped (`!Active`) and waits for `ctl.sock` to answer; `helper.Install`
  handles `StopPending`, restores service configuration on reinstall, waits for the service socket
  to become ready, hides console flashes on `icacls`/`version`, and writes service logs to
  `%ProgramData%\EasyTier MyGo\state\helper.log`.
- Settings › Run mode now displays switch/helper errors inline inside the sheet instead of letting
  them hide behind the sheet scrim.
- MyGo v0.10.0 / EasyTier v2.6.4 (checked 2026-11-28, unchanged); UPX v5.3.1.

## 0.3.1 (2026-11-27)

- Bundled EasyTier core returned to the latest stable release `v2.6.4` after `v2.7.1` regressed
  WinTun device creation on Windows; `v2.7.0` and `v2.7.1` adapter fixtures remain covered in tests.
- Core log (`core.log`): full cores now run with `--console-log-level error`, `coreLog` drops
  non-`ERROR` records (such as `INFO` connection noise) and caps `core.log` strictly at 10 MiB in
  place without `.1` backups, automatically shrinking oversized existing logs on start.
- Windows privileged helper self-update (`SelfUpdate`) now stops running cores before exiting to
  restart (with a 2 s settle delay) instead of killing them via Job Object close right before the
  restarted helper launches new cores.
- GUI: reconnecting to a daemon session now replaces prior events and traffic points instead of
  duplicating them across helper restarts.
- MyGo v0.10.0 / EasyTier v2.6.4 (updated from v2.7.1, checked 2026-11-27); UPX v5.3.1.

## 0.3.0 (2026-11-27)

- HTTPS certificates for MagicDNS names ([certificates.md](certificates.md)): the daemon runs a
  private certificate authority (generate ECDSA P-256 or RSA, or import one; export the
  certificate, or it with its private key) and keeps server certificates current for a network's
  MagicDNS name, hostname and virtual IP plus names of your own (wildcards and IPs in the SAN,
  90 days by default, at most 397). Files (`cert.pem`, `fullchain.pem`, `key.pem`) are written
  atomically to a folder you choose; certificates renew at start, every 6 hours and when a
  network's name or address or the CA changes; a command after renewal (for example
  `caddy reload`) runs with a timeout only when a new certificate was written, and its failure
  never undoes the certificate.
- Settings › Certificates in the app, and `easytier-mygo-ctl cert …` from a terminal. Trusting the
  CA on this computer is a command to run as administrator (`cert trust install` runs it when
  elevated); the app never asks for administrator rights for it and the daemon never changes the
  system trust store.
- In the privileged helper a certificate's own folder or command needs an administrator's approval
  (`easytier-mygo-svc helper approve-cert`; the app asks once when saving), checked again before
  every write or command; the command runs as administrator.
- Local API: `cert.*` requests (write tier) within protocol version 2.
- MyGo v0.10.0 / EasyTier v2.7.1 (checked 2026-11-27, unchanged).
## 0.2.5 (2026-11-21)

- Bundled EasyTier core updated from v2.6.4 to v2.7.1 (upstream still marks 2.7.1 as pre-release
  on GitHub); adapter fixtures re-captured on v2.7.1 (v2.6.4 and v2.7.0 fixtures kept) and v2.7.1
  labeled tested.
- `tools/deps check` reports `ahead of latest` instead of failing `-strict` when the bundled
  EasyTier version is newer than GitHub's latest non-prerelease tag.
- MyGo v0.10.0 (updated from v0.7.1) / EasyTier v2.7.1 (updated from v2.6.4, checked 2026-11-21);
  Go module dependencies updated.

## 0.2.4 (2026-10-28)

- EasyTier 2.7.0 readiness (the bundled core stays v2.6.4; 2.7.0 is a pre-release): the form
  reads and writes the 2.7 VPN portal (named clients), `tcp_stun_servers`, `socket_mark` and
  Prefer existing relays (offered on 2.7 cores); the editor names settings the network's core
  version refuses or ignores. v2.7.0 is now labeled tested.
- Fix: applying a saved document checked it with the fallback core instead of the selected one,
  so a 2.7 document could be refused (or a 2.6 one accepted) by the wrong version.
- EasyTier mini, optional and never bundled: Settings › EasyTier core › EasyTier mini downloads
  it (with the same release's `easytier-cli`, both verified). "Make a mini copy" in a network's
  editor adds "<name> (mini)" without what mini ignores, keeping the original as its backup;
  mini copies run on the newest mini, one at a time, and their editor marks what mini does not
  run. `easytier-mygo-ctl` gains `mini-releases`, `install-mini` and `mini-copy`.
- MyGo v0.7.1 / EasyTier v2.6.4 (checked 2026-10-28, unchanged).

## 0.2.3 (2026-10-28)

- macOS: opening at login now starts in the tray. A login item gets no command-line argument,
  and the GUI asked whether it was opened at login before macOS could say so, so the window
  always opened.
- App updates can install themselves: About & updates › Install updates automatically — off
  (default), when idle (15 minutes without keyboard or mouse), or daily within a chosen hour.
  An update installed while the window was closed relaunches into the tray.
- MyGo v0.7.1 (updated from v0.6.4) / EasyTier v2.6.4 (checked 2026-10-28, unchanged); UPX
  v5.3.0 for packaging.

## 0.2.2 (2026-10-25)

- First-run tour: the computers are drawn from one fixed viewpoint looking from the
  front left above, without perspective, larger, the system's logo lying square on the top (the
  Apple logo a little larger), and a softer shadow. The Windows Dev Kit and the Mac mini lose
  their ports; the Linux mini PC keeps its grooves, now on the faces in view. Labels under the
  computer and the virtual-device tag moved to make room.
- MyGo v0.6.4 / EasyTier v2.6.4 (checked 2026-10-25, unchanged).

## 0.2.1 (2026-10-25)

- First run: a tour of six steps replaces the welcome page — the virtual device, the three run
  modes side by side, startup and sign-in, staying online, then the choice. Each step has an
  animated illustration: this computer in perspective as a Windows Dev Kit, a Mac mini or a mini
  PC, with its system's logo on top. Skip starts in No privileges; Settings › Run mode › Watch
  tour shows it again. Open at login and the language can be set in the tour.
- MyGo v0.6.4 (updated from v0.6.3; Go 1.27.3) / EasyTier v2.6.4 (checked 2026-10-25, unchanged).

## 0.2.0 (2026-10-24)

- A new interface puts the sidebar on the window's material (Mica on Windows 11,
  the sidebar material on macOS) and the content is one floating pane whose header is the
  window's title bar. The 0.1.7 title strip is gone; Windows' window buttons are drawn in the
  header, macOS' traffic lights sit over the sidebar, Linux keeps the desktop's buttons.
- Sidebar: networks with a tile and a status dot, Activity, a light/dark toggle, Settings and the
  run mode at the foot; it folds to a rail of icons.
- Network pane: Edit and Connect/Disconnect in the header; a disconnected network shows its
  configuration (never its secret); without current data only "No current data" shows. Problems
  with the background service are cards under the header.
- Editor and Add network: fields as rows with one sentence each, Form | TOML and Save / Save and
  apply in the header, Delete network last. Logs became Activity, grouped by day.
- Settings is a sheet over the window with search, regrouped: Preferences › General; This
  computer › Run mode, EasyTier core; EasyTier MyGo › About & updates (Advanced moved into its
  Diagnostics).
- First run: the run modes are tiles to choose from, with one Continue button.
- MyGo v0.6.3 (updated from v0.6.2) / EasyTier v2.6.4 (checked 2026-10-24, unchanged).

## 0.1.7 (2026-10-22)

- The window's title bar is part of the interface: a slim strip across the top with the app chip
  replaces the system title bar, and the system's window buttons sit in it (traffic lights on
  macOS; caption buttons with Snap Layouts on Windows). The strip drags the window, a double-click
  maximizes it, and it hides in full screen.
- Tray: the icon's colors follow a dark or light menu bar or taskbar.
- Linux: the `.deb` and `install.sh` no longer need WebKitGTK (MyGo's `linux.webview`).
- MyGo v0.6.2 (updated from v0.5.5) / EasyTier v2.6.4 (checked, unchanged).

## 0.1.6 (2026-10-17)

- macOS: reinstalling the privileged helper (the "Update helper" banner) could leave it not
  running: `launchctl bootout` returns before the old job is gone, and the following `bootstrap`
  failed. The install now waits for the old job and retries; a helper that is installed but not
  running shows a banner with "Start helper".
- macOS: the helper updates itself by code signature (the new executables must satisfy the
  installed copies' designated requirement), so updates after this one need no administrator
  approval. Updating a 0.1.5 or earlier helper asks once more.
- Network page: without current data from the background service the status reads Unknown and
  the traffic, tiles and peers are hidden, instead of the last reported "Connected".
- MyGo v0.5.5 / EasyTier v2.6.4 (checked, unchanged).

## 0.1.5 (2026-10-17)

- macOS: the app is signed with the maintainer's Apple Development certificate (Team ID
  `982C6JDNCS`) instead of ad hoc, so macOS keeps its privacy grants across updates. The first
  update from an earlier version asks for them once more. The app is still not notarized: remove
  the quarantine of a downloaded copy once ([platform-notes.md](platform-notes.md)).
- macOS: updating the privileged helper asks for administrator approval, because the code
  signature changes the files its bundle manifest covers.
- MyGo v0.5.5 / EasyTier v2.6.4 (checked, unchanged).

## 0.1.4 (2026-10-16)

- Peer list: machine-style hostnames are shown as friendly names (`macbook-pro` → MacBook Pro,
  `Intel-NUC8i5BEH` → Intel NUC8i5BEH); the raw hostname is the row's tooltip.
- Peer list: the avatar shows the vendor's logo when the hostname names a known maker, product
  line, operating system or provider (Apple, Intel, Linksys, Windows, …); 63 bundled logos, sources
  in `internal/gui/assets/logos/SOURCES.md`.
- Peer list: right-click a peer to copy its IP address, MagicDNS name (when `accept_dns` is on) or
  hostname; a copy button beside the address appears on hover.
- Security: the privileged helper's signed self-update checked the bundle in the user-writable
  app folder and then read every file there again to copy it, so a program running as the same
  user could swap in its own binary between the two reads and have it installed and run as
  root/SYSTEM. The helper now reads each file once and installs exactly the bytes it verified
  (Windows, macOS, Linux).
- MyGo v0.5.5 / EasyTier v2.6.4 (checked, unchanged).

## 0.1.3 (2026-10-16)

- macOS: closing the window into the tray also hides the Dock icon; a switch in Settings → General
  turns this off. Minimizing keeps the Dock icon.
- The network form shows the instance ID: an empty or missing one is replaced by a fresh UUID,
  and a button generates a new one. New networks get one when created.
- MyGo v0.5.5 / EasyTier v2.6.4 (checked, unchanged).

## 0.1.2 (2026-10-16)

- The app updates itself from GitHub: a daily check (can be turned off) and "Check for updates" in
  Settings → About; updates are signed (`MYGO_UPDATER_PRIVATE_KEY`) and installed in place on
  request. Packages from a package manager keep updating through it.
- Windows: the privileged helper refused every network with a virtual device ("needs the
  privileged helper") because it took itself for unprivileged; it now checks its token. Adding a
  custom core to the helper had the same fault.
- Error messages at the bottom of the window were invisible (text color left unset); they are
  white on red now.
- An `instance_id` that is not a UUID is named before the core refuses it without a reason.
- New bundle signing key (`internal/bundlesig/release.pub`): helpers of 0.1.0 and 0.1.1 know only
  the old one, so updating them to 0.1.2 asks for administrator approval once.
- MyGo v0.5.5 / EasyTier v2.6.4 (checked, unchanged).

## 0.1.1 (2026-10-16)

- Windows: installing the privileged helper from the GUI failed when the app was installed under
  a path with a space (the default `…\Programs\EasyTier MyGo`): the administrator command split
  the bundle path. Arguments are now quoted for the Windows command line.
- The welcome page shows why a run-mode choice failed instead of staying silent.
- MyGo v0.5.5 / EasyTier v2.6.4 (checked, unchanged).

## 0.1.0 — First release of the rework (2026-10-16)

- Reset baseline: inherited tests, measurement scripts, acceptance documents and the ACL editor
  engine removed; documentation rewritten.
- Identifier `com.yuanzhe.easytiermygo`, module `github.com/YuanZhe-99/Easytier-MyGo`.
- MyGo v0.5.5 / EasyTier v2.6.4 (checked 2026-10-16).
- EasyTier release binaries are unpacked from UPX when fetched (about 250 ms → 3 ms of CPU per CLI
  call).
- New runtime: network store, per-network supervisor with apply rollback, local API v2 with
  sessions, run modes (no privileges / Follow GUI / background) and the Linux privileged helper.
- Health grace period after a deliberate start lowered from 45 s to 15 s.
- New GUI: dashboard with a live traffic chart, nodes with connection details, form and TOML
  editing, run modes, core manager, tray, four languages, light and dark themes.
- Packages: Linux tar.gz and `.deb`, Windows installer and portable zip (x64, ARM64), macOS disk
  image; signed bundles let the privileged helper update itself without a prompt.
- macOS and Windows backends: implemented, CI smoke tests with `no_tun` networks; verified on real
  machines (macOS 27 on Apple M1, including the helper with TUN; Windows 11 ARM64, user daemon and
  helper with `no_tun`).
- Not yet included: structured ACL editor, TCP/DNS probes, persistent traffic history, monitoring
  an external core.
- Core manager: choose the bundled core, download official releases (pre-releases on request) or
  add a custom build; upx 5.2.1 bundled; the adapter reads both v2.6 and v2.7 output.
