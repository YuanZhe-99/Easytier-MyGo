# CI/CD

GitHub Actions workflows live in `.github/workflows/` and run on the `github` remote.

## Workflows

| Workflow | Trigger | Purpose |
|---|---|---|
| `ci.yml` | Push to `main`, pull requests, manual | Runs `gofmt`, `go vet`, unit tests (with and without `CGO_ENABLED=0`), `mygo vet`, i18n catalog checks, `checkdocs`, and upstream pin checks; builds and tests on Linux, macOS, and Windows (x64 & ARM64), followed by `scripts/smoke.sh user` and `helper` service install/uninstall smoke tests on all platforms. |
| `release.yml` | Tag push `v*`, manual | Builds, signs, verifies, and publishes desktop packages (Windows x64/ARM64 NSIS installers & portable `.zip`s, macOS Apple silicon & Intel `.dmg`s, Linux x64/ARM64 `.deb` & `.tar.gz`), the signed Android ARM64 `.apk`, signed auto-update manifests/deltas, and `SHA256SUMS.txt`. |
| `tailscale-macos.yml` | Daily schedule, Tailscale pin/builder changes, manual | Compiles the pinned and newest stable Tailscale versions from tagged Go source (`tools/tsbuild`) for `darwin/arm64` and `darwin/amd64`, signs them with Apple Development and Ed25519 release keys, and publishes `tailscale-v<version>` releases ([tailscale-upstream.md](tailscale-upstream.md#macos)). |
| `upstream.yml` | Weekly schedule, manual | Runs `go run ./tools/deps check -strict` and opens an issue whenever MyGo, EasyTier, or Tailscale publishes a newer stable release. |
| `dependabot.yml` | Weekly schedule | Keeps GitHub Actions and Go module dependencies current. |

## Release pipeline and signing secrets

The macOS CI job runs `/bin/bash scripts/test-build.sh` to exercise release arguments on the system shell without downloading or signing files. Only Linux and macOS services receive `-tags with_gvisor`. The Windows x64 and ARM64 helper smoke tests exercise native → sing-tun → native in one service process and check the adapter address at each step. A manual run of `release.yml` on `main` produces a preview without production signing keys. Automatic publishing runs only on a tag.

`release.yml` verifies that the pushed `vX.Y.Z` git tag matches `internal/version.Version` (`mygo.json` is enforced by unit tests), guarantees both Windows architectures produce distinct setup installers and portable ZIPs (excluding installers from portable archives), builds and caches Android `libeasytier_ffi.so` from `third_party/easytier.json` (`android_bundled` if set, otherwise `bundled`), and signs artifacts using GitHub Secrets (private keys never enter the repository):

- **Helper bundle signature**: `EASYTIER_MYGO_SIGNING_KEY` (generated via `go run ./tools/sign keygen`, optional post-quantum seed via `EASYTIER_MYGO_SIGNING_PQ_KEY`) signs `bundle.json` → `bundle.sig` so installed privileged helpers verify upgrades against `internal/bundlesig/release.pub`.
- **Desktop self-updater**: `MYGO_UPDATER_PRIVATE_KEY` (generated via `go tool mygo keygen`; public key in `mygo.json` → `updates.publicKey`) signs platform update archives, deltas, and `update-<target>.json` manifests.
- **macOS code signing**: `EASYTIER_MYGO_MACOS_CERT_P12` and `EASYTIER_MYGO_MACOS_CERT_PASSWORD` import the Apple Development certificate into an ephemeral runner keychain (`MYGO_SIGN`), followed by `hdiutil verify` and `codesign --verify --deep --strict`.
- **Android APK signing**: `EASYTIER_MYGO_ANDROID_KEYSTORE` (base64), `EASYTIER_MYGO_ANDROID_KEYSTORE_PASSWORD`, `EASYTIER_MYGO_ANDROID_KEY_ALIAS`, and `EASYTIER_MYGO_ANDROID_KEY_PASSWORD` sign the release APK, verified via `apksigner` (never regenerate the Android keystore, or installed APKs cannot upgrade in place).

## Upstream update procedure

Start every change set with `go run ./tools/deps check`. Whenever MyGo, EasyTier, or Tailscale has a newer release, update them together in a dedicated commit:

1. **Update pins**: Run `go run ./tools/deps update` (moves MyGo to the newest tag, EasyTier `bundled` to the latest stable GitHub release or `-easytier <tag>`, and Tailscale `pinned` in `third_party/tailscale.json` to the latest stable release or `-tailscale <version>`).
2. **MyGo UI migration**: If MyGo moved, run `go tool mygo migrate-ui .` (then `-write`) and review reactive signal bindings and list identities by hand.
3. **EasyTier verification**: Run `go run ./tools/deps fetch`, recapture `internal/coreadapter/testdata` fixtures when EasyTier moved, run `TestLiveCore` (`EASYTIER_CLI`, `EASYTIER_RPC`) and the full verification gate, and add the new EasyTier tag to `tested` in `third_party/easytier.json` only after live checks pass.
4. **Tailscale verification**: Update `tailscale.com` in `go.mod` for Android (`GOWORK=off go get tailscale.com@vX.Y.Z && go mod tidy`), review the [LocalAPI v0 contract](tailscale-upstream.md#localapi-contract) (endpoints, preferences, IPN bus, daemon flags, and signing roots), recapture signed-out fixtures in `internal/tailscaleadapter/testdata`, run `TestLiveLocalAPI`, `TestLiveTailscaleEngine`, and `TestLiveTailscaleInstall`, and advance `tailscaleadapter.ReferenceVersion` once verified (`LocalAPIVersion` changes only if the `/localapi/v0/` path itself changes).
5. **Documentation sync**: Update the pinned versions table in [README.md](README.md) (and `doc/zh-cn/README.md`), run `go run ./tools/checkdocs`, and record the checked versions and date in [version-history.md](version-history.md) on the next release.

## CI and release verification

`CI` runs on pull requests, pushes to `main` and manual dispatch. The `Result` job checks the expected jobs against the change classification. Ordinary documentation edits can omit platform jobs. An unknown base, a change to the version history or a manual check runs the full matrix. `GOWORK=off` isolates the module. CI runs `python3 -B -m unittest discover -s .github/scripts` and validates the workflow syntax with a checksum-pinned actionlint binary.

Run `Release` manually for a preview without production signing keys or publication. Pull requests that change delivery scripts also get a preview. Only a pushed annotated `vX.Y.Z` tag can publish. Push the commit first, let the full `main` CI pass, then push the tag. Preflight checks the exact commit, the version and both histories. Publication verifies the remote draft and the published files. A conflicting draft or a public release is never overwritten. The `release-preview` artifact contains the bilingual page.

`.github/distribution.json` lists the platform targets and the mapping from build outputs to manual downloads. Only the public names of standalone installers, disk images and portable ZIPs change during staging. Older releases keep their original names. The application continues to read the existing `update-<os>-<arch>.json` feed. Every signed update must have a matching target, URL, byte count and signature. The release publishes the platform download table, signing status, checksums and links to the tagged sources.

Linux checks and smoke tests run in parallel. Each smoke job prepares its verified command binaries once. The daily Tailscale workflow selects missing versions on Linux before starting a Mac, and keeps its own tags out of Latest.

### Runner selection

Hosted runners are the default. `MYGO_MACOS_ARM64_RUNNER`, `MYGO_MACOS_X64_RUNNER` and `MYGO_LINUX_ARM64_RUNNER` select `github` or `self-hosted` for existing targets. `MYGO_MACOS_RELEASE_RUNNER` selects a separate signing Mac where applicable. Provide a read-only `MYGO_RUNNER_READ_TOKEN` for the repository runner inventory. Before dispatch, `MYGO_RUNNER_FALLBACK=github` chooses the matching hosted platform if no eligible runner is available. Set `stop` to fail instead. After dispatch, GitHub queues the selected job. Cancel and rerun it if the machine goes offline.

Use isolated ephemeral workers restricted to trusted workflows. Standard self-hosted labels must include OS, architecture and `mygo-native` for tests, `mygo-release` for signing or `mygo-apple-lab` for the isolated Linux ARM64 job. Labels alone cannot restrict access. Keep untrusted pull requests on hosted runners. Configure access controls before registering a worker.

Run **macOS under Linux** manually on `main` with `hosted-arm64` or `hosted-x64` for a single GitHub-hosted check, even when the lab is off. It builds Darwin ARM64 / x86_64 with `CGO_ENABLED=0`, links `./cmd/easytier-mygo` and verifies the Mach-O architecture with the [owngoal verifier](https://github.com/owngoal-dev/xcodebuild-linux-action-arm64/releases). Each run selects the highest published stable `vX.Y.Z`, including new major versions. Drafts, previews and toolchain releases are excluded. The job records the tag and commit in its summary. These runs use no Apple SDK, guest, signing keys or release uploads.

`configured` follows `MYGO_MACOS_UNDER_LINUX`. The default `off` disables this route. `manual` enables manual runs and `shadow` also runs on pushes to `main`. Only a separately authorized, disposable Linux ARM64 worker with `MYGO_APPLE_LAB_APPROVED=true` may run a guest. The default `adapter` driver calls `/opt/mygo-lab/bin/macos-under-linux` with `--source`, `--output` and `--commit`. For `MYGO_APPLE_LAB_DRIVER=idroid`, provision an isolated guest at `/opt/mygo-lab/guest/root` and the matching `/opt/mygo-lab/guest/build-ikernel/ikernel`. The launcher comes from the same checkout as the verifier. The probe checks it against the digest captured at checkout, locks the guest and requires `TestOlder` to pass. The operator must verify applicable Apple authorization before provisioning. Discard the worker after the job. Native macOS checks and release signing stay separate.
