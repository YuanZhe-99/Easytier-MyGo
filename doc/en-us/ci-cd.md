# CI/CD

GitHub Actions workflows live in `.github/workflows/`, helper scripts and unit tests live in `.github/scripts/`, and CI/release automation runs on the `github` remote.

## Workflows

| Workflow | Trigger | Purpose |
|---|---|---|
| `ci.yml` | Push to `main`, pull requests, manual | Classifies changed files, runs Linux static/unit/race checks (`gofmt`, `go vet`, `go test`, `CGO_ENABLED=0 go test`, `mygo vet`, `mygo i18n check`, `checkdocs`, `deps check`, `.github/scripts` Python tests, `actionlint`), and runs native builds, tests, and `scripts/smoke.sh user` + `helper` smoke tests across Linux, macOS, and Windows (`amd64` & `arm64`). |
| `release.yml` | Annotated tag push `v*`, delivery-script pull requests (preview), manual | Verifies release preflight, builds and signs desktop packages (Windows `amd64`/`arm64`, macOS `arm64`/`amd64`, Linux `amd64`/`arm64`) and Android `arm64` `.apk`, stages public download filenames from `.github/distribution.json`, verifies signed auto-update feeds, and generates a bilingual preview or publishes the GitHub Release. |
| `macos-under-linux.yml` | Push to `main` (when `shadow` is configured), manual | Performs auxiliary SDK-free `CGO_ENABLED=0` Darwin (`arm64` & `amd64`) compilation and Mach-O architecture verification on Linux via the latest stable `owngoal` verifier release, with an optional isolated disposable Linux ARM64 guest smoke test when explicitly approved. |
| `tailscale-macos.yml` | Daily schedule, Tailscale pin/builder changes, manual | Filters missing versions on Linux first, then compiles pinned and latest stable Tailscale tags from Go source (`tools/tsbuild`) on macOS for `darwin/arm64` and `darwin/amd64`, signs them with Apple Development and Ed25519 keys, and publishes `tailscale-v<version>` releases ([tailscale-upstream.md](tailscale-upstream.md#macos)). |
| `upstream.yml` | Weekly schedule, manual | Runs `go run ./tools/deps check -strict` and opens or updates a tracking issue whenever MyGo, EasyTier, or Tailscale publishes a newer stable release. |
| `dependabot.yml` | Weekly schedule | Opens automated pull requests for GitHub Actions and Go module dependency updates. |

## Continuous integration (`ci.yml`)

All Go workflow steps run with `GOWORK=off` to keep module resolution isolated.

1. **Change classification (`Changes`)**: Classifies the diff against the base revision. Documentation-only edits still run `Checks (Linux)` (`checkdocs`, workflow tests, and `actionlint`) while skipping heavy multi-OS build and smoke jobs. Unknown bases, edits to `version-history.md` or `.github/`, and manual workflow dispatches run the full cross-platform matrix.
2. **Static, unit, and race checks (`Checks (Linux)`)**:
   - Runs `python3 -B -m unittest discover -s .github/scripts` and validates workflow YAML with a SHA-256-pinned `actionlint` binary.
   - Verifies `gofmt -l`, `go vet ./...`, unit tests (`go test ./...` and `CGO_ENABLED=0 go test ./...`), race-detector suites (`go test -race` across `internal/supervisor`, `internal/appbridge`, `internal/netmux`, `internal/daemon`, and `internal/dnsmanager`), `go tool mygo vet .`, `go tool mygo i18n check`, `go run ./tools/checkdocs`, and `go run ./tools/deps check`.
3. **Parallel platform builds and smoke tests (`Build and test` & `Smoke`)**:
   - Runs in parallel across Linux, macOS, and Windows (`amd64` and `arm64`). Only Linux and macOS service builds pass `-tags with_gvisor` (enabling `sing-tun`'s `Mixed` stack). The macOS job also executes `/bin/bash scripts/test-build.sh` to validate `scripts/build.sh` argument handling on the system Bash without downloading or signing artifacts.
   - Each `Smoke` job builds its verified daemon and CLI binaries once, exercises `scripts/smoke.sh user` and privileged `scripts/smoke.sh helper` (install, status, connect, uninstall), and on Windows `amd64`/`arm64` switches a live helper across `native → sing-tun → native` while verifying active adapter prefixes at each transition.
4. **Gate evaluation (`Result`)**: Verifies that every job required by the `Changes` classification succeeded before reporting green status.

## Release pipeline, distribution staging, and signing secrets

### Commit-first verification and preview modes

- **Non-publishing previews**: Running `release.yml` manually on `main` — or opening a pull request that modifies `.github/workflows/release.yml`, `.github/distribution.json`, or `.github/scripts/` — executes the staging, manifest, and bilingual release-notes pipeline without production signing keys or publication, uploading a `release-preview` artifact for inspection.
- **Certified tag publication (`Preflight` → `Publish and audit`)**: Only a pushed **annotated** `vX.Y.Z` tag can publish a release. Push the release commit to `main` first and wait for the full `main` `CI` run to succeed, then push the annotated tag:
  - `Preflight` verifies that the tag is annotated, matches `internal/version.Version` (`mygo.json` parity is enforced by unit tests), carries matching release sections in both `doc/en-us/version-history.md` and `doc/zh-cn/version-history.md`, and points to the exact commit certified by a passing full `main` CI run.
  - `Publish and audit` inspects any existing remote draft or public release before uploading, never overwrites a conflicting draft or an already-published release, and audits every uploaded asset's byte size, SHA-256 checksum, and updater signature after publication.

### Public download staging vs. signed auto-update feeds

`.github/distribution.json` defines the platform release targets and maps `mygo build` outputs (`build/<goos>-<goarch>/`) to consistent manual-download filenames during release staging (`.github/scripts/packages.py`):

- **Public manual downloads**: `easytier-mygo-<version>-windows-<arch>-setup.exe`, `easytier-mygo-<version>-windows-<arch>-portable.zip` (verified free of embedded setup installers), `easytier-mygo-<version>-darwin-<arch>-installer.dmg`, `easytier-mygo_<version>_<arch>.deb`, `easytier-mygo-<version>-linux-<arch>.tar.gz`, `install.sh`, `easytier-mygo-<version>-android-arm64.apk` (with cached `libeasytier_ffi.so` built from `third_party/easytier.json` `android_bundled` or `bundled`), and `SHA256SUMS.txt`. Historical releases retain their original asset names.
- **Signed in-app auto-update feeds**: Desktop auto-update artifacts keep their stable protocol filenames — `update-<os>-<arch>.json`, `easytier-mygo-<version>-<os>-<arch>.tar.gz`, and `easytier-mygo-<old>-to-<version>-<os>-<arch>.delta`. Staging verifies every manifest entry's target platform, HTTPS download URL, exact byte size, and dual Ed25519 signature (`mygo-update-file-2`) against `mygo.json` → `updates.publicKey`.

### Signing secrets

All private signing keys live exclusively in GitHub Secrets (and the maintainer's offline backup) and never enter the repository:

- **Helper bundle signature**: `EASYTIER_MYGO_SIGNING_KEY` (generated via `go run ./tools/sign keygen`, plus optional post-quantum ML-DSA-65 seed `EASYTIER_MYGO_SIGNING_PQ_KEY`) signs `bundle.json` → `bundle.sig` so installed privileged helpers verify upgrades against `internal/bundlesig/release.pub`.
- **Desktop self-updater**: `MYGO_UPDATER_PRIVATE_KEY` (generated via `go tool mygo keygen`; public key in `mygo.json` → `updates.publicKey`) signs desktop update archives, binary deltas, and `update-<os>-<arch>.json` manifests.
- **macOS code signing**: `EASYTIER_MYGO_MACOS_CERT_P12` and `EASYTIER_MYGO_MACOS_CERT_PASSWORD` import the Apple Development certificate into an ephemeral runner keychain (`MYGO_SIGN`), followed by `hdiutil verify` and `codesign --verify --deep --strict`.
- **Android APK signing**: `EASYTIER_MYGO_ANDROID_KEYSTORE` (Base64), `EASYTIER_MYGO_ANDROID_KEYSTORE_PASSWORD`, `EASYTIER_MYGO_ANDROID_KEY_ALIAS`, and `EASYTIER_MYGO_ANDROID_KEY_PASSWORD` sign the release APK, verified via `apksigner` (never regenerate the Android keystore, or installed APKs cannot upgrade in place).

## Native macOS runners vs. Linux-hosted Darwin verification

EasyTier MyGo separates authoritative native macOS builds from fast, SDK-free Darwin cross-verification on Linux:

- **What native macOS runners provide (`ci.yml`, `release.yml`, `tailscale-macos.yml`)**: Full Xcode / Apple SDK and AppKit CGO compilation, live macOS unit and LaunchDaemon helper smoke tests, Apple Development code signing (`codesign` + hardened runtime), `.app` and `.dmg` packaging, and signed `tailscale-v<version>` archives (`tailscale-macos.yml` checks missing versions on Linux first so macOS runners start only when new builds are needed, and never marks `tailscale-v*` releases as GitHub `Latest`).
- **What Linux-hosted Darwin verification provides (`macos-under-linux.yml`)**:
  - **SDK-free `CGO_ENABLED=0` Darwin build & Mach-O check**: Cross-compiles `./cmd/easytier-mygo` for `darwin/arm64` and `darwin/amd64` with `CGO_ENABLED=0` on Linux and verifies the resulting Mach-O headers and architectures using [`owngoal-dev/xcodebuild-linux-action-arm64`](https://github.com/owngoal-dev/xcodebuild-linux-action-arm64/releases). You can trigger a one-off check on GitHub-hosted Linux runners anytime via `workflow_dispatch` (`hosted-arm64` or `hosted-x64`), even when lab mode is off.
  - **Automatic tracking of the highest stable verifier release**: Each run queries upstream releases and selects the highest published stable `vX.Y.Z` tag (including new major versions while excluding drafts, pre-releases/previews, and toolchain archives), recording the resolved tag and commit SHA in the workflow job summary. Because no Apple SDK or CGO toolchain is present, CGO/AppKit code paths, Apple code signing, and release artifact uploads remain strictly on native macOS runners.
  - **Optional disposable Linux ARM64 guest check (`configured` route)**: Controlled by repository variable `MYGO_MACOS_UNDER_LINUX` (`off` by default; `manual` enables manual runs; `shadow` also runs alongside `main` pushes). Executing a Darwin test binary inside a guest requires a separately authorized, disposable self-hosted Linux ARM64 worker (`mygo-apple-lab`) with `MYGO_APPLE_LAB_APPROVED=true`. The default `adapter` driver invokes `/opt/mygo-lab/bin/macos-under-linux` (`--source`, `--output`, `--commit`); `MYGO_APPLE_LAB_DRIVER=idroid` uses a pre-provisioned isolated guest at `/opt/mygo-lab/guest/root` with `/opt/mygo-lab/guest/build-ikernel/ikernel`. The probe verifies the launcher digest captured from the same verifier checkout, acquires an exclusive guest lock, and requires `TestOlder` (`./internal/version`) to pass. Operators must verify applicable Apple authorization before provisioning any guest worker and discard the worker after each job.

## Runner selection

GitHub-hosted runners are the default for every workflow. Repository variables `MYGO_MACOS_ARM64_RUNNER`, `MYGO_MACOS_X64_RUNNER`, and `MYGO_LINUX_ARM64_RUNNER` can opt individual targets into `github` or `self-hosted`, while `MYGO_MACOS_RELEASE_RUNNER` selects a dedicated signing Mac for `release.yml`.

- **Pre-dispatch availability & fallback**: Provide a read-only `MYGO_RUNNER_READ_TOKEN` so pre-dispatch runner selection can inspect online runner inventory. When `MYGO_RUNNER_FALLBACK=github` (the default), jobs fall back automatically to the matching GitHub-hosted runner if no eligible self-hosted worker is idle; setting `stop` fails fast instead. Once a job is dispatched to a runner class, GitHub queues it there (cancel and re-run if a self-hosted machine goes offline mid-queue).
- **Single-role ephemeral workers**: Self-hosted workers must be isolated, ephemeral, and restricted to trusted workflows (keep untrusted pull requests on GitHub-hosted runners and configure repository/organization runner-group access controls before registration — labels alone are not a security boundary). Besides OS and architecture labels, each worker carries a single role label: `mygo-native` for CI/test jobs, `mygo-release` for release signing, or `mygo-apple-lab` for the isolated Linux ARM64 guest job.

## Upstream update procedure

Start every change set with `go run ./tools/deps check`. Whenever MyGo, EasyTier, or Tailscale has a newer stable release, update them together in one dedicated commit:

1. **Update pins**: Run `go run ./tools/deps update` (moves MyGo to the newest tag, EasyTier `bundled` to the latest stable GitHub release or `-easytier <tag>`, and Tailscale `pinned` in `third_party/tailscale.json` to the latest stable release or `-tailscale <version>`).
2. **MyGo UI migration**: If MyGo moved, run `go tool mygo migrate-ui .` (then `-write`) and review reactive signal bindings and `ui.For` item identities by hand.
3. **EasyTier verification**: Run `go run ./tools/deps fetch`, recapture `internal/coreadapter/testdata` fixtures when EasyTier moved, run `TestLiveCore` (`EASYTIER_CLI`, `EASYTIER_RPC`) and the full verification gate, and add the new EasyTier tag to `tested` in `third_party/easytier.json` only after live checks pass.
4. **Tailscale verification**: Update `tailscale.com` in `go.mod` for Android (`GOWORK=off go get tailscale.com@vX.Y.Z && go mod tidy`), review the [LocalAPI v0 contract](tailscale-upstream.md#localapi-contract) (endpoints, preferences, IPN bus, daemon flags, and signing roots), recapture signed-out fixtures in `internal/tailscaleadapter/testdata`, run `TestLiveLocalAPI`, `TestLiveTailscaleEngine`, and `TestLiveTailscaleInstall`, and advance `tailscaleadapter.ReferenceVersion` once verified (`LocalAPIVersion` changes only if the `/localapi/v0/` path itself changes).
5. **Documentation sync**: Update the pinned versions table in [README.md](README.md) and `doc/zh-cn/README.md`, run `go run ./tools/checkdocs`, and record all checked versions and date in [version-history.md](version-history.md) on the next release.
