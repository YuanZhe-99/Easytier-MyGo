# CI/CD

Workflows live in `.github/workflows` and run on GitHub. The private Gitea remote has no runner,
so a push there is checked only by the local gate.

| Workflow | Trigger | Does |
|---|---|---|
| `ci.yml` | push to `main`, pull requests, manual | Formatting, vet, tests (also with `CGO_ENABLED=0`), MyGo vet, interface catalogs, doc mirror check, upstream pins; build and unit tests on Windows (x64 and ARM64) and macOS. |
| `ci.yml` → smoke | after the checks | `scripts/smoke.sh user` and `helper` on Linux, macOS and Windows (x64, ARM64) runners: a `no_tun` network through the user daemon and through an installed helper, then uninstall. |
| `upstream.yml` | weekly, manual | `go run ./tools/deps check -strict`; opens an issue when MyGo or EasyTier has a newer release. |
| `tailscale-macos.yml` | daily, pushes changing the Tailscale pin or the builder, manual | Builds Tailscale's pinned and newest stable version for macOS (`tools/tsbuild`, both architectures), signs them (Apple Development certificate, release key) and publishes the missing ones as `tailscale-v<version>` releases, never marked latest ([tailscale-upstream.md](tailscale-upstream.md)). |
| `dependabot.yml` | weekly | Action and Go module updates. |

The Windows build collects `easytier-mygo-setup-<version>-<arch>.exe` for both `amd64` and
`arm64` by its exact name. Each portable ZIP excludes its installer. Publication requires both
standalone installers and both portable archives after merging the build artifacts.

`release.yml` (tag `v*`, or manual) runs `scripts/build.sh` per platform: Linux and Windows on
Ubuntu (NSIS for the installers), macOS on a macOS runner, and an `android` job (Android Beta,
`ubuntu-latest`) that builds and caches `libeasytier_ffi.so` from `third_party/easytier.json`
→ `android_bundled` (falling back to `bundled`), builds `easytier-mygo-<version>-android-arm64.apk`, signs it with the four
`EASYTIER_MYGO_ANDROID_*` secrets (Keystore base64, keystore password, key alias, key password),
and verifies the signature with `apksigner`. A tag publishes the downloads with `SHA256SUMS.txt`
after checking that it matches `internal/version`. The secret
`EASYTIER_MYGO_SIGNING_KEY` (from `go run ./tools/sign keygen`) signs the bundles; keep the
private key only there and in the maintainer's offline copy. The secret `MYGO_UPDATER_PRIVATE_KEY`
(from `go tool mygo keygen`; its public key is `updates.publicKey` in `mygo.json`) signs the app
updates: per platform an archive, deltas from the last versions and `update-<target>.json`, all
attached to the release. Installed apps read the manifests of the latest release; without the
secret no updates are published and installed apps stay on their version. The secrets
`EASYTIER_MYGO_MACOS_CERT_P12` (the Apple Development certificate and its key as a base64 `.p12`)
and `EASYTIER_MYGO_MACOS_CERT_PASSWORD` (its password) sign the macOS apps: the job imports them
into a temporary keychain, trusts the certificate as a root only when it is self-signed, and sets
`MYGO_SIGN` to the certificate's SHA-1 ([packaging.md](packaging.md)); without them the apps are
signed ad hoc. Each disk image is then checked with `hdiutil verify` and the app in it with
`codesign --verify --deep --strict`.

## Upstream update procedure

Every change set starts with `go run ./tools/deps check`. When MyGo or EasyTier has a newer
version, move everything together in one commit:

1. `go run ./tools/deps update` (MyGo to latest; EasyTier manifest to the latest stable release, or
   `-easytier <tag>` when pinning an explicit release).
2. `go tool mygo migrate-ui .`, then `-write`, and review identity/bound-value changes by hand.
3. `go run ./tools/deps fetch`, re-capture `internal/coreadapter/testdata`, run the live adapter
   test and the full local gate.
4. Add the new EasyTier tag to `tested` in `third_party/easytier.json` only after the live checks
   pass; update the version table in [README.md](README.md).
5. Record "MyGo vX / EasyTier vY (checked YYYY-MM-DD)" in [version-history.md](version-history.md),
   also when nothing changed.

The bundled core normally follows stable releases (GitHub's "latest"); when upstream leaves `2.7.x`
marked as pre-release on GitHub, an explicit `-easytier <tag>` pin is used (`tools/deps check`
reports `ahead of latest` without failing `-strict`). Pre-releases are otherwise tried through the
in-app core manager.

For Tailscale, `tools/deps check` prints the adapter's LocalAPI version and reference separately
from the stable package pin. A newer stable release fails `-strict`. `tools/deps update` changes
the desktop fallback in `third_party/tailscale.json` (`pinned`, optionally `-tailscale <version>`).
Review the [contract](tailscale-upstream.md#localapi-contract), including the handlers, preferences,
status, IPN bus, daemon flags and signing roots. Update the Android `tailscale.com` module separately.
Recapture the signed-out fixtures from a disposable daemon. Run `TestLiveLocalAPI` (`TAILSCALE_LOCALAPI`),
`TestLiveTailscaleEngine` (`MYGO_TEST_TAILSCALED`) and `TestLiveTailscaleInstall` (`TAILSCALE_PKGS_LIVE`,
Linux and Windows). Record signed-in upgrade and rollback results separately. Advance the adapter's
`ReferenceVersion` after reviewing the implementation. Change `LocalAPIVersion` only for a real path
change. Compatibility follows the required operations, independently of the release pin.
