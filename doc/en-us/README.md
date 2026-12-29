# EasyTier MyGo Documentation

EasyTier MyGo is a cross-platform native client for [EasyTier](https://github.com/EasyTier/EasyTier), EasyTier mini, and [Tailscale](https://tailscale.com) on **Windows, macOS, Linux, and Android (Beta)**, built in Go with [MyGo](https://github.com/egoist/mygo).

`doc/en-us/` is the primary English reference and `doc/zh-cn/` ([中文文档](../zh-cn/README.md)) is its full Simplified Chinese mirror.

## Reading Map by Audience

### Users & Evaluators

| Document | Covers |
|---|---|
| [user-guide.md](user-guide.md) | Download and installation, first-run onboarding, desktop run modes, Independent vs. Fusion mode, adding EasyTier & Tailscale/Headscale networks, DNS, exit nodes, Same computer, App Network Assistant, Android policies, local HTTPS certificates, CLI reference, local data/identity storage, updates, uninstallation, and troubleshooting |
| [run-modes.md](run-modes.md) | Privilege modes (`No privileges`, `Follow GUI`, `Background service`), Independent vs. Fusion mode, Fusion adapters (`native` & `sing-tun`), peer-credential authorization, and privileged helper safety rules |
| [configuration.md](configuration.md) | Lossless raw TOML documents, span-rewriting form projection, EasyTier & Tailscale options, save vs. 30-second confirmed apply, global exit nodes, route overlaps, and secret/identity protection |
| [dns.md](dns.md) | MyGo DNS naming (`*.mygo.internal`, `*.et.net`, `*.ts.net`), resolution precedence, local protection zones, UDP/TCP/DoT/DoH upstreams, per-server direct vs. exit routing, query strategies, and OS DNS integration/cleanup |
| [certificates.md](certificates.md) | Built-in private CA, Let's Encrypt issuance via Tailscale, atomic renewal, OS root trust helpers, reload hooks, and administrator approvals in the privileged helper |
| [same-computer.md](same-computer.md) | Unified `4x4` Node ID vs. Ed25519 `computer.json` identity, TCP port-25880 ownership & service discovery, multi-network path probing, and weighted connection spreading in Fusion mode |
| [android.md](android.md) | Single-process Android client (Beta): multi-network Fusion VPN (`tun0`), no-system-VPN userspace coexistence mode (`BridgeService`), embedded `libeasytier_ffi.so` & `tsnet`, 3-tier flow-aware standby, Trusted Wi-Fi, per-app VPN, and APK builds |
| [platform-notes.md](platform-notes.md) | Per-platform OS integration details for Windows, macOS, Linux, and Android, automated & live verification coverage, and current platform limitations |

### App Integrators & Architecture

| Document | Covers |
|---|---|
| [app-assistant.md](app-assistant.md) | App Network Assistant (`mygo-netbridge/v1`), zero-secret security boundary, desktop `bridge.sock`, Android dual-dataplane coexistence, scoped wake leases, and external MyGo app integration via `MyGo-Network` |
| [architecture.md](architecture.md) | Process topology, repository packages and shared foundation modules (`MyGo-UI`, `MyGo-Helper`, `MyGo-Network`), routing/polling invariants, core management, local API protocol, and cross-cutting rules |
| [functions/INDEX.md](functions/INDEX.md) | Single-package-per-row directory of every repository Go package, its responsibility, and primary entry declarations |
| [health-monitoring.md](health-monitoring.md) | Health state dimensions, EasyTier & Tailscale probes, fault attribution, retry budgets, bounded recovery rules, and persisted events |
| [gui.md](gui.md) | Desktop & mobile UI design: frameless window chrome, sidebar & top tabs, network pane, forms, Settings search/navigation, first-run tour, peer rows, tray Quick panel, and ARB localization |
| [easytier-upstream.md](easytier-upstream.md) | EasyTier release manifests, loopback RPC observer & CLI JSON contracts, v2.6/v2.7 schema compatibility, EasyTier mini, Android `libeasytier_ffi.so` C ABI, and runtime projections |
| [tailscale-upstream.md](tailscale-upstream.md) | Tailscale LocalAPI v0 contract, official MSI/tarball signature chain, macOS standalone builds (`MyGo build`, `Build here`, `Homebrew`), `tailscaled` flags, and Android `tsnet` (`MemTun`) |

### Development, Packaging, CI/CD & History

| Document | Covers |
|---|---|
| [development.md](development.md) | Build prerequisites, iterative and full verification commands, isolated local daemon/CLI dev loop, and opt-in live integration test suites |
| [packaging.md](packaging.md) | `scripts/build.sh` pipeline, `.github/distribution.json` public asset names vs. signed auto-update feeds, macOS code signing, bundled resources, open-source licenses, and offline vendor logos |
| [ci-cd.md](ci-cd.md) | GitHub Actions workflows (`ci.yml`, `release.yml`, `macos-under-linux.yml`, `tailscale-macos.yml`, `upstream.yml`), Linux-hosted Darwin verification, single-role runners, signing secrets, and upstream dependency update procedure |
| [translation-guide.md](translation-guide.md) | Structural mirror rules between `doc/en-us/` and `doc/zh-cn/`, style conventions, and English–Chinese glossary |
| [version-history.md](version-history.md) | Chronological release notes and pinned upstream versions across releases |

## Pinned Versions

| Component | Version | Source of Truth |
|---|---|---|
| EasyTier MyGo | 0.11.0 | `internal/version/version.go`, `mygo.json` |
| Go | 1.27.5 | `go.mod` |
| MyGo | v1.0.0-beta.18 | `go.mod` |
| MyGo-UI / MyGo-Helper / MyGo-Network | v0.3.1 / v0.1.2 / v0.4.0 | `go.mod` |
| [sing-tun](https://github.com/SagerNet/sing-tun) / [sing](https://github.com/SagerNet/sing) | v0.9.7-0.20261226025453-ff57fbc3f01b / v0.9.7-0.20261221041315-4600cb2a55be | `go.mod` |
| EasyTier (bundled) | v2.7.2 | `third_party/easytier.json` |
| UPX (bundled on Windows & Linux) | v5.3.1 | `third_party/upx.json` |
| Tailscale (desktop default pin / Android `tsnet`) | 1.106.6 / v1.106.8 | `third_party/tailscale.json` / `go.mod` |
| Tailscale LocalAPI / reference implementation | v0 / 1.106.6 | `internal/tailscaleadapter/client.go` |
