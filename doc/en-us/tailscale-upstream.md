# Tailscale upstream

This reference documents the [Tailscale](https://tailscale.com) LocalAPI contract, package verification chain, macOS source-build pipeline, runtime `tailscaled` flags, and Android `tsnet` integration used by EasyTier MyGo. The adapter targets **LocalAPI v0**, reviewed against **Tailscale 1.106.6** as its reference implementation.

## Licensing

Tailscale's source code and official binaries are licensed under **BSD-3-Clause** (compatible with GPL-3.0). `internal/tailscaleadapter` defines minimal BSD-attributed wire structs (`LICENSE.tailscale`) rather than importing the full `tailscale.com` dependency tree into desktop builds, while Android builds link `tailscale.com` (`tsnet`) directly; binary distributions reproduce the BSD-3-Clause notice in `resources/NOTICE`. EasyTier MyGo is an independent client and is not affiliated with Tailscale Inc.

## Releases and verification

Official track metadata is published at `https://pkgs.tailscale.com/{stable,unstable}/?mode=json` (stable releases carry even minor version numbers). Every package publishes `<file>.sha256` and `<file>.sig` (an Ed25519 signature over `BLAKE2s-256(file) || uint64_le(len)` signed by a key listed in `/distsign.pub`, which in turn is signed by `/distsign.pub.sig` under the root public keys pinned in `third_party/tailscale.json`).

| Platform | Upstream Distribution | Extracted Binaries |
|---|---|---|
| **Windows** | `tailscale-setup-<v>-<arch>.msi` | `tailscaled.exe`, `tailscale.exe`, and `wintun.dll` extracted via `msiexec /a` (requires no elevation and installs no system service) |
| **Linux** | `tailscale_<v>_<arch>.tgz` | `tailscaled`, `tailscale` |
| **macOS** | GUI app with System Extension only (no standalone `tailscaled` tarball) | Signed MyGo build, local **Build here**, or Homebrew import (see [macOS](#macos)) |

`go run ./tools/deps check` compares `third_party/tailscale.json` (`pinned`) against the latest upstream stable release. First-time desktop installation downloads the newest available stable release (using `pinned` as a fallback), without artificial release allowlists; existing version pins, release channels, cryptographic verification, identity backups, and automatic rollback apply uniformly across versions.

### macOS

Because Tailscale's official macOS app embeds its engine inside an Apple-team-restricted Network Extension that cannot run multiple isolated instances, macOS Tailscale cores come from one of three verified sources (`TailscaleCore.Origin`):

| Source | Mechanism | Integrity Verification |
|---|---|---|
| **MyGo build** (`mygo-build`) | GitHub workflow `tailscale-macos.yml` compiles the pinned and latest stable tags daily (`tools/tsbuild`) for `arm64` and `amd64` and publishes `tailscale-mygo_<v>_darwin_<arch>.tgz` under release tag `tailscale-v<version>` (never marked GitHub `latest`) | SHA-256 digest + Ed25519 release signature (`bundlesig.VerifyPackage`) |
| **Built here** (`built-here`) | In-app **Build here** (`cores.install` with `build`) downloads the official Go toolchain (SHA-256 verified against `go.dev`) and compiles `tailscaled` and `tailscale` locally on the Mac | Verified module source via `proxy.golang.org` and `sum.golang.org` |
| **Homebrew** (`homebrew`) | Copies `tailscaled` and `tailscale` from Homebrew's Cellar (`brew install tailscale`) | Verified by Homebrew; importing into the privileged helper requires explicit administrator execution (`easytier-mygo-svc helper add-tailscale`) |

`internal/tsbuild` fetches `tailscale.com@v<version>` in a completely isolated environment (`GOENV=off`, `GOTELEMETRY=off`, `CGO_ENABLED=0 -trimpath`, dedicated scratch `HOME`/`GOPATH`/caches under `<cores>/tailscale/.build`, and version stamps matching Homebrew's `-mygo` format). Enabling **Keep the build tools** (`Settings.KeepTailscaleBuild`) retains the Go toolchain and module/build caches (~2 GB) so subsequent local builds finish in seconds rather than minutes; disabling it deletes the cache immediately. When a brand-new stable Tailscale release appears before `tailscale-macos.yml` has published its prebuilt archive, **Settings › Tailscale** lists it as `not_built` so users can either **Build here** immediately or wait for the automated build.

## LocalAPI contract

`tailscaleadapter.LocalAPIVersion` (`"v0"`) selects the `/localapi/v0/` HTTP path prefix, while `ReferenceVersion` (`"1.106.6"`) records the upstream release reviewed for handler paths, JSON schemas, and behavioral semantics. Installed `tailscaled` binaries may be newer or older than `ReferenceVersion` and continue working whenever these required endpoints and fields remain compatible (neither `/localapi/v0/` nor the `Tailscale-Cap` header guarantees permanent forward compatibility on its own; incompatible responses follow normal health and rollback paths).

Desktop workers talk to each instance's dedicated Unix socket or Windows named pipe (`Host: local-tailscaled.sock`, 5-second per-request deadline; Windows pipes require exclusive daemon-account ownership); Android connects in-process via `tsnet.Server.LocalClient()`.

| Endpoint | Purpose | Adapter Method |
|---|---|---|
| `GET status` (`?peers=false`) | Node state, account/tailnet metadata, peer list, health warnings, pending `AuthURL`, `CertDomains` | `Status` |
| `GET` / `PATCH prefs` | Inspect and enforce managed preferences (`…Set` masks) | `Prefs`, `EditPrefs` |
| `POST start` | Start backend state machine (optionally supplying a one-time auth key) | `Start` |
| `POST login-interactive` | Request interactive browser login URL (delivered as `BrowseToURL` on IPN bus) | `LoginInteractive` |
| `POST logout` | Invalidate current node identity and sign out | `Logout` |
| `GET dns-config` | Read tailnet MagicDNS suffix, extra records, split-DNS routes, and global resolvers | `DNSConfig` |
| `GET derpmap` | Fetch active DERP relay servers for Fusion physical-gateway underlay bypasses | `DERPMap` |
| `GET dns-query?name=&type=` | Resolve DNS queries directly through the userspace instance | `DNSQuery` |
| `GET watch-ipn-bus?mask=N` | Long-lived stream pushing backend state, login URL, peer, and health transitions | `WatchIPNBus` |
| `GET cert/<domain>?type=pair&min_validity=D` | Obtain/renew the node's Let's Encrypt TLS key and certificate chain (3-minute timeout) | `CertPair` |

Errors classify into structured kinds (`tailscaleadapter.KindOf`): `unavailable` (missing socket), `unreachable`, `timeout`, `denied` (403), `not-found` (404), `no-netmap` (503 before sign-in), `rejected` (4xx validation error), `server` (5xx), `parse`, and `rate-limited` (429 with `Retry-After`). Auth keys (`tskey-…`), private keys (`privkey:…`, `nlpriv:…`), and sign-in URLs are redacted across all logs and errors (`Redact`).

## Signing in

`Client.SignIn` mirrors `tailscale up` for both official Tailscale control servers and custom Headscale servers:

1. Without an auth key or `Force`, if `status` already carries a pending `AuthURL`, is `Running`, or awaits machine approval, that state is returned immediately without invalidating a link the user is currently opening.
2. Otherwise, the client subscribes to `watch-ipn-bus`, applies `WantRunning` and `ControlURL` via `PATCH prefs`, calls `POST start` (with the auth key if provided), and triggers `POST login-interactive` when needed (required by Headscale and fresh unkeyed nodes after `start` to transition out of `NeedsLogin`).
3. Waits up to 20 seconds for `BrowseToURL`, `Running`, `NeedsMachineAuth`, or an explicit backend error. OAuth client secrets (`tskey-client-…`) are rejected upfront with clear guidance to use an auth key instead.

## Running tailscaled

`supervisor.NewTailscale` launches each desktop network's `tailscaled` with isolated parameters:

| Flag | Value |
|---|---|
| `--state`, `--statedir` | `<state>/identities/<id>/data/tailscaled.state` and its parent directory |
| `--socket` | Per-network `AF_UNIX` socket (`0700` dir) or account-restricted Windows named pipe ([run-modes.md](run-modes.md)) |
| `--port` | Configured UDP port (`0` for automatic selection) |
| `--tun` | `userspace-networking` (No privileges & Fusion), or `MyGo Tailscale` / `tsmygo0` / `utun` (Independent helper TUN) |
| `--socks5-server`, `--outbound-http-proxy-listen` | Configured loopback proxies (plus automatic loopback SOCKS5 bridge in Fusion mode) |
| `--encrypt-state=false`, `--hardware-attestation=false` | Passed when supported (`tailscaled --help`) so TPM resets or backup restores never lock out identities |
| `--windows-mode=dev` | Windows: permits custom named pipes restricted to the daemon's own account |

Key upstream `tailscaled` behaviors handled by the supervisor:
- **Empty vs. corrupted state**: A missing or empty `tailscaled.state` causes `tailscaled` to silently generate a brand-new node identity; the supervisor checks state integrity before launch and restores from rolling backups (`internal/tsstate`) instead.
- **Windows unattended persistence & SID ownership**: Without `ForceDaemon` (`unattended mode`), Windows `tailscaled` reverts to an empty background profile whenever no LocalAPI connection is open. Furthermore, Windows `tailscaled` scopes profiles in `_profiles` by `LocalUserID` SID (hiding user-owned profiles when run as `LocalSystem` and vice versa); `tsstate.Identity.Adopt` updates the profile owner SID (after saving a backup) before every start so run-mode switches preserve the signed-in node seamlessly.
- **macOS exit-node routing**: Upstream standalone `tailscaled` on macOS uses `userspaceBSDRouter` (`/sbin/route` without `-ifscope`), which can delete `en0`'s physical default and LAN routes when toggling `ExitNodeID`. Independent TUN mode therefore blocks Tailscale exit nodes on macOS (`macos-fusion-required`), while **Fusion mode** runs `tailscaled` safely in userspace with `ExitNodeID` enabled, collects control/DERP/peer endpoints for physical `/32` underlay bypasses (`Worker.Underlay()`), routes split defaults via `internal/exitroute`, and resolves `ExitDNS` over LocalAPI `/localapi/v0/dns-query`.

## Engine on Android

On Android, `internal/tsengine` links `tailscale.com/tsnet` directly into the single app binary ([android.md](android.md)):

- **Zero-syscall `MemTun`**: Supplies a custom in-memory `wireguard-go/tun.Device` (`tsengine.MemTun`, MTU 1280, honoring `tun.ReadPacketSpacing`) wired straight into `netmux.PacketLink`, avoiding kernel TUN descriptors or socketpair copies per engine.
- **Netlink-restricted phones**: Links `tailscale.com/feature/androidbin` so `tsnet`'s interface monitor succeeds on physical Android devices that block unprivileged `NETLINK_ROUTE` sockets (`netlinkrib: permission denied`).
- **Privacy & session lifecycle**: Sets `TS_NO_LOGS_NO_SUPPORT=true` to disable upstream log uploads, stores `tailscaled.state` in the network's identity folder for ~1.7 s warm reconnects, and refreshes pending sign-in URLs automatically if an idle control-plane login stream times out.
