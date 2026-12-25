# Android

The Android client (currently **Beta**, ARM64, Android 10 and newer) runs inside **a single application process**: the Material Design 3 UI, the MyGo daemon, EasyTier (`libeasytier_ffi.so`), Tailscale (`tsnet`), and the **App Network Assistant** (`internal/appbridge`) share one process in **Fusion mode** — operating either behind one Android `VpnService` (`tun0`) or in **No-system-VPN coexistence mode** alongside third-party VPN apps such as Clash ([app-assistant.md](app-assistant.md)). You can connect **any number of EasyTier and Tailscale networks simultaneously** — even networks with overlapping subnets or multiple tailnets — with user-ordered network priority when IP addresses collide.

## Shape

| Layer | Package | Role |
|---|---|---|
| **Mobile Host** | `internal/phonehost` | Boots the in-process daemon once, bridges it to `VpnService` via `netmux`, and enforces phone policies (Trusted Wi-Fi, Wi-Fi only, per-app VPN, on-demand standby). |
| **Daemon** | `internal/daemon` (`HostAndroid`) | Shares the desktop daemon's profiles, lossless config store, health engine, bounded recovery, MyGo DNS, and local API (`files/run/ctl.sock`, mode `0600` inside a `0700` folder, accessible only to the app's own UID). No separate helper service or child processes. |
| **EasyTier Engine** | `internal/etffi`, `supervisor.NewEasyTierLib` | Loads `libeasytier_ffi.so` (LGPL-3.0) via `dlopen` and runs one named instance (`mygo-<id>`) per connected EasyTier network. |
| **Tailscale Engine** | `internal/tsengine` | Embeds Tailscale's Go engine (`tsnet`, BSD-3-Clause) directly into the Android build, connected to `netmux` over a zero-syscall in-memory tunnel (`MemTun`). |
| **Android VPN & IPC Bridge** | `internal/androidvpn` | MyGo Kotlin native module managing `VpnService`, `BridgeService` (Binder `Os.socketpair` + multi-cert SHA-256 allowlist), `MyGoIdentityProvider` (`4x4` `NodeID` consensus), foreground notification, Quick Settings tile, VPN consent, boot/update receivers, and connectivity callbacks. |
| **App Network Assistant** | `internal/appbridge` | Serves `mygo-netbridge/v1` over Binder `Os.socketpair` FDs to supported MyGo apps, managing service registrations, standby wake leases, SOCKS5 TCP/UDP streams, and inbound virtual port forwarding. |
| **Fusion Dispatcher** | `internal/netmux` | Owns Android `tun0` (Mode A) or attaches an in-memory gVisor `UserspaceStack` + `Proxy` (Mode B non-VPN coexistence), routes packets lock-free across all connected networks with stateless RFC 1624 NAT, manages N-network standby/wake, and relays `100.100.100.53` to MyGo DNS. |

Running everything in one process avoids Android 12+ phantom-process termination of child executables and minimizes CPU wakeups on battery power.

## Engines

Both engines implement `supervisor.Engine` behind the supervisor worker's in-process `runner`, preserving identical health verdicts, 30-second apply confirmation, rollback, and bounded recovery as on desktop. Because engines are bundled inside the APK, desktop core download managers do not apply on Android; **Settings › About** displays the bundled EasyTier version alongside the embedded `tsnet` version and its [LocalAPI v0](tailscale-upstream.md#localapi-contract) reference (`1.106.6`).

- **EasyTier (`libeasytier_ffi.so`)**: On Connect and Apply, configurations are validated by both MyGo's checks and EasyTier's native `parse_config` (`supervisor.LibPreflight`), then launched via `run_network_instance` (projecting `flags.disable_relay_data = true` and `flags.relay_network_whitelist = ""` by default unless `disable_relay_data = false` is explicitly set). Telemetry and peer tables come from `collect_network_infos`. Once the instance reports `my_node_info`, a non-blocking `AF_UNIX` datagram socketpair is attached via `set_tun_fd` ([easytier-upstream.md](easytier-upstream.md)), routing the network's virtual subnet, cross-subnet `/32` peers, and `proxy_cidrs`. Disconnecting calls `retain_network_instance` without disturbing other active EasyTier instances.
- **Tailscale (`tsnet` + `MemTun`)**: Each connected Tailscale network runs its own `tsnet.Server` backed by `<state>/identities/<id>/tailscaled.state`, talking to the adapter in-process via `LocalClient()` so browser sign-in, auth keys, MyGo DNS, identity backups, and exit nodes work identically to desktop. Packet I/O passes directly through `tsengine.MemTun` without extra kernel socket copies. Because Android restricts unprivileged `NETLINK_ROUTE` sockets on physical phones (`netlinkrib: permission denied`), the Android build links `tailscale.com/feature/androidbin` to discover outbound interfaces safely without netlink. Log uploads are disabled (`TS_NO_LOGS_NO_SUPPORT=true`), and the default hostname comes from the phone's device name.

## VPN

`internal/netmux` supports two Android dataplanes — system-wide **Mode A (`android_vpn`)** over a clean Layer-3 Android `tun0` interface, and **Mode B (`android_userspace`)** for coexisting with third-party VPN apps without claiming `VpnService`:

- **Stable virtual addresses**: Assigns fixed host addresses (`100.100.100.2/32` and `fd4d:7947:6f00::1/128`) so `tun0` never needs rebuilding when individual networks connect, disconnect, or renew DHCP leases, and never pollutes Android's main routing table with broad `/10` connected prefixes. `netmux` translates between the fixed `tun0` source IPs and each network's virtual IP using lock-free stateless RFC 1624 checksum-neutral NAT, writing to EasyTier `FDLink` sockets with `MSG_DONTWAIT` so a stalled link never blocks other networks or DNS. A lightweight local `UserspaceStack` tap alongside `tun0` lets EasyTier MyGo's own excluded process answer and dial TCP port `25880` (`samehost` `Node ID` and service recognition).
- **Multi-network routing**: Installs Tier-1 `/32` and `/128` peer host routes (merging identical subnets cleanly across networks) plus Tier-2 CIDR routes for Tailscale (`100.64.0.0/10`, `fd7a:115c:a1e0::/48`, accepted subnets), EasyTier subnets and `proxy_cidrs`, and `0.0.0.0/0` + `::/0` when an exit node is active, ordered by `Settings.NetworkPriority`.
- **DNS and MTU**: Sets VPN DNS to `100.100.100.53` with active search domains (dropping non-UDP/53 traffic to `100.100.100.53`) and MTU `1280`.
- **Application and address-family scope**: Excludes EasyTier MyGo's own UID (`addDisallowedApplication`) so engine underlay sockets always use physical Wi-Fi/cellular directly without `protect()`, keeps official sibling MyGo packages (`com.yuanzhe.*`) routed by default unless explicitly excluded (reporting accurate `CallerRouted` over `mygo-netbridge/v1`), applies the user's per-app exclusion/inclusion list, and calls `allowFamily` for both IPv4 and IPv6 so unrouted IPv6 traffic continues using the underlying carrier network rather than being blackholed.

Interface updates establish the new `tun0` descriptor before closing the old one and coalesce bursts within a 150 ms debounce window (`host.applyLoop`), updating only notification text (`VPN.UpdateStatus`) whenever routes are unchanged.

### No-system-VPN coexistence mode (Mode B)

Android allows only one active `VpnService` per user profile. When another VPN app (such as Clash or Sing-box) takes over Android's VPN slot and triggers `MyGoVpnService.onRevoke()` while **App Network Assistant** is enabled — or when you explicitly enable **No-system-VPN coexistence mode** (`Settings.AndroidUserspaceHub`) in **Settings › App Network Assistant** — EasyTier MyGo transitions cleanly into `android_userspace` without disconnecting `libeasytier_ffi.so` or `tsnet`:

- `internal/netmux` attaches an in-memory gVisor IPv4/IPv6 TCP/UDP endpoint (`netmux.UserspaceStack`) and `netmux.Proxy` directly to `netmux.Mux` at `100.100.100.2` / `fd4d:7947:6f00::1`.
- Supported MyGo apps bind `com.yuanzhe.easytiermygo.BridgeService` (verified via `Binder.getCallingUid()` + `PackageManager.GET_SIGNING_CERTIFICATES` SHA-256 allowlist), receive dedicated `Os.socketpair(AF_UNIX, SOCK_STREAM)` descriptors with zero `127.0.0.1` ports exposed on the phone, dial outbound TCP (`CONNECT`) and UDP (`UDP ASSOCIATE` using length-prefixed RFC 1928 frames in-band), and accept inbound virtual connections to registered local services (`bridge.service.register` → `listen.accept`; see [app-assistant.md](app-assistant.md)).

## DNS

MyGo DNS ([dns.md](dns.md)) listens on an app-internal loopback port while `netmux` relays UDP queries sent to `100.100.100.53`. When all connected networks enter on-demand standby and the local MyGo DNS server stops:
- `netmux.Mux` keeps sleeping networks' DNS zones registered on `tun0`.
- Standard queries matching `mygo.internal` or a sleeping network's domain automatically wake only that target network and wait briefly for mesh peer routes to settle.
- Unrelated public internet queries forward directly to the phone's active Wi-Fi/cellular DNS servers without waking sleeping engines.
- If the local MyGo DNS listener still cannot resume during wake or teardown, `netmux` returns `SERVFAIL` locally for `mygo.internal` and any matched network zone so private hostnames never leak to carrier DNS.

## Lifecycle

- **Zero-idle background execution**: When the app enters the background (`Activity.onStop` → `App.SetVisible(false)` and `Request.Hidden`), UI frame updates, detail polling, and periodic 500 ms daemon session pushes pause completely. Stopped and standby supervisor workers disarm their timers (`nextWake == 0`), connectivity callbacks are deduplicated, and `tsnet.log` is capped at 256 KB.
- **Flow-aware on-demand standby & sibling app wake leases**: Because mobile devices primarily initiate connections rather than acting as 24/7 relay servers, EasyTier defaults to `disable_relay_data = true` (toggleable directly on each network screen). `host.idleLoop` tracks genuine phone-initiated traffic (`flowTracker`: outbound TCP SYNs, non-chatter UDP data, ICMP echo requests, and matching replies — ignoring background discovery chatter, TCP teardowns, and unsolicited remote probes). After inactivity (`Policy.IdleMinutes`, default 5 min; shortened to 30 s when the screen turns off, or immediate on Android Doze; bypassed when using/offering an exit node, when **Keep always awake** is enabled, or while a connected sibling MyGo app holds an active `bridge.lease.acquire` standby wake lease), idle networks enter `standby` (`StateStandby`): native EasyTier and `tsnet` instances stop so radio keepalives drop to zero, while `tun0` retains their routes and DNS suffixes. Binding `BridgeService` (`BIND_AUTO_CREATE`) boots headless Go via `HostImpl.startHeadless` and exempts EasyTier MyGo from Android 12+ cached-app freezing while bound; if the sibling app closes or crashes, socket EOF / Binder death releases its wake lease immediately. The first outbound packet or matching DNS query queues cleanly and wakes only the needed network in milliseconds without rebuilding `tun0`.
- **VPN consent**: First-time connection requests Android VPN authorization (`VpnService.prepare`). Background launches (Quick Settings tile, boot receiver, Always-on VPN) reuse existing consent or post a prompt asking the user to open the app if another VPN revoked permission (`await_consent`).
- **Foreground notification**: Runs as a `systemExempted` foreground service with a **Disconnect** action. **Settings › App › VPN status notification** can hide the ongoing notification (`hide_status_notification`), while swiping it away when enabled triggers automatic restoration (`ACTION_RESTORE_NOTIFICATION`); **Show network names** controls whether network names appear in the notification and Quick Settings tile.
- **Quick Settings tile & Always-on VPN**: Tapping the tile disconnects all active networks or reconnects the set last turned off by the tile. When Android's **Always-on VPN** is enabled, disconnecting keeps `tun0` open as an empty zero-route shell (`100.100.100.53/32` only) so Android does not force-restart the VPN against user intent.
- **Boot, app update, and process-loss recovery**: A non-exported receiver handles `BOOT_COMPLETED` and `MY_PACKAGE_REPLACED` after device unlock, and an in-process sticky `VpnSessionService` guards against Android 16 unbind races on unexpected process death — restoring the VPN only when saved user intent, link policy, and VPN consent all permit it (never overriding an unfinished manual stop).
- **Link transitions and phone policies (`<state>/phone.json`)**: Connectivity changes notify `tsengine` immediately and reconcile link policy after a 750 ms settling window:
  - **Trusted Wi-Fi**: Automatically disconnects networks when joining user-listed Wi-Fi SSIDs (or puts them into zero-route dormant standby when **Always-on VPN** is active) and reconnects/wakes them upon leaving (unless **Reconnect when leaving** is turned off). Reading Wi-Fi SSIDs requires Android Location permission (`ACCESS_BACKGROUND_LOCATION` on Android 10+ for background checks); Always-on VPN **Lockdown mode** is incompatible with Trusted Wi-Fi pause and is flagged in the UI.
  - **Wi-Fi only**: Pauses selected networks automatically on cellular data and resumes them on Wi-Fi.
  - **Apps using the VPN**: Supports excluding selected apps (`outside`) or restricting the VPN to an explicit allowlist (`inside`), resolving visible package UIDs and always excluding EasyTier MyGo itself.

## Not on Android

Desktop privilege modes and helper services, dynamic core downloads (engines ship inside the APK), EasyTier mini, local CA / Let's Encrypt certificate jobs, Same computer multi-path connection spreading (unified `4x4` `Node ID` and port-25880 peer/service recognition are supported on Android), desktop system tray, and in-app self-updater (updates install via APK / app stores).

## Build

```bash
go tool mygo build -platform android/arm64 .   # produces build/android/*.apk and *.aab
```

- **Native EasyTier FFI library**: Compile `libeasytier_ffi.so` from the EasyTier release pinned in `third_party/easytier.json` (`v2.7.2`, crate `easytier-contrib/easytier-ffi`) via `cargo build -p easytier-ffi --release --target aarch64-linux-android`, strip symbols, and place it at `internal/androidvpn/kotlin/src/main/jniLibs/arm64-v8a/libeasytier_ffi.so` (untracked build input).
- **Toolbar & SDK requirements**: Go 1.27.5+, JDK 17, Android SDK, and Android NDK. If a persistent Gradle daemon on Windows caches an outdated manifest path across MyGo upgrades, set `GRADLE_OPTS="-Dorg.gradle.daemon=false -Dorg.gradle.configuration-cache=false"`.
- **On-device engine tests**: Cross-compile `internal/tsengine` tests with `GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK-clang> go test -c ./internal/tsengine` and run on an emulator or device with writable `TMPDIR`; run `TestStartWithoutNetlink` standalone (`-test.run TestStartWithoutNetlink`) because it installs a process-wide seccomp filter blocking netlink.
- **Release signing**: Configured via `mygo.json` (`android.keystore`, `keyAlias`) and `MYGO_ANDROID_KEYSTORE_PASSWORD` / `MYGO_ANDROID_KEY_PASSWORD` (supplied in CI via `EASYTIER_MYGO_ANDROID_*` GitHub Secrets; never commit signing keys to the repository).
