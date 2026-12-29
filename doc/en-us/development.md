# Development

EasyTier MyGo builds and runs natively on **Windows**, **macOS**, and **Linux** development machines, and cross-builds for **Android (ARM64)**.

## Requirements

- **Go 1.27.5+** (`go.mod`). MyGo is declared as a Go tool dependency and invoked via `go tool mygo …` (no separate global CLI install required).
- **`upx`** on `PATH` when fetching bundled EasyTier binaries for Windows or Linux (`tools/deps fetch`; macOS EasyTier archives are not UPX-packed).
- **Platform GUI & packaging prerequisites**:
  - **Windows** (x64 / ARM64): No C compiler required for standard `CGO_ENABLED=0` daemon/CLI builds or `mygo` builds; install NSIS (`makensis`) only when packaging the standalone `-setup.exe` installer.
  - **macOS** (Apple silicon / Intel): Xcode Command Line Tools (`xcode-select --install`).
  - **Linux** (x64 / ARM64): Graphical session, GTK 3 development headers, and `libayatana-appindicator3-1` for system tray support.
  - **Android** (ARM64): JDK 17, Android SDK, Android NDK, and `libeasytier_ffi.so` ([android.md](android.md#build)).

## Verification commands

During iterative edits, keep Go build and test caches warm and start with the smallest package test covering your change (for example `go test -p 1 -run '^TestCoreLog' ./internal/supervisor`), reserving `-count=1` for deliberate uncached runs. Before submitting a change set, run the full local verification gate from the repository root with `GOWORK=off`:

```bash
go run ./tools/deps check          # check MyGo, EasyTier, and Tailscale upstream pins
go run ./tools/deps fetch          # fetch & unpack bundled EasyTier core for this host
gofmt -l cmd internal tools third_party
go mod tidy -diff
go vet ./...
go test ./...
CGO_ENABLED=0 go test ./...
go tool mygo vet .
go tool mygo i18n check
go run ./tools/checkdocs           # verify doc/en-us and doc/zh-cn structural parity
python3 -B -m unittest discover -s .github/scripts -p 'test_*.py'
```

- **Localization generation**: When adding or editing ARB keys in `locales/*.json`, regenerate `locales/catalog_gen.go` via `go tool mygo generate .` and verify both catalog parity and generated code with `go tool mygo i18n check -generated`.
- **Race detection & host-safe OS adapter tests**: Linux CI runs `go test -race` across `internal/supervisor`, `internal/appbridge`, `internal/netmux`, `internal/daemon`, and `internal/dnsmanager` ([ci-cd.md](ci-cd.md)). Windows unit tests exercise cache-only DNS cancellation, simulated delayed native callbacks, and NRPT registry reconciliation inside a disposable per-user registry subtree with a mock policy-reload counter so the development machine's live DNS settings remain untouched.
- **Android NDK static check**: When modifying Android-reachable packages (`internal/androidvpn`, `internal/etffi`, `internal/tsengine`, `internal/phonehost`, `internal/netmux`, or `internal/daemon`), also run `go vet` against the Android NDK toolchain:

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
- Test fixtures that launch a `supervisor.Worker` must cancel its context and wait on `<-Worker.Done()` before closing temporary servers or loggers, and clean up owned temporary directories on failure paths as well.

## Gated live integration tests

Unit tests run offline in under a minute without external binaries or root access. Real-engine and namespace integration suites are opt-in via environment variables:

| Environment Variable(s) | Package / Test | Exercises |
|---|---|---|
| `EASYTIER_CLI` + `EASYTIER_RPC` | `internal/coreadapter` (`TestLiveCore`) | Real `easytier-cli` queries (`node`, `peer`, `-v peer`, `route`) against a live isolated core |
| `EASYTIER_REQUIRE_RPC=1` + `EASYTIER_CLI` + `EASYTIER_RPC` | `internal/coreadapter` (`TestLiveCore`) | Enforces the pinned loopback RPC observer protocol, cross-checks CLI responses, and reuses one connection across 22 observation rounds |
| `EASYTIER_TEST_MANAGED_DIR` + `EASYTIER_RPC` | `internal/supervisor` (`TestLiveObserverWithoutCLI`) | Runs against an isolated `cores/v2.7.2` installation with a connected peer, disabling the CLI fallback in memory across two sets of ten RPC observations |
| `TAILSCALE_LOCALAPI` | `internal/tailscaleadapter` (`TestLiveLocalAPI`) | Real `/localapi/v0/` status, preference enforcement, and DNS queries against a disposable `tailscaled` socket |
| `MYGO_TEST_TAILSCALED` | `internal/supervisor` (`TestLiveTailscaleEngine`) | Full Tailscale worker startup on a private userspace socket, signed-out health verdict, duplicate-instance rejection, and teardown |
| `TAILSCALE_PKGS_LIVE=1` | `internal/cores` (`TestLiveTailscaleInstall`) | Official `pkgs.tailscale.com` download, SHA-256 + distribution signature verification, and archive/MSI extraction |
| `MYGO_TEST_CORE_DIR` | `internal/daemon` (`TestLiveOperator`) | End-to-end client-to-helper authorization, profile lifecycle, mode switches, and privilege denials against real EasyTier binaries |
| `ET_TEST_WINTUN_DLL=1` | `internal/netmux` (`TestSingWintunModule`) | Windows only: verifies loading a sibling architecture-matched `wintun.dll` without creating an adapter (Windows CI smoke tests additionally switch a live helper across `native → sing-tun → native`) |
| `ET_TEST_PRIVATE_NETNS=1` | `internal/exitroute`, `internal/dnsmanager`, `internal/netmux` | Isolated Linux network-namespace route recovery, `etmdns` ownership, and live Fusion TUN traffic (`TestPrivateFusionAdapters`, requiring `/dev/net/tun`, `unshare`, and `ip`; add `-tags with_gvisor` to include `Mixed`) |

Example namespace & standby verification run on Linux:

```sh
ET_TEST_PRIVATE_NETNS=1 go test -race -count=2 -run '^Test(RouteRecovery|PrivateNetlinkRecovery|LinuxDNSOwnership|DNSCleanupRecovery|SettledLinkPolicy|StandbyDNSPrivacy|StandbyDNSTimeout)$' ./internal/exitroute ./internal/dnsmanager ./internal/phonehost ./internal/netmux
```

## Testing principles

- Write table-driven tests that verify observable contracts, security boundaries, state machines, and edge-case parsing.
- Every bug fix includes a regression test reproducing the failure mode.
- Check idle logging and timer activity separately for `easytier-mygo-svc` and supervised upstream processes so quiet sessions do not churn disk or CPU.
- Do not write brittle tests asserting exact UI prose strings or unexported implementation details (`go tool mygo i18n check` validates localization catalogs).
