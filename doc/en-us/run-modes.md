# Run modes

Creating a TUN device needs administrator rights on every platform. EasyTier MyGo follows the
model Tailscale uses: administrator authorization happens **once**, when a privileged helper is
installed, and never again when the GUI starts. The GUI itself never runs elevated.

## The three modes

| Mode | Requirement | When networks run | Linux | macOS | Windows |
|---|---|---|---|---|---|
| No privileges | none | While the GUI runs; `no_tun` networks only | The GUI starts a user-level daemon as its child | same | same |
| Follow GUI | privileged helper installed once | While a GUI session is attached. When the GUI quits or crashes, networks stop and the idle helper exits. Nothing runs at boot. | systemd socket-activated system unit (not enabled at boot) | LaunchDaemon, always loaded; the daemon runs networks only with a session | automatic service; the daemon runs networks only with a session |
| Background service | same helper; switching from Follow GUI needs no new authorization | From boot, independent of the GUI | the same unit enabled for `multi-user.target` | the same daemon; the setting lets networks run without a session | the same service; same setting |

## Authorization

- Installing or uninstalling the helper asks once: pkexec (Linux), the administrator password
  (macOS), UAC (Windows). The installing user becomes the **operator**.
- The helper's socket accepts writes from the operator and from members of the `easytier-mygo`
  group. Linux uses credentials and supplementary groups captured by the kernel at connect time
  (`SO_PEERCRED` and `SO_PEERGROUPS`). Missing supplementary evidence grants no extra groups.
  On Windows, the helper socket's DACL is
  applied natively via Win32 `SetNamedSecurityInfo` (granting only `SYSTEM`, `Administrators`, and
  the operator SID), and the daemon refuses restricted tokens, AppContainer sandboxes, tokens below
  Medium integrity level and incomplete token records. A normal operator uses their own SID.
  Administrative actions also require elevation. The peer process must predate acceptance.
  Only the Linux installer creates the group. On macOS it is honored when an
  administrator creates it.
- The local API enforces a default-deny operation allowlist (`localapi.IsKnownRequest`,
  `Access.Allows`): unknown or unmapped request types never reach daemon handlers. Stopping the
  privileged helper (`shutdown`) requires root, `SYSTEM`, or an elevated Administrator, and session
  watch updates are bound to the owning account.
- Prompts appear only for: installing or uninstalling the helper, installing a custom core binary,
  updating the helper from an unsigned build, approving or revoking a certificate's own folder or
  command, or forcing a renewal on a certificate with a command ([certificates.md](certificates.md)).
  Never on GUI start. When the helper is already installed, GUI elevation runs the installed
  administrator-owned copy (`helper.SvcPath()`) rather than the user-writable app bundle copy.

## Session binding

The GUI keeps one long-lived session connection to the helper. When it closes and the mode is
Follow GUI, the helper stops the networks; with no session and no running network it exits after
an idle period, and systemd/launchd starts it again on the next connection.

## Safety rules for the helper

The helper runs cores as root/SYSTEM, so:

- path-valued and host-privileged config options (`credential_file`, `file_logger`, `netns`, Unix
  `rpc_portal`, traversal `dev_name`, and invalid `tld_dns_zone`) are refused fail-closed on parse
  errors and re-checked on the frozen revision before launch (`checkHelperSafety`);
- helper binary and state directories are locked down to administrator ownership and verified at
  startup (`fsutil.VerifyAdminOnlyPath`): on Windows, `BinDir` and `StateDir` resolve via Win32
  Known Folders (never `os.Getenv`), NTFS junctions/reparse points are refused, and `Install`
  natively takes ownership and applies Protected Explicit DACLs recursively (`fsutil.LockDownAdminDir`)
  so a pre-created folder under `%ProgramData%` cannot retain attacker ownership or permissions;
  exclusive state locking (`lockState`) runs on Linux, macOS, and Windows;
- privileged helper subprocesses resolve OS tools strictly from fixed system directories
  (`fsutil.SystemBin`), never inherited `PATH`; the helper never falls back to `PATH` for
  `easytier-core`, `easytier-cli`, or `upx`, hardens Windows DLL search order (`SetDllDirectory("")`),
  and compiles Tailscale with `-buildvcs=false` and a sanitized `PATH`;
- MyGo DNS changes only the system DNS settings it created itself (a dummy interface, NRPT rules
  or resolver files of its own) and removes them when it stops, at its next start after a crash,
  and on uninstall; this needs no prompt ([dns.md](dns.md));
- official cores are downloaded and SHA-256-verified by the helper itself, never copied from a
  user-writable file; archive extraction rejects traversal, Windows backslashes, symlinks, and
  oversized entries;
- on macOS a Tailscale core is MyGo's build, verified with the release key, or built by the helper
  itself from Tailscale's source checked by sum.golang.org ([tailscale-upstream.md](tailscale-upstream.md));
  Homebrew's tailscaled is copied in only by `easytier-mygo-svc helper add-tailscale`, run by an
  administrator;
- custom core binaries require administrator authorization each time;
- a certificate writes to a folder of its own or runs a command (as root/SYSTEM) only while an
  administrator's approval covers exactly those settings and the pinned SHA-256 digests of its
  referenced scripts/executables remain intact and administrator-controlled, given by
  `easytier-mygo-svc helper approve-cert` and never through the API; unprivileged forced renewal of
  hooked certificates is refused and hook runs are cooldown-limited; the helper never changes the
  system trust store ([certificates.md](certificates.md));
- the helper binary lives in a root/administrator-owned location; both initial `helper install` and
  self-update verify release integrity: release builds write `bundle.json` (SHA-256 of
  `easytier-mygo-svc`, the core, the CLI, `upx`, and Windows driver/DLL companions) and
  `bundle.sig` (ed25519, `internal/bundlesig`) and link `bundlesig.RequireSigned()` so stripped
  signatures cannot downgrade a release build to unsigned installation (unsigned development builds
  require `--allow-unsigned`). For self-update, the helper serializes updates, reads each regular
  file once inside `os.OpenRoot`, verifies the signature against the embedded public key
  (`internal/bundlesig/release.pub`), checks every hash against the filename allowlist, verifies
  that the executable architecture matches this computer (`bundlesig.VerifyExecutablePlatform`),
  and requires a strictly newer SemVer version (`service.CheckVersion`, blocking downgrades and
  same-version replays). The helper stages all verified files, rolls back earlier replacements on
  failure and restarts after success. On macOS, both `Install` (when signed) and `SelfUpdate`
  stage into root-owned `BinDir` and verify `/usr/bin/codesign --verify --strict` against the
  designated requirement. Unsigned (development) builds fall back to one administrator prompt.
- `MyGo-Helper` provides the filesystem, socket, token and installation checks. A failed probe
  preserves an existing socket unless the connection was refused and the same socket remains.
  A new install records `app_dir` in `helper.json`. Only legacy or transient mounts may supply a
  different local directory for a signed update. Moving an app never deletes identities or stops
  the helper. Windows checks service status via SCM without starting a console program.
- The application owns both trust anchors. `release.pqpub` is empty by default. Populating it
  also requires a valid ML-DSA-65 signature on the same manifest. `tools/sign` creates new files
  exclusively. `-pq-out` creates the optional seed, and `EASYTIER_MYGO_SIGNING_PQ_KEY` supplies
  it during signing. Keep all private key material outside the repository.

## Tailscale networks

Each Tailscale network runs a tailscaled of its own in whichever daemon holds it:

- **Userspace mode** runs in every mode without privileges (`--tun=userspace-networking`, on
  Windows also `--windows-mode=dev`); its tailscaled configures no system DNS or routes.
- **TUN mode** runs only in the privileged helper, for one network per computer in Independent mode, and is refused
  while Tailscale's own app runs with its network device (`tailscale0`, `Tailscale`), whose
  routing state a second TUN instance would reset on start. macOS is not checked for this: its
  `utun` devices do not say whose they are. On macOS, selecting a Tailscale TUN exit node in
  Independent mode is blocked (`macos-fusion-required`) because standalone `tailscaled`'s
  `userspaceBSDRouter` deletes the physical interface's global default and LAN routes on
  reconfiguration; Fusion mode avoids this by keeping `tailscaled` in userspace and managing split
  default routes in `internal/exitroute` ([tailscale-upstream.md](tailscale-upstream.md)). `internal/systs` detects Tailscale's own installation
  read only (Linux packages and socket, the Windows service, the macOS app, its network extension
  and Homebrew's tailscaled) for the Tailscale settings page.
- The socket is `<state>/run/<id>/tailscaled.sock` in a 0700 directory; on Windows the named pipe
  `\\.\pipe\easytier-mygo-ts-<id>` (the helper's under `ProtectedPrefix\Administrators\`), which
  dev mode makes the daemon account's alone; the daemon refuses a pipe another account owns or
  may serve.
- A start is refused while an earlier tailscaled of the network still answers on its socket, so
  one identity never runs twice.
- A run-mode change moves each Tailscale network with its identity: the source stops it and hands
  the identity over, the target writes and backs it up, then the source deletes its copy. This
  holds even when the target already has networks of its own (EasyTier networks are then left
  as they are there), so a Tailscale network never stays behind in a helper that is removed.
- On Windows tailscaled keeps a signed-in profile per account and hides one that another account
  owns. Before every start the engine therefore hands the network's signed-in profile to the
  account the daemon runs as (`tsstate.Identity.Adopt`; the helper is LocalSystem), makes it that
  account's current profile and the one tailscaled starts unattended, and backs up the state
  first (`before-adopt`). The same node then comes back in either run mode, and a network that an
  earlier version started under the wrong account recovers on its next start.
- Removing the helper from the app moves its networks to the user daemon first, identities
  included. `easytier-mygo-svc helper uninstall --purge` deletes the helper's state with its
  identities: it first names the networks whose identity still holds a device (`tsstate.Held`) and
  goes on only when `yes` is typed, or with `--yes` (without a terminal it refuses otherwise).
- Both daemon start (after taking the state lock) and `helper uninstall` clean up any orphaned
  `easytier-core` or `tailscaled` child processes scoped to that state directory (`core.pid` and
  argv check; `supervisor.CleanupOrphans`) alongside leftover exit routes (`exitroute.CleanupAll`)
  and MyGo DNS rules, so an ungraceful crash on platforms without `Pdeathsig` (such as macOS)
  cannot leave root cores holding ports or `tailscaled.sock`. On Unix, daemon startup also raises
  `RLIMIT_NOFILE` explicitly (`supervisor.RaiseFileLimit`, paired with `SoftResourceLimits` in the
  macOS LaunchDaemon plist and `LimitNOFILE=65536` in the Linux systemd unit) so child cores
  inherit a high file-descriptor cap rather than macOS launchd's default 256-FD limit.

## Network modes (Independent vs. Fusion)

Orthogonal to privilege level (No privileges / Follow GUI / Background service), the daemon runs
networks in one of two cleanly separated **network modes** (`Settings.NetworkMode`):

| Mode | Default on | Engine networking | Ingress & routing | Same computer | Exit node |
|---|---|---|---|---|---|
| **Independent mode** (`independent`) | Desktop | Each EasyTier and Tailscale network manages its own TUN device or userspace proxy. | Per-network OS routes (privileged helper) or per-network proxy (No privileges); at most one Tailscale TUN. | Off (`needs-fusion`). | Per-engine; macOS Tailscale TUN exit blocked (`macos-fusion-required`). |
| **Fusion mode (Beta)** (`fusion`) | Android (opt-in on Desktop) | All EasyTier and Tailscale engines run in userspace (`no_tun` + `use_smoltcp` + `socks5_proxy` for EasyTier; `--tun=userspace-networking` + `--socks5-server` for Tailscale; saved documents stay untouched). | One MyGo-managed virtual network (`internal/netmux`): a single TUN (`etmygo0` / `utun` / `EasyTier MyGo` on Desktop helper; `tun0` on Android) or one loopback auto-detecting SOCKS5 (TCP+UDP) + HTTP CONNECT proxy (`Settings.FusionProxy`, default `127.0.0.1:10808`) in No privileges. | Active in both Privileged TUN and No privileges proxy ([same-computer.md](same-computer.md)). | Unified across EasyTier and Tailscale: split defaults (`0.0.0.0/1` + `128.0.0.0/1`) + `/32` underlay bypass + `ExitDNS` on Desktop helper TUN; proxy default in No privileges; `tun0` default on Android. |

- **Same-subnet merging & priority:** In Fusion mode, arbitrary EasyTier and Tailscale networks
  (including identical subnets such as two `10.126.126.0/24` EasyTier networks or multiple
  `100.64.0.0/10` tailnets) merge without false conflicts via Tier-1 O(1) exact remote peer
  `/32`+`/128` host routing and Tier-2 longest-prefix CIDR routing. When two networks assign the
  exact same peer IP or shared LAN CIDR, `Settings.NetworkPriority` picks the winner immediately and
  `FusionStatus.Conflicts` reports the shadowed networks; in proxy mode, dialing a MyGo DNS name
  (such as `<host>.<network>.mygo.internal`) passes a network hint to reach shadowed hosts too.
- **EasyTier mini in Fusion:** EasyTier mini lacks `socks5_proxy`, so in Fusion mode it stays
  receive-only while full EasyTier and Tailscale networks carry outbound traffic.
- **CLI control:** `easytier-mygo-ctl fusion status`, `fusion mode independent|fusion`,
  `fusion proxy <host:port>`, and `fusion priority <id1> <id2> ...`.

## Isolation from other EasyTier installations

Unit, socket and state names use `easytier-mygo`; an EasyTier network's TUN device is named by
its document (`dev_name`), otherwise by EasyTier (`tun0`, `tun1`, … on Linux); the daemon
always passes an explicit `--rpc-portal`. The EasyTier defaults (RPC 15888, listeners 11010,
device `easytier0`) are never assumed. Tailscale's own installation is never used or changed:
managed instances have their own state, sockets and pipes, the TUN device `tsmygo0` (Linux) or
`MyGo Tailscale` (Windows), and never the default socket or `tailscale0`.

## Current implementation

Linux: the user daemon (`easytier-mygo-svc run --host user --lifeline-fd N`), the helper
(`run --host helper`, socket-activated) and `easytier-mygo-svc helper install|uninstall|status`
are implemented; the GUI flow comes with the new interface. `helper install` must run as root
(the GUI uses pkexec) and records the user from `PKEXEC_UID`/`SUDO_UID` as operator. Helper
self-update by signature and the macOS/Windows backends are implemented too;
[platform-notes.md](platform-notes.md) records what was verified.
