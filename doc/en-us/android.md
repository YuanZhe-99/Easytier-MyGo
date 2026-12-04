# Android

The Android app is one process: the GUI, the daemon, EasyTier and Tailscale run inside it, under
one Android VPN. It runs at most **one EasyTier network and one Tailscale network** at a time;
more may be saved, and connecting a second one of the same engine disconnects the first.
What has been run where is in [platform-notes.md](platform-notes.md).

## Shape

| Part | Package | Role |
|---|---|---|
| Host | `internal/phonehost` | Starts the daemon in the app's process once, ties it to the VPN, applies the phone's own settings (below). |
| Daemon | `internal/daemon` (host kind `android`) | The same daemon as on desktops: documents, health, bounded recovery, apply with rollback, MyGo DNS, the local API on a socket in the app's files folder, open only to the app's own user. No run modes, no helper, no child processes. |
| EasyTier | `internal/etffi`, `supervisor.NewEasyTierLib` | `libeasytier_ffi.so` (EasyTier's `easytier-ffi`, LGPL-3.0) opened with `dlopen`; one instance, named `mygo-<network ID>`. |
| Tailscale | `internal/tsengine` | Tailscale's engine (tsnet, BSD-3-Clause) linked into the app's Go program, Android build only; the desktop keeps its separate `tailscaled`. |
| VPN | `internal/androidvpn` | A MyGo native module: the `VpnService`, its notification, the Quick Settings tile, consent, the phone's connection and Always-on state (Kotlin). |
| Dispatcher | `internal/vpnmux` | Owns the VPN's descriptor and sends each packet to the network whose ranges hold its destination. |

Why one process: Android 12 and later limit and kill apps' child processes, and one process
wakes the CPU least.

## Engines

Both engines keep their `supervisor.Engine` and run behind the worker's `runner`: a child
process on desktops, a library inside the process on Android. The worker, the health engine,
revisions, confirmation, rollback and recovery are unchanged.

- **EasyTier.** A revision's document is checked with EasyTier's own parser (`parse_config`) on
  top of MyGo's checks, then started with `run_network_instance`. Status, peers and routes come
  from `collect_network_infos`, mapped to the same snapshots as `easytier-cli`'s output, so peer
  rows, traffic and the health verdict work as on desktops. The VPN end of a socketpair is
  attached with `set_tun_fd` once the instance reports its own node (an earlier one is dropped;
  [easytier-upstream.md](easytier-upstream.md)). Stopping keeps the other instances
  (`retain_network_instance`). Without the library the network fails with that reason.
- **Tailscale.** One tsnet server per running network, its identity in `tailscaled.state` of the
  network's state folder, as on desktops. Its LocalAPI is reached in-process: the daemon uses the
  engine's own client (there is no socket), so the thin client, sign-in through the browser,
  sign-out, MyGo DNS, identity backups and exit nodes work as today. The engine's
  device is one end of a socketpair ([tailscale-upstream.md](tailscale-upstream.md)). Logs are
  never uploaded. The node's name defaults to the phone's name (Settings › About phone).
  Most phones deny apps netlink, so Go's `net.Interfaces` fails (`route ip+net: netlinkrib:
  permission denied`); the engine links Tailscale's `feature/androidbin`, which then reports one
  interface carrying the addresses the kernel picks for outbound sockets. A failed start closes
  the node's server and device through their own `Close`, never a descriptor by number.

## VPN

The dispatcher builds the interface from the running networks:

- addresses: each network's own, with its prefix (Tailscale `/10` and `/48`, EasyTier its
  network's), so Android picks the right source address for each network's routes;
- routes: Tailscale's `100.64.0.0/10` and `fd7a:115c:a1e0::/48`, the tailnet's subnet routes when
  accepted, and the default route while an exit node is online; EasyTier's network and its
  peers' proxied ranges; the longest prefix wins;
- DNS: MyGo DNS's address, `100.100.100.53` (in Tailscale's reserved service range), with the
  networks' search domains;
- MTU 1280;
- apps: every app except this one (so the engines' own sockets use the phone's connection
  without `protect()`) and the apps the user keeps outside;
- both address families allowed: a family no network routes (IPv6 while only EasyTier runs) uses
  the phone's own connection, which Android would otherwise block.

A change establishes the new interface first, then closes the old one. When no network runs the
VPN stops; under Always-on VPN, which would restart it, an interface with only MyGo DNS's address
and no routes stays instead.

## DNS

MyGo DNS ([dns.md](dns.md)) runs as on desktops on a loopback port; its system DNS is the VPN
(`vpnmux.DNS`). The dispatcher answers UDP queries to `100.100.100.53` by relaying them to it.
Other names go to the DNS servers of the phone's own connection.

## Lifecycle

- **Consent.** Connecting asks for Android's VPN consent when it is needed (the first time, or
  after another VPN took over). Refused, the app says so and nothing runs. A VPN started without
  the window (the daemon at start, the tile, Always-on) takes the VPN with the consent already
  given, or reports that the app must be opened.
- **Notification.** While the VPN runs, a notification names the connected networks (or says
  that none is connected) and offers Disconnect. The service is a foreground service of type
  `systemExempted`.
- **Quick Settings tile.** Shows whether a network runs, with their names; tapping it disconnects
  them all, or brings back the networks the last Disconnect turned off. Under Always-on VPN,
  Disconnect keeps the interface with no routes rather than stopping the VPN, which Android would
  restart.
- **Always-on VPN.** Android may start the app without a window (after a reboot, or when the
  user turns Always-on on); the daemon then starts the networks the user left connected. The
  setting is changed in Android's VPN settings, which the app opens.
- **Revoke.** When another VPN takes over or the user withdraws consent, every network is turned
  off.
- **The phone's own settings**, kept in `<state>/phone.json`:
  - **Trusted Wi-Fi:** on Wi-Fi networks the user lists (the current one, or a name typed in),
    the networks turn off by themselves; leaving them brings back those the phone turned off,
    unless Reconnect when leaving is off (`trusted_stay_off`). A network the user turned on or
    off by hand is not brought back. Reading the Wi-Fi's name needs the location permission,
    asked for only when adding the current one. Under Always-on VPN the networks turn off but the
    VPN stays, with no routes (Android would restart it), so its key icon and notification
    remain; the setting explains this. Always-on VPN's lockdown mode blocks all traffic while the
    VPN carries nothing, so the setting says the two do not go together.
  - **Wi-Fi only** per network: off on mobile data, back on Wi-Fi.
  - **Apps outside the VPN**; or, written into the file by hand (`inside`), the only apps that use
    it.

  Each change of the phone's connection is checked against them (`phonehost.Policy.Decide`).

## Not on Android

Run modes and the helper; core downloads and updates (the cores ship in the APK and update with
it); EasyTier mini; certificates; Same computer; the tray; app self-update.

## Build

```bash
go tool mygo build -platform android/arm64 .   # build/android/*.apk and *.aab
```

- `libeasytier_ffi.so` is built from the pinned EasyTier tag
  (`easytier-contrib/easytier-ffi`, `cargo ndk -t arm64-v8a build --release`), stripped and put
  in `internal/androidvpn/kotlin/src/main/jniLibs/arm64-v8a/` (not committed). The module's
  Gradle script packs only the ABIs being built.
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
