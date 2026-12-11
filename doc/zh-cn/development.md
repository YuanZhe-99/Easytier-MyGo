# 开发

## 要求

- Go 1.27.5（`go.mod`）；MyGo 是 Go 工具依赖（`go tool mygo …`）。
- 运行 GUI 需要 Linux 桌面；托盘需要 `libayatana-appindicator3-1`。macOS 主机同样可以构建和运行本应用；
  在 macOS 上用 Homebrew 安装 Go（`brew install go`）。
- 在 Linux 和 Windows 上用 `upx` 解压内置的 EasyTier 二进制（见
  [easytier-upstream.md](easytier-upstream.md)）；macOS 的发布二进制没有压缩。

## 命令

```bash
go run ./tools/deps check          # pinned vs latest MyGo and EasyTier
go run ./tools/deps fetch          # bundled core into resources/<goos>-<goarch>/bin
gofmt -l cmd internal tools third_party
go vet ./...
go test ./...
CGO_ENABLED=0 go test ./...
go tool mygo vet .
go run ./tools/checkdocs           # doc/en-us and doc/zh-cn mirror each other
```

Android 应用的构建及其 EasyTier 库见 [android.md](android.md)（构建）。需要 Android SDK、NDK 和
JDK 17；仅限 Android 的包用 NDK 的编译器做 vet
（`GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK>/aarch64-linux-android29-clang`）。模拟器在任何
VPN 下的怪异行为见 [platform-notes.md](platform-notes.md)。

## 开发循环

让 daemon 使用私有 socket、状态目录和显式端口运行，再让 GUI 指向它：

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

开发用网络配置需要显式且未占用的监听端口（`listeners = ["tcp://0.0.0.0:21110"]`），除非在测试特权路径，否则要设 `[flags] no_tun = true`。第二个本地内核必须拨本机网卡地址，而不是 `127.0.0.1`。Socket 路径要短：macOS 最多接受 103 字节（Linux 107），超长时 `Listen` 会拒绝。

## Live adapter 测试

只有设置了 `EASYTIER_CLI`（`easytier-cli` 路径）和 `EASYTIER_RPC`（隔离的开发内核的 portal）时，这个门控测试才会运行。内置 EasyTier 版本变化时，要从真实内核重新采集 `internal/coreadapter/testdata`。

## 测试原则

测试保护产品契约和容易出错的逻辑，优先使用表驱动；每个修复的 bug 都要有回归测试。不为文案、内部状态细节或收集证据写测试。`go test ./...` 保持在一分钟以内。
