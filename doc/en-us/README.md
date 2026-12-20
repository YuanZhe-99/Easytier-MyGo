# EasyTier MyGo documentation

**These docs are the authoritative description of the code.** `doc/en-us/` is the source;
`doc/zh-cn/` mirrors it file for file. Plans and open work are not documented here; while a
multi-step plan is active it lives only in the repository's `PLAN.md`.

EasyTier MyGo is a native client for [EasyTier](https://github.com/EasyTier/EasyTier), EasyTier mini,
and [Tailscale](https://tailscale.com), built in Go with
[MyGo](https://github.com/egoist/mygo). Linux is the primary platform; the Windows and macOS
backends are experimental and partly verified on real machines, and an Android app (Beta, arm64,
Android 10 and later) runs both engines under one VPN (see [platform-notes.md](platform-notes.md)
and [android.md](android.md)).

[0.7.0](version-history.md) shows [friendly computer headings](same-computer.md#display-names)
and the [Tailscale interface](tailscale-upstream.md#localapi-contract). Fusion mode, Exit node
and Same computer retain their Beta labels.

| Document | Covers |
|---|---|
| [architecture.md](architecture.md) | Processes, packages, the local API, cross-cutting rules |
| [run-modes.md](run-modes.md) | The three run modes, Independent vs. Fusion mode, the privileged helper, authorization |
| [health-monitoring.md](health-monitoring.md) | Health vocabulary, policy, bounded recovery |
| [configuration.md](configuration.md) | Raw config documents, form projection, save vs. apply |
| [certificates.md](certificates.md) | Private CA, TLS certificates for MagicDNS names, renewal, hooks, trust store |
| [dns.md](dns.md) | MyGo DNS: names of every network, ordered upstreams & Secure DNS (DoH/DoT), direct vs. exit routing, query strategies, system DNS routing, cleanup |
| [same-computer.md](same-computer.md) | One computer on several networks: its ID, recognition, paths, spreading connections |
| [android.md](android.md) | The Android app: one process, Fusion mode under one VPN, DNS, lifecycle, the phone's own settings, build |
| [gui.md](gui.md) | Window, sidebar, top tabs, network pane, editing, Settings, first run, peer rows, wording, charts, tray, languages |
| [easytier-upstream.md](easytier-upstream.md) | The EasyTier CLI contract, release assets and verified quirks |
| [tailscale-upstream.md](tailscale-upstream.md) | The Tailscale LocalAPI contract, licensing and verified behavior |
| [platform-notes.md](platform-notes.md) | What is implemented and verified on each platform |
| [development.md](development.md) | Environment, commands, the dev loop |
| [ci-cd.md](ci-cd.md) | Workflows, the upstream update procedure, releases |
| [packaging.md](packaging.md) | Release artifacts, bundled binaries, licenses, vendor logos |
| [translation-guide.md](translation-guide.md) | Mirror rules and the glossary |
| [version-history.md](version-history.md) | Releases and the upstream versions they pin |
| [functions/INDEX.md](functions/INDEX.md) | Per-package roles and key declarations |

## Pinned versions

| Component | Version | Source of truth |
|---|---|---|
| Go | 1.27.5 | `go.mod` |
| MyGo | v1.0.0-beta.14 | `go.mod` |
| EasyTier (bundled) | v2.6.4 (desktop) / v2.7.1 (Android) | `third_party/easytier.json` |
| Tailscale desktop fallback / Android `tsnet` | 1.106.6 / v1.106.6 | `third_party/tailscale.json` / `go.mod` |
| Tailscale LocalAPI / reference implementation | v0 / 1.106.6 | `internal/tailscaleadapter/client.go` |
