# Android

The Android app (currently in **Beta**, arm64, Android 10 and later) is one process: the GUI,
the daemon, EasyTier and Tailscale run inside it, under one Android VPN in **Fusion mode** by
default. It runs **arbitrary concurrent EasyTier and Tailscale networks** (including multiple
EasyTier networks on identical subnets or multiple Tailscale tailnets) merged behind one unified
virtual interface (`internal/netmux`), with user-ordered network priority when IP addresses collide.
What has been run where is in [platform-notes.md](platform-notes.md).

## Shape

| Part | Package | Role |
|---|---|---|
| Host | `internal/phonehost` | Starts the daemon in the app's process once, ties it to the VPN via `netmux`, applies the phone's own settings (below). |
| Daemon | `internal/daemon` (host kind `android`) | The same daemon as on desktops (defaulting to Fusion mode): documents, health, bounded recovery, apply with rollback, MyGo DNS, network priority, the local API on a socket in the app's files folder, open only to the app's own user. No run modes, no helper, no child processes. |
| EasyTier | `internal/etffi`, `supervisor.NewEasyTierLib` | `libeasytier_ffi.so` (EasyTier's `easytier-ffi`, LGPL-3.0) opened with `dlopen`; one instance per connected EasyTier network, named `mygo-<network ID>`. |
| Tailscale | `internal/tsengine` | Tailscale's engine (tsnet, BSD-3-Clause) linked into the app's Go program, Android build only, bridged to `netmux` via zero-syscall `MemTun`; the desktop keeps its separate `tailscaled`. |
| VPN | `internal/androidvpn` | A MyGo native module: the `VpnService`, its notification, the Quick Settings tile, consent, the phone's connection and Always-on state (Kotlin). |
| Fusion dispatcher | `internal/netmux` | Owns the VPN's descriptor, merges arbitrary concurrent networks via a lock-free `atomic.Pointer` `RouteTable` (Tier-1 peer host routing + Tier-2 priority CIDR routing + stateless `FusionIPv4`/`FusionIPv6` NAT), handles N-network standby/wake, and relays MyGo DNS's address. |

Why one process: Android 12 and later limit and kill apps' child processes, and one process
wakes the CPU least.

## Engines

Both engines keep their `supervisor.Engine` and run behind the worker's `runner`: a child
process on desktops, a library inside the process on Android. The worker, the health engine,
revisions, confirmation, rollback and recovery are unchanged.

- **EasyTier.** A revision's document is checked with EasyTier's own parser (`parse_config` via
  `supervisor.LibPreflight`) on top of MyGo's checks on both Connect and Apply, then started with
  `run_network_instance` (projecting `flags.disable_relay_data = true` and
  `flags.relay_network_whitelist = ""` unless the document sets `disable_relay_data = false`). Status, peers and routes come from `collect_network_infos`, mapped to the
  same snapshots as `easytier-cli`'s output, so peer rows, traffic and the health verdict work as on
  desktops. The VPN end of a socketpair is attached with `set_tun_fd` once the instance reports its
  own node (an earlier one is dropped; [easytier-upstream.md](easytier-upstream.md)), routing its
  own subnet, cross-subnet peer IPv4 `/32`s, and peers' `ProxyCIDRs` (omitting unrouted EasyTier
  IPv6 addresses from Android DNS). Stopping keeps
  the other instances (`retain_network_instance`). Without the library the network fails with that reason.
- **Tailscale.** One tsnet server per running network (any number of tailnets concurrently), its
  identity in `tailscaled.state` of the network's state folder, as on desktops. Its LocalAPI is
  reached in-process: the daemon uses the engine's own client (there is no socket), so the thin
  client, sign-in through the browser, sign-out, MyGo DNS, identity backups and exit nodes work as
  today. The engine's device is `tsengine.MemTun` — a zero-syscall in-memory bridge implementing
  both Tailscale's `wireguard-go/tun.Device` and `netmux.PacketLink` (`StartLink`, replacing the
  earlier kernel `AF_UNIX` `pairTun` to eliminate syscall overhead and extra copies;
  [tailscale-upstream.md](tailscale-upstream.md)). Logs are never uploaded. The node's name
  defaults to the phone's name (Settings › About phone). Most phones deny apps netlink, so Go's
  `net.Interfaces` fails (`route ip+net: netlinkrib: permission denied`); the engine links
  Tailscale's `feature/androidbin`, which then reports one interface carrying the addresses the
  kernel picks for outbound sockets. A failed start closes the node's server and device through
  their own `Close`, never a descriptor by number.

## VPN

`internal/netmux` builds the interface from the running networks (pure L3 packet dispatch, zero
gVisor):

- addresses: fixed single virtual host addresses (`FusionIPv4` = `100.100.100.2/32`, `FusionIPv6` =
  `fd4d:7947:6f00::1/128`), so `tun0` never needs to be rebuilt when networks connect, disconnect,
  or rotate IPs, and Android never installs overlapping `/10` connected routes into `table main`;
  `netmux` performs zero-lock stateless RFC 1624 NAT between the fixed Fusion address and each
  backend's own virtual IP (with stateful fallback for foreign OS source IPs), and writes EasyTier
  `FDLink` sockets via non-blocking datagram sends (`MSG_DONTWAIT`) so one stalled engine never
  blocks others or DNS;
- routes: Tier-1 exact remote peer `/32`+`/128` host routing merges identical subnets across
  networks without false conflicts, while Tier-2 longest-prefix CIDR routing covers Tailscale's
  `100.64.0.0/10` and `fd7a:115c:a1e0::/48`, accepted subnet routes, EasyTier's own subnet and
  peers' `proxy_cidrs`, and the default route while an exit node is online, ordered by
  `Settings.NetworkPriority` when peer IPs or shared LAN CIDRs collide;
- DNS: MyGo DNS's address, `100.100.100.53` (in Tailscale's reserved service range; non-UDP/53
  packets to it are dropped rather than falling through to Tailscale), with the
  networks' search domains;
- MTU 1280;
- apps: every app except this one (so the engines' own sockets use the phone's connection
  without `protect()`) and the apps the user keeps outside;
- both address families allowed: a family no network routes (IPv6 while only EasyTier runs) uses
  the phone's own connection, which Android would otherwise block.

A change establishes the new interface first, then closes the old one. When no network runs or
stands by, the VPN stops; under Always-on VPN, which would restart it, an interface with only MyGo
DNS's address and no routes stays instead. Range updates from engines are sorted canonically and
`host.applyLoop` coalesces bursts within a 150 ms debounce window, calling `VPN.UpdateStatus` when
only the notification text changed so connecting N networks never rebuilds the VPN interface
repeatedly.

## DNS

MyGo DNS ([dns.md](dns.md)) runs as on desktops on a loopback port; its system DNS is the VPN
(`netmux.DNS`). The Fusion dispatcher answers UDP queries to `100.100.100.53` by relaying them to
it. When all networks are in on-demand standby and MyGo DNS's listener stops, `netmux.Mux` keeps the
sleeping networks' DNS zones in the interface search list, wakes a sleeping network on a matching
query, and relays unrelated queries directly to the DNS servers of the phone's own connection.

## Lifecycle

- **Background zero-idle.** The window is always created shown so `SurfaceWindow` attaches to
  `HostImpl.root` before `MyGoActivity` draws (avoiding blank cold starts), while Android starts
  with `App.SetVisible(false)` so headless Always-on VPN and tile launches stay zero-idle.
  `App.OnDidBecomeActive` and `Power.OnResume` (`Activity.onResume`) set `App.SetVisible(true)`
  (watching all active running networks on phones so multi-engine views refresh promptly), and
  `Power.OnSuspend` (`Activity.onStop`) sets `App.SetVisible(false)` when backgrounded or sleeping,
  pausing `w.Update` redraws and detail polling and telling the daemon session (`Request.Hidden`) to
  suppress periodic 500 ms status pushes. Idle `supervisor.Worker` loops disarm their timers
  (`nextWake == 0`) while stopped or in standby, active background checks hold a brief
  post-start/wake mesh-settling cadence within `StartupWindow` before slowing to 60 s (with 200 ms
  core-startup polling), and `AndroidVPN` deduplicates connectivity callbacks
  (`FLAG_INCLUDE_LOCATION_INFO`) and caps `tsnet.log` at 256 KB.
- **On-demand standby.** Because phones initiate outbound access rather than acting as always-online
  servers, EasyTier defaults to not relaying traffic for other nodes (`disable_relay_data = true` and
  `relay_network_whitelist = ""` projected when unset, with a prominent UI switch), and
  `host.idleLoop` monitors per-network traffic activity (`Mux.LastActivity`, floored at
  `StartedAt` and skipped while `Mux.Waking`), screen-off state, and Android Doze events (clearing
  Doze on screen-on). Activity tracking (`flowTracker` / `classifyOutbound` / `classifyInbound`)
  counts only genuine phone-initiated outbound flows (new TCP SYN, non-chatter UDP payloads, ICMP
  Echo Requests) and matching inbound data payloads/replies — ignoring EasyTier underlay
  link-building outside `tun0`, unsolicited inbound probes (such as desktop `samehost`), TCP
  FIN/RST/pure ACKs, and discovery chatter. After inactivity (`Policy.IdleMinutes`, default 5 min;
  shortened to 30 s when the screen turns off, or immediate on Doze; skipped while acting as or
  using an exit node or when `Policy.KeepAwake` is set), connected networks enter standby
  (`RequestSleep` / `StateStandby`): their EasyTier (`Retain`) and Tailscale (`tsnet.Server.Close`)
  engines stop so cellular/Wi-Fi keepalives drop to zero while `netmux` keeps all N sleeping
  networks' peer hosts, sorted routes, and DNS zones intact. A genuine outbound packet (`shouldWakePacket`) or
  a DNS query for a sleeping zone (or `mygo.internal` alias) queues cleanly and wakes only that
  network concurrently (`RequestWake`). While waking, `Mux.SetRanges` preserves saved routes
  (unioning new peer `ProxyCIDRs`), EasyTier waits for a real non-relay mesh peer before calling
  `Mux.Ready` or `Mux.NotifyDNSReady`, and `Mux.answer` retries transient `NXDOMAIN`/`SERVFAIL`
  within a short post-wake settling window until delayed OSPF peers populate DNS.
- **Consent.** Connecting asks for Android's VPN consent when it is needed (the first time, or
  after another VPN took over). Refused, the app says so and nothing runs. A VPN started without
  the window (the daemon at start, the tile, Always-on) takes the VPN with the consent already
  given, or reports that the app must be opened.
- **Notification.** While the VPN runs, a persistent VPN status notification names the connected
  and standby networks (or says that none is connected) and offers Disconnect. The service runs as
  a foreground service of type `systemExempted`. A dedicated **VPN status notification** toggle in
  Settings › App (`Policy.HideStatusNotification`, mirrored into Android `SharedPreferences` via
  `VPN.SetStatusNotification`) controls whether this notification is shown (on by default). While
  on, clearing or swiping the notification (including "Clear all" on Android 14+) triggers its
  `deleteIntent` (`ACTION_RESTORE_NOTIFICATION`) to automatically restore the notification (unless
  notifications are disabled at the OS level). While off, the service drops foreground notification
  presentation (`stopForeground(STOP_FOREGROUND_REMOVE)` + `cancel`).
- **Quick Settings tile.** Shows whether a network runs or stands by, with their names; tapping it
  disconnects them all, or brings back the networks the last Disconnect turned off. Under Always-on
  VPN, Disconnect keeps the interface with no routes rather than stopping the VPN, which Android would
  restart.
- **Always-on VPN.** Android may start the app without a window (after a reboot, or when the
  user turns Always-on on); the daemon then starts the networks the user left connected (`HostAndroid`),
  starting both engines in parallel. The setting is changed in Android's VPN settings, which the app opens.
- **Revoke.** When another VPN takes over or the user withdraws consent, every network is turned
  off.
- **The phone's own settings**, kept in `<state>/phone.json`:
  - **Trusted Wi-Fi:** on Wi-Fi networks the user lists (the current one, or a name typed in),
    behavior follows Always-on VPN (`phonehost.Policy.DecideFor`):
    - **Without Always-on VPN:** the networks turn off by themselves (`RequestDisconnect`) and the
      VPN stops completely; leaving the trusted Wi-Fi brings back those the phone turned off,
      unless Reconnect when leaving is off (`trusted_stay_off`).
    - **With Always-on VPN:** Android keeps the system VPN service up, so instead of disconnecting,
      active networks enter sleep/standby (`RequestSleep` / `StateStandby`, recorded in `Slept`
      unless `trusted_stay_off`) and `applyLoop` keeps the system `tun0` interface as a dormant
      zero-route, zero-DNS shell (`100.100.100.53/32` only) so zero traffic or DNS queries enter
      the app and both engines, MyGo DNS, and timers stay idle with virtually no overhead. Leaving
      the trusted Wi-Fi wakes `Slept` networks (`RequestWake`) and restores `tun0` routes and DNS
      (moving any `WiFiOnly` networks onto mobile data into `Paused`).
    A network the user turned on, woke, or turned off by hand (`Unpause`) is not overridden. Reading
    the Wi-Fi's name needs the location permission (and `ACCESS_BACKGROUND_LOCATION` on Android 10+
    when checked in the background or under Always-on VPN). Always-on VPN's lockdown mode blocks all
    traffic while the VPN carries nothing, so the setting says the two do not go together.
  - **Wi-Fi only** per network: off on mobile data, back on Wi-Fi.
  - **Apps outside the VPN**; or, written into the file by hand (`inside`), the only apps that use
    it.
  - **Power saving:** `keep_awake` and `idle_minutes` configure on-demand standby.
  - **VPN status notification:** `hide_status_notification` toggles the ongoing VPN status
    notification (false by default).

  Each change of the phone's connection is checked against them (`phonehost.Policy.DecideFor`);
  Android connectivity events also call `tsengine.Host.NetworkChanged` so Tailscale updates
  immediately without waiting for its 10-minute Android polling fallback.

## Not on Android

Run modes and the helper; core downloads and updates (the cores ship in the APK and update with
it); EasyTier mini; certificates; Same computer; the tray; app self-update.

## Build

```bash
go tool mygo build -platform android/arm64 .   # build/android/*.apk and *.aab
```

- `libeasytier_ffi.so` is built from `third_party/easytier.json` → `android_bundled` (`v2.7.1`,
  `easytier-contrib/easytier-ffi`, `cargo build -p easytier-ffi --release --target aarch64-linux-android`),
  stripped and put in `internal/androidvpn/kotlin/src/main/jniLibs/arm64-v8a/` (not committed). The
  module's Gradle script packs only the ABIs being built.
- The Go side needs `go 1.27.4` (tsnet's requirement).
- `internal/tsengine`'s tests run on a device or emulator: build them with
  `GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK clang> go test -c ./internal/tsengine`, push the
  binary, and run it with `TMPDIR` set to a writable folder. `TestStartWithoutNetlink` denies the
  process netlink (a seccomp filter), so run it on its own (`-test.run`); with `MYGO_LIVE_TS=1` it
  also asks Tailscale for a sign-in link.
- Release signing: `mygo.json` › `android.keystore` and `keyAlias`, the passwords in
  `MYGO_ANDROID_KEYSTORE_PASSWORD` and `MYGO_ANDROID_KEY_PASSWORD`. The keystore lives with the
  maintainer's other signing material, never in this repository, and is never regenerated: an
  APK signed with another key cannot update an installed one. CI finds them in the GitHub secrets
  `EASYTIER_MYGO_ANDROID_KEYSTORE` (the keystore in base64), `EASYTIER_MYGO_ANDROID_KEYSTORE_PASSWORD`,
  `EASYTIER_MYGO_ANDROID_KEY_ALIAS` and `EASYTIER_MYGO_ANDROID_KEY_PASSWORD`.
- With MyGo v0.11.1 a second build fails while the first build's Gradle daemon still runs: it
  keeps that build's temporary manifest path, and Gradle reports that `mainManifest` names a file
  that does not exist. Run `.mygo/android/gradlew --stop` before each build.
