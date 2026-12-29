# EasyTier MyGo Documentation

EasyTier MyGo is a cross-platform native client for [EasyTier](https://github.com/EasyTier/EasyTier), EasyTier mini, and [Tailscale](https://tailscale.com) on **Windows, macOS, Linux, and Android (Beta)**, built in Go with [MyGo](https://github.com/egoist/mygo).

`doc/en-us/` is the primary English reference and `doc/zh-cn/` is its full Simplified Chinese mirror.

## Guides and Reference

| Document | Audience | Covers |
|---|---|---|
| [user-guide.md](user-guide.md) | Users | Installation, choosing a run mode, adding EasyTier & Tailscale networks, DNS, exit nodes, HTTPS certificates, CLI quick reference, troubleshooting |
| [run-modes.md](run-modes.md) | Users & Developers | Privilege modes (No privileges, Follow GUI, Background service), Independent vs. Fusion mode, Fusion adapters (native & `sing-tun`), helper authorization and security rules |
| [configuration.md](configuration.md) | Users & Developers | Lossless TOML documents, form projection, EasyTier & Tailscale options, save vs. apply, exit nodes, route overlaps, secret protection |
| [dns.md](dns.md) | Users & Developers | MyGo DNS naming, resolution order, DoH/DoT upstreams, per-server direct vs. exit routing, query strategies, OS DNS integration and cleanup |
| [certificates.md](certificates.md) | Users & Developers | Built-in private CA, Let's Encrypt via Tailscale, automatic renewal, reload hooks, OS trust store, privileged helper approvals |
| [same-computer.md](same-computer.md) | Users & Developers | Unified `4x4` Node ID, single- & multi-network peer and service recognition, friendly display names, path probing, weighted connection spreading in Fusion mode |
| [app-assistant.md](app-assistant.md) | Users & Developers | App Network Assistant (`mygo-netbridge/v1`), zero-secret security boundary, desktop `bridge.sock`, Android dual-dataplane Clash coexistence, standby wake leases, sibling MyGo app integration |
| [android.md](android.md) | Users & Developers | Single-process Android app (Beta): multi-network Fusion VPN, no-system-VPN userspace hub mode, embedded engines, standby power saving, Trusted Wi-Fi, per-app VPN, APK builds |
| [architecture.md](architecture.md) | Developers | Process topology, package responsibilities, network lifecycle, core version management, local API protocol, cross-cutting invariants |
| [health-monitoring.md](health-monitoring.md) | Developers | Health state model, EasyTier & Tailscale probes, failure attribution, retry policy, bounded recovery |
| [gui.md](gui.md) | Developers | Desktop & mobile UI design: window chrome, sidebar & top tabs, network pane, forms, Settings, onboarding tour, peer rows, tray Quick panel |
| [platform-notes.md](platform-notes.md) | Users & Developers | OS-specific implementation details for Windows, macOS, Linux, and Android, verification coverage, known limitations |
| [easytier-upstream.md](easytier-upstream.md) | Developers | EasyTier CLI contract, release archives, configuration compatibility, EasyTier mini, Android FFI library, verified engine behavior |
| [tailscale-upstream.md](tailscale-upstream.md) | Developers | Tailscale LocalAPI v0 contract, package verification, macOS source builds, `tailscaled` runtime flags, Android `tsnet` integration |
| [development.md](development.md) | Developers | Build prerequisites, verification commands, local daemon/CLI dev loop, gated live integration tests |
| [packaging.md](packaging.md) | Developers | Release artifacts, macOS code signing, bundled binaries, open-source licenses, vendor logo maintenance |
| [ci-cd.md](ci-cd.md) | Maintainers | GitHub Actions workflows, release signing secrets, upstream dependency update procedure |
| [translation-guide.md](translation-guide.md) | Contributors | Structural mirror rules between `doc/en-us/` and `doc/zh-cn/`, style guidelines, English–Chinese glossary |
| [version-history.md](version-history.md) | Users & Developers | Release notes and pinned upstream versions across releases |
| [functions/INDEX.md](functions/INDEX.md) | Developers | Package-by-package directory of primary types and entry-point functions |

## Pinned Upstream Versions

| Component | Version | Source of Truth |
|---|---|---|
| Go | 1.27.5 | `go.mod` |
| MyGo | v1.0.0-beta.18 | `go.mod` |
| MyGo-UI / MyGo-Helper / MyGo-Network | v0.3.1 / v0.1.2 / v0.4.0 | `go.mod` |
| [sing-tun](https://github.com/SagerNet/sing-tun) | v0.9.7-0.20261226025453-ff57fbc3f01b | `go.mod` |
| EasyTier (bundled) | v2.7.2 | `third_party/easytier.json` |
| Tailscale (desktop default pin / Android `tsnet`) | 1.106.6 / v1.106.8 | `third_party/tailscale.json` / `go.mod` |
| Tailscale LocalAPI / reference implementation | v0 / 1.106.6 | `internal/tailscaleadapter/client.go` |
