# Architecture

On macOS, adding a route never removes another route first. Removal supplies the recorded interface or gateway and reports routing socket failures even if the command exits successfully. An already absent route counts as cleared.

Fusion checks the current attachment after a blocked packet read returns. Replacing the host TUN, replacing a network link, sleeping or removing a network invalidates the old reader. A packet queued for wake is discarded if a priority change moved the destination to another network. New packets use the new priority immediately.

Exit routes are journaled before the first kernel change, including the first half of a split default. The manager checks the current routing table on wake, preserves pre-existing host routes and retries missing managed bypasses. An unsuccessful removal keeps the recovery record and the active manager's lease. Startup and subsequent cleanup can retry it. A replacement TUN waits until the previous split default has been removed. Two working preconfigured halves can be used without taking ownership. A single unowned `/1` is a conflict even on the selected TUN, because the backend installs and removes both halves together.

When changing TUNs, the manager removes the old split default from its journal as soon as the kernel confirms removal. This also applies when the next TUN already has both routes and no new installation is needed. A failed journal update is reported and retried without deleting routes from the old adapter again.

When the physical default gateway or adapter changes, the manager compares each live `/32` with the **previous** route in its journal. A matching bypass moves to the new gateway in the same reconciliation. If another route already covers that host, the manager withdraws its old path and leaves the other route outside the journal. On Linux, removal includes the original metric so that a parallel route to the same destination with a different metric survives cleanup.

## Processes

| Process | Binary | Runs as | Role |
|---|---|---|---|
| GUI | `easytier-mygo` | the user, never elevated | Window, tray, settings. A client of the daemon; holds no network state of its own. |
| Daemon | `easytier-mygo-svc` | the user (no-privilege mode) or root/SYSTEM (privileged helper) | Owns network profiles, starts one engine process (`easytier-core` or `tailscaled`) per running network, monitors health, performs bounded recovery, answers the networks' names (MyGo DNS), recognizes computers seen on several networks and spreads connections to them ([same-computer.md](same-computer.md)), serves the local API. |
| Core | `easytier-core` + `easytier-cli` | inherited from the daemon | The EasyTier network itself and its management CLI, always a matching pair from one release. |
| Tailscale | `tailscaled` (+ `tailscale`) | inherited from the daemon | One per Tailscale network, with its own socket, state and port; never Tailscale's own installation ([tailscale-upstream.md](tailscale-upstream.md)). |
| Control CLI | `easytier-mygo-ctl` | the user | Scriptable client of the local API. |

The daemon runs in one of two privilege contexts, chosen by the run mode
([run-modes.md](run-modes.md)): a user-level child of the GUI, or the privileged helper registered
once with the operating system. The API and behavior are the same in both; only authorization,
paths and lifetime differ. On Android the GUI, the daemon and both engines run in the app's one
process, under one VPN ([android.md](android.md)).

## Packages

| Package | Role |
|---|---|
| `internal/health` | Side-effect-free health engine: verdicts, causes, bounded recovery decisions. |
| `internal/configdoc` | Raw TOML documents: revisions, conflict-checked atomic saves, backups, lossless form projection. |
| `internal/coreadapter` | Typed, bounded wrapper around `easytier-cli` output with error classification. |
| `internal/tailscaleadapter` | Thin, bounded client of one tailscaled's LocalAPI with error classification ([tailscale-upstream.md](tailscale-upstream.md)). |
| `internal/telemetry` | Counter samples to rates and a sequenced ring of curve points; gaps and resets stay visible. |
| `internal/localapi` | The versioned newline-delimited JSON protocol over a local socket, sessions, peer-credential authorization. |
| `internal/tsdoc` | Tailscale network documents: validation, the preferences the daemon enforces ([configuration.md](configuration.md)). |
| `internal/tsstate` | A Tailscale network's device identity: backups, restore before a start, moves between the daemons. |
| `internal/systs` | Tailscale's own installation on this computer, detected read only: installed, version, running, network device ([run-modes.md](run-modes.md)). |
| `internal/tsbuild` | Compiles tailscaled and the CLI from Tailscale's tagged source in an isolated scratch environment (macOS cores: release CI and Build here) ([tailscale-upstream.md](tailscale-upstream.md)). |
| `internal/profiles` | Network store: raw documents, metadata (engine and Tailscale version pin included), run intent, frozen applied revisions. |
| `internal/supervisor` | One worker per network: engine process, checks, bounded recovery, apply with rollback, traffic. The engine-specific parts sit behind `supervisor.Engine`: EasyTier (full and mini) and Tailscale; the engine runs as a child process, or on Android as a library in the process (`runner`). |
| `internal/daemon` | The host: workers, run-mode decisions, cleanly separated Independent vs Fusion network modes (`mode_independent.go`, `mode_fusion.go`), sessions, API handlers. |
| `internal/helper` | Installing, removing and inspecting the privileged helper (Linux: systemd). |
| `internal/bundlesig` | Signing and verifying the app bundle the helper updates itself from (Linux, Windows; macOS checks the code signature); verified files are returned as bytes, never re-read. |
| `internal/sdnotify` | systemd notifications and socket activation. |
| `internal/certmanager` | Private CA, TLS certificates for network names, Let's Encrypt certificates through a Tailscale network's tailscaled, renewal, hooks, system trust store ([certificates.md](certificates.md)). |
| `internal/exitroute` | OS default-route inspection, managed split default routes (`0.0.0.0/1`, `128.0.0.0/1`), underlay `/32` bypass routes, orphan cleanup, and exit-node internet probes. |
| `internal/routemap` | Ranges the running TUN networks route into this computer that overlap a local network or each other; reported, never changed ([configuration.md](configuration.md)). |
| `internal/dnsmanager` | MyGo DNS: the names of every running network, tailnets' own names and split DNS, the resolver and forwarder (plain DNS and DNS-over-HTTPS), and routing this computer's DNS to it (systemd-resolved, NRPT, resolver files) ([dns.md](dns.md)). |
| `internal/samehost` | This computer's ID, the answer on port 25880 that proves which computer owns an address, asking and probing peers ([same-computer.md](same-computer.md)). |
| `internal/netmux` | Fusion multi-network multiplexer: lock-free `atomic.Pointer` `RouteTable` (Tier-1 peer host routing, Tier-2 longest-prefix CIDR routing with explicit `NetworkPriority` and conflict tracking, Tier-3 exit fallback), stateless `FusionIPv4`/`FusionIPv6` NAT, generalized N-network Android standby/wake, Desktop single-TUN gVisor bridge (`etmygo0` / `utun` / `EasyTier MyGo`), auto-detecting SOCKS5 (TCP+UDP) + HTTP CONNECT proxy with DNS-network-hint disambiguation, and integrated Same Computer connection spreading. |
| `internal/phonehost` | Android: the daemon in the app's process, the VPN it builds over `netmux`, the phone's own settings (trusted Wi-Fi, Wi-Fi only, apps outside) ([android.md](android.md)). |
| `internal/androidvpn` | Android's `VpnService`, notification and Quick Settings tile, as a MyGo native module in Kotlin. |
| `internal/etffi` | EasyTier's C library (`libeasytier_ffi.so`) opened on Android. |
| `internal/tsengine` | Tailscale's engine (tsnet) inside the process, Android only, bridged to `netmux` via zero-syscall `MemTun`. |
| `MyGo-Helper/fsutil` | Atomic writes (including `os.Root`-scoped writes), JSON documents, bounded symlink-safe reads, trusted OS executable lookup, and administrator-only path/ACL enforcement. |
| `internal/gui` | The GUI: daemon connection, session, views, tray. |
| `internal/version` | The single product version. |
| `third_party` | The embedded EasyTier release manifest. |
| `tools/deps` | Upstream pin maintenance and bundled-core download. |

A network runs when the user wants it connected **and** the run mode allows it: a GUI session is
attached, or the helper is in background mode. Each running network has its own core with an
explicit management port allocated from 25888 upwards. Applying a saved document first runs the
core's `--check-config`, then restarts the core with a frozen copy; if the new revision fails within
the confirmation window (30 s), the worker returns to the revision that was running.

Checks run every second while a session displays the network (or while its core is not healthy),
every 10 s when a visible window shows another network, and every 30 s (`IdleInterval`,
`Worker.SetIdle`) when all desktop sessions are hidden in the tray (60 s on Android background); one
`node` and one `-v peer` query feed both health and traffic, while Desktop Tailscale engines also
subscribe to `WatchIPNBus` so state, peer, exit, and login transitions trigger immediate refreshes.

## Performance

Targets: with the dashboard open and refreshing every second, the daemon and GUI together use at
most 5 % of one core per network; hidden in the tray, at most 1 %. Sessions receive changes as
pushed increments (at most every 500 ms), the curve lives in a fixed ring buffer, and one
`node` plus one `-v peer` query feeds both health and traffic. Measured values are in
[platform-notes.md](platform-notes.md).

## Cores

The daemon runs the core selected in its settings: the bundled one (default), an official release
it downloaded on request, or a custom build. `internal/cores` reads the release list from the
GitHub API (cached with its ETag), downloads on request or by an unattended update (below), verifies the published SHA-256, and
unpacks UPX-packed executables with the bundled `upx`. Each core lives in `<state>/cores/<tag>/`
with its matching CLI. Switching cores restarts running networks on the new core. Versions in
`third_party/easytier.json` → `tested` are labeled tested. The privileged helper downloads official
cores itself; a custom build for the helper is added only through
`easytier-mygo-svc helper add-core` with administrator approval.

EasyTier mini ([easytier-upstream.md](easytier-upstream.md)) is optional and
never bundled: the core manager downloads it from `EasyTier/easytier-mini` together with the
same-tag `easytier-cli` of the full release, both verified, into `<state>/cores/mini-<tag>/`. It is
never the selected core. A network runs on it only when it was created as a mini copy
(`profiles.Profile.Mini`, `network.mini-copy`); such networks always use the newest installed
mini, ignore core switches, start with `-c` alone on mini's fixed port 15888, are checked by
`configdoc.Parse` instead of `--check-config`, and run one at a time (`Daemon.checkMini`). The
original network stays as it was.

Desktop Tailscale cores ([tailscale-upstream.md](tailscale-upstream.md)) are installed separately and live
apart, in `<state>/cores/tailscale/<version>/` (tailscaled, tailscale, and `wintun.dll` on
Windows), so EasyTier core lists and switches never see them. The core manager installs a version
on request from pkgs.tailscale.com (`Manager.InstallTailscale`): the package's published SHA-256
must match and its distribution signature must chain to the root keys pinned in
`third_party/tailscale.json`. Linux uses the tarball; Windows the MSI, unpacked with
`msiexec /a` (extraction only); macOS has no official standalone tailscaled. Installing a version
keeps the others, so a network can be rolled back to one. A Tailscale network runs on the version
it is pinned to (`network.core`, `profiles.Profile.TailscaleCore`) or else on the newest installed
one; installing a version moves the unpinned networks to it one at a time, each identity backed up
first, and a version a network uses cannot be removed. EasyTier core switches never touch
Tailscale networks. The helper downloads and verifies Tailscale cores itself, as it does
EasyTier's.

The GUI and CLI use MyGo local protocol **2**. Tailscale core lists, releases and `cores.updates`
carry one optional `tailscale_api` object with the adapter's `version` (`v0`) and `reference`
(`1.106.6`). This also works for an empty installation. Only EasyTier returns the `tested`
boolean, including explicit `false`. The daemon ignores an old Tailscale `untested` flag while
retaining the update record and failed-version guard. `ts-cores`, `ts-releases`, `tailscale cores`,
`tailscale releases` and `updates` report the contract. A `computers` entry can also carry an
optional `display_name` while its original `name` and `id` remain intact.

Core updates (PLAN.md D6) have a policy per engine in the daemon's settings
(`Settings.EasyTierUpdates`, `TailscaleUpdates`): a channel (stable, or pre-releases too: EasyTier's
pre-releases, Tailscale's unstable track) and an unattended-install switch, off by default. Off,
nothing is downloaded: the GUI's daily check reads the channel's releases and notifies once per
version. On, the daemon (`Daemon.runCoreUpdates`) checks once a day, two minutes after it starts
and at once when the switch is turned on, and installs the channel's newest release when it is
newer than what runs (never a downgrade). EasyTier: it is installed and selected like a choice in
Settings, and every EasyTier network that was up must come up again on it within two minutes;
otherwise the previous core is selected again. A selected custom build is never replaced, and
EasyTier mini is not updated this way. Tailscale (only while a version is installed): the
unpinned networks move to it one at a time, each confirmed; when one fails, every moved network
goes back to the previous version with the identity backed up before the change
(`Worker.RollBackBinaries`, `tsstate.Identity.Restore`). The daemon removes the new version only after every rollback succeeds. A
rollback of either engine starts every network that should run on the previous version at once,
also one whose process the failed version left exited. A version that was rolled back is skipped until a newer one appears; a failed download is tried
again the next day. What each engine last did is in `<state>/core-updates.json` (`cores.updates`).

The worker waits for the old daemon to exit before taking the upgrade snapshot, including its final writes. A damaged identity or a failed backup blocks the switch. A rollback to the current pair leaves the identity alone. A failed restore keeps the backup available for another attempt. Repeated clock readings cannot overwrite earlier copies. If a request ends partway through a change, recovery has its own deadline. The result includes any rollback failures. A failed pin leaves the old choice in place.

The core manager protects each worker's actual executable as well as the selected or pinned release. It treats the optional `v` in Tailscale versions consistently and reserves storage directory names across case variants. During a core change, profile creation, removal and identity changes report busy. Manual stops remain available. Each restart clears old addresses, peers and traffic rates. A local fault, an unresponsive process or a failed observation cannot confirm an upgrade.

Desktop mode changes wait for every old worker to stop before replacing the worker set. A Windows helper update verifies the bundle before stopping workers and requires successful stops before replacing files. A failed transition keeps the original workers available and reapplies stored intent. A successful Windows update keeps the cores stopped until service restart.

An engine's automatic installs run at any time (a day after its last check) or within an hour of
the computer's local time (`CoreUpdatePolicy.Daily`, `Hour`; `updateDue`); the loop looks every ten
minutes, so a run of a few minutes never skips an hour. When both engines are due together,
EasyTier goes first and Tailscale after it, each confirmed or rolled back before the next starts.
`cores.updates` also reports `Running` and `Next` (when the next check is due, `nextUpdate`), and
the GUI's own automatic install waits while one runs or is due within 15 minutes (`coresHold`), so
restarting for an app update never cuts a core update short. A daemon that is not running in its
hour waits for the next day.

## Local API

- Transport: a Unix domain socket (named pipe on Windows planned); newline-delimited JSON with a
  `version` field. One request per connection, except a session (`session.attach`), which keeps
  its connection and receives pushed frames (network statuses, new traffic points, new events) at
  most every 500 ms. Errors carry a code (`not-found`, `conflict`, `invalid-config`,
  `needs-helper`, …).
- `localapi.ProtocolVersion` is checked by both sides. Enums cross the socket as names. Changing a
  field's meaning requires a version bump; added fields and requests do not (0.2.4 added
  `network.mini-copy` and the mini fields within version 2, 0.3.5 the `dns.*` requests,
  `NetworkStatus.DNSZone`, `PeerInfo.DNSName` and `PeerInfo.IPv6`, 0.4.0 `NetworkStatus.Engine`
  and `CorePin`, `PeerInfo.Offline` and `OS`, `Request.Engine` (Tailscale networks and cores)
  and `Request.Identity`, the `network.core` and `network.identity` requests, `tailscale.login`
  (`Request.Login`, `Response.Login`), `tailscale.logout` and `NetworkStatus.Tailscale`,
  `PeerInfo.NodeName`, `NetworkDetail.Tailnet` and the DNS setting `tailnet_upstream`, the
  `exit.list` and `exit.set` requests (`Request.Exit`, `Response.Exit`), `PeerInfo.NodeID` and
  `ExitOption` and `TailnetDNS.ExitDNS`, the update policies `Settings.EasyTierUpdates` and
  `TailscaleUpdates` (with `Daily` and `Hour`) and the `cores.updates` request (`Response.Updates`,
  with `Running` and `Next`), `NetworkStatus.Overlaps`, and after 0.4.0 `Request.Build` (build a
  Tailscale version here) with `cores.add` for Tailscale (Homebrew's) and the Tailscale core
  sources `mygo-build`, `built-here` and `homebrew`, then `Settings.KeepTailscaleBuild`,
  `CoreUpdatePolicy.Build` and `Response.BuildTools`, and in 0.4.2 the `computers` request
(`Response.Computers`), `PeerInfo.Computer`, `Settings.NoBalance` and `NoBalanceComputers`
([same-computer.md](same-computer.md)); then `network.sleep`, `network.wake`, `StateStandby` (`standby`), and `Request.Hidden` for Android on-demand standby and background push suppression; and in 0.6.0 `NetworkMode` (`independent` / `fusion`), `Settings.NetworkMode`, `Settings.NetworkPriority`, `Settings.FusionProxy`, `Info.Fusion`, `Push.Fusion` (`FusionStatus`, `RouteConflict`), and `BalanceNeedsFusion`;
  an older daemon answers
  a new request with "unknown request").
- Authorization comes from the operating system's peer credentials, never from the request body.
  A default-deny operation allowlist, read/write tiers, and elevated-admin checks (rejecting
  Windows restricted/AppContainer/low-integrity tokens and Linux PID-reuse group spoofing) protect
  this application's control entry point.
- The core's own `--rpc-portal` (TCP on loopback) is a separate entry point reachable by local
  users; this application does not claim to close it.

## Cross-cutting rules

Deleting a network requires a confirmed worker stop. Keep the profile and identity available
for retry if stopping or committing the profile list fails. A failed settings write leaves the
previous core selection and run mode in memory. If the operating system already changed the
background setting, request its previous value and report any failure to restore it.

- **Health semantics are the product contract** — see [health-monitoring.md](health-monitoring.md).
- **Never show stale data as current.** Every snapshot carries its sample times; the GUI marks
  stale data and lost connections.
- **Secrets never travel.** `easytier-cli node` returns the raw TOML including `network_secret`;
  it is blanked before anything is cached, logged or sent over the API. Event details are scrubbed
  before they are stored. A Tailscale network's identity (`tailscaled.state`, private keys) stays
  in its directory; the only exception is a run-mode change, which moves it to the other daemon
  over the authorized local API (`network.identity`, then `network.create` with it), after which
  the source deletes its copy. tailscaled's output has sign-in URLs and keys removed before it
  reaches `core.log`.
- **Configs are raw documents** — see [configuration.md](configuration.md).
- **One instance per core.** Multi-instance CLI output is reported as `ErrMultiInstance`, never
  misparsed.
