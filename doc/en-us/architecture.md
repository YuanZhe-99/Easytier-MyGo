# Architecture

EasyTier MyGo splits unprivileged user interaction from network lifecycle management: a stateless native GUI and a scriptable CLI communicate over a local IPC socket with a background daemon that supervises EasyTier and Tailscale engines, evaluates health, manages DNS and exit routing, and issues local TLS certificates.

## Processes

| Process | Binary | Runs as | Role |
|---|---|---|---|
| **GUI** | `easytier-mygo` | Current user (never elevated) | Window, tray Quick panel, onboarding tour, and Settings UI. Pure client of the daemon; holds no authoritative network state of its own. |
| **Daemon** | `easytier-mygo-svc` | Current user (No privileges) or `root` / `LocalSystem` (privileged helper) | Owns network profiles, spawns one engine process per connected network, runs health probes and bounded recovery, serves MyGo DNS, manages Fusion routing and exit routes, recognizes MyGo devices and services ([same-computer.md](same-computer.md)), serves the isolated App Network Assistant ([app-assistant.md](app-assistant.md)), and exposes the local API. |
| **EasyTier Engine** | `easytier-core` + `easytier-cli` | Inherited from daemon | Runs one EasyTier mesh instance per connected profile; always executed as a version-matched pair from the same release. |
| **Tailscale Engine** | `tailscaled` (+ `tailscale`) | Inherited from daemon | Runs one isolated Tailscale instance per connected profile with dedicated state, socket/pipe, and UDP port ([tailscale-upstream.md](tailscale-upstream.md)). |
| **Control CLI** | `easytier-mygo-ctl` | Current user | Scriptable command-line client for every local API operation. |

On desktop (Windows, macOS, and Linux), the daemon runs either as a user-level child process of the GUI (**No privileges** mode) or as an OS-registered system service (**Follow GUI** and **Background service** modes; [run-modes.md](run-modes.md)). Both expose the exact same local API and state machine; only privilege boundaries, state paths, and process lifetime differ.

On **Android**, the GUI, daemon, `libeasytier_ffi.so`, embedded Tailscale (`tsnet`), and the App Network Assistant (`BridgeService`) run together inside a single app process — operating either behind one Android `VpnService` (`tun0`) or in pure-userspace coexistence mode alongside third-party VPNs ([android.md](android.md), [app-assistant.md](app-assistant.md)).

## Packages

| Package | Responsibility |
|---|---|
| `internal/health` | Side-effect-free health state machine: verdicts, fault attribution, and bounded recovery budgets. |
| `internal/configdoc` | Raw EasyTier TOML documents: SHA-256 revisions, conflict-checked atomic saves, rolling backups, and lossless span-rewriting form projection. |
| `internal/coreadapter` | Typed, timeout-bounded wrapper around `easytier-cli` JSON output with structured error classification. |
| `internal/tailscaleadapter` | Thin, timeout-bounded HTTP client for `tailscaled` LocalAPI v0 with error classification and secret redaction ([tailscale-upstream.md](tailscale-upstream.md)). |
| `internal/telemetry` | Monotonic byte-counter differentiation and fixed-capacity ring buffers for traffic charts; gaps and counter resets remain explicit. |
| `internal/localapi` | Versioned newline-delimited JSON protocol over `AF_UNIX` sockets, streaming sessions, peer-credential inspection, and default-deny access tiers. |
| `internal/tsdoc` | Tailscale network TOML schema validation and enforced preference projection ([configuration.md](configuration.md)). |
| `internal/tsstate` | Tailscale device identity (`tailscaled.state`): rolling backups, pre-start integrity checks, cross-daemon transfers, and Windows SID adoption. |
| `internal/systs` | Read-only detection of any standalone system Tailscale installation on Windows, macOS, or Linux. |
| `internal/tsbuild` | Hermeitc compilation of `tailscaled` and `tailscale` from tagged upstream source (used by macOS release CI and in-app **Build here**). |
| `internal/profiles` | Persistent network store: raw documents, engine kind, core version pins, desired run state, and frozen applied revisions. |
| `internal/supervisor` | Per-network worker supervising an engine (`supervisor.Engine`: desktop child process or Android in-process library), probes, 30-second apply confirmation with automatic rollback, and crash recovery. |
| `internal/daemon` | Top-level coordinator: worker lifecycle, privilege and network-mode transitions (`mode_independent.go`, `mode_fusion.go`), session push coalescing, and API handlers. |
| `internal/helper` | Installation, inspection, removal, and verified self-update of the privileged system helper across Windows SCM, macOS `launchd`, and Linux `systemd`. |
| `internal/bundlesig` | Ed25519 (and optional ML-DSA-65) manifest signing and verification for helper installations, self-updates, and macOS Tailscale packages. |
| `internal/sdnotify` | Linux `systemd` readiness notifications and socket activation support. |
| `internal/certmanager` | Built-in private CA, Let's Encrypt issuance via Tailscale, atomic certificate renewal, OS trust checks, and administrator-approved reload hooks ([certificates.md](certificates.md)). |
| `internal/exitroute` | Crash-journaled split default routes (`0.0.0.0/1`, `128.0.0.0/1`), physical-gateway `/32` underlay bypass reconciliation, and exit reachability probes. |
| `internal/routemap` | Read-only detection of CIDR route overlaps between active TUN networks and local physical interfaces. |
| `internal/dnsmanager` | MyGo DNS: cross-network name registry, UDP/TCP/DoT/DoH forwarder with per-server direct/exit routing and strategies, and OS DNS integration ([dns.md](dns.md)). |
| `internal/samehost` | Unified `4x4` `NodeID` + Ed25519 computer identity, port-25880 cryptographic ownership & local service proofs, and multi-path peer latency probing ([same-computer.md](same-computer.md)). |
| `internal/appbridge` | App Network Assistant (`mygo-netbridge/v1`) server: isolated desktop `bridge.sock` and Android `Os.socketpair` connections, zero-secret network/peer snapshots, local service registry, standby wake leases, SOCKS5 TCP/UDP streams, and inbound virtual port forwarding ([app-assistant.md](app-assistant.md)). |
| `internal/netmux` | Fusion multi-network L3 multiplexer: lock-free `atomic.Pointer` `RouteTable` (Tier-1 peer host routes, Tier-2 priority CIDR routes, Tier-3 exit route), stateless RFC 1624 NAT, conflict-aware address selection, desktop native (`wireguard-go`) and [sing-tun](https://github.com/SagerNet/sing-tun) TUN adapters, Android non-VPN gVisor `UserspaceStack`, auto-detecting SOCKS5 + HTTP CONNECT proxy, Android N-network standby/wake, and Same computer connection spreading. |
| `internal/phonehost` | Android in-process daemon host, `VpnService` and non-VPN userspace hub reconciliation, standby wake-lease gating, and mobile network policies (Trusted Wi-Fi, Wi-Fi only, per-app VPN, on-demand standby). |
| `internal/androidvpn` | MyGo Kotlin native module implementing Android `VpnService`, `BridgeService` (Binder `Os.socketpair` + multi-cert SHA-256 allowlist), `MyGoIdentityProvider` (`4x4` `NodeID` consensus), foreground notification, Quick Settings tile, boot/replacement receiver, and sticky session recovery. |
| `internal/etffi` | Pure-Go `dlopen` binding to EasyTier's Android native library (`libeasytier_ffi.so`). |
| `internal/tsengine` | Android in-process Tailscale engine (`tsnet`) bridged to `netmux` via zero-syscall `MemTun`. |
| `MyGo-Helper/fsutil` | Shared `os.Root`-scoped atomic writes, bounded symlink/junction-safe reads, fixed system binary lookup, and Windows/Unix administrator ACL enforcement. |
| `MyGo-Network/nodeid` | Shared deterministic 64-bit `4x4` `NodeID` derivation from OS installation fingerprints and Android consensus provider hooks. |
| `MyGo-Network/netkey` | Shared `mygo-same-net` network membership key derivation and non-reversible `PublicID()` digests for zero-secret duplicate-network arbitration. |
| `MyGo-Network/bridge` | Shared `mygo-netbridge/v1` NDJSON protocol, peer-credential-checked Unix listener, and stream-hijacked SOCKS5/inbound transport primitives. |
| `internal/gui` | Reactive MyGo desktop and mobile views, App Network Assistant controls, tray Quick panel, onboarding tour, and client session synchronization. |
| `internal/version` | Single product version constant and SemVer comparison utilities. |
| `third_party` | Embedded EasyTier and Tailscale release manifests and signing root keys. |
| `tools/deps` | Upstream dependency checker, pin updater, and verified core fetcher. |

## Network lifecycle, routing, and polling

A network runs whenever its stored user intent is `run` **and** the active run mode permits execution (an active GUI session is attached, or Background service mode is enabled). Desktop EasyTier workers allocate explicit management RPC ports starting from `25888` upward. Applying a saved configuration runs pre-flight validation first, launches the engine on a frozen copy of the revision, and automatically reverts to the previous working revision if the engine fails within the 30-second confirmation window. Mode transitions wait for all previous workers to stop cleanly before activating replacement workers, preserving user intent if a transition fails.

### Routing and packet ownership invariants
- **Fusion addresses** belong to a mux snapshot. `fusion-addresses.json` caches successful automatic selections only. The helper checks local interfaces, OS routes, peer claims and accepted subnets before activation and on coalesced changes. It withdraws managed exit routes before replacing a device and tries to restore the prior backend if the new one fails. The default `native` and optional [`sing-tun`](https://github.com/SagerNet/sing-tun) devices share the same flow limits, per-network dialers and route lookup. `fusion_tun_backend`, `fusion_stack`, `fusion_ipv4` and `fusion_ipv6` are optional settings. Live status reports actual prefixes and the helper's `sing_stacks` capabilities.
- **Fusion packet multiplexing (`internal/netmux`)**: Packet readers revalidate their active attachment after every blocked read returns; replacing the host TUN, swapping a backend link, entering standby, or deleting a network immediately invalidates stale readers. Queued wake packets are dropped if a priority change reassigned their destination while sleeping, and new packets follow updated `NetworkPriority` immediately.
- **Crash-journaled exit routes (`internal/exitroute`)**: Exit routes are persisted to a recovery journal *before* the first kernel routing change (including the first half of `0.0.0.0/1` + `128.0.0.0/1`). On TUN replacement or teardown, journal entries clear only after the OS confirms deletion; an existing unowned single `/1` route is treated as a conflict rather than partially overwritten. When the host's physical default gateway or adapter changes, managed `/32` underlay bypasses migrate atomically to the new gateway without disturbing unrelated third-party routes (preserving distinct route metrics on Linux and verifying routing-socket errors on macOS).

### Adaptive polling and resource targets
- **Sampling and health checks** have separate demand. Visible chart subscriptions request a one-second interval. Other healthy networks normally use 10 seconds, increasing to 30 seconds on hidden desktops. Stopped and standby workers suspend periodic collection. Withdrawing chart demand stops traffic points and resets the rate baseline. Health, routing and recovery retain their own triggers. New and replacement workers inherit current demand.
- **Desktop EasyTier** reuses a read-only loopback RPC connection for recognized official v2.7.2 full and mini cores. Other builds use their paired CLI. Normal observation rounds start at least two seconds apart. Failures get short one-second confirmation intervals and then back off to ten seconds. Process exits and commands are handled independently. Desktop Tailscale coalesces `WatchIPNBus` notifications over 250 ms with a trailing update. Dial and read failures back off from 500 ms to 15 seconds, resetting after 30 seconds of stability following an event. Explicit rejection ends the watch.
- Readers decorate private copies of published worker snapshots with peer and DNS data. `OnPublished` identifies the consumers of a change. Health-only updates reach control sessions, DNS changes refresh names, and route changes update Fusion. Worker replacement refreshes all consumers. Counters, sample times and link measurements alone trigger neither `OnPublished` nor the compatibility callback `OnChange`.

## Cores and automatic updates

- **EasyTier cores**: `internal/cores` manages the bundled default core (`third_party/easytier.json`), on-demand downloads from GitHub Releases (ETag-cached, SHA-256 verified, and unpacked with bundled `upx` on Windows/Linux), and administrator-approved custom builds (`helper add-core`). Each release resides in `<state>/cores/<tag>/` with its matching `easytier-cli`, and releases verified by project live tests carry a `tested` indicator.
- **EasyTier mini**: Downloaded on demand from `EasyTier/easytier-mini` paired with the matching tag's full `easytier-cli` into `<state>/cores/mini-<tag>/`. Mini runs exclusively for profiles created via **Make a mini copy** (`profiles.Profile.Mini`), uses fixed RPC port `15888` (at most one active mini network at a time), and ignores global core switches.
- **Desktop Tailscale cores**: Stored independently under `<state>/cores/tailscale/<version>/` so EasyTier version switches never affect Tailscale networks. Linux downloads official `.tgz` archives and Windows extracts official `.msi` packages (`msiexec /a` without elevation), verifying both SHA-256 digests and Tailscale distribution signatures chained to `third_party/tailscale.json` roots. macOS supports signed MyGo builds, local source compilation (**Build here**), and Homebrew imports ([tailscale-upstream.md](tailscale-upstream.md)). Unpinned networks run on the newest installed version, migrating one by one after snapshotting `tailscaled.state`; versions currently in use or referenced by active workers cannot be deleted.
- **Unattended core updates**: Disabled by default per engine (`Settings.EasyTierUpdates`, `Settings.TailscaleUpdates`), with independent channel selection (**Stable** or **Pre-releases**) and schedule (**Any time** or a specific local hour `0–23`, checked every 10 minutes). When enabled, EasyTier upgrades must bring every previously running network back to `healthy` within 2 minutes or automatically roll back to the previous core; Tailscale upgrades migrate unpinned networks one at a time after waiting for clean process exit and taking an upgrade identity backup, rolling back binaries and restoring `tailscaled.state` across all affected networks if any instance fails. Failed versions are recorded and skipped until a newer release is published, and desktop app auto-installs wait whenever a core update is running or due within 15 minutes (`coresHold`).

## Local API

Readers start with a small buffer and grow only for a fragmented line. The request limit is 1 MiB and the response limit is 8 MiB including the newline. A rejected frame ends the connection without echoing its content.

- **Transport** uses newline-delimited JSON over local `AF_UNIX` sockets. Ordinary calls use one connection each. The first `session.attach` frame carries the session ID, summary and up to 50 recent events. Later frames retain a full summary with incremental events and traffic. Traffic cursors reset on worker replacement. Visible streams coalesce status changes over 500 ms. Only traffic demand schedules a one-second check for new points. Empty sample frames are skipped.
- **GUI subscriptions** use one writer per session for `session.watch`, keeping only the latest demand. Revisions are client-local. A synchronous reply confirms its own revision. An uncertain result retires the session and demand is replayed on reconnect. Quiet visible sessions check liveness. Visible peer details refresh in batches every two seconds and navigation cancels obsolete reads. The open tray panel independently requests connected-network totals. Suspension pauses all surfaces.
- **Protocol versioning (`ProtocolVersion = 2`)**: Both client and server verify `version` on every request. Enumerations serialize as readable strings rather than brittle integers. Adding new optional fields or request types is backward-compatible within the same protocol version (older daemons reply `"unknown request"`), whereas changing existing field semantics increments `ProtocolVersion`. Tailscale core and update responses also include `tailscale_api` (`version: "v0"`, `reference: "1.106.6"`) so UI and CLI clients display the adapter contract independently of installed binaries.
- **Peer-credential security**: Authorization derives strictly from kernel peer credentials (`SIO_AF_UNIX_GETPEERPID` + token SID/elevation/integrity on Windows, `LOCAL_PEERCRED` on macOS, `SO_PEERCRED` + `SO_PEERGROUPS` on Linux, and app-UID sandbox ownership on Android) — never from payload fields. Requests pass through a default-deny allowlist separated into read, write, and elevated-admin tiers.
- **Isolated App Network Assistant endpoint**: Supported MyGo applications connect to `bridge.sock` on desktop or `BridgeService` (`Os.socketpair`) on Android rather than `ctl.sock`, receiving only read-only network/peer metadata, service/lease sessions, and SOCKS5/inbound streams ([app-assistant.md](app-assistant.md)).
- **Engine RPC boundary**: `easytier-core`'s own `--rpc-portal` listens on loopback TCP (`127.0.0.1:25888+`), which is accessible to local user processes on single-user workstations; EasyTier MyGo protects its own control socket and privileged helper boundary without claiming to add authentication to upstream EasyTier's loopback RPC.

## Cross-cutting rules

The supervisor filters each core log record before combining adjacent records into a file write. The byte limit and line rotation apply to filtered output. After a partial write the next write or close resumes at the exact unwritten byte. Closing reports any final flush or file error. This policy applies to the supervisor's `core.log` only. The upstream process manages its own log queue independently.

- **Transactional state changes**: Deleting a network requires confirmed worker shutdown first, retaining the profile and identity for retry if stopping or saving fails. Failed settings writes leave in-memory run-mode and core selections unchanged and roll back partial OS background-service toggles.
- **Health semantics are a strict contract**: Only `local-fault` and `unresponsive` trigger restarts; manual stops always win ([health-monitoring.md](health-monitoring.md)).
- **Never present stale data as live**: Every snapshot carries sample timestamps; lost daemon sessions or expired samples immediately display as `Unknown`.
- **Secrets never travel**: `network_secret`, private keys, Tailscale auth keys, and sign-in URLs are scrubbed before caching, logging, API transmission, or event persistence, and never cross the `mygo-netbridge/v1` App Network Assistant boundary (which publishes only non-reversible `PublicNetID` digests). `tailscaled.state` leaves its directory only during an authorized run-mode migration between user daemon and helper, after which the source copy is deleted.
- **Configurations remain lossless raw TOML**: See [configuration.md](configuration.md).
- **One instance per engine**: Unexpected multi-instance CLI responses fail explicitly with `ErrMultiInstance` rather than being misparsed.
