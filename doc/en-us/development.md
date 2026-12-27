# Development

EasyTier MyGo builds and runs natively on **Windows**, **macOS**, and **Linux** development machines, and cross-builds for **Android (ARM64)**.

## Requirements

- **Go 1.27.5+** (`go.mod`). MyGo is declared as a Go tool dependency and invoked via `go tool mygo …` (no separate global CLI install required).
- **`upx`** on `PATH` when fetching bundled EasyTier binaries for Windows or Linux (`tools/deps fetch`; macOS EasyTier archives are not UPX-packed).
- **Platform GUI prerequisites**:
  - **Windows** (x64 / ARM64): No C compiler required for standard `CGO_ENABLED=0` daemon/CLI builds or `mygo` builds; install NSIS (`makensis`) only when packaging the standalone `.exe` setup installer.
  - **macOS** (Apple silicon / Intel): Xcode Command Line Tools (`xcode-select --install`).
  - **Linux** (x64 / ARM64): Graphical session, GTK 3 development headers, and `libayatana-appindicator3-1` for system tray support.
  - **Android** (ARM64): JDK 17, Android SDK, Android NDK, and `libeasytier_ffi.so` ([android.md](android.md#build)).

## Verification commands

Linux CI runs the race detector for the supervisor, bridge, multiplexer, daemon and DNS manager. Windows tests cancel cache-only DNS requests and simulate delayed callbacks. Registry tests use a disposable subtree under the current user and substitute a counter for the system policy reload. They leave machine DNS settings unchanged.

Run the full local verification gate from the repository root before submitting changes:

```bash
go run ./tools/deps check          # check MyGo, EasyTier, and Tailscale upstream pins
go run ./tools/deps fetch          # fetch & unpack bundled EasyTier core for this host
gofmt -l cmd internal tools third_party
go vet ./...
go test ./...
CGO_ENABLED=0 go test ./...
go tool mygo vet .
go tool mygo i18n check -generated
go run ./tools/checkdocs           # verify doc/en-us and doc/zh-cn structural parity
```

When modifying Android-reachable packages (`internal/androidvpn`, `internal/etffi`, `internal/tsengine`, `internal/phonehost`, `internal/netmux`, or `internal/daemon`), also run `go vet` against the Android NDK toolchain:

```bash
GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK>/toolchains/llvm/prebuilt/<host>/bin/aarch64-linux-android29-clang \
  go vet ./internal/daemon ./internal/phonehost ./internal/netmux ./internal/etffi ./internal/tsengine
```

## Local dev loop

To test daemon changes without touching an installed system helper or your personal VPN profiles, run `easytier-mygo-svc` against a private socket, state directory, and high RPC port base:

```bash
go run ./tools/deps fetch
go build -o build/easytier-mygo-svc ./cmd/easytier-mygo-svc
go build -o build/easytier-mygo-ctl ./cmd/easytier-mygo-ctl
cp "resources/$(go env GOOS)-$(go env GOARCH)/bin/"easytier-* build/

build/easytier-mygo-svc run --host user --rpc-base 25888 \
  --socket "$PWD/.dev/ctl.sock" --state-dir "$PWD/.dev/state" &

CTL="build/easytier-mygo-ctl -socket $PWD/.dev/ctl.sock"
$CTL create "Dev" .dev/dev-network.toml
$CTL connect <ID>
$CTL watch <ID>      # in user / Follow GUI mode, networks run while a session is attached
```

Development tips:
- Use explicit, unused listener ports (`listeners = ["tcp://0.0.0.0:21110"]`) and `[flags] no_tun = true` in `.dev/dev-network.toml` unless testing privileged TUN adapters.
- Two local `easytier-core` processes on the same host must dial a host interface IP (`tcp://<lan-ip>:<port>`) rather than `127.0.0.1` ([easytier-upstream.md](easytier-upstream.md)).
- Keep Unix socket paths under **103 bytes** (macOS `sockaddr_un` limit; Linux allows 107 bytes).
- Test fixtures that launch a `supervisor.Worker` must cancel its context and wait on `<-Worker.Done()` before closing temporary servers or loggers.

## Gated live integration tests

Unit tests run offline in under a minute without external binaries or root access. Real-engine and namespace integration suites are opt-in via environment variables:

| Environment Variable(s) | Package / Test | Exercises |
|---|---|---|
| `EASYTIER_CLI` + `EASYTIER_RPC` | `internal/coreadapter` (`TestLiveCore`) | Real `easytier-cli` queries (`node`, `peer`, `-v peer`, `route`) against a live isolated core |
| `EASYTIER_REQUIRE_RPC=1` + the two settings above | `internal/coreadapter` (`TestLiveCore`) | Require the pinned RPC protocol, compare CLI responses and reuse one connection for 22 rounds |
| `EASYTIER_TEST_MANAGED_DIR` + `EASYTIER_RPC` | `internal/supervisor` (`TestLiveObserverWithoutCLI`) | Use an isolated `cores/v2.7.2` installation with a connected peer. The test selects the managed observer and disables the CLI path in memory for two sets of ten observations. |
| `TAILSCALE_LOCALAPI` | `internal/tailscaleadapter` (`TestLiveLocalAPI`) | Real `/localapi/v0/` status, preference enforcement, and DNS queries against a disposable `tailscaled` socket |
| `MYGO_TEST_TAILSCALED` | `internal/supervisor` (`TestLiveTailscaleEngine`) | Full Tailscale worker startup on a private userspace socket, signed-out health verdict, duplicate-instance rejection, and teardown |
| `TAILSCALE_PKGS_LIVE=1` | `internal/cores` (`TestLiveTailscaleInstall`) | Official `pkgs.tailscale.com` download, SHA-256 + distribution signature verification, and archive/MSI extraction |
| `MYGO_TEST_CORE_DIR` | `internal/daemon` (`TestLiveOperator`) | End-to-end client-to-helper authorization, profile lifecycle, mode switches, and privilege denials against real EasyTier binaries |
| `ET_TEST_WINTUN_DLL=1` | `internal/netmux` (`TestSingWintunModule`) | Windows only. Place the test executable next to the verified `wintun.dll` for its architecture. Check library loading without creating an adapter. Isolated Windows CI additionally switches a running helper from native to sing-tun and back. |
| `ET_TEST_PRIVATE_NETNS=1` | `internal/exitroute`, `internal/dnsmanager`, `internal/netmux` | Isolated Linux route recovery, `etmdns` ownership and real Fusion TUN traffic (`TestPrivateFusionAdapters`, requires `/dev/net/tun`, `unshare` and `ip`). Add `-tags with_gvisor` to include Mixed. |

Example namespace & standby verification run on Linux:

```sh
ET_TEST_PRIVATE_NETNS=1 go test -race -count=2 -run '^Test(RouteRecovery|PrivateNetlinkRecovery|LinuxDNSOwnership|DNSCleanupRecovery|SettledLinkPolicy|StandbyDNSPrivacy|StandbyDNSTimeout)$' ./internal/exitroute ./internal/dnsmanager ./internal/phonehost ./internal/netmux
```

## Testing principles

- Write table-driven tests that verify observable contracts, security boundaries, state machines, and edge-case parsing.
- Every bug fix includes a regression test reproducing the failure mode.
- Do not write brittle tests asserting exact UI prose strings or unexported implementation details (`go tool mygo i18n check` validates localization catalogs).
