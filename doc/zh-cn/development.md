# 开发指南

EasyTier MyGo 支持在 **Windows**、**macOS** 与 **Linux** 主机上原生编译、运行与调试，并支持交叉编译 **Android（ARM64）** 安装包。

## 环境要求

- **Go 1.27.5+**（定义于 `go.mod`）。MyGo 作为 Go 工具依赖声明在模块中，直接通过 `go tool mygo …` 调用，无需全局单独安装 CLI。
- **`upx`**（配置在 `PATH` 中）：拉取 Windows 或 Linux 平台的内置 EasyTier 内核（`tools/deps fetch`）时用于预解压（macOS 官方发布包未经 UPX 压缩）。
- **各平台图形与打包依赖**：
  - **Windows**（x64 / ARM64）：常规 `CGO_ENABLED=0` 守护进程/命令行编译及 `mygo` 构建均无需 C 编译器；仅在打包独立 `-setup.exe` 安装向导时需安装 NSIS（`makensis`）。
  - **macOS**（Apple silicon / Intel）：Xcode Command Line Tools（`xcode-select --install`）。
  - **Linux**（x64 / ARM64）：图形桌面环境、GTK 3 开发头文件，以及系统托盘支持库 `libayatana-appindicator3-1`。
  - **Android**（ARM64）：JDK 17、Android SDK、Android NDK 以及预先编译好的 `libeasytier_ffi.so`（[android.md](android.md#构建说明)）。

## 本地验证命令

日常迭代修改时请复用编译与测试缓存，优先运行覆盖当前修改包的最小测试（例如 `go test -p 1 -run '^TestCoreLog' ./internal/supervisor`），仅在确需无缓存全量重跑时使用 `-count=1`。提交变更集前，请在仓库根目录设置 `GOWORK=off` 完整运行以下本地门禁：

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

- **多语言代码生成检查**：新增或修改 `locales/*.json` 词条后，运行 `go tool mygo generate .` 重新生成 `locales/catalog_gen.go`，并使用 `go tool mygo i18n check -generated` 同时核验多语言词条对齐与生成代码最新状态。
- **并发竞态检测与无副作用系统适配器测试**：Linux CI 对 `internal/supervisor`、`internal/appbridge`、`internal/netmux`、`internal/daemon` 与 `internal/dnsmanager` 运行 `go test -race` 竞态检测（[ci-cd.md](ci-cd.md)）。Windows 单元测试覆盖仅查缓存的 DNS 取消、模拟迟到原生回调，并在当前用户注册表下的临时子树中以计数器替代系统策略刷新来验证 NRPT 规则协调与回滚，绝不改动开发机自身的系统 DNS 设置。
- **Android NDK 静态检查**：当修改涉及 Android 构建链路的包（`internal/androidvpn`、`internal/etffi`、`internal/tsengine`、`internal/phonehost`、`internal/netmux` 或 `internal/daemon`）时，还需配合 Android NDK 编译器执行一次 `go vet`：

```bash
GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK>/toolchains/llvm/prebuilt/<host>/bin/aarch64-linux-android29-clang \
  go vet ./internal/daemon ./internal/phonehost ./internal/netmux ./internal/etffi ./internal/tsengine
```

## 本地隔离调试循环

如需在不触碰系统已安装特权助手和个人日常 VPN 配置的前提下调试守护进程，可将 `easytier-mygo-svc` 指向独立的临时套接字、状态目录与高位 RPC 端口基址：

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

调试注意事项：
- 在 `.dev/dev-network.toml` 中显式指定未占用的监听端口（如 `listeners = ["tcp://0.0.0.0:21110"]`），非测试特权网卡时加上 `[flags] no_tun = true`。
- 同一台主机上的两个 `easytier-core` 实例互连时，必须拨号本机网卡 IP（`tcp://<局域网IP>:<端口>`），不能拨 `127.0.0.1`（[easytier-upstream.md](easytier-upstream.md)）。
- 保持 Unix 域套接字路径短于 **103 字节**（macOS `sockaddr_un` 长度上限，Linux 为 107 字节）。
- 测试用例中凡启动了 `supervisor.Worker`，在关闭临时测试服务或日志器之前必须先取消上下文并等待 `<-Worker.Done()` 返回，且在错误分支中同样立即清理自建临时目录。

## 按需开启的实测集成测试

常规 `go test ./...` 纯离线运行、无需外部引擎二进制或管理员权限，耗时在 1 分钟以内。涉及真实引擎二进制或网络命名空间的实测集成套件通过环境变量按需启用：

| 环境变量 | 所在包 / 测试名 | 验证范围 |
|---|---|---|
| `EASYTIER_CLI` + `EASYTIER_RPC` | `internal/coreadapter`（`TestLiveCore`） | 调用真实 `easytier-cli` 对隔离内核执行 `node`、`peer`、`-v peer` 与 `route` 查询 |
| `EASYTIER_REQUIRE_RPC=1` + `EASYTIER_CLI` + `EASYTIER_RPC` | `internal/coreadapter`（`TestLiveCore`） | 强制启用回环 RPC 观测器协议，交叉核对 CLI 返回结果，并在单条连接上连续复用 22 轮观测 |
| `EASYTIER_TEST_MANAGED_DIR` + `EASYTIER_RPC` | `internal/supervisor`（`TestLiveObserverWithoutCLI`） | 基于已连接对端的隔离 `cores/v2.7.2` 安装目录启用受管观测器，在内存中禁用 CLI 回退并连续完成两组各 10 轮采集 |
| `TAILSCALE_LOCALAPI` | `internal/tailscaleadapter`（`TestLiveLocalAPI`） | 对一次性 `tailscaled` 套接字实测 `/localapi/v0/` 状态、首选项同步与 DNS 查询 |
| `MYGO_TEST_TAILSCALED` | `internal/supervisor` (`TestLiveTailscaleEngine`) | 验证私有用户态套接字启动、未登录健康判定、重复实例拒绝与干净退出清理 |
| `TAILSCALE_PKGS_LIVE=1` | `internal/cores`（`TestLiveTailscaleInstall`） | 实测 `pkgs.tailscale.com` 官方包下载、SHA-256 与分发签名校验以及压缩包/MSI 解包 |
| `MYGO_TEST_CORE_DIR` | `internal/daemon`（`TestLiveOperator`） | 端到端检验普通用户连接助手进程的操作者鉴权、网络增删改查、模式切换与越权拦截 |
| `ET_TEST_WINTUN_DLL=1` | `internal/netmux`（`TestSingWintunModule`） | 仅限 Windows：将测试程序置于已校验、架构匹配的 `wintun.dll` 同目录下，在不创建虚拟网卡的情况下验证模块加载（Windows CI 冒烟测试另在运行中助手内实测 `native → sing-tun → native` 切换） |
| `ET_TEST_PRIVATE_NETNS=1` | `internal/exitroute`、`internal/dnsmanager`、`internal/netmux` | 在隔离的 Linux 网络命名空间内验证路由恢复、`etmdns` 归属与真实融合 TUN 流量（`TestPrivateFusionAdapters` 需 `/dev/net/tun`、`unshare` 与 `ip`；加 `-tags with_gvisor` 覆盖 `Mixed` 协议栈） |

Linux 下的命名空间与按需待机专项回归命令示例：

```sh
ET_TEST_PRIVATE_NETNS=1 go test -race -count=2 -run '^Test(RouteRecovery|PrivateNetlinkRecovery|LinuxDNSOwnership|DNSCleanupRecovery|SettledLinkPolicy|StandbyDNSPrivacy|StandbyDNSTimeout)$' ./internal/exitroute ./internal/dnsmanager ./internal/phonehost ./internal/netmux
```

## 测试编写原则

- 优先采用表驱动测试，聚焦保护对外产品契约、安全边界、状态机流转以及易出错的边界解析逻辑。
- 每修复一个缺陷，必须补充能稳定复现该问题的回归测试。
- 分别检查 `easytier-mygo-svc` 服务本身与各受管上游引擎进程在空闲状态下的日志写入和定时器唤醒，避免静默待机期间无谓刷盘。
- 不为具体界面文案措辞或内部私有状态细节编写脆弱断言（多语言词条一致性统一由 `go tool mygo i18n check` 校验）。
