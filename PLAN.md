# PLAN: multiple engines, Tailscale accounts and one MyGo DNS

The app grows from an EasyTier client into the manager of every network on the computer:
EasyTier, EasyTier mini and Tailscale, several networks and several Tailscale accounts online at
once, one system DNS owned by MyGo, one certificate manager, and later cross-network path choice
and an Android build with a single VPN. The cores stay network engines; profiles, accounts, DNS,
certificates, device identity, routes and policy belong to the daemon.

Source: the maintainer's specification "EasyTier-MyGo 多内核、多账户与统一网络管理扩展规划"
(2026-11-30). Every requirement below comes from it; items that cannot ship in their phase keep
an interface and an acceptance criterion here instead of being dropped.

## Releases

Decided by the maintainer on 2026-11-30:

| Release | Phases | State |
|---|---|---|
| v0.3.5 | Phase 0 and Phase 1, tested | done (MyGo DNS, `doc/en-us/dns.md`) |
| v0.4.0 | Phase 2 (Tailscale, labelled Beta) and Phase 3 as far as built | released 2026-12-03 (the maintainer chose to release here) |
| v0.4.1 | Phase 2 and 3 work after 0.4.0 (macOS Tailscale cores, system Tailscale view, M2.8) | released 2026-12-03 |
| v0.4.2 | Phase 4 (same computer, spreading connections; `doc/en-us/same-computer.md`) | released 2026-12-03 |
| v0.4.x | Phase 2, 3 and 4 leftovers below | |
| v0.5.0 | Phase 5, Android Beta | released 2026-12-06 |
| v0.5.1 | Tray/menu bar icon styles (#5), Same computer default off, and macOS Same computer support | released 2026-12-06 |
| v0.5.2 | MyGo v1.0.0-beta.4 retained signal UI migration and dependency refresh | released 2026-12-07 |
| v0.6.0 | Phase 6: Fusion multi-network mode (Beta; Android default, Desktop opt-in alongside Independent mode), Exit node (Beta), Same computer (Beta) folded into Fusion, macOS exit-node fixes, power efficiency | released 2026-12-08 |
| v0.6.1 | Interface: macOS traffic lights aligned under `TitleBarHiddenInset`, Top tabs as an alternative to the sidebar, networks reordered by dragging, MyGo v1.0.0-beta.10 | released 2026-12-10 |

## Ground rules

- Extend what exists: MyGo native views, the network list, cards, peer list, charts, settings,
  tray, the helper, the local API, `internal/supervisor`, health recovery, apply rollback, signed
  updates, lossless TOML and the installers. No WebView, no second daemon or API beside the
  current ones.
- Do not fork or patch EasyTier or Tailscale; use their supported interfaces. Embedding deeper
  needs its own written case first.
- One owner of system DNS (MyGo, `internal/dnsmanager`). Each profile keeps its own identity,
  credentials, config and state; no profile reaches another network's resources implicitly.
- Each phase runs, tests and rolls back on its own. Docs (en-us and zh-cn), the INDEX rows and
  the ARB catalogs change with the code.

## Behavior-contract decisions

1. **Core updates (decided 2026-11-30, for v0.4.0).** EasyTier and Tailscale cores may check,
   download, verify, install and roll back on their own, but only when the user turns that on,
   separately for each engine, with a per-engine channel (stable or pre-release). Off by default,
   the app checks and notifies. AGENTS.md "Cores. Never download automatically" and the docs
   change with that code.
2. **EasyTier DNS off by runtime projection (decided, shipped in 0.3.5).**
3. **Privileged DNS without new prompts (shipped in 0.3.5,** AGENTS.md "MyGo DNS"); routes of
   several engines in v0.4.0 follow the same rule.
4. **Local API version.** 0.3.5 only added fields and requests (still version 2). v0.4.0 adds an
   engine kind to `NetworkStatus`; a field changing meaning bumps `ProtocolVersion`.
5. **Tailscale code and binaries** are BSD-3-Clause (compatible with GPL-3.0). No published
   trademark guideline: use the name only to say what is supported, no logo, and a "not
   affiliated with Tailscale Inc." line in About and `packaging.md`.

## Phase 0 findings (2026-11-30, from source and live runs)

EasyTier (v2.6.4, v2.7.1): `accept_dns` only starts EasyTier's own resolver; hostnames and
addresses travel regardless, so MyGo DNS builds every record from `node` and `-v peer`
(recorded in `easytier-upstream.md`). Android JNI: `setTunFd(instance, fd)` and several
instances per process; v2.7.1 merges their routes for one `VpnService` TUN.

Tailscale (latest stable v1.104.7):

- **Instances.** `tailscaled --socket --statedir --tun <name>|userspace-networking --port
  --socks5-server --outbound-http-proxy-listen --no-logs-no-support`. Linux: two TUN instances
  conflict (routing table 52, rule priorities 5210–5270, fwmarks and iptables chains are fixed,
  and startup `router.CleanUp` touches the other's state), so **one TUN instance plus any number
  of userspace instances**. Windows: `tailscaled.exe` runs in the foreground as a child of our
  service; `--socket` must be a pipe under `\\.\pipe\ProtectedPrefix\Administrators\`; each TUN
  instance needs its own Wintun name and `wintun.dll`; NRPT/firewall interplay still to check;
  only installers are published, so the binaries come from the MSI or a build. macOS: no
  official standalone `tailscaled`; build from source (BSD-3) or support userspace only.
- **Releases.** `https://pkgs.tailscale.com/{stable,unstable}/?mode=json`; every file has
  `.sha256` and `.sig` (ed25519 over `blake2s-256(file) || len`, keys in `distsign.pub` signed
  by roots embedded in `clientupdate/distsign/roots`).
- **LocalAPI.** HTTP/1.1 + JSON over the socket (`/localapi/v0/...`, header `Tailscale-Cap`):
  `status`, `login-interactive` (URL arrives as `Notify.BrowseToURL` on `watch-ipn-bus`),
  `start` (`ipn.Options{AuthKey, UpdatePrefs}`), `prefs` (`CorpDNS`, `WantRunning`,
  `ControlURL`, `AutoUpdate`), `logout`, `dns-config` (raw tailnet DNS config: resolvers, split
  routes, ExtraRecords; 503 before the first netmap), `dns-query`, `cert-domains`,
  `cert/<domain>?type=pair&min_validity=`. A thin client is realistic; importing
  `tailscale.com` pulls about 550 modules and forces `go 1.27.4`. Decision for v0.4.0: thin
  client with the needed structs copied under their BSD notice, pinned to tested core versions.
- **DNS.** With `CorpDNS=false` Quad100 still answers MagicDNS names and ExtraRecords, and
  `dns-config` still returns the tailnet's config, so MyGo DNS serves `*.ts.net` per instance.
- **Updates.** Disable per managed instance with `AutoUpdate{Check:false, Apply:false}` (set
  explicitly, else the tailnet default is written in); state is a JSON key→bytes store with no
  documented downgrade guarantee: back it up before an upgrade, roll back the binary only.
- **Certificates.** Need MagicDNS and HTTPS enabled in the admin console; Let's Encrypt, 90
  days, CT-logged, rate-limited (`RateLimitRetryAfter`).
- **tsnet.** Several userspace nodes in one process are possible but lose per-process isolation
  and link all of Tailscale into the daemon; keep separate `tailscaled` processes.

OS split DNS: implemented and verified for Linux (systemd-resolved) and Windows (NRPT); macOS
`/etc/resolver` implemented, not yet run on a Mac.

## Phase 1 left for later

- macOS real run of MyGo DNS (`/etc/resolver`, `scutil`), the full helper on Windows, Linux
  without systemd-resolved (now reported as not supported).
- A multi-network acceptance run with two EasyTier networks and a mini copy at once on one
  computer (covered by tests and a one-network real run so far).

## Phase 2: Tailscale engine, sign-in and accounts (v0.4.0)

### Phase 2 design decisions (decided by the maintainer on 2026-12-02)

From the Tailscale v1.104.7 source and release list:

- **D1 binaries.** Linux: the official tgz. Windows: the official MSI, verified (`.sha256`,
  `.sig`) and then unpacked with `msiexec /a` (extract only) for `tailscaled.exe`,
  `tailscale.exe` and `wintun.dll`. macOS: pkgs.tailscale.com ships only the GUI app with its
  system extension (one per Mac, no standalone `tailscaled`), so release CI builds
  `tailscaled`/`tailscale` from the pinned and newest stable tag (`go mod download`, checked by
  sum.golang.org), codesigns them (not notarized) and signs the package with the release key;
  labelled "MyGo build". Never bundled; installed from the core manager (or by unattended update,
  D6). The maintainer added two more (2026-12-03): Build here (the same source compiled on the
  Mac, leaving nothing behind) and Homebrew's tailscaled copied in. Built: `internal/tsbuild`,
  `tools/tsbuild`, `tailscale-macos.yml` ([tailscale-upstream.md](doc/en-us/tailscale-upstream.md)).
- **D2 run modes.** Userspace instances need no privileges anywhere: Linux and macOS
  `--tun=userspace-networking`; Windows also `--windows-mode=dev` with our own pipe name, which
  restricts the pipe to the daemon's own account (the default mode opens it to every local user,
  so the helper uses dev mode too, under `\\.\pipe\ProtectedPrefix\Administrators\`). The
  system-TUN instance runs only in the helper, at most one per computer. Sockets live in 0700
  directories. (Windows userspace verified in M2.4; it also needs unattended mode, see
  tailscale-upstream.md.)
- **D3 device identity (`tailscaled.state`) is never lost.** It is the machine and node keys that
  keep a headless computer online. Persistent 0700/0600 directory per profile; one instance per
  state directory (lock); `--encrypt-state=false` and `--hardware-attestation=false` so a TPM
  reset or a restore cannot invalidate it; backups after sign-in, after key changes and before
  core upgrades (last 5); a state tailscaled cannot read is restored from the newest backup
  (bounded), never silently replaced by a new identity; only deleting the network, logging out
  or `helper uninstall --purge` removes it, each with a warning; a run-mode switch moves (never
  copies) the state between the two daemons over the authorized socket (AGENTS.md "Secrets never
  travel" gains this exception). As built in M2.4: the source deletes its copy once the target
  has written and backed it up, not after the target runs it, because a Follow GUI helper runs
  nothing until the GUI attaches after the switch.
  The UI shows key expiry and recommends disabling it (or tagged, non-ephemeral keys) for
  headless computers. Tailscale's sign-in auth key is used once and never stored.
- **D4 accounts.** One profile = one `tailscaled` = one node identity; tailscaled's own profile
  switching is never used. The accounts page aggregates profiles; the default account is the
  instance holding the system TUN.
- **D5 DNS.** `CorpDNS=false` drops split DNS and global resolvers inside tailscaled, so:
  userspace instances run with `CorpDNS=true` (userspace mode creates no OS DNS configurator)
  and MyGo DNS sends their MagicDNS and split suffixes to that instance's LocalAPI `dns-query`;
  the TUN instance keeps `CorpDNS=false` and MyGo DNS answers names and ExtraRecords from
  `dns-config`, forwarding split suffixes to their resolvers (DoH support added to the
  forwarder). An expired node's names go away at once. A tailnet's global resolvers are off by
  default, and one tailnet may be chosen for all other names; when the chosen exit node (D7) is a
  tailnet node, other names go through its DNS proxy. Two tailnets claiming one suffix is a
  conflict; user rules win. Search domains are shown, not applied.
- **D6 core updates.** Per engine: channel (stable or pre-release) and an unattended-install
  switch, off by default. Unattended install takes the newest release of the channel, untested
  ones labelled, confirms each restarted instance and rolls back binary and state backup on
  failure. `tools/deps check` reports Tailscale too and `tools/deps update` pins its latest
  stable release (maintainer, 2026-12-02: Tailscale is updated, not held back).
- **D7 one exit node for the whole computer.** An exit-node page lists every candidate of every
  running network: Tailscale peers with `ExitNodeOption` (only the TUN instance's are
  selectable; userspace ones serve their proxy only), EasyTier online peers (EasyTier does not
  advertise exit capability: "capability unknown", checked by the exit test) and each EasyTier
  document's `exit_nodes` list as a failover entry. The choice lives in `<state>/exit.json`,
  never in a document: Tailscale through `ExitNodeID`, EasyTier through the started copy
  (`exit_nodes` removed from the others, the chosen node only in the chosen one). Cross-engine
  `exitroute.Lease` enforces it. Migration: exactly one network with `exit_nodes` and auto
  route becomes the choice; several leave it unset with a notice. "Allow LAN access" is a page
  option; acting as an exit stays per network. `accept_routes` is off by default.
- **D8 system Tailscale installs** are detected, never taken over; while one runs with a TUN,
  our TUN instance is refused (its start-up cleanup would break it); userspace ones still run.
- **D9 custom control servers (Headscale)** are an advanced option: HTTPS only (loopback
  excepted), a trust warning, the control host on the card; no Let's Encrypt certificates there;
  pushed DNS can never cover `mygo.internal`.

### Phase 2 milestones (each runs, tests and rolls back on its own)

Verified on the maintainer's Windows 11 computer (2026-12-03, release 0.4.0 and test builds 0.3.11
and 0.3.12): TUN in the production helper (the `MyGo Tailscale` adapter up, connected, 9 peers);
a Tailscale network's sign-in following it between No privileges and Background service, the same
node both ways; NRPT routing of the tailnet's suffixes; several tailnets online in parallel for
hours (two Tailscale tailnets, three Headscale nodes and two EasyTier networks in the test daemon,
beside the helper's TUN network); the exit-node page listing candidates of both engines.

- [ ] M2.5 leftover: a tailnet that requires device approval. Headscale has none (it always
  authorizes), so this needs a Tailscale test tailnet with Device approval turned on in its
  admin console (the maintainer's setting) and a new test node.
- [ ] M2.6 leftover: `tailnet_upstream` (needs a tailnet with global DNS servers).
- [ ] M2.7 leftovers: an EasyTier exit node (needs a peer on another machine offering one), and
  choosing and clearing on the exit-node page across engines.
- [ ] M2.9 leftover: Tailscale's unattended update installing inside the helper (its policy was
  checked there; no newer release has appeared since).
- [ ] macOS Tailscale cores on a real Mac: install a MyGo build from the first `tailscale-macos.yml`
  release, Build here, Homebrew's (user daemon and, with the administrator prompt, the helper),
  and a network running on each; a second Build here with the tools kept, and an automatic
  install that builds here. So far: the CI tool's build installed through the core manager as
  macOS would (WSL), and Build here through a scratch Linux daemon.
- Never uninstall the maintainer's own Windows helper, which is in production, or clear its
  identities (maintainer, 2026-12-03). The `--purge` warning ran on a WSL helper (2026-12-03).
- [ ] Open decision: new EasyTier networks get no device name of MyGo's, so the core picks
  `tun0`…; give them an `etm` name by default? (It would rename the device of existing networks,
  which firewall rules, scripts and Windows network profiles may name.)
- Test nodes (git-ignored scripts; `up` rebuilds and restarts on the same identities): WSL
  `mygo-test` (tailnet A) and `mygo-test-b` (tailnet B) in `.dev/ts-dev.sh`'s daemon
  (`.dev/m210.sh`); Windows `mygo-win-a` and `mygo-win-b` in `.dev/m210-win.ps1`'s daemon
  (`%USERPROFILE%\mygo-m210`). Do not sign them out until all testing is done (maintainer's
  request, 2026-12-02).

### Phase 2 requirements

- Acceptance: several tailnets stay signed in and connected in parallel; no socket, state or
  TUN clashes; DNS per tailnet does not mix; network loss loses no account; default route not
  overwritten; an update verifies its assets and a simulated failure restores the old binary
  and the identities. Met in userspace on WSL and Windows (M2.10), with TUN in the WSL helper
  and with TUN in the Windows helper. Still to run: a real loss of the network (so far killed
  processes and daemon restarts).

## Phase 3: certificates and route coordination (v0.4.0)

Verified on the maintainer's Windows computer (2026-12-03): a Let's Encrypt certificate issued
in the helper with its hook; a private-CA job with its own folder and command approved by
`helper approve-cert`, its hook run and the CA trusted; a certificate created in the GUI for a
Tailscale network; the overlap check reporting a real EasyTier network against a LAN.

- [ ] M3.1 leftover: a sign-in with another account changing the certificate.
- [ ] M3.3 leftovers (the underlay bypass across networks is built and unit-tested): run it with
  an EasyTier exit node (with M2.7's), and a Tailscale TUN network with `accept_routes` in the
  overlap check (needs a tailnet subnet router).
- Acceptance: private-CA and Tailscale certificates issue and renew from one page; permission
  tests pass; switching or stopping networks leaves no wrong DNS or routes.

## Phase 4: one computer across networks, spreading connections (v0.4.2)

Decided by the maintainer (2026-12-03): no pairing and no confirmation; two addresses answering
"I am computer A" with a valid signature are one computer, and this computer's new connections to
either are spread over both networks. Built as described in `doc/en-us/same-computer.md` (the
helper's own adapter and a re-opened connection instead of DNAT, so Windows needs no WinDivert,
which has no ARM64 build). Verified on Linux in network namespaces (`platform-notes.md`).

Left:

- [ ] Windows live run: the helper's WinTun adapter, `IP_UNICAST_IF`, the firewall rule, and a
  real peer (needs the helper installed with administrator rights; ask first, and leave the
  maintainer's production helper alone).
- [ ] A tailnet as the second network in a live run (a TUN Tailscale network beside an EasyTier
  one).
- [ ] Whether EasyTier `no_tun` and Tailscale userspace hand a peer's connection to the answer on
  `127.0.0.1`; record the result in `easytier-upstream.md` and `tailscale-upstream.md`.
- [ ] A killed helper on Linux: its next start removes the rules (`balancer.Cleanup`).
- [x] macOS spreading: implemented in `internal/balancer` (`utun` + `-ifscope` + `SOCK_RAW`/`IP_HDRINCL` reply passthrough; checks macOS `/sbin/route` exit-0 routing-socket errors); live-verified on macOS 27.2.1 arm64 via `TestDarwinLiveBalancer` (2026-12-06: 7/13 TCP spread, inbound reply passthrough keeping peer IP, ICMP echo, 0/10 failover, clean teardown); real two-computer macOS helper run optional. Same computer now defaults to off (`Settings.NoBalance = true`) while Beta.
- Out of v0.4.x: moving existing connections between paths, multipath (MPTCP, QUIC), IPv6.

## Phase 5: Android client, one VPN (v0.5.0)

Asked by the maintainer (2026-12-04): design the interface first, then run the networks through
Android's VPN. Decided by the maintainer (2026-12-04): the phone runs at most **one EasyTier
network and one Tailscale network** at a time, both inside the app's own process, under one
Android VPN. Several networks may be saved; connecting a second one of the same engine
disconnects the first. Built on 2026-12-04 as `doc/en-us/android.md` describes; run on the
emulator (`platform-notes.md`); what is left is below.

### Starting point (checked 2026-12-04)

- **MyGo v0.11.1 builds Android:** `mygo build -platform android` (APK and AAB), native UI with
  the same `ui` package (OpenGL ES), Kotlin native modules and plugins that add manifest entries
  (services), `startHeadless` to run Go with no Activity (what a VPN started at boot needs).
- **This machine:** Android SDK API 36, NDK 30, JDK 17, emulator `Pixel_9a_API_36`; Rust 1.99
  with the `aarch64-linux-android` and `x86_64-linux-android` targets; `cargo-ndk` not installed.
- **EasyTier** publishes no Android library. `easytier-contrib/easytier-ffi` builds from source
  with cargo-ndk (LGPL-3.0). With the `c-abi` feature it exports `run_network_instance(toml)`,
  `set_tun_fd(name, fd)`, `retain_network_instance`, `delete_network_instance`,
  `collect_network_infos` (JSON), `call_json_rpc`, `get_error_msg`; the `ffi-dataplane` feature
  adds user-space TCP and UDP calls. It has no route helper: the VPN's addresses and routes come
  from `collect_network_infos` (virtual IPv4, `proxy_cidrs`).
- **Tailscale:** `tailscaled` cannot open a TUN as an app. Tailscale's own Android app links the
  engine in-process (BSD-3) and hands it the VPN's packets, with the interface list from Java
  because Android 11 restricts netlink.

### Shape

- **One process.** The app holds the GUI, the daemon (`internal/daemon` with an Android host
  kind, the local API in-process), the EasyTier engine and the Tailscale engine. No helper, no run
  modes, no child processes: Android 12 and later limit and kill apps' child processes
  ("phantom processes"), which a VPN cannot afford, and one process wakes the CPU least.
- **EasyTier engine:** `libeasytier_ffi.so` built from the pinned tag with cargo-ndk, loaded with
  `dlopen` by a new `supervisor.Engine`, one instance. It runs the raw TOML document (the same
  documents, forms and apply-with-rollback as the desktop). Status, peers and routes come from
  `collect_network_infos` and `call_json_rpc`, mapped to the same snapshots as `coreadapter`.
  Health and bounded recovery are unchanged.
- **Tailscale engine:** Tailscale's engine linked into the app's Go program (Android build only;
  the desktop keeps its separate `tailscaled`), one tailnet with its own state directory. Its
  LocalAPI is served on an in-process listener, so the thin client, identity backups and browser
  sign-in work as today.
- **One VPN, two engines.** The VPN module (Kotlin native module, a foreground `VpnService`)
  establishes the interface and gives Go the descriptor. A small dispatcher (`internal/vpnmux`)
  reads it and sends each packet by destination:
  - Tailscale: `100.64.0.0/10`, `fd7a:115c:a1e0::/48` and the tailnet's accepted subnet routes,
    through an in-memory device (no copy through the kernel);
  - EasyTier: its virtual range and proxy CIDRs, through a socketpair end handed to `set_tun_fd`;
  - MyGo DNS's address: answered in-process by `dnsmanager.Resolver`.

  With only one network running, the descriptor goes straight to that engine and the dispatcher
  steps aside. Ranges that overlap are refused when the second network starts, with a message;
  only one exit node (either engine's) holds the default route. If EasyTier does not accept a
  socketpair as its TUN, the fallback is its `ffi-dataplane` calls behind a user-space TCP/IP
  stack (gVisor, as `internal/balancer` uses), without ICMP.
- **Underlay:** the VPN excludes this app (`addDisallowedApplication`), so both engines' own
  sockets stay outside it without `protect()`.
- **The VPN interface** is built from the running networks:
  - addresses: both networks' virtual IPv4 and IPv6;
  - routes: the ranges above, plus an exit node's default route;
  - DNS: MyGo DNS's address with the networks' search domains;
  - MTU 1280;
  - per-app include or exclude lists (a setting).

  A change establishes the new interface before closing the old one.
- **Lifecycle:**
  - consent on first connect;
  - a foreground notification with the connected networks and Disconnect;
  - Always-on VPN and its lockdown mode, which start the VPN after a reboot;
  - `onRevoke` stops the networks and says why;
  - while the screen is off, checks wait for events instead of polling;
  - per network: Wi-Fi only, or also on metered networks;
  - **trusted Wi-Fi** (asked by the maintainer, 2026-12-04): on Wi-Fi networks the user lists
    (home, office), the VPN turns off by itself; when the phone leaves them it turns back on with
    the networks that were running. A network the user turned off by hand stays off. Reading the
    Wi-Fi's name needs the location permission (Android 10 and later) and is asked for only when
    the user adds a trusted Wi-Fi; without it the setting says so and does nothing. Always-on
    VPN's lockdown mode blocks traffic while the VPN is off, so the setting explains that the
    two do not go together;
  - a Quick Settings tile.
- **Not on Android in v0.5.0:**
  - run modes and the helper;
  - core downloads and updates (cores ship in the APK and update with it);
  - EasyTier mini;
  - certificates;
  - spreading connections (Same computer);
  - the tray;
  - app self-update (a newer GitHub release is only announced).

### Interface (designed before the engines are wired)

- Material Design 3 Expressive as in MyApps UI (decided by the maintainer, 2026-12-04; Kyokai's
  Android client is the model on MyGo): a floating bottom bar, also on unfolded foldables, with
  an optional side rail on the left or the right. Built in `phone.go` and `phone_theme.go`
  (`gui.md`, "Phones"); dynamic colours wait for the VPN module (M5.2). Laid out for a phone:
  - **Home:** the VPN's state, then two slots, EasyTier and Tailscale. Each slot shows its
    network's state, address, peer count, a traffic sparkline and its switch, or Add when none is
    saved. A slot with several saved networks lets you choose which one runs.
  - **Network:** state, address, peers (as desktop peer rows), traffic chart, Connect or
    Disconnect, Edit, Exit node.
  - **Add network:** EasyTier (name, secret and peers; or paste or import a TOML document) and
    Tailscale (sign in through the browser; control server).
  - **Edit:** the desktop's form and its raw document.
  - **Settings:** VPN (open Android's Always-on settings, apps inside or outside the VPN), DNS,
    Exit node, language and look, About and diagnostics.
- Tablets and foldables in two panes (home beside the network), like the desktop's sidebar and
  pane.
- The deliverable is screenshots of the real MyGo views on the emulator with made-up state (the
  GUI's render tests), reviewed by the maintainer before M5.2. Strings in the four ARB catalogs.

### Phase 5 milestones

- [x] M5.0 Feasibility (2026-12-04, emulator): (a) `easytier-upstream.md` › Android library;
  (b) `tailscale-upstream.md` › Engine on Android; (c)–(f) `platform-notes.md` › Android (both
  engines under one VPN, Always-on after a reboot, `systemExempted`, an idle hour: 14.6 s of CPU,
  no wake locks). Emulator quirks (the `local` table, framework restarts) are recorded there.
- [x] M5.1 Interface design: phone and two-pane layouts with made-up state; reviewed by the
  maintainer 2026-12-04.
- [x] M5.2 Android build (2026-12-04): in-process daemon (host `android`), the VPN module, the
  dispatcher with MyGo DNS at `100.100.100.53`; the EasyTier network end to end on the emulator.
- [ ] M5.3 EasyTier engine: status, peers, routes and traffic run through `collect_network_infos`
  (seen on the emulator). Left: a recovery (an instance that fails) and apply with rollback, run
  on the phone.
- [ ] M5.4 Tailscale engine: runs in the process with the test node's identity, backed up after
  sign-in, together with EasyTier under one VPN (emulator). Left: browser sign-in from the app,
  an exit node (the default route through the VPN).
- [ ] M5.5 Lifecycle: built (Always-on, revoke, network changes, Wi-Fi only, trusted Wi-Fi, apps
  outside or inside, notification, tile). Run on the emulator: Always-on after a reboot and an
  update, the tile's Disconnect and reconnect, the notification. Left, needing a real phone:
  revoke by another VPN, trusted Wi-Fi and Wi-Fi only on real Wi-Fi and mobile data, Doze,
  battery and data use over 24 h.
- [ ] M5.6 Packaging:
  - done: release signing keystore (in the maintainer's secrets store) and the GitHub secrets
    `EASYTIER_MYGO_ANDROID_KEYSTORE`, `…_KEYSTORE_PASSWORD`, `…_KEY_ALIAS`, `…_KEY_PASSWORD`;
    release APK built and signed in CI (`release.yml` › `android` job, `libeasytier_ffi.so`
    built in CI from the pinned tag and cached, `apksigner`-verified); LGPL and BSD notices in
    the APK and About; `README.md`, `android.md`, platform notes, `ci-cd.md`, `packaging.md`, and
    the INDEX rows in both languages;
  - left: optional dynamic colours of `m3Scheme`; report the MyGo v0.11.1 Gradle daemon bug upstream.

Acceptance:

- one EasyTier network and one tailnet connected at once under one VPN on a real phone;
- their names resolve through MyGo DNS;
- switching between Wi-Fi and mobile data keeps them connected;
- on a trusted Wi-Fi the VPN is off, and leaving it brings the same networks back;
- Always-on VPN brings them back after a reboot;
- no traffic outside the networks' routes enters the VPN;
- no secret appears in logs.

### Phase 5 decisions

- **Decided (2026-12-04):**
  - one EasyTier network and one Tailscale network at a time;
  - both engines in the app's process, the Tailscale engine linked in on Android only. This is
    the written case for embedding Tailscale's engine.
- **Decided (2026-12-04), as proposed:**
  - **D1 Distribution:** an arm64 APK on GitHub releases, `minSdk` 29 (Android 10); Google Play
    later (its VPN declaration).
  - **D3 Underlay:** the app excluded from its own VPN (no `protect()`).
  - **D4 EasyTier version on Android:** the pinned stable tag (v2.6.4), as on the desktop; one
    instance needs nothing newer.
  - **D5 Same app:** identifier `com.yuanzhe.easytiermygo`, this repository, and one version
    shared with the desktop.

### Phase 5: from the maintainer's phone test (2026-12-04 – 2026-12-06)

Done on the phone UI, dual-engine connectivity, and battery/standby work: notifications switch,
Import's Create on screen, the all-networks switch, typed trusted Wi-Fi names, Reconnect when
leaving, Always-on VPN & `TrustedStayOff` fix + `ACCESS_BACKGROUND_LOCATION` prompt/banner,
`"this phone"` wording across Android views, fast dual-engine connect (canonical route sorting,
150 ms debounced VPN updates, parallel Android reconcile & concurrent `phoneConnectAll`),
**Zero-Idle Background + On-Demand Standby** (0 ticks / 10 s in 0-network background and Dual
Standby on `emulator-5554`, 30 s screen-off / Doze / 5 min configurable auto-idle sleep, fallback
internet DNS while sleeping, targeted packet/DNS wake with 0 `tun0` rebuilds, Power saving sheet,
and Standby UI cards), cold-start `SurfaceWindow` fix, `libeasytier_ffi` `parse_config`
preflight, default EasyTier `disable_relay_data = true` with prominent switch + flow-aware wake
filtering, and concurrent EasyTier + Tailscale connectivity (`/32`+`/128` host prefixes +
per-network source NAT + non-blocking writes).

Verified on the maintainer's physical phone (2026-12-06): cold-start rendering, dual-engine
connectivity, and standby battery consumption acceptable for v0.5.0 (Beta). Remaining long-term /
environment-specific checks (real-AP `TrustedStayOff` SSID edge cases, 24 h `dumpsys batterystats`)
continue alongside Beta feedback.

## Phase 6: Fusion multi-network mode & macOS Tailscale exit-node fix (v0.6.0 tentative)

Decided by the maintainer (2026-12-08):

- **macOS Tailscale exit-node crash fix:** standalone `tailscaled` on macOS uses `userspaceBSDRouter` (`/sbin/route add/delete`), which breaks `en0`'s global `default` and LAN routes when `ExitNodeID` is toggled/disabled. Independent Mode blocks selecting a Tailscale TUN exit node on macOS (guiding users to Fusion Mode); Fusion Mode runs `tailscaled` in userspace and routes exit traffic cleanly via `internal/exitroute` split defaults (`0.0.0.0/1` + `128.0.0.0/1`, `::/1` + `8000::/1`) + underlay `/32` bypass + MyGo DNS `ExitDNS`.
- **Two cleanly separated network modes:**
  - **Independent Mode (Desktop default):** existing per-network TUN / userspace proxy behavior preserved untouched (plus macOS Tailscale TUN exit guard).
  - **Fusion Mode (Desktop opt-in, Android default):** EasyTier-MyGo owns ONE managed virtual network (`internal/netmux`) — a single TUN in privileged helper / Android VPN, or a single loopback SOCKS5 (TCP+UDP) + HTTP CONNECT proxy in unprivileged mode — forcing all EasyTier and Tailscale engines to run in userspace behind it.
- **Same-subnet merging & explicit priority:** arbitrary concurrent EasyTier and Tailscale networks (including overlapping subnets such as two `10.x.x.0/24` EasyTier networks or multiple `100.64.0.0/10` tailnets) merge seamlessly via Tier-1 O(1) exact peer `/32`+`/128` host routing, Tier-2 longest-prefix CIDR routing, and user-ordered `Settings.NetworkPriority` conflict resolution (with visible conflict badges and DNS-network-hint disambiguation in proxy mode).
- **MyGo DNS stays shared across both modes** (`<host>.<net>.mygo.internal` and unique `*.tailXXXX.ts.net` prevent domain conflicts; Fusion adds priority-aware `PTR`, proxy DNS resolution with network hint, and Android N-network standby wake).
- **Exit node differs by mode:** Independent keeps per-engine exit selection (with macOS Tailscale guard); Fusion provides one unified exit node across all EasyTier and Tailscale networks (split defaults + underlay bypass + `ExitDNS` on Desktop TUN; proxy default in No Privileges; `tun0` default on Android).
- **Same computer (Beta) moves exclusively into Fusion Mode:** reuses `internal/samehost` (port 25880 discovery/signature), dials peers via `netmux.DialBackend` (working in both Privileged TUN and No-Privileges SOCKS5), spreads connections inside `netmux`, and retires `internal/balancer`'s separate `mygobal0` sidecar TUN.
- **Desktop vs. Android process architecture:** Desktop keeps stock child processes (`easytier-core`, `tailscaled`) bridged to `netmux` (never bundling Tailscale on Desktop); Android consolidates in-process (`libeasytier_ffi.so` + `tsnet` via zero-syscall `memTun`, pure L3, zero gVisor) and lifts the 1+1 network cap to arbitrary N concurrent networks.
- **Extreme simplicity & power efficiency:** 0-alloc / lock-free `atomic.Pointer` `RouteTable` hot path, zero-syscall `memTun` on Android, 0-tick N-network standby, disarmed idle tickers in `same.go` and `dnsmanager`, push-based `WatchIPNBus` for Desktop Tailscale, and `Request.Hidden` slow polling on desktop tray.

### Phase 6 milestones

- [x] M6.0 Safety guard & idle-ticker power fixes: macOS Independent Mode Tailscale TUN exit-node guard (`exit.go`, `supervisor/tailscale.go`); disarm idle 2 s `same.go` ticker and 60 s `dnsmanager` retry ticker.
- [x] M6.1 `internal/netmux` core + daemon mode boundary: cross-platform lock-free `RouteTable` (`50.56 ns/op, 0 B/op, 0 allocs/op`), stateless `FusionIPv4`/`FusionIPv6` NAT + stateful fallback, generalized N-network `wake.go`, `NetworkMode`/`NetworkPriority`/`FusionProxy`/`RouteConflict`/`BalanceNeedsFusion` in `localapi` v2, priority-aware `dnsmanager` `PTR` + `ResolveHost`, and separated `daemon/mode_{independent,fusion}.go`.
- [x] M6.2 Android default Fusion Mode & `MemTun`: replaced `tsengine`'s `AF_UNIX` `pairTun` with zero-syscall in-process `MemTun`, removed 1+1 cap (`disconnectSameEngine`), retired `internal/vpnmux`, wired `phonehost` to `netmux` for N concurrent networks with 0-rebuild standby, and updated phone UI to an N-network `ui.For` list + conflict banner + Priority screen (`phone_pages.go`). (Cross-compiled for `android/arm64` & unit/UI-tested; live run on Android emulator/device left.)
- [x] M6.3 Desktop Fusion No-Privileges proxy & integrated Same Computer: userspace projection for EasyTier & Tailscale (`ExitNodeID` enabled in Fusion), single SOCKS5 (TCP+UDP) + HTTP CONNECT proxy (`netmux/proxy.go`) with DNS-network-hint disambiguation, Same Computer folded exclusively into Fusion (`netmux.DialBackend` + `netmux.SetComputers`), live verification on Windows 11 ARM64 against 4 real `easytier-core.exe` v2.6.4 peers sharing `10.126.126.0/24` (also proving `--no-tun --use-smoltcp` natively forwards inbound virtual TCP to `127.0.0.1:<port>`), and Desktop GUI/CLI (`easytier-mygo-ctl fusion`).
- [x] M6.4 Desktop Fusion Privileged single TUN, safe macOS exit node & `WatchIPNBus`: single MyGo TUN + thin gVisor stream bridge (`netmux/bridge.go`, `tun_{linux,darwin,windows}.go`), `exitroute` split defaults + cross-network underlay bypass + `ExitDNS`, retired `internal/balancer`, push-based `WatchIPNBus` + desktop hidden-window `IdleInterval` (30 s) slow polling. (Unit-tested & cross-compiled for linux/darwin/windows; live elevated helper TUN / real Mac exit-node run left.)
- [x] M6.5 Documentation (`doc/en-us/` & `doc/zh-cn/`), 4-language ARB catalogs (`en`, `zh-Hans`, `zh-Hant`, `ja`), live multi-network verification on Windows ARM64 (leaving existing WSL/Windows/Android Tailscale credentials untouched), and full local verification gate.
- [ ] Phase 6 hardware follow-ups (optional before/after `v0.6.0` tag): live macOS helper Fusion TUN + Tailscale exit-node toggle (confirming Wi-Fi stays intact), live Linux/Windows elevated helper Fusion TUN + two-computer Same Computer spreading, and live Android N-network Fusion APK run on emulator/phone.

## Next step

Confirm `v0.6.0` version bump, tagging, and pushing with the maintainer, then run hardware follow-ups on macOS / Android as available.
