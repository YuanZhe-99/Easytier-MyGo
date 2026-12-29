# EasyTier MyGo

**EasyTier MyGo** is a native cross-platform client for [EasyTier](https://github.com/EasyTier/EasyTier), EasyTier mini, and [Tailscale](https://tailscale.com) on **Windows, macOS, Linux, and Android (Beta)**, built in Go with [MyGo](https://github.com/egoist/mygo).

It lets you run multiple EasyTier and Tailscale networks side by side, manages DNS and exit nodes across engines, monitors network health with bounded automatic recovery, and keeps the graphical interface unprivileged at all times.

**[English Documentation](doc/en-us/README.md)** · **[中文文档](doc/zh-cn/README.md)** · **[User Guide](doc/en-us/user-guide.md)** · **[用户指南](doc/zh-cn/user-guide.md)** · **[Changelog](doc/en-us/version-history.md)**

---

## Supported Platforms

| Platform | Architectures | Package Formats | Notes |
|---|---|---|---|
| **Windows** | x64, ARM64 | NSIS installer (`.exe`), portable `.zip` | Windows Service helper, WinTun & userspace modes, NRPT DNS routing |
| **macOS** | Apple silicon (`arm64`), Intel (`x64`) | `.dmg` (`EasyTier MyGo.app`) | LaunchDaemon helper, `utun` & userspace modes, `/etc/resolver` DNS routing |
| **Linux** | x64, ARM64 | `.deb`, `.tar.gz` (`install.sh`) | systemd helper, TUN & userspace modes, `systemd-resolved` DNS routing |
| **Android (Beta)** | ARM64 (Android 10+) | `.apk` | Single-process app running multiple EasyTier and Tailscale networks under one Android VPN or in no-system-VPN App Network Assistant mode |

Features currently marked **Beta**: Android client, Fusion mode, Exit nodes, and Same computer multi-path spreading.

## Key Features

### Multi-Engine Virtual Networking
- **EasyTier & Tailscale side by side**: Run any number of EasyTier networks, an optional lightweight EasyTier mini network, and multiple Tailscale networks (including [Headscale](https://headscale.net) and other custom control servers) simultaneously without interfering with an existing system Tailscale installation.
- **Lossless configuration**: Edit networks through structured forms or a raw TOML editor with line numbers. Comments, formatting, and unknown fields are preserved; saves are conflict-checked and backed up, and failed configuration changes roll back automatically.
- **Smart health recovery**: Distinguishes local engine crashes or hangs from normal peer outages or sign-in prompts, restarting only broken local processes within a bounded retry budget and never overriding a manual disconnect.
- **Engine version management**: Ships with a verified EasyTier core on desktop and Android, installs official EasyTier, EasyTier mini, and Tailscale releases (via [LocalAPI v0](doc/en-us/tailscale-upstream.md#localapi-contract)), and supports optional per-engine automatic updates with health confirmation and rollback.

### Privilege & Network Modes
- **Authorize once, never run the GUI as admin**: Choose between three desktop run modes in [Settings › Run mode](doc/en-us/run-modes.md):
  - **No privileges** — Runs networks in userspace (`no_tun` / local proxy) with zero administrator prompts.
  - **Follow GUI** — Installs a privileged system helper once; full TUN virtual adapters run only while the app is open.
  - **Background service** — Uses the same helper to keep networks connected from system boot before sign-in.
- **Independent & Fusion modes**:
  - **Independent mode** (desktop default) — Each network manages its own virtual adapter or proxy.
  - **Fusion mode (Beta)** (Android default, optional on desktop) — Merges any number of EasyTier and Tailscale networks (even with overlapping subnets) behind one unified virtual interface (with conflict-aware automatic addressing and an optional [sing-tun](https://github.com/SagerNet/sing-tun) adapter backend on desktop) or one loopback SOCKS5 + HTTP CONNECT proxy (`127.0.0.1:10808`), with user-ordered network priority and conflict detection.

### Unified DNS, Exit Nodes & Multi-Path Routing
- **MyGo DNS**: One local resolver across all active networks answering `<host>.<network>.mygo.internal`, EasyTier MagicDNS (`*.et.net`), Tailscale MagicDNS (`*.ts.net`), split DNS, reverse `PTR` records, and custom aliases. Optional **Handle all DNS** adds loop-safe system routing, ordered custom upstreams (UDP, TCP, **DoT** `tls://`, and **DoH** `https://`), per-server **Direct** vs. **Exit node** routing, and four query strategies (**Ordered**, **Strict order**, **Parallel**, **Fastest**).
- **Exit nodes (Beta)**: Route internet traffic for your computer or phone through an EasyTier or Tailscale exit peer, complete with split default routes and automatic physical-gateway bypasses.
- **Same computer (Beta)**: Assigns every desktop and phone a unified `4x4` **Node ID**, automatically recognizes peers and registered sibling MyGo services across single or multiple shared networks without manual pairing, and spreads new outgoing connections across healthy paths in Fusion mode.
- **App Network Assistant** lets supported MyGo apps discover verified services and use active networks through an isolated [local bridge](doc/en-us/app-assistant.md). Inbound access depends on the available transport. Android can share networks while another VPN is active.
- **Local HTTPS certificates**: Run a private Certificate Authority for internal network names (`*.et.net`, `*.mygo.internal`) or fetch public Let's Encrypt certificates through Tailscale (`*.ts.net`), with automatic renewal and server reload hooks for Caddy, Nginx, or containers.

### Native Desktop & Mobile Experience
- **Desktop and mobile views** offer friendly device names, vendor logos, drag-and-drop ordering and on-demand traffic charts. The desktop tray or menu-bar Quick panel requests live rates while open.
- **Battery-conscious Android app** supports Always-on VPN, a Quick Settings tile, Trusted Wi-Fi, Wi-Fi-only rules and per-app routing. [On-demand standby](doc/en-us/android.md#lifecycle) can wake networks for matching traffic, DNS queries or an app's activity lease.
- **Four languages**: English, Simplified Chinese (简体中文), Traditional Chinese (繁體中文), and Japanese (日本語).

## Installation & Quick Start

Download the latest package for your platform from [GitHub Releases](https://github.com/YuanZhe-99/Easytier-MyGo/releases):

- **Windows**: Run `easytier-mygo-<version>-windows-<arch>-setup.exe`, or extract the portable `.zip` archive.
- **macOS**: Open the `.dmg` and drag **EasyTier MyGo** to `Applications`. Because builds are signed with an Apple Development certificate rather than notarized, clear the quarantine attribute on first download if Gatekeeper blocks launch:
  ```bash
  xattr -dr com.apple.quarantine "/Applications/EasyTier MyGo.app"
  ```
- **Linux**: Install the `.deb` package (`sudo apt install ./easytier-mygo_<version>_<arch>.deb`), or extract the `.tar.gz` archive and run `./install.sh` for a rootless per-user install (`libayatana-appindicator3-1` is recommended for the system tray icon).
- **Android (Beta)**: Install `easytier-mygo-<version>-android-arm64.apk` on an ARM64 device running Android 10 or newer.

On first launch on desktop, an interactive tour helps you choose a run mode. Click **+** to join or import an EasyTier network or create and sign in to a Tailscale network. For full step-by-step setup instructions, see the **[User Guide](doc/en-us/user-guide.md)** ([中文用户指南](doc/zh-cn/user-guide.md)).

### Command-Line Control (`easytier-mygo-ctl`)

Desktop packages include `easytier-mygo-ctl`, a scriptable CLI client that talks to the active user daemon or privileged helper over the local API:

```bash
easytier-mygo-ctl list                                  # List networks, status, virtual IPs, and overlaps
easytier-mygo-ctl create "Office" office.toml           # Create an EasyTier network from a TOML file
easytier-mygo-ctl connect <network-id>                  # Connect or disconnect a network
easytier-mygo-ctl tailscale create "Work"               # Create a Tailscale network
easytier-mygo-ctl tailscale login <network-id>          # Start interactive or auth-key Tailscale sign-in
easytier-mygo-ctl dns query nas.office.mygo.internal    # Test MyGo DNS resolution and routing
easytier-mygo-ctl exit list                             # List available cross-engine exit nodes
easytier-mygo-ctl fusion mode fusion                    # Switch between Independent and Fusion modes
easytier-mygo-ctl assistant status                      # Inspect Node ID, App Network Assistant, and connected apps
easytier-mygo-ctl cert status                           # Inspect private CA and TLS certificate jobs
```

## Build from Source

### Prerequisites

- **Go 1.27.5+** (`mygo` is invoked automatically via `go tool mygo`).
- **`upx`** on PATH when fetching Linux or Windows EasyTier archives (macOS archives are not UPX-packed).
- **Linux GUI dependencies**: GTK 3 development headers and `libayatana-appindicator3-1`.
- **Android builds**: JDK 17, Android SDK & NDK, and `libeasytier_ffi.so` built for `aarch64-linux-android` (see [Android build instructions](doc/en-us/android.md#build)).

### Build Commands

```bash
# Build for the current desktop OS and architecture (fetches core, builds daemon & CLI, packages app)
scripts/build.sh

# Cross-target specific desktop platforms
scripts/build.sh windows/amd64 windows/arm64 linux/amd64

# Build the Android ARM64 APK / AAB
go tool mygo build -platform android/arm64 .
```

Build outputs are written to `build/<goos>-<goarch>/` (and `build/android/` for Android). For local development workflows, testing commands, and live engine tests, see [doc/en-us/development.md](doc/en-us/development.md).

## Network Access & Privacy

EasyTier MyGo makes external requests only when needed:
- **GitHub** (`api.github.com`, `github.com`) when checking or downloading EasyTier cores and signed desktop app updates (daily update checks can be turned off in Settings).
- **Tailscale Packages** (`pkgs.tailscale.com`) when installing Tailscale cores on Linux or Windows, and **Go Module Proxy** (`go.dev`, `proxy.golang.org`, `sum.golang.org`) only if you compile Tailscale from source on macOS.
- **Let's Encrypt** (via `tailscaled`) only when you configure a Tailscale HTTPS certificate job.

Device vendor logos are bundled offline and never fetched over the network. Network secrets, private keys, and sign-in links are scrubbed from logs, status snapshots, and diagnostic exports.

## Documentation

- **For Users**: [User Guide](doc/en-us/user-guide.md) · [Run Modes](doc/en-us/run-modes.md) · [Configuration](doc/en-us/configuration.md) · [MyGo DNS](doc/en-us/dns.md) · [HTTPS Certificates](doc/en-us/certificates.md) · [Same Computer](doc/en-us/same-computer.md) · [App Network Assistant](doc/en-us/app-assistant.md) · [Android](doc/en-us/android.md)
- **For Developers**: [Architecture](doc/en-us/architecture.md) · [Package & Function Index](doc/en-us/functions/INDEX.md) · [Health Monitoring](doc/en-us/health-monitoring.md) · [GUI Design](doc/en-us/gui.md) · [Platform Notes](doc/en-us/platform-notes.md) · [Development](doc/en-us/development.md) · [Packaging](doc/en-us/packaging.md) · [CI/CD](doc/en-us/ci-cd.md)
- **Upstream References**: [EasyTier Upstream](doc/en-us/easytier-upstream.md) · [Tailscale Upstream](doc/en-us/tailscale-upstream.md) · [Version History](doc/en-us/version-history.md)
- **中文文档**: [文档首页](doc/zh-cn/README.md) · [用户指南](doc/zh-cn/user-guide.md) · [App 组网助手](doc/zh-cn/app-assistant.md) · [架构设计](doc/zh-cn/architecture.md) · [开发指南](doc/zh-cn/development.md)

## Acknowledgements

- **[EasyTier](https://github.com/EasyTier/EasyTier)** — Core mesh networking engine, CLI, and Android FFI library (LGPL-3.0).
- **[Tailscale](https://tailscale.com)** — Tailscale daemon and embedded `tsnet` engine (BSD-3-Clause). EasyTier MyGo is an independent client and is not affiliated with Tailscale Inc.
- **[MyGo](https://github.com/egoist/mygo)** — Native Go UI framework and build toolchain.
- **[sing-tun](https://github.com/SagerNet/sing-tun)** — Optional desktop Fusion TUN adapter backend and `gVisor` / `System` / `Mixed` network stacks, with [sing](https://github.com/SagerNet/sing) (GPL-3.0-or-later).
- **[EasyTier-iOS](https://github.com/EasyTier/EasyTier-iOS)** — UI design inspiration and application icon artwork (see [resources/NOTICE](resources/NOTICE)).
- **[Arion](https://github.com/AstraFoundry/Arion)** — Layout inspiration for the first-run onboarding tour (no code copied).
- **[Lucide](https://lucide.dev)** — Interface icons (ISC).
- **Vendor logos** — Sourced primarily from [Simple Icons](https://simpleicons.org/) (CC0) and Wikimedia Commons to identify device manufacturers (see [SOURCES.md](internal/gui/assets/logos/SOURCES.md)).

## License

EasyTier MyGo is licensed under [GPL-3.0](LICENSE), and links [sing-tun](https://github.com/SagerNet/sing-tun) (with [sing](https://github.com/SagerNet/sing)) under GPL-3.0-or-later for the optional desktop Fusion adapter backend. Shared foundation modules (`MyGo-UI`, `MyGo-Helper`, and `MyGo-Network`) are licensed under MIT. Bundled EasyTier binaries and `libeasytier_ffi.so` are licensed under LGPL-3.0, and the Tailscale engine (`tsnet`) linked into the Android APK is licensed under BSD-3-Clause; binary distributions include their license texts and source locations in [resources/NOTICE](resources/NOTICE).
