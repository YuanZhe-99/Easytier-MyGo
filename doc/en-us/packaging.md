# Packaging

`scripts/build.sh [goos/goarch …]` orchestrates desktop release builds:

1. Runs `go run ./tools/deps fetch -platform <goos>-<goarch>` to download, SHA-256-verify, and unpack the pinned EasyTier binaries (plus `upx` on Windows and Linux) into `resources/<goos>-<goarch>/bin/`.
2. Cross-compiles `easytier-mygo-svc` and `easytier-mygo-ctl` (`CGO_ENABLED=0 -trimpath`, adding `-tags with_gvisor` for `easytier-mygo-svc` on Linux and macOS) into `resources/<goos>-<goarch>/bin/`.
3. When `EASYTIER_MYGO_SIGNING_KEY` is set, embeds `bundlesig.RequireSigned()` into `easytier-mygo-svc` and writes `bundle.json` + `bundle.sig` (`tools/sign`) so installed privileged helpers can verify installations and self-updates without elevation prompts.
4. Invokes `go tool mygo build` to produce native packages under `build/<goos>-<goarch>/` (which `.github/scripts/packages.py` stages to consistent public download names per `.github/distribution.json` during GitHub Releases; [ci-cd.md](ci-cd.md)):

| Platform (`goos/goarch`) | Local `build/` Output | Public Release Asset Name (`.github/distribution.json`) |
|---|---|---|
| **Windows** (`windows/amd64`, `windows/arm64`) | Standalone `.exe`, NSIS setup (`easytier-mygo-setup-<version>-<arch>.exe`), portable `.zip` | `easytier-mygo-<version>-windows-<arch>-setup.exe`, `easytier-mygo-<version>-windows-<arch>-portable.zip` |
| **macOS** (`darwin/arm64`, `darwin/amd64`, built on macOS) | Signed `EasyTier MyGo.app` bundle and `.dmg` disk image | `easytier-mygo-<version>-darwin-<arch>-installer.dmg` |
| **Linux** (`linux/amd64`, `linux/arm64`) | `.deb` package and rootless `.tar.gz` archive + `install.sh` (`mygo.json` sets `linux.webview: false`, requiring only GTK 3 and `libayatana-appindicator3-1`, never WebKitGTK) | `easytier-mygo_<version>_<arch>.deb`, `easytier-mygo-<version>-linux-<arch>.tar.gz`, `install.sh` |
| **Android (Beta)** (`android/arm64`, via `go tool mygo build -platform android/arm64 .`) | Signed `.apk` and `.aab` under `build/android/` ([android.md](android.md#build)) | `easytier-mygo-<version>-android-arm64.apk` |

When `MYGO_UPDATER_PRIVATE_KEY` is provided, `mygo build` also extracts the matching release section from `doc/en-us/version-history.md` and emits signed in-app auto-update archives (`easytier-mygo-<version>-<os>-<arch>.tar.gz`), binary deltas (`easytier-mygo-<old>-to-<version>-<os>-<arch>.delta`), and `update-<os>-<arch>.json` manifests whose filenames remain stable across releases ([ci-cd.md](ci-cd.md)).

## macOS code signature

macOS release builds are signed with an Apple Development certificate (`TeamIdentifier=982C6JDNCS`). Passing `MYGO_SIGN` to `scripts/build.sh` forwards `-sign` to `mygo build`, signing the `.app` bundle, every embedded binary under `Contents/Resources`, and the `.dmg` with hardened runtime and a secure timestamp:

```bash
MYGO_SIGN=<certificate SHA-1> scripts/build.sh darwin/arm64
codesign -dvv "build/darwin-arm64/EasyTier MyGo.app"   # TeamIdentifier=982C6JDNCS
```

Signing with a stable Team ID gives every release an identical designated requirement so macOS preserves TCC/privacy grants across updates, and allows the privileged LaunchDaemon helper to verify self-updates strictly via `/usr/bin/codesign --verify --strict` (because `codesign` mutates Mach-O binaries after `resources/` staging, macOS helpers verify Apple code signatures rather than `bundle.sig`). Ad-hoc development builds (where `MYGO_SIGN` is unset) bind to a single binary hash and therefore prompt for administrator approval once on helper update. Because builds are not submitted for Apple notarization, browser-downloaded copies require clearing quarantine once (`xattr -dr com.apple.quarantine "/Applications/EasyTier MyGo.app"`).

## Bundled binaries

Files staged under `resources/<goos>-<goarch>/` are packaged inside the application bundle and located at runtime via `mygo.App.Path(mygo.PathResources)`. `resources/<goos>-<goarch>/` (along with Android's `libeasytier_ffi.so`) is a generated build input and must never be committed to git.

## Licenses

- **EasyTier MyGo**: Licensed under **GPL-3.0** (`LICENSE`).
- **Shared MyGo modules**: Links `MyGo-UI`, `MyGo-Helper`, and `MyGo-Network` under **MIT**; Android packages also include AndroidX Window 1.4.0 under **Apache-2.0** for foldable hinge detection.
- **EasyTier**: Bundled desktop executables and Android `libeasytier_ffi.so` are **LGPL-3.0**; distributions ship their license text and upstream source URLs from `third_party/easytier.json`.
- **Tailscale**: Wire structs in `internal/tailscaleadapter` (`LICENSE.tailscale`) and the Android in-process `tsnet` engine are **BSD-3-Clause**. EasyTier MyGo is not affiliated with Tailscale Inc.
- **[sing-tun](https://github.com/SagerNet/sing-tun)** (with [sing](https://github.com/SagerNet/sing)): Linked into desktop builds under **GPL-3.0-or-later** for the optional Fusion TUN adapter backend (alongside SagerNet's `gvisor`, `netlink`, and `nftables` forks under **Apache-2.0**). On Windows, both the default `wireguard-go` backend and `sing-tun` load the same unmodified `wintun.dll` (Wintun 0.14.1, covered by `bundle.sig` and verified by `sing-tun`'s architecture-specific SHA-256 digest) beside the helper so switching backends never registers duplicate process-private Wintun namespaces. On Linux and macOS, `scripts/build.sh` builds `easytier-mygo-svc` with `-tags with_gvisor` to enable the optional `Mixed` stack.
- **Protocol Buffers for Go** (`google.golang.org/protobuf` v1.36.12): Supplies the EasyTier RPC wire decoder under **BSD-3-Clause** (`resources/NOTICE`).
- **Bundled `upx`** (Windows & Linux): **GPL-2.0-or-later** with the UPX stub exception (`upx-COPYING`).
- **Artwork & icons**: Application icon from [EasyTier-iOS](https://github.com/EasyTier/EasyTier-iOS) (**GPL-3.0-or-later**); UI line icons from [Lucide](https://lucide.dev) (**ISC**). Combined notices live in `resources/NOTICE`.

## Vendor logos

Device manufacturer and OS logos displayed in peer lists ([gui.md](gui.md#peer-rows)) are monochrome SVGs stored in `internal/gui/assets/logos/` and embedded at compile time (never fetched online). Each logo's origin, license (primarily [Simple Icons](https://simpleicons.org/) CC0 1.0 and public-domain Wikimedia Commons geometry), and trademark owner are documented in `internal/gui/assets/logos/SOURCES.md` and summarized in `resources/NOTICE`.

To add or update a vendor logo:

1. Obtain a monochrome, single-viewBox (`24 × 24`) path-only SVG from a pinned `simple-icons` release or a public-domain source (no `<text>`, `<image>`, or SVG filter elements, as enforced by `ui.ParseSVG`).
2. Save it as `internal/gui/assets/logos/<slug>.svg` (lowercase alphanumeric filename).
3. Record its file name, brand, source URL, license, and trademark owner in `internal/gui/assets/logos/SOURCES.md`.
4. Map its whole-word hostname keywords in `vendorKeywords` (`internal/gui/vendorlogo.go`) and add test cases to `TestVendorLogoName` (`TestVendorLogosParse` verifies all SVG assets and keyword mappings automatically).

Any trademark is used solely for nominative device identification and will be removed promptly upon request by its owner.
