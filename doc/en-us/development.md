# Development

## Requirements

- Go 1.27.5 (`go.mod`); MyGo is a Go tool dependency (`go tool mygo …`).
- Linux desktop for the GUI; `libayatana-appindicator3-1` for the tray. macOS hosts build and run
  the app too; install Go there with Homebrew (`brew install go`).
- `upx` to unpack the bundled EasyTier binaries on Linux and Windows (see
  [easytier-upstream.md](easytier-upstream.md)); macOS release binaries are not packed.

## Commands

```bash
go run ./tools/deps check          # upstream pins and Tailscale interface reference
go run ./tools/deps fetch          # bundled core into resources/<goos>-<goarch>/bin
gofmt -l cmd internal tools third_party
go vet ./...
go test ./...
CGO_ENABLED=0 go test ./...
go tool mygo vet .
go tool mygo i18n check -generated
go run ./tools/checkdocs           # doc/en-us and doc/zh-cn mirror each other
```

The Android app's build and its EasyTier library are in [android.md](android.md) (Build). Android
SDK, NDK and JDK 17 are needed; Android-only packages are vetted with the NDK's compiler
(`GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK>/aarch64-linux-android29-clang`). The
emulator's quirks with any VPN are in [platform-notes.md](platform-notes.md).

For Android changes include `internal/daemon` in the NDK vet pass. `mode_shared_test.go`
keeps mode validation and underlay retention available on Android. Desktop Fusion tests in
`mode_test.go` use the desktop TUN and exit-route manager. A fixture that starts a supervisor
worker must cancel it and wait for `Worker.Done()` before closing its server or logger.

## Dev loop

Run the daemon against a private socket, state directory and explicit ports, then point the GUI at
it:

```bash
go build -o build/easytier-mygo-svc ./cmd/easytier-mygo-svc
go build -o build/easytier-mygo-ctl ./cmd/easytier-mygo-ctl
cp resources/linux-amd64/bin/easytier-* build/
build/easytier-mygo-svc run --host user --rpc-base 25888 \
  --socket "$PWD/.dev/session/ctl.sock" --state-dir "$PWD/.dev/session/state" &
C="build/easytier-mygo-ctl -socket $PWD/.dev/session/ctl.sock"
$C create "Dev" .dev/dev-network.toml
$C connect <ID>
$C watch <ID>      # networks run while a session is attached
```

The dev network config needs explicit, unused listener ports (`listeners = ["tcp://0.0.0.0:21110"]`)
and `[flags] no_tun = true` unless the privileged path is being tested. A second local core must
dial the machine's interface address, not `127.0.0.1`. Keep the socket path short: macOS accepts at
most 103 bytes (Linux 107), and `Listen` refuses a longer one.

## Live adapter test

The gated test runs only when `EASYTIER_CLI` (path to `easytier-cli`) and `EASYTIER_RPC` (an
isolated dev core's portal) are set. Re-capture `internal/coreadapter/testdata` from a real core
when the bundled EasyTier version moves.

`TestLiveTailscaleEngine` on Linux takes `MYGO_TEST_TAILSCALED` pointing to a verified
executable. It checks startup with a private userspace socket, the signed-out verdict and
duplicate instance rejection, then shuts down and removes the temporary state.

Point `TAILSCALE_LOCALAPI` at a disposable `tailscaled` socket for `TestLiveLocalAPI`. It
changes DNS and update preferences. On Windows ARM64, set `MYGO_TEST_CORE_DIR` to the
directory containing a matching official EasyTier core and CLI and run `TestLiveOperator`
as an ordinary user. This exercises a separate helper process without registering a service.
The same operator must be denied helper shutdown and Android-only requests before continuing
to manage the test network.

To repeat the [dual-engine experiment](platform-notes.md), use two disposable network namespaces
joined by a veth pair with no default route. Put the unprivileged user daemon, a counted UDP DNS
responder and an upstream Tailscale `testcontrol` server with private DERP/STUN in one namespace.
Use loopback for the daemon's test control URL and the veth address for the peer. In the other
namespace run a matching `no_tun` EasyTier peer and a userspace Tailscale peer, each with a
different HTTP response body. Keep reading every `session.attach` push for the entire test.
Check both response bodies through Fusion CONNECT before and after dropping and restoring the
peer link. Compare worker PIDs, the Tailscale node ID, forwarded queries and the IPv4 route table.

On Linux, `ET_TEST_PRIVATE_NETNS=1` enables `TestPrivateNetlinkRecovery` and
`TestLinuxDNSOwnership`. They need `unshare`, unprivileged user and network namespaces,
`iproute2` and dummy interface support. Each creates its own network namespace. Netlink
changes are real. The DNS test substitutes the `resolvectl` command. The standby DNS tests
use a loopback responder and a simulated wake timeout. Run from the app root.

```sh
ET_TEST_PRIVATE_NETNS=1 go test -race -count=2 -run '^Test(RouteRecovery|PrivateNetlinkRecovery|LinuxDNSOwnership|DNSCleanupRecovery|SettledLinkPolicy|StandbyDNSPrivacy|StandbyDNSTimeout)$' ./internal/exitroute ./internal/dnsmanager ./internal/phonehost ./internal/netmux
```

## Testing principles

Tests protect product contracts and error-prone logic, preferably table-driven; every fixed bug
gets a regression test. No tests for wording, internal state details or evidence collection.
`go test ./...` stays under a minute.
