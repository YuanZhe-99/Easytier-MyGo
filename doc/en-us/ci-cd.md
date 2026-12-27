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

The macOS CI job runs `/bin/bash scripts/test-build.sh` to exercise release arguments on the system shell without downloading or signing files. Only Linux and macOS services receive `-tags with_gvisor`. The Windows x64 and ARM64 helper smoke tests exercise native → sing-tun → native in one service process and check the adapter address at each step. A manual run of `release.yml` on `main` produces signed artifacts for inspection. Automatic publishing runs only on a tag.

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
