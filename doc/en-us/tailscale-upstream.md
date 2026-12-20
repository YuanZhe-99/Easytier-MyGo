# Tailscale upstream

What this application relies on from Tailscale, and what was verified against a real tailscaled.
The adapter uses **LocalAPI v0**, with **Tailscale 1.106.6** as its reference implementation.

## Licensing

Tailscale's code and binaries are BSD-3-Clause, compatible with GPL-3.0. `internal/tailscaleadapter`
copies a few structs from tailscale.com instead of importing it (about 550 modules); they carry
the notice and `LICENSE.tailscale` sits beside them, and `resources/NOTICE` repeats it for
binary distributions. The name is used only to say what is supported; no logo; EasyTier MyGo is
not affiliated with Tailscale Inc.

## Releases and verification

`https://pkgs.tailscale.com/{stable,unstable}/?mode=json` names the newest version of a track
(stable versions have an even minor number). Every package has `<file>.sha256` and `<file>.sig`.
The signature is ed25519 over blake2s-256 of the file followed by its length (little-endian
uint64), made by a signing key from `/distsign.pub`, which is itself signed (`/distsign.pub.sig`)
by one of the root keys pinned in `third_party/tailscale.json` (copied from tailscale.com
`clientupdate/distsign/roots`). Older versions stay downloadable under their file names.

| Platform | Package | Taken |
|---|---|---|
| Linux | `tailscale_<v>_<arch>.tgz` | `tailscaled`, `tailscale` |
| Windows | `tailscale-setup-<v>-<arch>.msi` (`x86` for 386) | `tailscaled.exe`, `tailscale.exe`, `wintun.dll` from `msiexec /a`, which needs no administrator rights and installs nothing |
| macOS | only the GUI app with its system extension; no standalone tailscaled | MyGo's build of the same version (below) |

`tools/deps check` compares the stable distribution pin with the latest stable release. Desktop
first install selects the newest downloadable stable version offered by the daemon, including
the pin as a fallback. Existing installations, explicit pins, release channels, package verification,
backup and rollback still apply. There is no release allowlist for Tailscale.

### macOS

Tailscale's macOS app runs its backend in a system extension signed with Tailscale's team ID,
which cannot run as separate instances, so a macOS core comes from one of three places
(`internal/cores`, recorded as the core's source):

| Source | How | Verified by |
|---|---|---|
| MyGo build (`mygo-build`) | The workflow `tailscale-macos.yml` builds the pinned and the newest stable version daily (`tools/tsbuild`), for Apple silicon and Intel, and publishes them as the GitHub release `tailscale-v<version>` (never marked latest; app updates take only `v` tags): `tailscale-mygo_<v>_darwin_<arch>.tgz` holding `tailscaled`, `tailscale` and Tailscale's `LICENSE`, with `.sha256` and `.sig`. Install downloads it. | SHA-256, then the release key (`bundlesig.VerifyPackage`: ed25519 over a domain prefix and the package's SHA-256); a development build without the key refuses it |
| Built here (`built-here`) | Build here (`cores.install` with `build`) downloads the newest stable Go (SHA-256 from go.dev) and compiles the version on this Mac | the source itself, as below |
| Homebrew (`homebrew`) | Use copies Homebrew's `tailscaled` and `tailscale` (`brew install tailscale`, version from its Cellar path) | nothing: Homebrew did; the helper takes it only from `easytier-mygo-svc helper add-tailscale` run by an administrator |

A build (`internal/tsbuild`), in CI or here, fetches `tailscale.com@v<version>` from the Go module
proxy, checked against sum.golang.org, so it is Tailscale's tagged source byte for byte; only
tagged (stable) versions exist there. It compiles `./cmd/tailscaled` and `./cmd/tailscale` with
`CGO_ENABLED=0 -trimpath` and stamps the version as Homebrew does (`version.shortStamp`,
`version.longStamp=<v>-mygo`, the commit). Every go command gets a complete environment of its
own: `GOENV=off`, `GOTELEMETRY=off`, `GOFLAGS=-modcacherw`, `GOPROXY`/`GOSUMDB` fixed, and
`HOME`, `GOPATH`, the module and build caches and temporary files under one scratch directory
(here `<cores>/tailscale/.build`), which is removed afterwards, as is one left by an interrupted
build. With "Keep the build tools" (`Settings.KeepTailscaleBuild`) only the output and temporary
files go: the Go toolchain stays (replaced when go.dev lists a newer stable one; used as it is
when go.dev cannot be reached), and so do the downloaded modules and the build cache, so the next
build downloads and compiles only what changed. Switching it off deletes them; the cores list
reports their size (`build_tools`). A build here needs about 2 GB while it runs (more, slowly
growing, when kept) and takes minutes; the local API client waits
up to 45 minutes for it. CI also runs the native `tailscale version` and checks the code
signature before publishing; the programs are signed with the app's Apple Development
certificate, not notarized (the core manager's downloads carry no quarantine flag).

Automatic updates download the next MyGo build once it is published (a version not built yet is
skipped until then), or, with "Build new versions on this Mac" (`CoreUpdatePolicy.Build`), compile
the newest stable version here, with the kept tools when they are kept. A Homebrew copy as the
newest installed version is not updated (`homebrew`). Pre-releases have no tagged source, so macOS offers none.
Checking for releases lists the newest stable version before its MyGo build is published, marked
`not_built` (`TailscaleLatest` returns it with `ErrNotBuilt`): it can be built here at once,
and Install appears once the build is published.

## LocalAPI contract

The adapter's `LocalAPIVersion` selects the HTTP path. `ReferenceVersion` records the upstream
source reviewed for this implementation. The installed binary can differ from that reference.
Android connects through `tsnet.Server.LocalClient()` in the app and uses the same HTTP contract.
The separate `tailscale.com` dependency in `go.mod` determines the Android implementation.

Upstream [handlerForPath](https://github.com/tailscale/tailscale/blob/v1.106.6/ipn/localapi/localapi.go#L309-L327)
matches `/localapi/v0/`. The [Go client](https://github.com/tailscale/tailscale/blob/v1.106.6/client/local/local.go#L4-L10)
documents stability per method. The `Tailscale-Cap` header reports a capability number. Neither
that number nor the `v0` prefix guarantees that every future build offers the required handlers,
fields, flags or semantics. A release can work while those requirements hold. Missing endpoints,
rejected preferences and incompatible responses still follow the normal failure paths.

Each managed tailscaled has its own socket; the daemon talks to it through
`tailscaleadapter.Client`: HTTP/1.1 and JSON under `/localapi/v0/`, host name
`local-tailscaled.sock`, one connection per request (5 s), the IPN bus as a long-lived stream. On
Windows the client opens the named pipe for overlapped I/O (deadlines work) and refuses it unless
this account owns it and its access list admits no one else.

| Endpoint | Use | Client |
|---|---|---|
| `GET status` (`?peers=false`) | node, tailnet, peers, health, sign-in URL | `Status` |
| `GET` / `PATCH prefs` | read preferences; change those marked `…Set` | `Prefs`, `EditPrefs` |
| `POST start` | start the backend, optionally with an auth key | `Start` |
| `POST login-interactive` | ask for a sign-in URL (arrives as `BrowseToURL`) | `LoginInteractive` |
| `POST logout` | sign out (the identity becomes invalid) | `Logout` |
| `GET dns-config` | the tailnet's raw DNS settings | `DNSConfig` |
| `GET derpmap` | the tailnet's DERP relay map (Fusion underlay bypasses) | `DERPMap` |
| `GET dns-query?name=&type=` | resolve through the instance; raw DNS answer | `DNSQuery` |
| `GET watch-ipn-bus?mask=N` | state, prefs, health and status changes | `WatchIPNBus` |
| `GET cert/<domain>?type=pair&min_validity=D` | the node's Let's Encrypt certificate (3 min) | `CertPair` |

Failures are classified (`tailscaleadapter.KindOf`): `unavailable` (no socket), `unreachable`,
`timeout`, `denied` (403), `not-found` (404, an older tailscaled), `no-netmap` (503),
`rejected` (other 4xx, with tailscaled's reason), `server` (5xx), `parse`, `rate-limited` (429
from `cert`, with `Retry-After` as `Error.RetryAfter`).

Certificates (read in the v1.106.3 source, not yet run against Let's Encrypt): `cert/<domain>`
needs write or cert access and answers the key PEM followed by the certificate chain PEM (leaf,
then intermediates); the client splits them where a PEM end line meets the next begin line, as
Tailscale's own client does. tailscaled accepts only one of the status's `CertDomains` (the node's
own `<host>.<tailnet>.ts.net`, listed only while HTTPS certificates are on in the tailnet's admin
console), caches the certificate and an ECDSA P-256 key under its state directory (`certs/`),
and renews on a request: when Let's Encrypt's renewal window (ARI) opens, else after two thirds
of the lifetime, in the background while the cached one is returned; `min_validity` above the
remaining lifetime renews at once. Errors are plain text with status 500 ("your Tailscale account
does not support getting TLS certs", "invalid domain …"), 429 for Let's Encrypt's rate limits.

Secrets: an auth key goes only into the `start` request and never into an error; messages pass
through `Redact` (`tskey-…`, `privkey:…`, `nlpriv:…`). The sign-in URL is never logged. The
preferences' key material (`"Config"`) is not decoded.

## Signing in

`Client.SignIn` follows `tailscale up`:

1. Without an auth key and without `Force`, a pending sign-in URL (`status` → `AuthURL`) is
   returned as it is, a running node is done and one waiting for approval says so; nothing is
   restarted, so asking again never replaces a URL someone is opening.
2. Otherwise it subscribes to the IPN bus first, sets `WantRunning` and the control server
   (`PATCH prefs`), calls `start` (with the auth key, if any), then `login-interactive`: always
   without a key, with one when the node has no node key yet or `Force` is set. `start` only
   hands tailscaled the key; without `login-interactive` a new node waits in `NeedsLogin`
   (seen against Headscale, as `tailscale up` does it).
3. It waits (20 s) for the first of: a sign-in URL (`BrowseToURL`), `Running`, `NeedsMachineAuth`
   (an administrator must approve the device) or an error (`ErrMessage`, key removed). A forced
   sign-in of a running node waits for the new URL.

Verified against Headscale 0.29.8 (2026-12-03, in a container, `control_url`
`http://127.0.0.1:…`): one node signed in with an auth key, another through the sign-in URL
approved with `headscale auth register`; both ran and saw each other. Such a node's status has
no `CertDomains`, and its tailnet name is what Headscale reports.

OAuth client secrets (`tskey-client-…`) are refused: turning one into an auth key needs
Tailscale's API, which only its CLI does. Signing out (`logout`) also cancels a pending sign-in.
The daemon offers these as `tailscale.login` and `tailscale.logout` (write tier); the URL and the
key travel only in that request and its answer, never in a status, log or event.

## Running tailscaled

The Tailscale engine (`supervisor.NewTailscale`) starts each network's tailscaled with:

| Flag | Value |
|---|---|
| `--state`, `--statedir` | `<state>/identities/<id>/data/tailscaled.state` and its directory |
| `--socket` | the network's socket or named pipe ([run-modes.md](run-modes.md)) |
| `--port` | the document's `port` (`0`: any free port) |
| `--tun` | `userspace-networking`, or `tsmygo0` / `MyGo Tailscale` / `utun` in TUN mode |
| `--socks5-server`, `--outbound-http-proxy-listen` | the document's proxies, when set |
| `--encrypt-state=false`, `--hardware-attestation=false` | when the build has them (TPM builds), so a TPM reset or a restore never invalidates the identity |
| `--windows-mode=dev` | Windows: a socket of our own, the pipe restricted to the daemon's account |

`TS_LOGS_DIR` keeps tailscaled's own log buffers in the identity's data directory. Optional flags
are read once per binary from `tailscaled --help`. The daemon never passes an auth key on the
command line.

Facts the engine relies on (1.104.7 source, unchanged in 1.106.3 and 1.106.4):

- An empty or missing state file makes tailscaled start as a new node (`store.NewFileStore`); a
  file that is not JSON makes it exit. The daemon restores either from a backup first.
- On Windows, when no LocalAPI client is connected tailscaled switches to the "background
  profile": without unattended mode (`ForceDaemon`) it disconnects and forgets an unsaved
  profile's preferences. The daemon's requests use one connection each, so every managed
  instance runs with `ForceDaemon` on (no effect on other systems).
- On Windows, Tailscale's system policies (`HKLM\SOFTWARE\Policies\Tailscale`) apply to every
  tailscaled on the computer, managed instances included.
- On Windows each profile in the state's `_profiles` names its owner (`LocalUserID`: the account's
  SID, empty for LocalSystem); the current profile is `_current/<SID>` for an account and
  `_current-profile` for LocalSystem, and `server-mode-start-key` names the profile an unattended
  start uses. When an account connects, profiles another account owns are hidden: tailscaled
  switches to a new empty profile and drops `server-mode-start-key`. A state moved between the
  user daemon and the helper therefore looks signed out until its owner is changed (seen moving
  between run modes in 0.3.9, 2026-12-03); the engine changes it before each start
  ([run-modes.md](run-modes.md)).
- On macOS, standalone `tailscaled` in TUN mode uses `userspaceBSDRouter` (`/sbin/route add/delete`
  without `-ifscope`). Setting or clearing `ExitNodeID` on that router can delete the physical
  interface's global `default` and LAN routes until Wi-Fi is restarted. In Independent mode, this
  application therefore blocks setting a Tailscale TUN exit node on macOS (`macos-fusion-required`,
  enforced in both `daemon/exit.go` and `supervisor/tailscale.go`); in **Fusion mode**, `tailscaled`
  is forced into `--tun=userspace-networking` + `--socks5-server=127.0.0.1:<port>` with
  `CorpDNS=true` and `ExitNodeID` enabled, while `internal/exitroute` manages split defaults
  (`0.0.0.0/1` + `128.0.0.0/1`) + `/32` underlay bypasses safely without touching `en0`'s default
  route. Because `--tun=userspace-networking` disables `netns` inside `tailscaled`, the Tailscale
  worker collects control-plane hosts, `log.tailscale.io`, active `DERPMap` IPv4 nodes, `CurAddr`,
  `PeerRelay`, and active/exit peer `Addrs` via `Worker.Underlay()` so every encrypted underlay
  path stays on the physical gateway, and `dnsmanager` forwards `ExitDNS` through `tailscaled`'s
  LocalAPI `/localapi/v0/dns-query` (`ViaInstance`) instead of dialing peer PeerAPI over OS TCP.
- Desktop Tailscale engines subscribe to `WatchIPNBus` (`tailscale.watchIPNBus`, `SetNotify` →
  `Worker.Refresh`) so backend state, health, login URL, and peer/exit changes refresh immediately
  even while idle polling slows down when the window is hidden in the tray.

## Verified behavior

tailscaled 1.104.7, 1.106.3 and 1.106.4, linux-arm64 official tarball, userspace mode, never
signed in (2026-12-02 and 2026-12-04; fixtures in `internal/tailscaleadapter/testdata`,
re-captured from 1.106.5 on 2026-12-12):

- A request with another host name is refused with 403; unknown endpoints answer 404.
- Without a network map, `dns-config` answers 503 with the text `no netmap`; `dns-query` still
  answers (an empty answer, no resolvers).
- `PATCH prefs` answers the whole preference set; an invalid route (host bits set) is refused with
  400 and `{"Error": …}`, while an invalid tag name is accepted locally (the control server judges
  it).
- The IPN bus mask is a decimal number; the first message carries the state as a number
  (`2` = NeedsLogin), the preferences, the status and the health warnings.
- The socket is created with mode 0666, so managed sockets live in 0700 directories; the state
  file is 0600 and its directory (`--statedir`) holds `tailscaled.state` and a DNS cache.
- Userspace mode configures no system DNS (`dns: OScfg: {}`).

The engine with tailscaled 1.104.7, userspace mode, never signed in (2026-12-02), on WSL Debian 13
arm64 and Windows 11 arm64 (beside a running Tailscale service, left untouched):

- The user daemon installs 1.104.7 itself (verified), starts each network's tailscaled with the
  flags above (two at once on Linux, no clash), and reports `needs-login`.
- The preferences read back with Tailscale's own CLI over the network's socket or pipe match the
  document and the managed values; a new hostname and route are applied with the revision.
  Without `ForceDaemon`, Windows showed Tailscale's defaults again on the next connection; with
  it the edit stays.
- After `kill -9` the worker restarts tailscaled; a damaged state file with no backup blocks the
  start and stays as it was; with a backup it is restored and the damaged file set aside.
- Stopping leaves no tailscaled; deleting the network removes its identity directory.

Moving to 1.106.3 (2026-12-02): between 1.104.7 and 1.106.3 the LocalAPI handlers, tailscaled's
flags and the signing root keys are unchanged; preferences gained `Tailnet` (a sign-in hint, not
used) and the IPN bus `NodeGUIVisibility` (not requested). Installing 1.106.3 in the WSL test
daemon moved the signed-in network to it with its identity backed up: same node, still signed
in, its peers, MagicDNS names, split DNS route, exit-node candidates and enforced preferences as
before. The MSI (Windows arm64) and the tarball (Linux arm64) install verified.

Moving to 1.106.4 (2026-12-04): between 1.106.3 and 1.106.4 the LocalAPI handlers, tailscaled's
flags and the signing root keys are unchanged; peer status and the IPN bus's peer state gained
`Protocol` (`wg-v1`, or `wg-v1-ts-pqh-v1` for a post-quantum hybrid session; not used). The
signed-out fixtures differ only in the version, session ID and times. Both WSL test networks
moved to it: same nodes, still signed in, the same peers, exit-node candidate and MagicDNS names
through MyGo DNS. The MSI (Windows arm64) and the tarball (Linux arm64) install verified.

Moving to 1.106.5 (2026-12-12): between 1.106.4 and 1.106.5 tailscaled's flags and the signing
root keys are unchanged, and so are the LocalAPI handlers the client uses; peer status gained
`LastProtocol` (not used), `serve-config` refuses path and socket handlers on Tailscale's
sandboxed macOS app, and that app publishes a separate read-only LocalAPI token
(`internal/systs` reads none). The signed-out fixtures differ only in the version, session ID,
times and the DNS query ID, and `TestLiveLocalAPI` passed against it. The MSI (Windows arm64) and
the tarball (Linux arm64) install verified. The Android engine's `tailscale.com` moved with it and
builds for android/arm64. No signed-in network was moved (the desktop test identities were
removed on 2026-12-04).

For 1.106.6 (2026-12-19) the LocalAPI handlers, preferences, status and IPN notifications,
daemon flags and signing roots match 1.106.5. Verified both signed ARM64 packages. Recaptured
the six signed-out fixtures from the Linux tarball. Only the version, session ID, warning time
and tag, and DNS request ID changed. The real adapter and user-mode engine passed with a
temporary identity. Android passed the netlink-denied startup, memory tunnel and failed-start
tests. A signed-in upgrade remains unverified.

Signing in (WSL Debian 13 arm64, 2026-12-02, the maintainer's tailnet, userspace mode, shields
up; fixtures `status-signedin.json` and `dns-config-signedin.json`, sanitized):

- `tailscale.login` returned a `login.tailscale.com/a/…` URL; asking again returned the same URL.
  Applying a new revision restarted tailscaled, after which a new URL was issued.
- After the maintainer signed in: connected, 10 of 16 peers online over DERP, the account (login,
  tailnet, node name, key expiry) in the status, an identity backup (`signed-in`) written at once.
- A new hostname applied to the signed-in node restarted it: same address, no new sign-in, no new
  backup (same node key), and its MagicDNS name followed the new hostname.
- A forced sign-in returned a new URL while the node kept running; signing out left it in
  `NeedsLogin` with its backups deleted and its state file kept.
- MagicDNS turned off from outside (the live adapter test) was turned back on by the next
  preference check.

MyGo DNS with a signed-in userspace network (WSL, user daemon, 2026-12-02): `dns status` listed
the tailnet's MagicDNS suffix (answered from its own names) and Tailscale's `ts.net` route (through
its tailscaled); a peer's MagicDNS name answered `A` and `AAAA` from the registry, an unknown name
under the suffix "no such name", the peer's `<host>.<network>.mygo.internal` name its tailnet
address, and a `ts.net` name went through tailscaled's `dns-query` (34 ms). Signed out: before
the fix in this version the names stayed until the next check; sign-in and sign-out now check at
once (`Worker.Refresh`, unit-tested). Not run: the TUN network's direct and DNS-over-HTTPS
forwarding and the system routing of tailnet suffixes (both need the helper).

## Engine on Android (1.106.4)

On Android the engine is linked into the app's Go program (PLAN.md, Phase 5), not run as
tailscaled. Verified on an arm64 Android 16 emulator on 2026-12-04, signed in to the maintainer's
tailnet as a test node:

- `tsnet.Server.Tun` takes a custom `tun.Device` from Tailscale's wireguard-go fork. Its `Read`
  fills one buffer with packets and keeps `tun.ReadPacketSpacing` (64) bytes free before, between
  and after them. From v0.6.0, a zero-syscall in-memory bridge (`tsengine.MemTun`, batch size 1,
  MTU 1280, wired directly to `netmux.PacketLink`) replaces the earlier kernel `AF_UNIX` socketpair,
  opening no kernel TUN and avoiding extra socket syscalls.
- Through that device: 20 of 20 ICMP echoes to a tailnet server answered, 43.7 ms on average. A
  node with shields up answers none (it accepts no incoming connections).
- The identity stays in the state directory: a restart reached Running in 1.7 s with no new
  sign-in. The engine also started inside an app's process (app user, not a shell), up to
  waiting for sign-in.
- `TS_NO_LOGS_NO_SUPPORT=true` keeps the engine from uploading its logs.
- Sign-in waits on a long-lived request to the control server. On the emulator that request was
  dropped silently after about 15 idle minutes; an approval given later never arrived and a new
  link was needed. The app asks for a new link when one has waited too long.
- The program with the engine and nothing else is 19.5 MB (stripped).
- tsnet's network monitor lists interfaces with Go's `net.Interfaces`, which most phones deny an
  app (`tsnet: route ip+net: netlinkrib: permission denied`, seen on the maintainer's phone; the
  emulator allows it). Unless the program links `tailscale.com/feature/androidbin`, the node
  never starts. With it, a test binary denied netlink by a seccomp filter started a new node and
  got a sign-in link in 1.3 s (emulator, 2026-12-04).
- In the app the engine is `internal/tsengine` ([android.md](android.md)). Importing
  `tailscale.com` raises the module's Go version to 1.27.4; desktop builds do not link it.
