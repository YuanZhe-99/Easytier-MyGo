# AGENTS.md

Operating guide for agents working on **EasyTier MyGo**. This file holds **only** rules about how to work in this repository. Everything describing what the product *is* or *does* belongs in `doc/en-us/` — see [Where to read what](#where-to-read-what).

## 1. Project Positioning & Working Scope

EasyTier MyGo is a native cross-platform client for EasyTier, EasyTier mini, and Tailscale on Windows, macOS, Linux, and Android (Go + MyGo), with a background daemon that supervises the network engines, evaluates health, manages local DNS, Fusion routing, exit routes, and TLS certificates, and exposes an isolated App Network Assistant bridge.

Treat the user's message as the modification request: plan, implement, verify, report. Keep edits tightly scoped and never revert or disturb unrelated work in the working tree.

## 2. Required Workflow

1. **Treat the user's message as the modification request.**
2. **Before any edit, run both pre-flight checks — every time, not only for releases:**
   - `git fetch` every remote (`origin` and `github`) and check whether the local branch is behind or diverged. Resolve any divergence before starting.
   - Run `go run ./tools/deps check` to see whether MyGo, EasyTier, or Tailscale has a newer release. If any moved, follow [Upstream versions](#upstream-versions) first, before making the requested change.
   - Repeat both checks right before a release commit.
3. **Read in order** per [Reading order](#reading-order). Plan when the work is non-trivial; active multi-step implementation plans go exclusively into `PLAN.md`.
4. **Keep changes scoped.** Do not revert, stage, or disturb unrelated work in the tree.
5. **Update documentation in the same change set** per [Documentation standards and maintenance](#documentation-standards-and-maintenance).
6. **Verify** per [Verification](#verification).
7. **Report briefly, in English and Chinese:** what changed, what was verified (with concrete evidence), the current version, the configured remotes (masked per [Remotes, secrets, and licensing](#remotes-secrets-and-licensing)), and anything that could not be run.
8. **Ask before pushing.** Never commit, tag, release, or push without explicit user confirmation.

## 3. Reading Order & Documentation Navigation

### Reading order

When you need to understand code, read in this order and stop as soon as you have what you need:

1. **`doc/en-us/`** — start here, always: `architecture.md` for system shape and cross-cutting rules, `functions/INDEX.md` to locate the right package, and the topic docs for behavior.
2. **Comments in the source** — the Function Explanation Layer on each declaration.
3. **The implementation** — only when the docs and comments are insufficient, or when you must confirm actual behavior before changing it.

Do not jump straight to reading function bodies. Where docs and code disagree on something you are about to change, verify against the code, then fix the docs in the same commit.

### Where to read what

| Question | Read |
|---|---|
| Active multi-step implementation plan (only while a plan is open) | `PLAN.md` |
| Documentation map and pinned upstream versions | `doc/en-us/README.md` |
| Installation, everyday usage, CLI quick reference, troubleshooting | `doc/en-us/user-guide.md` |
| Processes, packages, shared modules, network lifecycle, local API, invariants | `doc/en-us/architecture.md` |
| Package-by-package directory of roles and entry declarations | `doc/en-us/functions/INDEX.md` |
| Privilege modes, Independent vs. Fusion mode, Fusion adapters, helper authorization | `doc/en-us/run-modes.md` |
| Health vocabulary, policy numbers, bounded recovery semantics | `doc/en-us/health-monitoring.md` |
| Raw TOML documents, form projection, save vs. apply, exit nodes | `doc/en-us/configuration.md` |
| Built-in private CA, Let's Encrypt via Tailscale, renewal hooks | `doc/en-us/certificates.md` |
| MyGo DNS: naming, DoH/DoT upstreams, strategies, OS DNS cleanup | `doc/en-us/dns.md` |
| Unified `4x4` Node ID, single- & multi-network peer/service recognition, weighted Fusion spreading | `doc/en-us/same-computer.md` |
| App Network Assistant (`mygo-netbridge/v1`), security model, sibling MyGo app integration | `doc/en-us/app-assistant.md` |
| Desktop & mobile UI layout, wording, charts, tray Quick panel, i18n | `doc/en-us/gui.md` |
| Android single-process app: Fusion VPN, no-VPN userspace hub mode, standby, policies, build | `doc/en-us/android.md` |
| Per-platform OS integration details, verification scope, known limitations | `doc/en-us/platform-notes.md` |
| EasyTier CLI/RPC contract, release archives, mini, Android FFI, quirks | `doc/en-us/easytier-upstream.md` |
| Tailscale LocalAPI v0 contract, package signing, macOS builds, `tsnet` | `doc/en-us/tailscale-upstream.md` |
| Development prerequisites, verification gate, dev loop, live tests | `doc/en-us/development.md` |
| Release artifacts, public staging names, macOS signing, bundled binaries, licenses, logos | `doc/en-us/packaging.md` |
| GitHub Actions workflows, Linux-hosted Darwin checks, runners, signing secrets, upstream updates | `doc/en-us/ci-cd.md` |
| Structural mirror rules and English→Chinese glossary | `doc/en-us/translation-guide.md` |
| Release changelog and historical upstream version pins | `doc/en-us/version-history.md` |
| Shared UI, daemon, and networking modules (`MyGo-UI`, `MyGo-Helper`, `MyGo-Network`) | [Working with shared Go modules](#working-with-shared-go-modules), `doc/en-us/architecture.md`, `doc/en-us/gui.md`, `doc/en-us/run-modes.md`, `doc/en-us/app-assistant.md` |

## 4. Documentation Authoring Standards & Long-Term Maintenance Rules

### Documentation standards and maintenance

**Docs are the primary artifact. Update them first, and never let them drift.** Put product and architecture explanations in `doc/`, never in `AGENTS.md`. Follow all twelve long-term maintenance rules on every change:

1. **Distinct document responsibilities**:
   - **Root `README.md`**: Public landing page for users and external developers — product overview and use cases, supported platforms table, grouped capabilities, download/install and quick start, verified `easytier-mygo-ctl` quick reference, source build commands, network/privacy transparency, bilingual doc links, acknowledgements, and licensing. Never paste release notes, status blurbs, or long single-feature tutorials into `README.md`.
   - **`doc/*/user-guide.md`**: Task-oriented end-user manual covering installation, first-run onboarding, run modes, adding networks, DNS, exit nodes, Same computer and App Network Assistant, Android policies, local HTTPS certificates, CLI reference, local data/identity management, updates, uninstallation, and troubleshooting.
   - **Topic and architecture docs (`doc/*/architecture.md`, `run-modes.md`, `dns.md`, …)**: Timeless, authoritative specifications of **current** design, protocols, and invariants.
   - **Developer, packaging, and CI/CD docs (`development.md`, `packaging.md`, `ci-cd.md`)**: Accurate build prerequisites, verification gates, artifact staging contracts, runner selection, signing secrets, and upstream update steps.
   - **`doc/*/version-history.md`**: The sole chronological record of release notes and historical upstream version pins.
2. **Audience and tone**: Write clear, natural, concise open-source prose for general users and external developers — never progress reports to the maintainer, work summaries, QA run logs, debugging diaries, experiment logs, AI transcripts, or references to personal machines, phones, or accounts.
3. **Platform neutrality and source-verified accuracy**: Windows, macOS, Linux, and Android (Beta) are first-class supported targets. Never call any OS the "primary platform" or dismiss others as "experimental backends". Describe each platform's OS mechanisms, verification coverage, Beta boundaries, and real limitations objectively, and verify every flag, path, type, and version against current source code.
4. **No patch accumulation, `PLAN.md` IDs, or inline changelogs**: Never prepend or append raw commit/patch blurbs to the top or bottom of a file, and never narrate version history inside body docs (avoid `"In v0.4.0..."`, `"Since 0.3.x..."`, `"Previously..."`). Active multi-step plans live **only** in `PLAN.md` — never cite `PLAN.md` task or milestone IDs (`M2.10`, `D6`, etc.) in `README.md` or `doc/`; delete completed items from `PLAN.md` immediately, move durable contracts into `doc/`, and delete `PLAN.md` once complete.
5. **Single-package-single-row `doc/*/functions/INDEX.md`**: Maintain strictly **one table row per repository-owned Go package** (`cmd/*`, `internal/*`, `locales`, `third_party`, `tools/*`), reconciled against actual directories and exported/entry declarations in source. Never add multi-package rows, PR/commit-scoped rows, or external module rows (document shared external modules in `architecture.md`).
6. **Complete bilingual structural parity and terminology**: Every language directory under `doc/` (`en-us` and `zh-cn`) must mirror the others file-for-file with identical relative paths, identical heading counts and heading level sequences, identical table row counts, and byte-identical fenced code blocks. Write natural, idiomatic Simplified Chinese prose aligned with `doc/*/translation-guide.md` and MyGo-series terminology, adding new recurring domain terms to the glossary in both languages.
7. **Link, anchor, and doc-comment compatibility**: Preserve relative file paths and `#anchor` fragments referenced by Go doc comments, `README.md`, `AGENTS.md`, `version-history.md`, or sibling docs (or update every incoming reference across all languages in the same commit). Ensure `doc/zh-cn/` links point to `doc/zh-cn/` files and matching Chinese heading anchors.
8. **Mandatory same-commit code-to-doc synchronization**: Any change to user-facing behavior, CLI commands/flags, configuration schemas, local API or bridge protocols, platform support, dependency pins, or build/CI/release pipelines must update all affected docs and `functions/INDEX.md` in the **same commit**.
9. **Navigation synchronization**: Whenever adding, merging, renaming, or reorganizing documentation files, update `doc/en-us/README.md`, `doc/zh-cn/README.md`, root `README.md`, and [Where to read what](#where-to-read-what) in the **same commit**.
10. **Read full target sections before editing**: Always read the complete target section in both `doc/en-us/` and `doc/zh-cn/` before editing, weaving new facts seamlessly into existing prose and tables rather than tacking paragraphs onto section boundaries.
11. **Mandatory documentation verification gate**: Run `go run ./tools/checkdocs` and verify all relative Markdown links and `#anchor` targets before finishing any documentation edit. Never weaken, skip, or bypass `tools/checkdocs`.
12. **No version bumps or tags for documentation-only commits**: Documentation-only commits never modify `internal/version/version.go` or `mygo.json`, never create Git tags, and never trigger formal releases.

## 5. Code, Comment & UI Authoring Rules

**Function Explanation Layer.** Every function, method, and significant type carries a Go doc comment whose first sentence states its purpose in godoc style (`"Observe records …"`). Non-trivial declarations add concise lines as needed:

- `Inputs:` important parameters only
- `Returns:` what the caller receives
- `Side effects:` state, file, network, process, or UI effects
- `Notes:` assumptions, edge cases, invariants

Keep doc comments accurate in the same change as the code: they are the second layer of the reading order, and a stale comment leads to a wrong change.

**UI and localization conventions:**

- MyGo UI code follows `.agents/skills/mygo-maintenance`: views mount once against reactive signals (`ui.Show`, `ui.For`, `ui.Dynamic`, `ui.DynamicOn`), background results reach signals through `c.Post` or `Window.Update`, and `ui.For` keys come from stable item identity.
- Interface copy is written in plain language for the person using the app. Never surface internal reason codes, hashes, policy numbers, socket paths, or profile IDs in the main interface.
- All interface strings go through the ARB catalogs (`en`, `zh-Hans`, `zh-Hant`, `ja`); `go tool mygo i18n check` must pass.
- Layout dimensions and colors use named design tokens rather than scattered magic literals.

## 6. Architecture Constraints & Behavior Contract

Do not change any of these invariants without an explicit decision from the user:

- **Health semantics.** Only `local-fault` and `unresponsive` may trigger automatic recovery. External causes, collector failures, and normal transients degrade the verdict but never restart anything. A manual stop is never overridden. Recovery is bounded; `internal/health.Policy` holds the thresholds and budgets.
- **Never show stale data as current.** A green connected state must never outlive live evidence.
- **Secrets never travel.** `NodeInfo.Config` (raw TOML containing `network_secret`), private keys, auth keys, and sign-in URLs are never logged, cached into API snapshots, sent in diagnostics, or persisted in events. Event details are scrubbed before storage. The App Network Assistant (`internal/appbridge`, `bridge.sock` / Android `BridgeService`) is strictly isolated from `ctl.sock`, exposes only sanitized status and non-reversible `netkey.NetKey.PublicID()` digests, and never permits administrative mutations. The single exception: a run-mode switch transfers a Tailscale network's identity (`tailscaled.state`) to the target daemon over the authorized local API, after which the source deletes its copy. A Tailscale identity is never silently replaced by a fresh node.
- **Configs are raw documents.** Form edits rewrite only changed byte spans; saves are conflict-checked and backed up; applying is a separate explicit action with automatic rollback on failure; invalid drafts may be saved but never activated.
- **The GUI never runs elevated.** Administrator prompts appear only when installing or uninstalling the privileged helper, adding a custom core binary, updating the helper from an unsigned build, or approving/forcing a certificate job's custom folder or reload command in the helper — never when the GUI starts.
- **The privileged helper** authorizes only the installing operator and the `easytier-mygo` group (plus `root`/`SYSTEM`/elevated Administrators), refuses unsafe path-valued or namespace config options, and downloads and verifies official cores itself. Certificate jobs write to custom folders or run commands in the helper only while covered by an exact administrator approval (`helper approve-cert`); no local API call can grant approval, and the helper never modifies the OS trust store. In Follow GUI mode it stops networks when the GUI session ends.
- **MyGo DNS.** On desktop, only the privileged helper modifies system DNS, touching solely entries it created itself (`etmdns`, prefixed NRPT keys, header-marked `/etc/resolver` files) and removing them on stop, on startup recovery after a crash, and on uninstall. Names of stopped networks are never answered; conflicting names claimed by two nodes are never answered; private names are never forwarded upstream. Disabling EasyTier's built-in `accept_dns` under MyGo DNS is a runtime projection of the started copy, never an edit of the saved TOML document.
- **Same computer.** Every device derives a deterministic `4x4` `NodeID` from its OS install fingerprint (or Android `MyGoIdentityProvider` consensus) solely for display and addressing, while two addresses belong to one computer only when proven by a valid Ed25519 signature (`computer.json`) over the exact address dialed plus a network membership tag; the computer's private key never leaves its file. Peer Node ID and local service recognition run across single- and multi-network topologies, whereas connection spreading runs only in Fusion mode for this computer's own new outgoing connections across `>= 2` paths verified by the exact same Ed25519 public key over MyGo's own virtual adapter/proxy, routes, and rules (cleaned up on stop and on startup recovery). Nothing is ever forwarded between networks.
- **Cores.** Download cores only on explicit user request, or when the user enabled that engine's unattended updates (off by default, configured per engine with its own channel). Unattended installs verify signatures/checksums like manual ones, confirm every restarted network reaches healthy state, and roll back binaries and Tailscale identities if any network fails. `easytier-core` and `easytier-cli` always come from the same release; preserve `tested` labels and `--check-config` activation checks for EasyTier. Describe Tailscale by the adapter's LocalAPI contract and reference implementation — never rank, label, or block Tailscale versions by membership in a tested-release allowlist.
- **`internal/localapi` is versioned.** Enums cross the socket as string names; changing an existing field's meaning bumps `ProtocolVersion`.
- **One instance per core.** Multi-instance CLI output is rejected (`ErrMultiInstance`), never misparsed.

## 7. Shared Modules & Cross-Repository Collaboration

### Working with shared Go modules

Resolve `github.com/YuanZhe-99/MyGo-UI`, `github.com/YuanZhe-99/MyGo-Helper`, and `github.com/YuanZhe-99/MyGo-Network` through `go.mod`. Read each module's `doc/en-us/architecture.md` and `doc/en-us/functions/INDEX.md` in the directory reported by `go list -m`. Import public packages and keep shared implementation in the owning repository:

- **MyGo-UI**: Follow `internal/gui/shell.go` for `chrome.DesktopShell` and `forms.ToastManager`, `signals.go` for reactive bindings, and `phone.go` for mobile navigation. Reuse `theme`, `tray`, `tour`, and test helpers in `uitest`. Keep catalogs, network actions, VPN consent, desired state, and foreground-service notifications in this application.
- **MyGo-Helper**: Use `localipc` through `internal/localapi` for peer checks, `service` through `internal/helper` for verified replacement, and `fsutil` for protected paths and `RaiseFileLimit`. Pass this product's file list and keys through `internal/bundlesig` and `tools/sign`. Keep request scopes, certificate approvals, explicit uninstall, Tailscale identity, route and DNS ownership, and restart policy here. A missing app path alone never authorizes cleanup.
- **MyGo-Network**: Use `nodeid` for deterministic `4x4` `NodeID` derivation across desktop and Android, `netkey` for `mygo-same-net` membership keys and non-reversible `PublicID()` digests, and `bridge` through `internal/appbridge` to serve the `mygo-netbridge/v1` App Network Assistant IPC protocol without exposing secrets or administrative controls.

Run upgrades from a clean checkout: set `GOWORK=off`, clear `GOFLAGS`, run `go get github.com/YuanZhe-99/MyGo-Helper@vX.Y.Z` (or `MyGo-UI@vX.Y.Z` / `MyGo-Network@vX.Y.Z`) with the chosen published tag, then `go mod tidy`, and inspect `go.mod` and `go.sum` together:

```bash
export GOWORK=off GOFLAGS=
go mod download
go mod verify
go list -m -f '{{.Path}} {{.Version}} {{.Dir}} {{.Replace}}' github.com/YuanZhe-99/MyGo-UI github.com/YuanZhe-99/MyGo-Helper github.com/YuanZhe-99/MyGo-Network
go test -mod=readonly -count=1 ./internal/gui ./internal/localapi ./internal/helper ./internal/exitroute ./internal/netmux ./internal/phonehost ./internal/appbridge
```

Use a sibling checkout and an external `go.work` for joint development. Never edit the Go module cache or commit a local `replace` directive. Test fixes in the dependency repository first; with release authorization, publish it on both remotes and verify branch and tag CI before recording the app update. Confirm all replacements print `<nil>`, run [Verification](#verification) plus affected engine or Android checks, and preserve the MIT license notices in `resources/NOTICE`.

## 8. Upstream Dependencies & Version Management

### Upstream versions

Every change set keeps MyGo (latest tag), EasyTier (latest **stable** release), and Tailscale (latest **stable** release) current. When `go run ./tools/deps check` reports an update, move them together in one dedicated commit following `doc/en-us/ci-cd.md`:

1. Run `go run ./tools/deps update` (updates MyGo, EasyTier manifest, and the stable Tailscale fallback pin in `third_party/tailscale.json`; update `tailscale.com` in `go.mod` for Android).
2. If MyGo moved, run `go tool mygo migrate-ui .` and review reactive bindings and identities by hand.
3. If EasyTier moved, run `go run ./tools/deps fetch`, recapture `internal/coreadapter/testdata`, run the live adapter test, and add the new tag to `tested` only after live checks pass.
4. If Tailscale moved, review the endpoints, fields, and flags in `doc/en-us/tailscale-upstream.md`, recapture signed-out fixtures, run the live Tailscale checks, and advance `ReferenceVersion` only after that review (`LocalAPIVersion` changes only if the `/localapi/v0/` path changes).
5. Run the full [Verification](#verification) gate, update the pinned version tables in `doc/*/README.md` (and `platform-notes.md` if platform support changed), and record all three checked versions (including `"checked, unchanged"`) in `version-history.md` at release time.

## 9. Build, Test & Verification Gates

### Verification

For daily edits, reuse caches and start with the changed package, e.g.
`go test -p 1 -run '^TestCoreLog' ./internal/supervisor`. Reserve `-count=1` for a deliberate
fresh run. Keep build caches between runs and clean up owned temporary paths on errors too.
Check idle logging separately for the service and each upstream process. Preserve audit settings.
The full CI and release checks below still apply.

```bash
gofmt -l cmd internal tools third_party
go mod tidy -diff
go vet ./...
go test ./...
CGO_ENABLED=0 go test ./...
go tool mygo vet .
go tool mygo i18n check
go run ./tools/checkdocs
python3 -B -m unittest discover -s .github/scripts -p 'test_*.py'
```

- Run the gated live adapter and engine tests (`EASYTIER_CLI` + `EASYTIER_RPC`, `TAILSCALE_LOCALAPI`, `MYGO_TEST_TAILSCALED`, etc. in `doc/en-us/development.md`) and a real daemon run whenever a change touches an adapter, the daemon, or a run mode. Inspect rendered screenshots when a change touches UI layout.
- Write table-driven tests protecting product contracts, security boundaries, and error-prone logic; every bug fix includes a regression test. Do not write tests asserting UI wording, private internal state, or one-off evidence collection.
- **Never claim "verified" without executing the check;** state clearly what ran and where.
- Same-host EasyTier core-to-core connections must dial a host interface IP, never `127.0.0.1`.
- Installing the privileged helper requires administrator rights: ask the user first, and uninstall it after testing unless instructed otherwise.

## 10. Release, Versioning, Security & Git Policy

### Version bumps and release sequence

The single product version lives in `internal/version/version.go` (`Version`) and must match `mygo.json` (enforced by unit tests). Propose the SemVer bump based on scope; the user confirms the version and decides when to release:

- **Patch (`0.0.1`)** for bug fixes and small, incremental improvements.
- **Minor (`0.1.0`, resetting patch to `0`)** for a major new feature area, a reworked interface, or a behavior change users must learn.
- **Documentation-only changes** do not bump the version or create a tag.

Do not bump versions or create tags during ordinary work until the user explicitly confirms the release version and pushing. Once confirmed:

1. Set the version in `internal/version/version.go` and `mygo.json`.
2. Re-check `git fetch` (`origin` and `github`) and `go run ./tools/deps check`, bring upstreams current if needed, and re-run full [Verification](#verification).
3. Commit, including the new `doc/en-us/version-history.md` entry and its `doc/zh-cn/` mirror.
4. Push **the commit first** to both `origin` and `github`, and let the full `main` CI workflow pass (`release.yml` preflight certifies that the tagged commit passed full `main` CI).
5. Create an annotated git tag `vX.Y.Z` on that certified commit and push the tag to both `origin` and `github`.

GitHub Actions release builds publish only from pushed annotated `vX.Y.Z` tags on `github` (manual runs on `main` produce a non-publishing preview). Signing keys live exclusively in GitHub Secrets (and the maintainer's offline backup).

### Agent co-author attribution

An agent that made a real, material contribution to a commit may add its own accurate `Co-authored-by:` trailer. Attribution is strictly per commit: do not add an agent merely because it reviewed, observed, or continued another agent's work, and never copy a trailer automatically from an earlier commit. When multiple agents materially contributed to the same commit, include one accurate trailer for each. Use the agent's actual documented identity — never invent a provider, model, name, or email (approved examples: `Co-authored-by: Codex <noreply@openai.com>`, or for Claude Code `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` with the actual model name that performed the work).

### Remotes, secrets, and licensing

- `origin` → `<local_gitea_address>` (private Gitea)
- `github` → `git@github.com:YuanZhe-99/Easytier-MyGo.git`

Determine the repository path dynamically from the runtime workspace; never hardcode a machine-specific absolute path in committed files.

- **Masking rule:** Always write the `origin` URL literally as `<local_gitea_address>` in committed files and messages. Never write the underlying Tailscale hostname or port anywhere in the repo.
- **Never commit:** secrets, signing keys, credentials, network secrets, `.dev/`, `build/`, fetched binaries under `resources/<goos>-<goarch>/`, Android `libeasytier_ffi.so`, or machine-specific state.
- **Licensing:** EasyTier MyGo is licensed under **GPL-3.0** (`LICENSE`), linking `sing-tun` / `sing` under **GPL-3.0-or-later** for the optional desktop Fusion adapter backend. Never copy code from repositories with incompatible licenses. Bundled EasyTier binaries and `libeasytier_ffi.so` are **LGPL-3.0**, Tailscale components and Protocol Buffers for Go are **BSD-3-Clause**, bundled `upx` (Windows/Linux) is **GPL-2.0-or-later** with the UPX stub exception, and shared `MyGo-UI` / `MyGo-Helper` / `MyGo-Network` modules are **MIT** — keep all required license texts and source attributions current in `resources/NOTICE`.
