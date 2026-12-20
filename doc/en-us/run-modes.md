# Run modes

Creating a virtual network adapter (TUN) requires administrator privileges on Windows, macOS, and Linux. EasyTier MyGo separates the graphical interface from privileged networking: **administrator authorization happens once**, when the privileged helper service is installed, and never when the GUI launches. The GUI process itself never runs elevated.

## The three modes

| Mode | Requirement | When networks run | Windows | macOS | Linux |
|---|---|---|---|---|---|
| **No privileges** | None | While the GUI runs; userspace (`no_tun` / proxy) networks only | The GUI spawns a user-level daemon child process | Same | Same |
| **Follow GUI** | Privileged helper installed once | While a GUI session is attached; quitting or crashing the GUI stops networks | `EasyTierMyGoHelper` Windows Service (runs networks only while a session is attached) | `com.yuanzhe.easytiermygo.helper` LaunchDaemon (runs networks only while a session is attached) | Socket-activated `systemd` unit (stops networks on session close and exits after idle timeout) |
| **Background service** | Same privileged helper (no extra prompt) | Continuously from system boot, independent of GUI login | Same Windows Service with background setting enabled | Same LaunchDaemon with background setting enabled | Same `systemd` unit enabled for `multi-user.target` |

## Network modes (Independent vs. Fusion)

Orthogonal to privilege level, the daemon runs active networks in one of two **network modes** (`Settings.NetworkMode`):

| Mode | Default on | Engine networking | Ingress & routing | Same computer | Exit node |
|---|---|---|---|---|---|
| **Independent mode** (`independent`) | Desktop | Each EasyTier and Tailscale network manages its own TUN adapter or userspace proxy | Per-network OS routes (helper) or per-network proxy (No privileges); at most one Tailscale TUN | Off (`needs-fusion`) | Per-engine; macOS Tailscale TUN exit blocked (`macos-fusion-required`) |
| **Fusion mode (Beta)** (`fusion`) | Android (opt-in on Desktop) | All EasyTier and Tailscale engines run in userspace (`no_tun` + `use_smoltcp` + `socks5_proxy` for EasyTier; `--tun=userspace-networking` + `--socks5-server` for Tailscale; saved config files stay untouched) | One MyGo-managed virtual network (`internal/netmux`): a single TUN (`EasyTier MyGo` / `utun` / `etmygo0` on Desktop helper; `tun0` on Android) or one loopback SOCKS5 (TCP+UDP) + HTTP CONNECT proxy (`127.0.0.1:10808` by default) in No privileges | Active in both Privileged TUN and No privileges proxy ([same-computer.md](same-computer.md)) | Unified across EasyTier and Tailscale: split defaults (`0.0.0.0/1` + `128.0.0.0/1`), `/32` underlay bypasses, and `ExitDNS` on Desktop helper TUN; proxy default in No privileges; `tun0` default on Android |

- **Overlapping subnet merging and priority**: In Fusion mode, any number of EasyTier and Tailscale networks (even networks sharing `10.126.126.0/24` or multiple `100.64.0.0/10` tailnets) merge without false conflicts using Tier-1 exact remote peer `/32` and `/128` host routes ahead of Tier-2 longest-prefix CIDR routes. When two networks assign the exact same peer IP or shared LAN CIDR, `Settings.NetworkPriority` selects the active route immediately and `FusionStatus.Conflicts` reports shadowed networks. In proxy mode, dialing a MyGo DNS name (`<host>.<network>.mygo.internal`) passes an owning-network hint so shadowed peers remain directly reachable.
- **EasyTier mini in Fusion**: EasyTier mini does not implement `socks5_proxy`, so in Fusion mode mini copies remain receive-only while full EasyTier and Tailscale networks carry outbound traffic.
- **CLI control**: `easytier-mygo-ctl fusion status`, `fusion mode independent|fusion`, `fusion proxy <host:port>`, and `fusion priority <id1> <id2> ...`.

## Authorization

- **One-time helper installation**: Installing or uninstalling the privileged helper requests elevation once via UAC on Windows, the administrator password dialog on macOS, or `pkexec` on Linux. The account performing installation is recorded as the **operator**.
- **Peer credential verification**: The helper socket accepts control requests only from the operator and members of the `easytier-mygo` group (plus `root` / `SYSTEM` / elevated Administrators):
  - **Windows**: The AF_UNIX socket DACL is locked down via Win32 `SetNamedSecurityInfo` to `SYSTEM`, `Administrators`, and the operator SID. Peer tokens are inspected via `SIO_AF_UNIX_GETPEERPID`; restricted tokens, AppContainer sandboxes, tokens below Medium integrity, and incomplete token records are rejected, and administrative actions require full elevation.
  - **macOS**: Callers are verified via kernel `LOCAL_PEERCRED` (`easytier-mygo` group membership is honored when created by an administrator).
  - **Linux**: Callers are verified via kernel `SO_PEERCRED` and `SO_PEERGROUPS` captured at connect time, cross-checked against `/proc/<pid>/status` to prevent PID-reuse group spoofing.
- **Default-deny API allowlist**: Unknown or unmapped request types are rejected before reaching daemon handlers (`localapi.IsKnownRequest`, `Access.Allows`). Stopping the privileged helper (`shutdown`) requires `root`, `SYSTEM`, or an elevated Administrator, and session streams are bound to the owning account.
- **When elevation prompts appear**: Prompts appear only when installing or removing the helper, registering a custom core binary, updating the helper from an unsigned development build, approving or revoking a certificate job's custom folder or reload hook, or forcing renewal on a hooked certificate ([certificates.md](certificates.md)). When the helper is already installed, elevated GUI operations invoke the administrator-owned binary (`helper.SvcPath()`) rather than the user-writable app bundle copy.

## Session binding

In **Follow GUI** mode, the GUI maintains a persistent `session.attach` connection to the helper. When the last GUI session closes (whether by normal quit or crash), the helper stops all running networks. On Linux, an idle socket-activated helper with no active networks exits after 60 seconds and wakes automatically on the next socket connection; on Windows and macOS, the service stays lightweight and idle until a new session attaches or Background service mode is enabled.

## Safety rules for the helper

Because the privileged helper runs network engines as `root` or `LocalSystem`, it enforces strict isolation boundaries:

- **Unsafe config filtering**: Path-valued and host-privileged EasyTier options (`credential_file`, `file_logger`, `netns`, Unix `rpc_portal`, path-traversal `dev_name`, and invalid `tld_dns_zone`) fail closed on parse errors and are re-verified on the frozen configuration copy right before engine launch (`checkHelperSafety`).
- **Administrator-only directories**: Binary and state directories are verified for administrator ownership at startup (`fsutil.VerifyAdminOnlyPath`) and locked with exclusive state files (`lockState`). On Windows, `BinDir` and `StateDir` come from Win32 Known Folders (never environment variables), NTFS junctions and reparse points are rejected, and installation applies recursive Protected Explicit DACLs (`fsutil.LockDownAdminDir`).
- **Trusted executable lookup**: Helper subprocesses resolve OS utilities strictly from fixed system directories (`fsutil.SystemBin`), never inherited `PATH`. The helper never falls back to `PATH` for `easytier-core`, `easytier-cli`, or `upx`, hardens the Windows DLL search path (`SetDllDirectory("")`), and builds Tailscale from source with `-buildvcs=false` and a sanitized environment.
- **Scoped DNS ownership**: MyGo DNS modifies only system DNS entries it created itself (`etmdns` on Linux, prefixed NRPT rules on Windows, header-marked `/etc/resolver` files on macOS) and cleans them up on stop, on startup recovery after a crash, and on uninstallation ([dns.md](dns.md)).
- **Verified engine downloads**: Official EasyTier and Tailscale cores are downloaded and cryptographically verified by the helper itself, never copied from user-writable paths. Archive extraction rejects path traversal, backslashes, symlinks, and oversized entries. Custom core binaries and macOS Homebrew Tailscale imports (`helper add-core`, `helper add-tailscale`) require explicit administrator execution.
- **Certificate hook approvals**: Certificate jobs in the helper write to custom directories or execute reload commands only while covered by an explicit administrator approval (`helper approve-cert`) that pins resolved paths and SHA-256 script digests ([certificates.md](certificates.md)). The helper never modifies the OS trust store.
- **Signed installation and self-update**: Release builds embed `bundlesig.RequireSigned()` and ship `bundle.json` + `bundle.sig` (Ed25519 signature verified against `internal/bundlesig/release.pub`, with optional post-quantum ML-DSA-65 support via `release.pqpub`). Self-updates serialize execution, read regular files once inside `os.OpenRoot`, validate executable architecture (`VerifyExecutablePlatform`), enforce a strictly newer SemVer version (`service.CheckVersion`), stage all files transactionally with rollback on failure, and restart cleanly. On macOS, signed installations and self-updates verify `/usr/bin/codesign --verify --strict` against the installed designated requirement. Unsigned development builds require `--allow-unsigned` and an explicit administrator prompt. Moving the GUI application never deletes identities or stops the helper.

## Tailscale networks

Each Tailscale network runs an isolated `tailscaled` instance inside whichever daemon owns the active run mode:

- **Userspace mode**: Runs in No privileges mode and in Fusion mode (`--tun=userspace-networking`, plus `--windows-mode=dev` on Windows) without touching OS routes or system DNS.
- **TUN mode**: Runs in the privileged helper in Independent mode (at most one Tailscale TUN network per computer), and refuses to start if a standalone system Tailscale installation currently holds its own TUN adapter (`tailscale0` / `Tailscale`), preventing routing table resets. On macOS, Tailscale exit nodes in Independent TUN mode are blocked (`macos-fusion-required`) because upstream `tailscaled`'s BSD router can delete physical default routes; Fusion mode avoids this by keeping `tailscaled` in userspace and managing split default routes in `internal/exitroute` ([tailscale-upstream.md](tailscale-upstream.md)). `internal/systs` inspects any system Tailscale installation read-only for **Settings › Tailscale**.
- **Isolated sockets and pipes**: Each network uses `<state>/run/<id>/tailscaled.sock` inside a `0700` directory on Unix, or `\\.\pipe\easytier-mygo-ts-<id>` (under `ProtectedPrefix\Administrators\` for the helper) on Windows, refusing pipes owned by any other account. Startup is refused if a previous `tailscaled` still answers on that socket.
- **Seamless identity migration**: Switching between No privileges and helper modes transfers each Tailscale network's `tailscaled.state` over the authorized local API, backs it up on the target daemon, and deletes the source copy so one node identity never runs twice or gets stranded. On Windows, `tsstate.Identity.Adopt` reassigns the internal profile owner SID between the user account and `LocalSystem` (saving a `before-adopt` backup first) so nodes remain signed in across privilege transitions.
- **Clean uninstallation and crash recovery**: Removing the helper from the GUI migrates networks and identities back to the user daemon first. Running `easytier-mygo-svc helper uninstall --purge` permanently deletes helper state after listing any signed-in Tailscale identities and requiring confirmation (`yes` or `--yes`). Both daemon startup and `helper uninstall` terminate orphaned `easytier-core` or `tailscaled` processes scoped to that state directory (`supervisor.CleanupOrphans`), clear leftover exit routes and DNS rules, and raise Unix file-descriptor limits (`supervisor.RaiseFileLimit`).

## Isolation from system installations

Service units, sockets, named pipes, and state directories all use the `easytier-mygo` namespace. Managed EasyTier cores always receive an explicit `--rpc-portal` port starting from `25888` rather than EasyTier's default `15888` or `easytier0`. Managed Tailscale instances use dedicated state directories, sockets/pipes, and adapter names (`MyGo Tailscale` on Windows, `tsmygo0` on Linux), leaving any existing EasyTier or Tailscale installation on the machine completely untouched.
