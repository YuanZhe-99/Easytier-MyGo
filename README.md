# EasyTier MyGo

**EasyTier MyGo** is a native cross-platform client for [EasyTier](https://github.com/EasyTier/EasyTier), EasyTier mini, and [Tailscale](https://tailscale.com) on **Windows, macOS, Linux, and Android (Beta)**, built in Go with [MyGo](https://github.com/egoist/mygo).

It runs multiple EasyTier and Tailscale networks side by side, unifies local DNS and exit-node routing across engines, supervises engine health with bounded automatic recovery, shares active networks safely with supported MyGo apps, and keeps the graphical interface unprivileged at all times.

**[English Documentation](doc/en-us/README.md)** · **[中文文档](doc/zh-cn/README.md)** · **[User Guide](doc/en-us/user-guide.md)** · **[用户指南](doc/zh-cn/user-guide.md)** · **[Changelog](doc/en-us/version-history.md)**

---

## Overview & Use Cases

Running several overlay networks on one workstation, server, or phone often leads to conflicting TUN adapters, competing DNS settings, repeated elevation prompts, or duplicate peer-to-peer engines across apps. EasyTier MyGo solves those operational pain points in one client:

- **Multi-network workstations & home servers**: Connect work and personal Tailscale tailnets (including self-hosted [Headscale](https://headscale.net) control servers) alongside multiple EasyTier meshes and an optional lightweight EasyTier mini network without disturbing any standalone EasyTier or Tailscale installation on the machine.
- **Overlapping-subnet merging**: Use **Fusion mode (Beta)** to merge networks that share identical subnets (such as multiple `10.126.126.0/24` meshes or several `100.64.0.0/10` tailnets) behind a single virtual adapter or loopback proxy with deterministic priority ordering.
- **Private DNS & local HTTPS**: Reach devices across every active network under `<device>.<network>.mygo.internal`, `*.et.net`, and `*.ts.net`, and automatically issue/renew local TLS certificates from a built-in private CA or Let's Encrypt via Tailscale.
- **Shared transport for sibling MyGo apps**: Expose a zero-secret local bridge (`mygo-netbridge/v1`) so other supported MyGo apps reuse active networks, unified `4x4` **Node ID** addressing, and service discovery — including pure-userspace coexistence alongside Clash or corporate VPNs on Android.

## Supported Platforms

| Platform | System Requirements | Architectures | Package Formats | Implementation Highlights |
|---|---|---|---|---|
| **Windows** | Windows 10 (1809+) / Windows 11 | x64 (`amd64`), ARM64 (`arm64`) | NSIS installer (`-setup.exe`), portable archive (`-portable.zip`) | `EasyTierMyGoHelper` Windows Service, WinTun (`native` & `sing-tun`) and userspace modes, NRPT DNS routing |
| **macOS** | macOS 12+ | Apple silicon (`arm64`), Intel (`amd64`) | Disk image (`-installer.dmg`, `EasyTier MyGo.app`) | `launchd` helper, kernel `utun` (`native` & `sing-tun`) and userspace modes, `/etc/resolver` DNS routing |
| **Linux** | `systemd` + GTK 3 desktop (or headless `systemd` for CLI/service) | x64 (`amd64`), ARM64 (`arm64`) | `.deb` package, rootless `.tar.gz` (`install.sh`) | Socket-activated `systemd` helper, kernel TUN (`native` & `sing-tun`) and userspace modes, `systemd-resolved` DNS routing |
| **Android (Beta)** | Android 10+ (API 29+) | ARM64 (`arm64-v8a`) | Signed `.apk` | Single-process app combining `libeasytier_ffi.so` and `tsnet` behind one `VpnService` (`tun0`) or in no-system-VPN userspace coexistence mode |

Features currently designated **Beta**: Android client, Fusion mode, Exit nodes, and Same computer multi-path connection spreading.

## Core Capabilities

### Multi-Engine Virtual Networking
- **EasyTier & Tailscale side by side**: Run any number of EasyTier networks, one lightweight EasyTier mini network, and multiple Tailscale or Headscale networks concurrently, each with an isolated state directory, socket/pipe, and device identity.
- **Lossless raw TOML configuration**: Edit profiles through structured forms or a line-numbered TOML editor. Comments, key order, and unknown upstream fields remain intact; saves are SHA-256 conflict-checked and backed up, and failed configuration changes roll back automatically after a 30-second health window.
- **Evidence-based health recovery**: Separates local process crashes and management hangs (`local-fault`, `unresponsive`) from sign-in prompts or quiet single-node networks, restarting only broken local engines within a persisted sliding retry budget and never overriding a manual disconnect.
- **Verified engine lifecycle**: Ships with a verified EasyTier core (`v2.7.2`), installs official EasyTier, EasyTier mini, and Tailscale releases (targeting [LocalAPI v0](doc/en-us/tailscale-upstream.md#localapi-contract)), and supports optional per-engine unattended updates with automatic rollback.

### Privilege & Network Modes
- **Authorize once, never run the GUI elevated**: Select among three desktop [run modes](doc/en-us/run-modes.md) at any time:
  - **No privileges** — Runs networks in userspace (`no_tun` / loopback proxy) with zero administrator prompts.
  - **Follow GUI** — Installs the privileged system helper once; TUN adapters stay active only while the GUI session is open.
  - **Background service** — Uses the same helper to keep networks connected from system boot before user sign-in.
- **Independent & Fusion modes**:
  - **Independent mode** (desktop default) — Each network manages its own virtual adapter or proxy.
  - **Fusion mode (Beta)** (Android default, optional on desktop) — Multiplexes all active networks behind one virtual adapter (default `wireguard-go` or optional [sing-tun](https://github.com/SagerNet/sing-tun) backend on desktop) or one loopback SOCKS5 + HTTP CONNECT proxy (`127.0.0.1:10808`), with conflict-aware addressing and user-ordered network priority.

### Unified DNS, Exit Nodes, Multi-Path & Certificates
- **MyGo DNS**: Local cross-network resolver answering `<host>.<network>.mygo.internal`, EasyTier MagicDNS (`*.et.net`), Tailscale MagicDNS (`*.ts.net`), split DNS, reverse `PTR` records, and custom aliases. Optional **Handle all DNS** adds loop-safe OS routing, ordered UDP/TCP/**DoT** (`tls://`)/**DoH** (`https://`) upstreams, per-server **Direct** vs. **Exit node** routing, and four query strategies (**Ordered**, **Strict order**, **Parallel**, **Fastest**).
- **Exit nodes (Beta)**: Route host internet traffic through an EasyTier or Tailscale exit peer with crash-journaled split default routes (`0.0.0.0/1`, `128.0.0.0/1`) and automatic physical-gateway `/32` underlay bypasses.
- **Same computer (Beta) & App Network Assistant**: Assigns every desktop and phone a deterministic `4x4` **Node ID**, verifies peer ownership and sibling MyGo services over TCP port `25880`, spreads new outgoing connections across verified multi-network paths in Fusion mode, and shares networks with supported MyGo apps over an isolated [local bridge](doc/en-us/app-assistant.md).
- **Local HTTPS certificates**: Built-in private Certificate Authority for internal names (`*.et.net`, `*.mygo.internal`) and Let's Encrypt issuance via Tailscale (`*.ts.net`), with atomic renewal and approved reload hooks for Caddy, Nginx, or containers.

### Native Desktop & Mobile Experience
- **Responsive desktop & Material 3 Android UI**: Friendly peer names, offline bundled vendor logos, drag-and-drop network ordering, on-demand traffic charts, desktop tray/menu-bar Quick panel, and adaptive foldable two-pane layouts.
- **Battery-conscious Android lifecycle**: Supports Always-on VPN, Quick Settings tile, Trusted Wi-Fi pause, Wi-Fi-only networks, per-app VPN routing, and 3-tier [on-demand standby](doc/en-us/android.md#lifecycle) waking on matching packets, DNS queries, or scoped app leases.
- **Four interface languages**: English, Simplified Chinese (简体中文), Traditional Chinese (繁體中文), and Japanese (日本語).

## Download, Installation & Quick Start

Download the latest release package for your platform from [GitHub Releases](https://github.com/YuanZhe-99/Easytier-MyGo/releases):

- **Windows**: Run `easytier-mygo-<version>-windows-<arch>-setup.exe` (`arch` = `amd64` or `arm64`), or extract `easytier-mygo-<version>-windows-<arch>-portable.zip`.
- **macOS**: Open `easytier-mygo-<version>-darwin-<arch>-installer.dmg` (`arch` = `arm64` or `amd64`) and drag **EasyTier MyGo** into `/Applications`. Because builds are signed with an Apple Development certificate rather than Apple-notarized, clear quarantine once if Gatekeeper blocks first launch:
  ```bash
  xattr -dr com.apple.quarantine "/Applications/EasyTier MyGo.app"
  ```
- **Linux**: Install the Debian package (`sudo apt install ./easytier-mygo_<version>_<arch>.deb`), or extract `easytier-mygo-<version>-linux-<arch>.tar.gz` and run `./install.sh` for a rootless `~/.local` install (`libayatana-appindicator3-1` is recommended for the system tray icon).
- **Android (Beta)**: Install `easytier-mygo-<version>-android-arm64.apk` on an ARM64 device running Android 10 or newer.

On first desktop launch, an interactive six-step tour helps you pick a run mode. Click **+** to create or import an EasyTier `.toml` profile or create and sign in to a Tailscale network. See the **[User Guide](doc/en-us/user-guide.md)** ([中文用户指南](doc/zh-cn/user-guide.md)) for step-by-step instructions.

## CLI & Configuration Quick Reference

Desktop packages include `easytier-mygo-ctl`, a scriptable CLI client speaking the same authenticated local API as the GUI:

```bash
easytier-mygo-ctl list                                  # List networks, health, virtual IPs, and overlaps
easytier-mygo-ctl create "Office" office.toml           # Create an EasyTier network from a TOML file
easytier-mygo-ctl connect <network-id>                  # Connect, disconnect, apply, or retry a network
easytier-mygo-ctl config <network-id>                   # Print raw TOML configuration
easytier-mygo-ctl save <network-id> office.toml         # Conflict-checked atomic TOML update
easytier-mygo-ctl tailscale create "Work"               # Create a Tailscale network profile
easytier-mygo-ctl tailscale login <network-id>          # Start browser or --auth-key Tailscale sign-in
easytier-mygo-ctl fusion mode fusion                    # Switch between independent and fusion modes
easytier-mygo-ctl fusion status                         # Inspect Fusion adapter/proxy, prefixes, and conflicts
easytier-mygo-ctl dns query nas.office.mygo.internal    # Test MyGo DNS resolution and upstream routing
easytier-mygo-ctl exit list                             # List cross-engine exit-node candidates
easytier-mygo-ctl assistant status                      # Inspect 4x4 Node ID, bridge dataplane, and attached apps
easytier-mygo-ctl cert status                           # Inspect private CA and TLS certificate jobs
```

## Build from Source

### Prerequisites

- **Go 1.27.5+** (`mygo` is invoked automatically via `go tool mygo`).
- **`upx`** on `PATH` when fetching Windows or Linux EasyTier archives (`tools/deps fetch`; macOS archives are not UPX-packed).
- **Desktop GUI prerequisites**: Xcode Command Line Tools on macOS; GTK 3 development headers and `libayatana-appindicator3-1` on Linux; NSIS (`makensis`) on Windows only when building the setup `.exe`.
- **Android prerequisites**: JDK 17, Android SDK & NDK, and `libeasytier_ffi.so` compiled for `aarch64-linux-android` (see [Android build instructions](doc/en-us/android.md#build)).

### Build Commands

```bash
# Build for the current desktop OS and architecture (fetches core, builds daemon & CLI, packages app)
scripts/build.sh

# Build specific desktop targets
scripts/build.sh windows/amd64 windows/arm64 linux/amd64

# Build the Android ARM64 APK and AAB
go tool mygo build -platform android/arm64 .
```

Outputs are written to `build/<goos>-<goarch>/` (and `build/android/` for Android). For local verification gates, isolated daemon debugging, and live integration tests, see [doc/en-us/development.md](doc/en-us/development.md) and [doc/en-us/packaging.md](doc/en-us/packaging.md).

## Network Access, Permissions, Data Storage & Privacy

- **Zero telemetry**: EasyTier MyGo collects no analytics or crash reports, sets `TS_NO_LOGS_NO_SUPPORT=true` on embedded Tailscale, and bundles all device vendor SVG logos offline.
- **On-demand external connections only**:
  - **GitHub** (`api.github.com`, `github.com`) when checking or downloading EasyTier releases or signed desktop app updates (automatic checks can be disabled in Settings).
  - **Tailscale Packages** (`pkgs.tailscale.com`) when downloading official Tailscale releases on Windows or Linux, and **Go Module Proxy** (`go.dev`, `proxy.golang.org`, `sum.golang.org`) only when compiling Tailscale locally on macOS (**Build here**).
  - **Let's Encrypt** (via `tailscaled`) only when a Tailscale HTTPS certificate job is configured.
- **Privilege & IPC isolation**: The GUI never runs elevated. The privileged helper authenticates callers strictly via kernel peer credentials (`SIO_AF_UNIX_GETPEERPID` + token checks on Windows, `LOCAL_PEERCRED` on macOS, `SO_PEERCRED` + `SO_PEERGROUPS` on Linux) against a default-deny request table. Sibling MyGo apps connect to a separate read/stream-only endpoint (`bridge.sock` or Android `BridgeService` over Binder `Os.socketpair` FDs) that never exposes secrets or administrative mutations.
- **Local storage & redaction**: Profiles, `computer.json` keys, and `tailscaled.state` identities are stored locally with `0600` permissions inside the user or helper state directory. Network secrets, private keys, auth keys, and sign-in URLs are scrubbed from API snapshots, logs, events, and exported diagnostic bundles.

## Documentation

- **User Guides & Features (English)**: [Documentation Index](doc/en-us/README.md) · [User Guide](doc/en-us/user-guide.md) · [Run Modes](doc/en-us/run-modes.md) · [Configuration](doc/en-us/configuration.md) · [MyGo DNS](doc/en-us/dns.md) · [HTTPS Certificates](doc/en-us/certificates.md) · [Same Computer](doc/en-us/same-computer.md) · [App Network Assistant](doc/en-us/app-assistant.md) · [Android](doc/en-us/android.md)
- **Architecture & Development (English)**: [Architecture](doc/en-us/architecture.md) · [Package & Function Index](doc/en-us/functions/INDEX.md) · [Health Monitoring](doc/en-us/health-monitoring.md) · [GUI Design](doc/en-us/gui.md) · [Platform Notes](doc/en-us/platform-notes.md) · [Development](doc/en-us/development.md) · [Packaging](doc/en-us/packaging.md) · [CI/CD](doc/en-us/ci-cd.md) · [Translation Guide](doc/en-us/translation-guide.md)
- **Upstream Contracts & History (English)**: [EasyTier Upstream](doc/en-us/easytier-upstream.md) · [Tailscale Upstream](doc/en-us/tailscale-upstream.md) · [Version History](doc/en-us/version-history.md)
- **简体中文文档**: [文档总览](doc/zh-cn/README.md) · [用户指南](doc/zh-cn/user-guide.md) · [运行方式](doc/zh-cn/run-modes.md) · [配置管理](doc/zh-cn/configuration.md) · [MyGo DNS](doc/zh-cn/dns.md) · [证书管理](doc/zh-cn/certificates.md) · [同一台电脑](doc/zh-cn/same-computer.md) · [App 组网助手](doc/zh-cn/app-assistant.md) · [Android 客户端](doc/zh-cn/android.md) · [架构设计](doc/zh-cn/architecture.md) · [包与函数索引](doc/zh-cn/functions/INDEX.md) · [开发指南](doc/zh-cn/development.md) · [版本历史](doc/zh-cn/version-history.md)

## Acknowledgements

- **[EasyTier](https://github.com/EasyTier/EasyTier)** — Core mesh networking engine, CLI, and Android FFI library (LGPL-3.0).
- **[Tailscale](https://tailscale.com)** — Tailscale daemon and embedded `tsnet` engine (BSD-3-Clause). EasyTier MyGo is an independent client and is not affiliated with Tailscale Inc.
- **[MyGo](https://github.com/egoist/mygo)** — Native Go UI framework and build toolchain, paired with shared MIT foundation modules (`MyGo-UI`, `MyGo-Helper`, and `MyGo-Network`).
- **[sing-tun](https://github.com/SagerNet/sing-tun)** — Optional desktop Fusion TUN adapter backend and `gVisor` / `System` / `Mixed` network stacks, with [sing](https://github.com/SagerNet/sing) (GPL-3.0-or-later).
- **[EasyTier-iOS](https://github.com/EasyTier/EasyTier-iOS)** — UI design inspiration and application icon artwork (see [resources/NOTICE](resources/NOTICE)).
- **[Arion](https://github.com/AstraFoundry/Arion)** — Layout inspiration for the first-run onboarding tour (no code copied).
- **[Lucide](https://lucide.dev)** — Interface line icons (ISC).
- **Vendor logos** — Monochrome device manufacturer marks sourced primarily from [Simple Icons](https://simpleicons.org/) (CC0) and public-domain Wikimedia Commons geometry (see [SOURCES.md](internal/gui/assets/logos/SOURCES.md)).

## License

EasyTier MyGo is licensed under [GPL-3.0](LICENSE) and links [sing-tun](https://github.com/SagerNet/sing-tun) (with [sing](https://github.com/SagerNet/sing)) under GPL-3.0-or-later for the optional desktop Fusion adapter backend. Shared foundation modules (`MyGo-UI`, `MyGo-Helper`, and `MyGo-Network`) are licensed under MIT, Protocol Buffers for Go is licensed under BSD-3-Clause, bundled EasyTier binaries and `libeasytier_ffi.so` are licensed under LGPL-3.0, bundled `upx` on Windows and Linux is licensed under GPL-2.0-or-later with the UPX stub exception, and Tailscale wire structs and Android `tsnet` are licensed under BSD-3-Clause. Full third-party notices and source attributions live in [resources/NOTICE](resources/NOTICE).
