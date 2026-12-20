# Platform notes

| Platform | Status |
|---|---|
| Linux (systemd) | Primary platform. New daemon, run modes and helper implemented and verified (below); the GUI's shell is rebuilt in 0.2.0 (verified in the view tests and screenshots, not yet on a real desktop). |
| macOS | Implemented; CI smoke tests (user daemon and helper, `no_tun`) pass on GitHub runners; the user daemon, the GUI's daemon child and the LaunchDaemon helper (installed with `sudo`, `no_tun` and TUN) are verified on a real machine (below); not verified on a real machine: administrator prompt through `osascript`, signed self-update. |
| Android (arm64, Beta) | Built ([android.md](android.md)); run on the emulator (both engines concurrently under one VPN, MyGo DNS, Always-on after a reboot and update, tile, on-demand standby) and verified on the maintainer's physical phone (cold-start rendering, dual-engine connectivity, standby battery life). |
| Windows (x64, ARM64) | Implemented; CI smoke tests (user daemon and helper, `no_tun`) pass on GitHub runners; the user daemon and the service helper (installed through UAC, SID authorization over AF_UNIX, `no_tun`) are verified on a real ARM64 machine (below); not verified on a real machine: the GUI, TUN (WinTun), job object for cores, signed self-update. |

## 0.7.0 interface checks on 2026-12-19

- Windows ARM64 and Debian ARM64 reproduced the unformatted `.local` headings, Tailscale
  release badges, first-install preference for an older release and stale update labels. The
  corrected tests passed twice on both platforms, with race detection on Debian. The fixture
  with an older daemon selected the newest downloadable stable build and skipped a pre-release
  and a Mac build that was unavailable. EasyTier's explicit `tested=false` remained intact.
- MyGo's offscreen renderer showed **Mac mini**, **MacBook Pro** and **Razer Blade 14** in
  separate groups. The Tailscale page rendered in all four languages with a single LocalAPI v0
  reference. Android About showed the embedded engine and the reference in light and dark themes.
  These views used synthetic device and account data.
- In a private loopback-only Linux namespace `TestLiveCore`, `TestLiveLocalAPI` and
  `TestLiveTailscaleEngine` passed twice against EasyTier 2.6.4 and signed-out Tailscale 1.106.6.
  The user daemon and CLI reported the contract for installed cores and updates. Both release
  commands also handled legacy labels from a simulated server. No production identity was used.
- Direct requests to the disposable daemon's `/localapi/v0/` returned HTTP 200 for `status` and
  `prefs`, and 503 for `dns-config` before sign-in. `Tailscale-Cap` was 152. That value is a
  capability number. The interface path still uses `v0`.
- Android ARM64 vet of the affected packages and the daemon test build passed with NDK 30 after
  separating desktop Fusion fixtures from shared mode tests. The resulting Android test binary
  includes the computer and LocalAPI contract tests. No device run is implied.

## Isolated integration checks on 2026-12-19

These checks used the unreleased working tree based on 0.6.8. The older platform reports below
describe their own builds and environments. See [development.md](development.md) for the gated tests.

The first macOS CI run passed the user daemon and privileged helper smoke checks. Two GUI fixtures
failed. The shutdown test used a 106-byte socket path, above the 103-byte limit. It now uses a short
private directory. The title-bar test now checks both inset layouts against the native button owner.
AppKit owns the controls even at zero inset. Windows and Linux draw one Close button there.
The [follow-up CI](https://github.com/YuanZhe-99/Easytier-MyGo/actions/runs/50558052378) passed
all eight jobs, including macOS build and test and the separate user daemon and privileged helper
smoke steps. These ran on disposable runners. The host's installed services were left in place.

| Scope | Observation | Boundary |
|---|---|---|
| WSL Debian ARM64, real peers | A user daemon with no capabilities ran EasyTier 2.6.4 in `no_tun` mode and Tailscale 1.106.6 in userspace. Two network namespaces shared a veth pair without a default route. `TestLiveCore` passed. `TestLiveLocalAPI` passed in both `NeedsLogin` and `Running`. Fusion HTTP CONNECT returned distinct HTTP bodies from both peers. | Local Tailscale `testcontrol`, DERP and STUN with disposable identities. No production account, system TUN or public exit. |
| DNS and link loss | EasyTier A/PTR, private NXDOMAIN, Tailscale A/AAAA and `mesh.test` MagicDNS worked. Only `outside.example` reached the controlled upstream, once per completed run. Taking the peer link down stopped both HTTP responses. EasyTier withdrew its peer name while Tailscale still knew its peer. Both responses returned on the original processes after link repair. | A peer name alone cannot establish reachability. The DNS checks used the daemon API and a controlled upstream. |
| Recovery and mode changes | Killing both managed children withdrew their names. Replacement processes restored service. The Tailscale node ID survived the crashes, Fusion → Independent → Fusion and session reattachment. Both names returned in each mode. The Fusion proxy stopped in Independent mode. A manual EasyTier stop persisted while Tailscale resumed. | The isolated IPv4 route table was unchanged. These were userspace checks on a single host. |
| Exit routes and DNS ownership | All 19 `TestRouteRecovery` cases and `TestPrivateNetlinkRecovery` passed twice under the Linux race detector. Cleanup preserved parallel routes with different metrics, a single unowned `/1` and routes added after TUN replacement. `TestLinuxDNSOwnership` used real dummy interfaces with a substitute `resolvectl`. | A private routing table exercises route changes. No system DNS settings or live exit traffic were involved. |
| Ordinary users | Linux refused TUN on both engines and Background with `needs-helper`, Android-only methods with `forbidden`, and export of an active identity or removal of an active version with `busy`. Two further Windows ARM64 `TestLiveOperator` runs used AF_UNIX and a separate non-elevated helper. Shutdown and the three Android-only calls were denied. Stopped intent survived and management still worked. | Windows observed `connecting` with an address and `stopped`. No Windows peer, elevated service or WinTun. Windows ARM64 lacks Go race detection. |
| Android behavior on the host | `TestSettledLinkPolicy` used the control socket with simulated endpoints for loss, Wi-Fi-only pause on mobile, return, standby, manual stop and revoked consent. `TestStandbyDNSPrivacy` and `TestStandbyDNSTimeout` checked local `SERVFAIL`, public fallback, wake and timeout with a loopback DNS server and a simulated clock. | These tests run outside Android. The link test injects the settled event directly. |
| Earlier API 36 ARM64 emulator records | With VPN coverage limited to system Settings, boot, replacement and process recovery produced a connected VPN and a minimal notification with Disconnect. The default network changed `100 → none → 121` while VPN 120, `tun0` and the foreground service stayed up. | This observation covers service state. Physical Wi-Fi/mobile switching, packet recovery on Android, default app scope and sustained Always-on recovery remain open for this build. |
| macOS | `TestDarwinResolverOwnership` and `TestDarwinRouteOwnership` passed against filesystem and route-command fixtures after reproducing ownership failures. | The current fixes still need a native macOS run. |

## Linux

- Development machine: Debian 13, XFCE on X11, StatusNotifier tray host present, pkexec available.
- The tray uses `libayatana-appindicator3` (falling back to `libappindicator3`); without it the
  app runs without a tray.
- MyGo's login item writes an XDG autostart entry.

Verified on the development machine (2026-10-16, EasyTier v2.6.4, isolated ports):

| Check | Result |
|---|---|
| User daemon, two `no_tun` networks | Start when a session attaches, stop when it ends; intent kept |
| Lifeline | Pipe EOF stops the cores and the daemon |
| Crash recovery | `kill -9` of a core → restarted by bounded recovery |
| Apply rollback | A revision whose core exits returns to the running revision |
| Helper install (pkexec) | Binaries, group, operator, units; socket active, service on demand |
| Helper with TUN | Two TUN networks (`etm0`, `etm1`) run as root, peer, ping |
| Follow GUI | Session end stops cores and removes the devices; 60 s idle exit; socket reactivation |
| Background mode | Service enabled at boot; networks run without a session; off restores Follow GUI (no reboot tested) |
| Core manager (user daemon) | Download v2.7.0 (SHA-256 verified), switch running networks to it and back, remove it |
| Core manager (helper) | The helper downloads v2.7.0 itself; TUN networks run on it and back on the bundled core |
| GUI (real desktop, XFCE) | Live data, chart, peers, tray registered; kill -9 or SIGTERM of the GUI stops its daemon and cores |
| CPU, two `no_tun` networks, 120 s | Dashboard visible: GUI 3.5 %, daemon 1.3 %, cores 0.9 % (5.7 % of one core in total). Hidden in the tray: GUI 0.4 %, daemon 0.4 %, cores 0.6 % (1.4 %). GUI RSS 140–160 MB, daemon 18 MB |
| GUI run-mode switch | No privileges → Follow GUI without a prompt; networks copied to the helper and connected; quitting the GUI stops them |
| GUI Background service | No privileges → Background: networks move to the helper, service enabled at boot; quitting the GUI keeps them running; Background → No privileges stops them in the helper, disables the boot start and connects them in the user daemon; no port conflicts during switches |
| Open at login | The switch writes `~/.config/autostart/EasyTier-MyGo.desktop`; a login launch starts hidden in the tray and connects the networks |
| Packages | tar.gz installed with `install.sh` into a test home runs a network on the bundled core; `.deb` depends on GTK 3 and the tray library only |
| Smoke script | `scripts/smoke.sh user` and `helper` pass on this machine |
| Helper self-update | Signed bundle accepted without a prompt (binary replaced, helper restarted); unsigned and tampered bundles refused; the bundle signed by `release.yml` with the GitHub secret is accepted too |
| GUI helper buttons | Remove and install through the real polkit dialog (pkexec), operator recorded |
| EasyTier 2.7.0 and mini (WSL Debian 13 aarch64, 2026-10-28) | Live adapter test passes on a v2.7.0 core and on mini (queried by the v2.7.0 CLI); the user daemon downloads mini v2.7.0 with its CLI from GitHub (SHA-256 verified), makes "Default Network (mini)" without a QUIC listener and MagicDNS (the original unchanged), runs it beside the full network on v2.7.0 — both connected and peered over TCP — and refuses a second mini network |
| MyGo DNS (Intel NUC, Debian 13 x86_64, systemd 257 with systemd-resolved, Tailscale 1.104.7 beside it, 2026-11-30) | The development helper on a real TUN network (EasyTier v2.7.1, nine peers, `accept_dns = true`): `etmdns` gets `169.254.53.53` and `~mygo.internal ~et.net` plus the network's 32 reverse zones; `getent` resolves `<host>.default-network.mygo.internal` and `<host>.et.net` to the virtual address, `ping` reaches a peer by name, `resolvectl query` of a virtual address returns its MyGo name, `www.et.net`, `example.com` and Tailscale's MagicDNS names resolve as before; the core runs with `accept_dns = false` while the document keeps `true`; `kill -9` of the helper removes `etmdns` (`ExecStopPost`) and the restarted helper routes again; disconnecting removes it and `et.net` names go back to public DNS; Handle all DNS sets `~.` with the default route and still resolves other names; renaming the label moves the names; turning MyGo DNS off removes the routing and restarts the core with its own MagicDNS, on again restarts it with it off. The 0.3.4 helper was reinstalled afterwards |
| Tailscale networks (WSL Debian 13 aarch64, 2026-12-02) | The user daemon installs tailscaled 1.104.7 (signature and SHA-256 verified) and runs two userspace networks at once, each with its own state, socket and port; preferences enforced and read back with Tailscale's CLI; a revision with a new hostname and route applied; `kill -9` → restarted; a damaged identity without a backup blocks the start, with one it is restored. Signed in to the maintainer's tailnet through a sign-in URL: account, peers and an identity backup reported; a rename keeps the node; a forced sign-in and signing out work ([tailscale-upstream.md](tailscale-upstream.md)). Rebuilt and restarted on the same identity without a new sign-in; the exit-node list shows the tailnet's three exit nodes as proxy-only, choosing one is refused, clearing the choice writes an empty `exit.json`; routing through an exit node (TUN, helper) not run. The GUI's Tailscale views are rendered by the view tests only, not yet run against this daemon. Unattended core updates (2026-12-02, a scratch user daemon): with Tailscale on the stable channel, a signed-out userspace network on 1.104.7 moved by itself to 1.106.3 (downloaded, verified, restarted and confirmed); EasyTier on the pre-release channel installed and selected v2.7.1, labelled untested. A real rollback (2026-12-02, the new version's process killed on the scratch daemon): Tailscale back on 1.104.7 with the identity restored from its before-upgrade backup and 1.106.3 removed, EasyTier back on the bundled core; each failed version recorded and not tried again, and both networks running again at once (fixed here: they had stayed failed until a recovery restart). Two tailnets at once (M2.10, 2026-12-02): `mygo-test` and `mygo-test-b` signed in to two different tailnets beside two EasyTier `no_tun` networks peered over the interface address, all connected; each tailscaled with its own state, socket and port; each tailnet's names answered under `mygo.internal` and `ts.net`, the other tailnet's refused; `kill -9` of both tailscaled (back in about 20 s) and a daemon restart kept both accounts without a new sign-in; `ip route` unchanged. Not run: TUN mode in the helper, a real loss of the network |
| Tailscale and EasyTier TUN in the helper (WSL Debian 13 aarch64, 2026-12-03) | The development helper installed as root (operator uid 1000, Follow GUI with a session). It downloaded and verified Tailscale 1.106.3 itself. `mygo-test-b` moved from the user daemon into the helper the way a run-mode change does: stopped, identity handed over (the helper's moved-in backup is byte for byte the user daemon's file), the source's copy deleted; it ran in TUN mode (`tsmygo0` with the node's addresses, Tailscale's own table 52 and rules, the main table untouched), still the same signed-in node, and `tailscale ping` reached `mygo-win-b` on Windows through it. `mygo-test` moved in too; switching it to TUN while the other held it was refused with a clear message and it kept running on its previous revision. With `mygo-test` holding the TUN, routing through one of tailnet A's exit nodes changed the public address, `example.com` resolved through the exit node's DNS-over-HTTPS proxy, and clearing it restored direct traffic. An EasyTier TUN network (`tun0`, no `dev_name`) joined the user daemon's `no_tun` pair and pinged it; the helper's unattended EasyTier update installed, selected and confirmed v2.7.1 on it, and switching back and removing it worked. Both nodes moved back to the user daemon, signed in; `helper uninstall --purge` left no files, units, group, devices, rules or routes. Not run: system DNS routing (WSL has no systemd-resolved), `tailnet_upstream` (neither test tailnet has global DNS servers), Tailscale's unattended update inside the helper, an EasyTier exit node |
| Route overlaps (WSL Debian 13 aarch64, 2026-12-03) | A scratch daemon run as root from its own folder (nothing installed), a dummy interface `192.168.77.1/24` standing for a local network. Two EasyTier TUN networks on `192.168.77.10/24` and `192.168.77.130/25`, and a third TUN network whose `no_tun` peer shares `192.168.77.0/24`: `easytier-mygo-ctl list` reported all nine overlaps (each with the local network and with the other two), left the `no_tun` network out and did not take the networks' own devices for local networks; stopping one network removed its overlaps. Torn down without leftovers. Not run: a Tailscale TUN network with `accept_routes`, Windows, macOS |
| Helper uninstall `--purge` (WSL Debian 13 aarch64, 2026-12-03) | A development helper installed as root with a Tailscale network that was started, then given a made-up identity (the node never signed in, so no tailnet device existed). With input from `/dev/null` and no `--yes`: the network named, "Run again with --yes", nothing removed; at a terminal, `no` removed nothing; `yes` removed the units, binaries, state and group. A never-signed-in node (state `{}`) needs no answer. Fixed in the run: `/dev/null` counted as a terminal (the purge asked instead of refusing), and the empty `/run/easytier-mygo` was left behind. Not run: Windows, macOS, a signed-in node |
| Kept Build here tools (WSL Debian 13 aarch64, 2026-12-03) | A scratch user daemon with "Keep the build tools" on: Build here of 1.106.2 took 110 s and kept the Go 1.27.4 toolchain, modules and build cache (about 2 GB); with "Build new versions on this Mac" and automatic installs on, the daemon checked at once and built 1.106.3 with the kept tools in about 11 s (`tailscale version` 1.106.3, Tailscale's commit, `-mygo`). Switching the option off deleted the tools. Nothing was written outside the daemon's folder (home and `/tmp` compared before and after). Linux builds the same way as macOS; not run on a Mac |
| Same computer (WSL Debian 13 aarch64, 2026-12-03) | Two daemons run as the helper inside unprivileged network namespaces (`unshare -rn`, nothing installed), joined by a virtual LAN and sharing two EasyTier TUN networks ([same-computer.md](same-computer.md)). Each recognized the other on both networks within 14 s and listed it once with two paths; the side asking routed both of the other's addresses to `mygobal0` (table 5280). 20 connections to a service on the other computer, half to each address, arrived over both networks (7 and 3 per address); `ping` answered; the peer list marked the peer as the same computer. With one network stopped on the other computer, its path went down within 12 s and new connections to its address (10 of 10) arrived over the other network; started again, the path was up after 16 s and new connections used both; each change was a `path-changed` event. Replies to connections the other computer opened were not captured. After stopping, no rule, route or adapter was left. Not run: a tailnet as the second network, Windows, a crashed helper's leftovers |
| Certificates (WSL Debian 13 aarch64, 2026-11-27) | `internal/certmanager` tests (CA, SANs, renewal decisions, atomic writes, TLS handshake, hooks with process-group timeout) and the daemon tests (a job follows a running network's names; the helper refuses hooks and output directories) pass; installing into the trust store was not run (needs root) |

## macOS and Windows

In an earlier Windows ARM64 run, `TestLiveOperator` passed five consecutive times with a non-elevated client, a separate non-elevated helper process and the 2.6.4 core and CLI. The operator could create, rename and remove a network, attach and detach a session, switch between Follow GUI and Background, disconnect and reconnect. Each run checked the address returned by the core after each start. The network used no peers or TUN. This does not exercise a LocalSystem installation or prove peer connectivity. Run with `MYGO_TEST_CORE_DIR` pointing at the matching core and CLI directory.

- **macOS:** the helper is the LaunchDaemon `com.yuanzhe.easytiermygo.helper`
  (`/Library/LaunchDaemons`, binaries in `/Library/Application Support/EasyTier MyGo/bin`), always
  loaded (`RunAtLoad`/`KeepAlive`): launchd socket activation needs a C API, so Follow GUI is
  enforced by the daemon (networks run only while a session is attached unless background mode is
  on). Socket `/var/run/easytier-mygo/ctl.sock`; callers identified by `LOCAL_PEERCRED`. The
  operator is passed with `--operator` because `osascript` carries no `SUDO_UID`.
- **Windows:** the helper is the automatic service `EasyTierMyGoHelper` (binaries in
  `%ProgramFiles%\EasyTier MyGo\helper`, state in `%ProgramData%\EasyTier MyGo\state`, restricted
  with `icacls`, service log in `state\helper.log`), restarted on failure. Administrator elevation
  calls Win32 `ShellExecuteExW` (`runas`) owned by the GUI window rather than PowerShell, and
  install waits for the helper socket to answer. The local API is an AF_UNIX socket; callers are
  identified by `SIO_AF_UNIX_GETPEERPID` and their token (user SID, Administrators membership). The
  user daemon watches the GUI's process (`--parent-pid`) because a pipe cannot be handed to a
  child, and is stopped through `RequestShutdown` on mode switches; cores run in a kill-on-close
  job object. A self-update renames the running executable aside and exits so the service manager
  restarts it.
- **Fusion mode (No privileges, Windows 11 ARM64, 2026-12-08):** Verified live against four real
  `easytier-core.exe` v2.6.4 remote peers sharing the exact same subnet `10.126.126.0/24` (`Alpha`
  with `10.126.126.2` and `10.126.126.5`; `Beta` with `10.126.126.3` and colliding `10.126.126.5`)
  behind an isolated `easytier-mygo-svc` user daemon in Fusion mode (`127.0.0.1:29808`):
  SOCKS5 → `10.126.126.2:29201` reached `Alpha` (`ALPHA-2`, also confirming `easytier-core --no-tun
  --use-smoltcp` natively forwards inbound virtual TCP to `127.0.0.1:<port>`); HTTP CONNECT on the
  same port → `10.126.126.3:29203` reached `Beta` (`BETA-3`) with zero false conflict on the shared
  `10.126.126.0/24` subnet; priority `[Alpha, Beta]` routed colliding `10.126.126.5` through Alpha
  (`+74624 B` vs `0 B`), flipping to `[Beta, Alpha]` switched immediately to Beta (`0 B` vs
  `+74624 B`), and dialing `alpha-collide.alpha.mygo.internal` reached shadowed Alpha (`+74712 B` vs
  `0 B`) via DNS-network-hint disambiguation; saved TOML documents kept `no_tun = false` untouched;
  and the gated live `coreadapter` test passed against `127.0.0.1:29501`. Benchmark of `netmux`'s
  lock-free `RouteTable` dispatch measured `50.56 ns/op, 0 B/op, 0 allocs/op`. Desktop Privileged
  Fusion TUN (`etmygo0` / `utun` / `EasyTier MyGo`) and macOS Fusion exit routing are unit-tested
  and cross-compiled for linux/darwin/windows/android, not yet run elevated on a live Mac, Linux,
  Windows helper, or physical Android phone.
- **Tailscale networks:** verified on Windows 11 arm64 (2026-12-02, user daemon, beside a running
  Tailscale service it left untouched): the MSI of 1.104.7 unpacked without administrator rights,
  a userspace network's tailscaled in dev mode on its own pipe, preferences enforced (they hold
  only with unattended mode, [tailscale-upstream.md](tailscale-upstream.md)), a killed tailscaled
  restarted. Two tailnets at once (M2.10, 2026-12-03, 1.106.3): `mygo-win-a` and `mygo-win-b`
  signed in by browser to two different tailnets beside two EasyTier `no_tun` networks peered over
  the interface address, all connected; each tailscaled on its own pipe and state; names per
  tailnet not mixed; killing both tailscaled (back in about 20 s) and restarting the daemon kept
  both accounts without a new sign-in; the IPv4 route table unchanged. Headscale 0.29.8 in a WSL
  container (`wslc`, 2026-12-03, published on Windows loopback): two userspace networks signed
  in, one with an auth key (which found and fixed that a key alone never signed a new node in),
  one through the sign-in URL; both connected and saw each other, the account shows the control
  server, and a Let's Encrypt certificate job was refused. The GUI (a development build beside
  the maintainer's installed app, on the test daemon) created a third network, set the control
  server in its settings, signed in through the browser and, after Sign out, with an auth key;
  this found and fixed an empty sign-in title, a signed-in message without the account, and
  key-expiry advice for a key that does not expire. Not run: TUN mode in the
  helper (this computer runs the maintainer's own 0.3.7 helper and Tailscale's app with its
  device, which a test build would replace or which refuses a second TUN). macOS has no tailscaled yet (PLAN.md D1).
- **Window chrome and navigation (2026-12-10, view tests only):** on Windows 11 ARM64 the view
  tests render the window under the title bar macOS 26 and 27 report for a hidden-inset window
  (`Height` 67, `Left` 80, `Bottom` 33): the sidebar's top row, the rail, the top tab bar and the
  pane's header sit on the traffic lights' centre line with no empty band above them, the rail
  starts under the lights, and full screen keeps no room for them; screenshots of every layout,
  light and dark, were inspected. The same tests cover the drag regions, the double click,
  dragging networks into a new order and keeping it, and switching between Sidebar and Top tabs.
  Not run on a Mac: where AppKit draws the lights and the `Bottom` it reports on a real window are
  unconfirmed. Not opened as a native window on Windows or Linux either: the maintainer's
  installed app holds the single-instance lock, so a development GUI could not start beside it;
  Linux's own window buttons are unverified on a real desktop.
- **Handle all DNS checks (issue #6, Windows 11 ARM64, 2026-12-10, signed local build
  installed over 0.6.0):** the helper updated itself from the signed bundle, with an EasyTier and
  a Tailscale network running in it. With this computer's own servers, turning Handle all DNS on
  added the `.` NRPT rule and public names still resolved in 11–154 ms through the DNS Client
  (1–59 ms before). Setting the servers for other names to a TEST-NET address paused it
  (`dns status`: "paused: the servers for other names do not answer"): the `.` rule was removed,
  public names resolved in 2–62 ms, a network's own name still resolved through MyGo DNS, and
  Settings › DNS showed the paused row; asked directly, the resolver answered SERVFAIL after 2 s,
  which every name on the computer got before this fix. Setting the servers back added the `.`
  rule again. Earlier, without administrator rights, the adapter's `Probe` (`DnsQuery`) reached
  the helper's resolver (every probe name in its recent queries) and, with a test resolver the
  rule does not point at, the check paused as `unreachable`. Not run: a link-local IPv6 DNS server
  (this computer has none; covered by `TestDNSServerAddr`), and the reporter's setup with another
  VPN holding DNS.
- **Ordered custom DNS, Secure DNS, independent exit routing and strategies (Windows 11 ARM64,
  2026-12-10, signed local build running with privileged helper in Fusion TUN mode):** verified live
  with an EasyTier network and a Tailscale network connected and global exit set to `none`:
  `selectWindowsUpstreams` prioritized physical default-gateway adapters (`Ethernet 2` metric 25,
  then `Wi-Fi` metric 45) while excluding `EasyTier MyGo` and virtual/WSL `fec0:...` servers;
  `dns all off`/`on` removed and restored only `.` in NRPT cleanly; plain UDP/TCP, hostname DoT
  (`tls://one.one.one.one`, `tls://dns.google`, `tls://dns.quad9.net`), and pooled HTTP/2 DoH
  (`https://cloudflare-dns.com/dns-query`, `https://dns.google/dns-query`,
  `https://dns.quad9.net/dns-query`) answered with loop-free bootstrap and zero `PauseNoAnswer`;
  independent DNS exits routed UDP, DoT, and pooled HTTP/2 DoH through both a Tailscale exit peer
  and an EasyTier exit peer (UDP auto-upgraded to RFC 1035 TCP, with `o-o.myaddr.l.google.com TXT`
  confirming egress via the exit peer's public subnet rather than the host's local subnet) while
  global exit stayed `none`; unavailable exits fell back to direct (`no-global-exit`,
  `network-missing`); same-network exit conflicts and IPv6 literals on EasyTier exits were
  rejected; all four strategies (`fallback`, `strict`, `parallel`, `fastest`) behaved as specified
  (dead primary penalized in `fastest` from ~325 ms down to 27–51 ms); live GUI screenshots
  verified Settings › DNS and the Add DNS server dialog. Not verified live on Linux, macOS, or
  Android devices (cross-compiled and unit-tested).

Until verified on real machines, these are designs that compile and pass vet, not results.
Verified so far on Windows 11 ARM64 (Go 1.27.2 / 1.27.3, no C compiler): the local gate passes, and
`scripts/smoke.sh user` runs a `no_tun` network on the bundled core (v2.6.4, and on 2026-11-21
v2.7.1 including two peered `no_tun` cores and the live adapter test) through the user daemon
and shuts it down through the API. The helper, installed and removed through UAC, runs the same
network for a non-administrator operator while a session is attached (`ctl watch`); uninstalling
removes the service, the binaries, the state and the `EasyTier MyGo` folders under `%ProgramFiles%`
and `%ProgramData%`.

Verified on macOS 27.0.1, Apple M1 (2026-10-16, Go 1.27.2 from Homebrew, EasyTier v2.6.4):

| Check | Result |
|---|---|
| Local gate | Passes, including `CGO_ENABLED=0` |
| Smoke script | `scripts/smoke.sh user` passes |
| User daemon, two `no_tun` networks | Peer over the interface address and connect; live adapter test passes on both cores |
| Crash recovery | `kill -9` of a core → restarted by bounded recovery, back to healthy |
| Lifeline | Pipe EOF stops the cores and the daemon; the socket is removed |
| Packages | `scripts/build.sh` builds the `.app` and the `.dmg` |
| GUI daemon child | In no-privileges mode the `.app` starts the daemon from its resources (socket 0600 under the temporary directory); `kill -9` of the GUI stops the daemon and its core |
| Helper install (`sudo … --operator`) | LaunchDaemon loaded, binaries root-owned, the operator gets write access as a non-root user |
| Helper, Follow GUI | A connected network stays stopped without a session, runs as root with one; ending the sessions stops every core |
| Helper with TUN | Two TUN networks get `utun` devices with their addresses and peer; the devices go away when they stop |
| Helper uninstall `--purge` | Removes the LaunchDaemon, the binaries, the state, the `EasyTier MyGo` folder and the socket directory |
| Daemon tests | `internal/daemon` tests run on macOS too (they used to be Linux-only) |
| Helper reinstall, 0.1.5 → 0.1.6 (2026-10-17) | A 0.1.5 helper left installed but not loaded by the 0.1.5 reinstall: after updating the app to 0.1.6 and one administrator approval, the 0.1.6 install reloads it (launchd `state = running`, version 0.1.6, `ctl.sock` back) and the networks reconnect |
| Helper self-update by code signature (2026-10-17) | Unit test with ad hoc signed copies: a binary satisfying the installed copy's designated requirement is installed; another signature or an older version is refused, the installed files stay and nothing staged is left |
| Code signature (2026-10-17) | `MYGO_SIGN` build: the app, its executables and the `.dmg` carry `TeamIdentifier=982C6JDNCS` with the hardened runtime and verify strictly; the signed daemon runs the signed core (`no_tun` network up); a rebuild keeps the same designated requirement |
| Same computer (macOS 27.2.1 arm64, 2026-12-06) | `TestDarwinLiveBalancer` (simulated peers over `utun7` and `utun8`, balancer on `utun9`): 20 outbound TCP connections distributed `n1=7` / `n2=13`, inbound TCP reply preserved peer address `10.199.1.1` via `SOCK_RAW` + `IP_HDRINCL` + `IP_BOUND_IF`, outbound ICMP `ping` answered, failover sent 0/10 to `n1`/`n2`, and `Close` left zero balancer routes in `netstat` |

Not verified on macOS: the `osascript` prompt from the GUI's install button, helper self-update,
starting in the tray at login (fixed in 0.2.3), automatic app updates, EasyTier mini through
the app, the GUI's appearance (no screenshot was taken), and Tailscale cores of any of the
three macOS sources (MyGo build, Build here, Homebrew; [tailscale-upstream.md](tailscale-upstream.md)).

## Android

The app ([android.md](android.md)) ran on 2026-12-04 on the Android 16 emulator (Play Store
image, arm64, WHPX on Windows 11 arm64), installed from `mygo build` (release APK, 51.1 MB; the
bundle 21.6 MB); no real phone yet. Driven through the app's local API as the app's own user and
through its switch, Quick Settings and Android's settings:

- **EasyTier through the VPN.** A network joined a test peer on the host: 20 of 20 pings
  answered, 1.4 ms. The peer's MyGo DNS name resolved through Android's own resolver at
  `100.100.100.53`, and internet names were forwarded.
- **Both engines at once.** A Tailscale network on the test node's existing identity (moved in
  from the feasibility test app; no new sign-in) reached Running with 10 peers. 20 of 20 pings to
  a tailnet server (28.9 ms) and 20 of 20 to the EasyTier peer (1.4 ms), at the same time; a
  tailnet name resolved through MyGo DNS.
- **Always-on VPN.** After a reboot and after an app update, Android started the app without a
  window and both networks came back.
- **Tile and notification.** Disconnect from the tile stopped both networks; under Always-on the
  interface stayed with MyGo DNS's address only. Tapping the tile again brought both back. The
  tile follows while Quick Settings is open; the notification names the networks.
- **The app's switch** removed one network's addresses from the VPN while the other kept
  running, and added them back. Connecting a second EasyTier network disconnected the first.
- **Every screen, by tapping** (debug APK, the screen read from screenshots): Add network ›
  Join (typed on the keyboard) created a network that connected to the host's test peer (its
  Devices tab: direct, 0.7 ms); Import › Open file read a `.toml` through Android's picker and
  created it; a slot's Change chose another saved network; Edit configuration (form and TOML),
  the network's Exit node, Settings › DNS, Exit node, Trusted Wi-Fi, Apps using the VPN,
  Appearance, Navigation, Language (switching the interface to 简体中文) and About each opened;
  Back closed each; Sign in to Tailscale showed the sign-in link and opened it in Chrome
  (login.tailscale.com).
- **Fixed in the run:** a VPN started without the window (daemon, tile, Always-on) was refused
  until the app was prepared again; IPv6 was blocked while no network had an IPv6 route; a
  Tailscale network restarted in the same process kept reading the stopped node; Disconnect
  under Always-on came straight back; the open tile kept its old state. On the phone's screens:
  Add network's rows, Sign in and most Settings rows did nothing; sheets kept their open state
  in a bool of the frame, so they never showed and the window redrew without end (the freezes);
  Sign in asked for a tailscaled socket, which a node inside the app does not have.
- **On the maintainer's phone** (release APK, 2026-12-04): a new Tailscale network never offered
  its sign-in; it failed with `route ip+net: netlinkrib: permission denied` (the phone denies apps
  netlink, the emulator does not), and the app then closed. Fixed: the engine lists interfaces
  without netlink, and a failed start no longer closes the node's packet socket twice (the second
  close hit whichever file had that number by then; the likely cause of the close). Verified with
  the engine's tests on the emulator, netlink denied by a seccomp filter; not yet on the phone.
- **Power saving and on-demand standby** (debug APK on emulator, 2026-12-05):
  - **Zero-idle background:** With no networks active in the background, per-thread CPU dropped
    from 45 ticks to 0 ticks over 10 s (background frame updates, daemon session pushes, and
    stopped/standby worker timers are paused).
  - **On-demand standby:** Screen off automatically transitioned idle `m52ts` into `standby` after
    30 s (`phone: putting idle network ... into standby`). With both `m52` and `m52ts` in `standby`
    (`tun0` active with routes and DNS suffixes kept), background CPU measured 0 ticks over 10 s
    and sleeping triggered 0 VPN interface rebuilds.
  - **Fallback DNS and targeted wake:** With both networks in `standby`, `example.com` resolved
    via the underlying DNS forwarder in 43 ms while leaving both `standby`;
    `scratch-host.m52.mygo.internal` woke only `m52` and returned `10.144.9.10` in 225 ms;
    `ping -I tun0 10.144.9.10` woke only `m52` with 0 % packet loss (first queued ICMP answered in
    211 ms, follow-up pings 1.26–1.57 ms); `ping -I tun0 100.64.0.1` woke only `m52ts` (10 peers)
    while `m52` stayed `standby` — all with 0 `tun0` rebuilds.
  - **Phone UI screens:** Standby cards, Settings › Power saving, Trusted Wi-Fi (Always-on notice
    and background location warning card), DNS, and Exit node (`this phone` copy) captured and
    inspected.
- **Dual-engine connectivity, EasyTier no-relay toggle & physical phone** (emulator debug APK + host `easytier-core` `100.126.9.20/24` & physical-phone release APK `0.4.2`, 2026-12-05 / 2026-12-06):
  - **Both engines concurrent in one VPN:** Host prefixes (`/32` IPv4, `/128` IPv6) on `tun0` eliminated `table main` `/10` pollution; per-network source NAT (`100.70.119.75 -> 100.126.9.20`) fixed default-source packets from Android so both default and source-pinned pings to EasyTier `100.126.9.10` passed with 0 % loss while Tailscale `m52ts` remained online; concurrent MyGo DNS queries on `100.100.100.53` resolved EasyTier (`etpeer126.et.net.`, `etpeer126.scratchdual.mygo.internal.`) and Tailscale names together.
  - **Default no-relay & flow-aware standby:** Host `easytier-cli route` confirmed `avoid_relay_data = true` by default on Android, flipping via the prominent network-screen relay switch (`Save`/`Apply` via `libeasytier_ffi` `parse_config`, no `exec: no command` error); filtering unsolicited inbound probes and control packets allowed `m52ts` and `scratchdual` to enter standby in ~38 s after screen-off and wake cleanly on ping (5/5 replies, 0 % loss).
  - **Maintainer's physical phone (Beta):** Release-signed APK (`0.4.2`) verified cold-start rendering, dual-engine connectivity, and standby battery consumption acceptable for v0.5.0 Beta release.
- **EasyTier v2.7.1 FFI & VPN status notification toggle/auto-restore** (Android 16 emulator, `0.6.6` APK, 2026-12-14):
  - Built `libeasytier_ffi.so` from EasyTier `v2.7.1` (17.4 MB stripped, 16 KB aligned); Settings › About showed `EasyTier MyGo 0.6.6` / `Bundled EasyTier v2.7.1`; `Test271` parsed config, started in ~0.5 s, obtained DHCP IP `10.126.126.99`, and established `tun0` (`100.100.100.2/32`, DNS `100.100.100.53`).
  - Swiping away the ongoing status notification on Android 16 fired `ACTION_RESTORE_NOTIFICATION` and automatically posted a fresh notification (`0x08896c5c` → `0x08a8df6e`); tapping **Clear all** left the VPN status notification intact; toggling Settings › App › **VPN status notification** off wrote `"hide_status_notification": true` and immediately removed the notification while keeping `tun0` active, and toggling it back on restored the notification (`0x0dd82043`).
  - Always-on VPN + Trusted Wi-Fi dormant sleep policy (`Policy.DecideFor`, `Slept`, `DormantVPN`) is unit-tested; real AP SSID testing remains unrun on the emulator (synthetic Wi-Fi reports no SSID).
- **Not run yet:** revoke by another VPN; trusted Wi-Fi and Wi-Fi only on a real AP (even with
  `ACCESS_BACKGROUND_LOCATION` granted, the emulator's synthetic Wi-Fi reports no `WifiInfo` SSID
  and has no mobile data; policy and `TrustedStayOff` rules are unit-tested); finishing a browser
  sign-in (the login page opened; signing in needs the maintainer's account).

Feasibility was checked before the app, with a debug test APK (both engines in a Go library,
the VPN service in Java, built without Gradle):

- **Both engines under one VPN.** EasyTier runs through `libeasytier_ffi`
  ([easytier-upstream.md](easytier-upstream.md)) and Tailscale through tsnet
  ([tailscale-upstream.md](tailscale-upstream.md)), each on a socketpair. A dispatcher owns the
  VPN's fd and routes each packet by destination. 20 of 20 pings answered on each network, alone
  and at once: EasyTier 1.1 ms to a peer on the host, Tailscale 40–49 ms to a tailnet server.
- **Source addresses.** The VPN interface carries both networks' addresses. Each is added with
  its network's prefix (Tailscale `/10` and `/48`, EasyTier its own), so the kernel picks the
  right source address for each network's routes. With `/32` the first address added is used,
  and Tailscale drops the packets.
- **Rebuilding.** The VPN is rebuilt when an engine's addresses change: establish the new one,
  then close the old fd. The fd from `establish()` is non-blocking. Read it through Go's poller
  (`os.NewFile`); otherwise a blocked read keeps the old interface alive after its fd is closed.
- **Always-on VPN.** After a reboot, Android started the service 1.5 s after
  `LOCKED_BOOT_COMPLETED` (the emulator has no screen lock), with no one touching it; both
  engines and the VPN came up.
- **Foreground service.** Type `systemExempted` with `FOREGROUND_SERVICE_SYSTEM_EXEMPTED` was
  accepted both when the app starts the VPN and when Always-on does.
- **Underlay.** The app is excluded from its own VPN (`addDisallowedApplication`), so the
  engines' sockets use the underlying network without `protect()`.
- **Idle hour** (screen off, unplugged, both engines connected; an emulator does not enter
  real Doze): 14.6 s of CPU time in the hour (0.4 % of one core), no wake locks or alarms held
  by the app, 1.6 MB and about 13,000 packets on the network (the engines' keep-alives).
- **Size.** The debug APK is 16.8 MB; its native libraries are 41 MB unpacked
  (`libeasytier_ffi.so` 21.5 MB, the Go library with tsnet 19.5 MB).

Emulator quirks, not Android behavior:

- **No traffic reaches any VPN.** The emulator puts its default route in the kernel's `local`
  table, which is consulted before Android's per-network rules. The tests routed the networks'
  ranges into the VPN interface in that table, with the source addresses Android's own VPN table
  picks.
- **System restarts.** A VPN that covers system UIDs restarts the framework within a second (the
  display service dies first). The tests limited the VPN to `com.android.shell`
  (`addAllowedApplication`; in the app, `inside` in `phone.json`).
- **adb outside the VPN.** `adb shell` runs as root, so it is outside a VPN limited to the shell
  app.
- **Sign-in dropped.** Tailscale's sign-in request to the control server was dropped silently
  after about 15 idle minutes.

## Known limitations

- The EasyTier core's own RPC portal (TCP on loopback, a port from 25888 up) is reachable by every
  local user, so a local user can query or reconfigure a running core through `easytier-cli`. The
  app's local API is protected; the core's portal is not. Single-user desktops are the target.
- The privileged helper runs cores as root/SYSTEM; its API is limited to the operator and the
  `easytier-mygo` group, and path-valued config options are refused.
- Same computer ([same-computer.md](same-computer.md)): off by default while Beta (`Settings.NoBalance`
  defaults to `true`) and runs exclusively in **Fusion mode** via `internal/netmux` (retiring
  `internal/balancer`'s separate `mygobal0` sidecar TUN). Weighted multi-path selection, failover,
  and discovery dialing through `netmux.DialBackend` are unit-tested; EasyTier `no_tun` +
  `use_smoltcp` inbound TCP forwarding to `127.0.0.1` is verified live on Windows 11 ARM64
  (2026-12-08, v2.6.4); whether Tailscale userspace hands a peer's connection to `127.0.0.1:25880`
  and a live two-computer Fusion spreading run are not yet run.
- Windows has passed `no_tun` networks only; WinTun is untested. macOS TUN (utun) is verified
  through the helper.
- EasyTier mini runs one network at a time (its management port is fixed at 15888, which another
  program may hold) and has no `--check-config`: a mini copy whose document does not load fails at
  start and returns to its previous revision. On Windows, mini ran on its own on ARM64 (the x64
  build, emulated) but not yet through the app.
- Cores marked untested may change their CLI output or config format; the app degrades to
  "status unreadable" without restarting anything, and the previous core can be selected again.
- Unauthenticated GitHub API requests are limited to 60 per hour; release lists are cached with
  their ETag and fetched only on request, by the daily check or by an unattended update.
- The `.deb` does not depend on WebKitGTK (`linux.webview: false` in `mygo.json`).
- Certificates on Windows 11 ARM64 (2026-11-27): the user daemon generated a CA, issued a job with a wildcard and an IP, ran its `cmd` hook, skipped an unchanged job, exported the CA, and `cert trust install` without elevation printed the `certutil` command; the GUI's certificate requests (create a CA, save a certificate with a command, Renew now) ran against the same kind of daemon. Helper approvals: `helper approve-cert` refuses to run unelevated; a daemon in helper mode refused a job with a command (`needs-admin`) and kept one without; `cert job-set` printed the administrator command naming the installed helper's copy; on Linux (WSL) the daemon tests approve, save and run a command and refuse a changed command or a redirected folder. Not run anywhere yet: an approval through a real administrator prompt (pkexec, macOS password, UAC), elevated trust store installs (Windows, macOS, Linux), the certificate views in a native window (only rendered by the view tests), a real Caddy reload.
- MyGo DNS on Windows 11 ARM64 (2026-11-30): an elevated test of the NRPT adapter served on
  `127.0.0.153:53` and wrote one rule for `.mygo.internal`, `.et.net` and a reverse zone beside
  Tailscale's and EasyTier's own rules; `Resolve-DnsName` answered the MyGo, legacy and PTR names
  from it, `www.et.net` through this computer's servers (after a dead first server, which the
  staggered forwarder now skips), unknown MyGo names with "no such name", and other names as
  before; clearing removed only its rule. Not run yet: the whole helper on Windows, macOS
  (`/etc/resolver`, `scutil`), and NetworkManager without systemd-resolved (reported as not
  supported).
- The macOS app is signed but not notarized: Gatekeeper blocks a downloaded copy. Remove its
  quarantine once after copying it to Applications (`xattr -dr com.apple.quarantine
  "/Applications/EasyTier MyGo.app"`), or allow it in System Settings → Privacy & Security.
  Updating from a build signed before the Apple Development certificate (ad hoc) works, but macOS
  asks for its privacy permissions again once; later updates keep them.
- On macOS a helper of 0.1.5 or earlier cannot update itself by code signature (0.1.5 checks the
  bundle manifest; earlier builds are ad hoc signed), so its update asks for administrator
  approval once ([packaging.md](packaging.md)).
- Exit-node OS route management (`internal/exitroute`): `Evaluate`, `NeedsBypass`, `Manager`
  (split default routes `0.0.0.0/1` + `128.0.0.0/1`, fail-open offline grace, orphan cleanup),
  macOS `netstat` parsing, Windows `GetIpForwardTable2` route enumeration, and Linux/macOS
  `CGO_ENABLED=0` builds pass unit tests; live helper route installation and end-to-end exit-node
  forwarding through a real TUN peer have not yet been run on a real machine.
