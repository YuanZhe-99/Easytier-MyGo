# 持续集成与发布（CI/CD）

GitHub Actions 工作流位于 `.github/workflows/`，在 `github` 远端仓库上运行。

## 工作流一览

| 工作流文件 | 触发条件 | 执行内容 |
|---|---|---|
| `ci.yml` | 推送 `main`、Pull Request、手动触发 | 检查代码格式、`go vet`、单元测试（含 `CGO_ENABLED=0`）、`mygo vet`、多语言词条目录、`checkdocs` 文档镜像与上游版本锁定；在 Linux、macOS 和 Windows（x64 与 ARM64）上执行编译与测试，并运行 `scripts/smoke.sh user` 与 `helper` 完成用户态守护进程及系统特权助手安装/卸载冒烟验证。 |
| `release.yml` | 推送标签 `v*`、手动触发 | 构建、签名、校验并发布全平台桌面安装包（Windows x64/ARM64 NSIS 安装程序与便携版 `.zip`、macOS Apple silicon 与 Intel `.dmg`、Linux x64/ARM64 `.deb` 与 `.tar.gz`）、签名 Android ARM64 `.apk`、在线自动更新清单与增量包以及 `SHA256SUMS.txt`。 |
| `tailscale-macos.yml` | 每日定时、修改 Tailscale 版本或构建器、手动触发 | 从官方标签源码为 `darwin/arm64` 与 `darwin/amd64` 编译固定版本和最新稳定版 Tailscale（`tools/tsbuild`），使用 Apple Development 证书与 Ed25519 发布密钥双重签名后发布至 `tailscale-v<version>` Release（[tailscale-upstream.md](tailscale-upstream.md#macos)）。 |
| `upstream.yml` | 每周定时、手动触发 | 运行 `go run ./tools/deps check -strict`，当 MyGo、EasyTier 或 Tailscale 发布新稳定版时自动开启提醒 Issue。 |
| `dependabot.yml` | 每周定时 | 自动提交 GitHub Actions 与 Go 模块依赖安全更新。 |

## 发布流水线与签名密钥

macOS CI 使用系统自带的 `/bin/bash scripts/test-build.sh` 检查发布构建参数，测试期间不会下载文件或签名。只有 Linux 和 macOS 服务程序使用 `-tags with_gvisor`。Windows x64 和 ARM64 的助手冒烟测试在同一服务进程内从默认后端切换到 sing-tun，再切回默认后端，每一步均检查实际网卡地址。在 `main` 手动运行 `release.yml` 会生成预览，不使用正式签名密钥。仅在标签上运行时才会自动发布。

`release.yml` 会严格核对推送的 `vX.Y.Z` Git 标签与 `internal/version.Version` 一致（`mygo.json` 版本号由单元测试强制对齐），确保 Windows 两个架构均生成独立安装向导及不含安装器的纯净便携版 `.zip`，基于 `third_party/easytier.json`（若设置 `android_bundled` 则取该字段，否则取 `bundled`）编译并缓存 Android `libeasytier_ffi.so`，并通过 GitHub Secrets 完成全部产物签名（所有私钥仅保存在 GitHub Secrets 与维护者离线备份中，严禁进入仓库）：

- **特权助手构建包签名**：`EASYTIER_MYGO_SIGNING_KEY`（由 `go run ./tools/sign keygen` 生成，可选配后量子种子 `EASYTIER_MYGO_SIGNING_PQ_KEY`）为 `bundle.json` 生成 `bundle.sig`，供已安装的特权助手通过内置公钥 `internal/bundlesig/release.pub` 校验自更新。
- **桌面应用在线自更新签名**：`MYGO_UPDATER_PRIVATE_KEY`（由 `go tool mygo keygen` 生成，对应公钥位于 `mygo.json` → `updates.publicKey`）对各平台更新归档、历史版本差分包与 `update-<target>.json` 清单进行签名。
- **macOS 应用与镜像签名**：`EASYTIER_MYGO_MACOS_CERT_P12` 与 `EASYTIER_MYGO_MACOS_CERT_PASSWORD` 在临时钥匙串中导入 Apple Development 证书并注入 `MYGO_SIGN`，打包后依次通过 `hdiutil verify` 与 `codesign --verify --deep --strict` 严格校验。
- **Android APK 正式签名**：`EASYTIER_MYGO_ANDROID_KEYSTORE`（Base64）、`EASYTIER_MYGO_ANDROID_KEYSTORE_PASSWORD`、`EASYTIER_MYGO_ANDROID_KEY_ALIAS` 与 `EASYTIER_MYGO_ANDROID_KEY_PASSWORD` 完成正式版 APK 签名并通过 `apksigner` 校验（切勿重新生成 Android 签名密钥库，否则已安装客户端将无法覆盖升级）。

## 上游版本同步流程

每次开始开发变更前均先运行 `go run ./tools/deps check`。当 MyGo、EasyTier 或 Tailscale 有新版本时，在单独的一次提交中统一完成升级与验证：

1. **更新锁定清单**：执行 `go run ./tools/deps update`（将 MyGo 更新至最新标签，将 EasyTier `bundled` 更新至最新稳定版或指定 `-easytier <tag>`，并将 `third_party/tailscale.json` 中的 Tailscale `pinned` 更新至最新稳定版或指定 `-tailscale <version>`）。
2. **MyGo UI 迁移审查**：若 MyGo 版本升级，运行 `go tool mygo migrate-ui .`（随后加 `-write`），人工逐处复查响应式信号绑定与列表身份键。
3. **EasyTier 实测验证**：运行 `go run ./tools/deps fetch`；若 EasyTier 版本变更则从真实内核重新录制 `internal/coreadapter/testdata` 夹具，运行 `TestLiveCore`（`EASYTIER_CLI`、`EASYTIER_RPC`）及完整本地门禁，全部通过后才将新标签加入 `third_party/easytier.json` 的 `tested` 列表。
4. **Tailscale 契约审查与实测**：同步升级 Android 所用的 `go.mod` `tailscale.com` 依赖（`GOWORK=off go get tailscale.com@vX.Y.Z && go mod tidy`），对照审阅 [LocalAPI v0 契约](tailscale-upstream.md#localapi-契约)（端点、首选项、IPN 总线、启动标志与分发根密钥），从一次性实例重新录制 `internal/tailscaleadapter/testdata` 未登录夹具，运行 `TestLiveLocalAPI`、`TestLiveTailscaleEngine` 与 `TestLiveTailscaleInstall`，确认通过后更新 `tailscaleadapter.ReferenceVersion`（仅在 `/localapi/v0/` 实际路径改变时才调整 `LocalAPIVersion`）。
5. **文档同步**：同步更新 [README.md](README.md)（及 `doc/en-us/README.md`）中的锁定版本表，运行 `go run ./tools/checkdocs` 确认双语结构一致，并在发版时将核查版本与日期记入 [version-history.md](version-history.md)。

## 持续集成与发布验证

`CI` 检查拉取请求、推送到 `main` 的提交和手动运行。`Result` 按变更分类检查各任务的结果。普通文档改动可跳过平台任务。基准不明、修改版本历史或手动检查时运行完整矩阵。`GOWORK=off` 隔离当前模块。CI 执行 `python3 -B -m unittest discover -s .github/scripts`，并使用经过摘要校验的 actionlint 检查工作流语法。

手动运行 `Release` 可预览发布结果，无需正式签名密钥，也不会公开版本。修改交付脚本的拉取请求同样会生成预览。仅推送附注标签 `vX.Y.Z` 才能发布。先推送提交，等待 `main` 的完整 CI 通过，再推送标签。预检核对同一提交、版本号和两种语言的版本历史。发布时检查远端草稿和公开后的文件，不覆盖有冲突的草稿或已公开版本。可在 `release-preview` 产物中查看双语页面。

`.github/distribution.json` 定义平台目标和手动下载文件名。分发阶段仅调整独立安装程序、磁盘映像与便携 ZIP 的公开名称。历史版本仍沿用原名。应用继续读取原有的 `update-<os>-<arch>.json` 清单。每个签名更新包均须通过目标、地址、字节数和签名检查。发布页包含平台下载表、签名状态、校验清单及对应标签的源码链接。

Linux 检查与各平台冒烟测试并行运行。每个冒烟任务只准备一次经过验证的命令文件。每日 Tailscale 工作流先在 Linux 筛选缺失版本，确有需要时才启动 Mac，独立标签不占用 Latest。

### 运行器选择

默认使用 GitHub 托管运行器。`MYGO_MACOS_ARM64_RUNNER`、`MYGO_MACOS_X64_RUNNER` 和 `MYGO_LINUX_ARM64_RUNNER` 可为已有目标选择 `github` 或 `self-hosted`。有签名需求时，`MYGO_MACOS_RELEASE_RUNNER` 单独选择发布用 Mac。自建机清单查询需要只读的 `MYGO_RUNNER_READ_TOKEN`。派发前若找不到符合条件的空闲主机，默认的 `MYGO_RUNNER_FALLBACK=github` 会选择同平台托管机。设为 `stop` 则停止。任务派发后由 GitHub 排队，主机中途离线时需要取消并重跑。

自建机应使用隔离的一次性环境，仅对受信任的工作流开放。在系统、架构及 `self-hosted` 标签外，测试机使用 `mygo-native`，签名机使用 `mygo-release`，独立的 Linux ARM64 实验任务使用 `mygo-apple-lab`。仅靠标签无法限制访问。注册前需配置访问控制，来自外部的拉取请求继续使用托管环境。

在 `main` 手动运行 **macOS under Linux** 时，选择 `hosted-arm64` 或 `hosted-x64` 即可在 GitHub 托管机器上检查一次，无需开启常驻实验。工作流使用 `CGO_ENABLED=0` 交叉编译 Darwin ARM64 / x86_64，链接 `./cmd/easytier-mygo`，再用固定版本的 [owngoal 验证器](https://github.com/owngoal-dev/xcodebuild-linux-action-arm64/tree/v1.3.0/actions/verify) 核对 Mach-O 架构。编译用时见任务摘要，环境准备和验证用时见对应步骤。该路径不使用 Apple SDK、客体系统或签名密钥，也不上传发布文件。

`configured` 遵循 `MYGO_MACOS_UNDER_LINUX`。默认 `off` 关闭这条路径，`manual` 允许手动运行，`shadow` 还会随 `main` 推送并行运行。只有另行授权的独立一次性 Linux ARM64 运行器设置 `MYGO_APPLE_LAB_APPROVED=true` 后才可启动客体。默认的 `adapter` 驱动向 `/opt/mygo-lab/bin/macos-under-linux` 传入 `--source`、`--output` 和 `--commit`。使用 `MYGO_APPLE_LAB_DRIVER=idroid` 时，将 v1.3.0 启动脚本置于 `/opt/mygo-lab/bin/run-xcodebuild-linux.sh`，并预置隔离的 `/opt/mygo-lab/guest/root` 和配套的 `/opt/mygo-lab/guest/build-ikernel/ikernel`。脚本校验启动文件摘要，独占客体，并要求 `TestOlder` 实际通过。部署前须核实适用的 Apple 授权，任务结束后销毁运行器。原生 macOS 检查和发布签名保持独立。
