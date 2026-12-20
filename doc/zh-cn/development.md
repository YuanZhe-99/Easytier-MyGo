# 开发

## 要求

- Go 1.27.5（`go.mod`）；MyGo 是 Go 工具依赖（`go tool mygo …`）。
- 运行 GUI 需要 Linux 桌面；托盘需要 `libayatana-appindicator3-1`。macOS 主机同样可以构建和运行本应用；
  在 macOS 上用 Homebrew 安装 Go（`brew install go`）。
- 在 Linux 和 Windows 上用 `upx` 解压内置的 EasyTier 二进制（见
  [easytier-upstream.md](easytier-upstream.md)）；macOS 的发布二进制没有压缩。

## 命令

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

Android 应用的构建及其 EasyTier 库见 [android.md](android.md)（构建）。需要 Android SDK、NDK 和
JDK 17；仅限 Android 的包用 NDK 的编译器做 vet
（`GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK>/aarch64-linux-android29-clang`）。模拟器在任何
VPN 下的怪异行为见 [platform-notes.md](platform-notes.md)。

Android 相关变更使用 NDK 运行 vet 时应覆盖 `internal/daemon`。`mode_shared_test.go` 保留 Android 可用的模式校验和底层路径保留用例。`mode_test.go` 中的桌面融合用例依赖桌面 TUN 和出口路由管理器。启动 supervisor 工作线程的测试夹具应在关闭服务或日志前取消工作线程并等待 `Worker.Done()`。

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

Linux 上的 `TestLiveTailscaleEngine` 使用 `MYGO_TEST_TAILSCALED` 指向已校验的可执行文件。测试使用私有用户态套接字启动，验证未登录状态和拒绝第二实例，随后退出并清理临时状态。

运行 `TestLiveLocalAPI` 时，将 `TAILSCALE_LOCALAPI` 指向一次性 `tailscaled` 套接字。该测试会更改 DNS 和更新偏好。在 Windows ARM64 上，将 `MYGO_TEST_CORE_DIR` 指向同一官方版本的 EasyTier 内核与 CLI 所在目录，以普通用户运行 `TestLiveOperator`。测试使用独立的助手进程，不注册服务。同一操作员请求关闭助手或调用 Android 专用接口时必须被拒绝，随后应能继续管理测试网络。

复测[双引擎实验](platform-notes.md)时，使用两个一次性网络命名空间，以 veth 互连，不设默认路由。在一端运行非特权用户 daemon、记录查询次数的 UDP DNS 应答器以及配有私有 DERP/STUN 的上游 Tailscale `testcontrol` 服务。daemon 的测试控制地址使用回环地址，对端使用 veth 地址。另一端运行配套的 `no_tun` EasyTier 对端和用户态 Tailscale 对端，让两个 HTTP 服务分别返回不同正文。全程持续读取 `session.attach` 推送。断开对端链路前和恢复后，通过融合代理的 HTTP CONNECT 核对两路正文。对比工作进程 PID、Tailscale 节点 ID、转发查询及 IPv4 路由表。

Linux 上的 `ET_TEST_PRIVATE_NETNS=1` 启用 `TestPrivateNetlinkRecovery` 和 `TestLinuxDNSOwnership`。需要 `unshare`、非特权用户和网络命名空间、`iproute2` 及 dummy 网卡支持。两项测试分别创建独立的网络命名空间，实际操作 Netlink，DNS 测试用替身模拟 `resolvectl`。待机 DNS 测试使用回环应答器并模拟唤醒超时。在应用仓库根目录运行以下命令。

```sh
ET_TEST_PRIVATE_NETNS=1 go test -race -count=2 -run '^Test(RouteRecovery|PrivateNetlinkRecovery|LinuxDNSOwnership|DNSCleanupRecovery|SettledLinkPolicy|StandbyDNSPrivacy|StandbyDNSTimeout)$' ./internal/exitroute ./internal/dnsmanager ./internal/phonehost ./internal/netmux
```

## 测试原则

测试保护产品契约和容易出错的逻辑，优先使用表驱动；每个修复的 bug 都要有回归测试。不为文案、内部状态细节或收集证据写测试。`go test ./...` 保持在一分钟以内。
