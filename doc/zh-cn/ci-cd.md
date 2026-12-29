# 持续集成与发布（CI/CD）

GitHub Actions 工作流定义在 `.github/workflows/`，配套编排脚本与单元测试位于 `.github/scripts/`，在 `github` 远端仓库上运行。

## 工作流一览

| 工作流文件 | 触发条件 | 核心职责 |
|---|---|---|
| `ci.yml` | 推送 `main`、Pull Request、手动触发 | 识别变更范围，执行 Linux 静态/单元/竞态门禁（`gofmt`、`go vet`、`go test`、`CGO_ENABLED=0 go test`、`mygo vet`、`mygo i18n check`、`checkdocs`、`deps check`、`.github/scripts` Python 单元测试与 `actionlint`），并在 Linux、macOS 与 Windows（`amd64` 与 `arm64`）上并行执行原生编译、测试及 `scripts/smoke.sh user` + `helper` 冒烟验证。 |
| `release.yml` | 推送附注标签 `v*`、交付脚本 PR（预览）、手动触发 | 执行发版预检，构建并签名全平台桌面安装包（Windows `amd64`/`arm64`、macOS `arm64`/`amd64`、Linux `amd64`/`arm64`）与 Android `arm64` `.apk`，按 `.github/distribution.json` 整理公开下载文件名，校验签名自动更新流，生成双语预览或正式发布 GitHub Release。 |
| `macos-under-linux.yml` | 推送 `main`（配置 `shadow` 时）、手动触发 | 在 Linux 上使用最新稳定版 `owngoal` 验证器对 `CGO_ENABLED=0` Darwin（`arm64` 与 `amd64`）交叉编译产物执行无 Apple SDK 的 Mach-O 架构校验，并支持在显式授权的一次性隔离 Linux ARM64 客体环境中运行基础冒烟测试。 |
| `tailscale-macos.yml` | 每日定时、修改 Tailscale 锁定或构建器、手动触发 | 先在 Linux 筛选尚未构建的版本，确有缺失时再在 macOS 上从官方标签源码为 `darwin/arm64` 与 `darwin/amd64` 编译固定版本与最新稳定版 Tailscale（`tools/tsbuild`），经 Apple Development 与 Ed25519 双重签名后发布至 `tailscale-v<version>` Release（[tailscale-upstream.md](tailscale-upstream.md#macos)）。 |
| `upstream.yml` | 每周定时、手动触发 | 运行 `go run ./tools/deps check -strict`，当 MyGo、EasyTier 或 Tailscale 发布新稳定版时自动开启或更新提醒 Issue。 |
| `dependabot.yml` | 每周定时 | 自动提交 GitHub Actions 与 Go 模块依赖更新 Pull Request。 |

## 持续集成门禁（`ci.yml`）

所有 Go 构建与测试步骤均固定设置 `GOWORK=off` 以隔离当前模块环境。

1. **变更分类（`Changes`）**：对比基线修订判断改动范围。纯文档修改仍会完整运行 `Checks (Linux)`（含 `checkdocs`、工作流脚本测试与 `actionlint`），但可跳过耗时的多系统编译与冒烟矩阵；基线未知、修改了 `version-history.md` 或 `.github/` 以及手动触发时一律运行完整跨平台矩阵。
2. **Linux 静态、单元与竞态检查（`Checks (Linux)`）**：
   - 运行 `python3 -B -m unittest discover -s .github/scripts`，并使用固定 SHA-256 摘要的 `actionlint` 校验全部工作流语法。
   - 依次执行 `gofmt -l`、`go vet ./...`、单元测试（`go test ./...` 与 `CGO_ENABLED=0 go test ./...`）、关键并发包竞态检测（对 `internal/supervisor`、`internal/appbridge`、`internal/netmux`、`internal/daemon` 与 `internal/dnsmanager` 运行 `go test -race`）、`go tool mygo vet .`、`go tool mygo i18n check`、`go run ./tools/checkdocs` 以及 `go run ./tools/deps check`。
3. **跨平台并行构建与冒烟测试（`Build and test` 与 `Smoke`）**：
   - 在 Linux、macOS 与 Windows（`amd64` 与 `arm64`）上并行运行。仅 Linux 和 macOS 服务程序启用 `-tags with_gvisor`（提供 `sing-tun` 的 `Mixed` 协议栈）；macOS 任务还会运行 `/bin/bash scripts/test-build.sh`，在不联网下载和签名的前提下检验系统自带 Bash 对 `scripts/build.sh` 发布参数的处理。
   - 每个 `Smoke` 任务一次性编译经过校验的守护进程与 CLI 二进制，依次执行 `scripts/smoke.sh user` 与特权助手 `scripts/smoke.sh helper`（安装、状态查询、连接与卸载）；Windows `amd64` 与 `arm64` 助手冒烟测试还会在同一服务进程内实测 `native → sing-tun → native` 在线后端切换并逐轮核对实际网卡前缀。
4. **门禁汇总（`Result`）**：按 `Changes` 分类核对所有必选平台任务均已通过后才放行。

## 发布流水线、分发命名与签名密钥

### 先提交过 CI、再推附注标签与预览机制

- **无副作用发布预览**：在 `main` 分支手动运行 `release.yml`，或提交修改了 `.github/workflows/release.yml`、`.github/distribution.json`、`.github/scripts/` 的 Pull Request 时，流水线会在不使用正式签名密钥、不创建公开 Release 的前提下完整演练产物归集、清单生成与双语发布说明渲染，并上传 `release-preview` 产物供审阅。
- **经 CI 认证的附注标签发布（`Preflight` → `Publish and audit`）**：只有推送**附注标签（annotated tag）** `vX.Y.Z` 才会执行正式签名发布。标准发版顺序是先将发版提交推送到 `main`，等待 `main` 上的完整矩阵 `CI` 通过后，再对该提交推送附注标签：
  - `Preflight` 严格核验该标签为附注标签、版本号与 `internal/version.Version` 一致（`mygo.json` 一致性由单元测试保障）、`doc/en-us/version-history.md` 与 `doc/zh-cn/version-history.md` 均包含对应版本章节，且标签指向的提交已通过完整 `main` CI 认证。
  - `Publish and audit` 在上传前先检查远端草稿与已公开 Release，绝不覆盖存在冲突的草稿或任何已公开版本，并在发布后逐项审计所有公开资产的字节数、SHA-256 校验和与自动更新签名。

### 公开下载文件整理与签名自动更新流

`.github/distribution.json` 统一定义了发布平台矩阵以及从 `mygo build` 原始构建产物（`build/<goos>-<goarch>/`）到用户手动下载文件名的映射（`.github/scripts/packages.py`）：

- **公开手动下载资产**：整理为规范命名的 `easytier-mygo-<version>-windows-<arch>-setup.exe`、`easytier-mygo-<version>-windows-<arch>-portable.zip`（自动剔除并校验便携包内不含安装程序）、`easytier-mygo-<version>-darwin-<arch>-installer.dmg`、`easytier-mygo_<version>_<arch>.deb`、`easytier-mygo-<version>-linux-<arch>.tar.gz`、`install.sh`、`easytier-mygo-<version>-android-arm64.apk`（按 `third_party/easytier.json` 的 `android_bundled` 或 `bundled` 编译并缓存 `libeasytier_ffi.so`）以及 `SHA256SUMS.txt`。历史已发布版本保留原有资产文件名不变。
- **签名应用内自动更新流**：桌面端在线更新产物继续保持稳定的协议文件名——`update-<os>-<arch>.json`、`easytier-mygo-<version>-<os>-<arch>.tar.gz` 与增量差分包 `easytier-mygo-<old>-to-<version>-<os>-<arch>.delta`。分发脚本会逐个校验更新清单中的目标平台、HTTPS 下载链接、精确字节大小，并用 `mygo.json` → `updates.publicKey` 验证双重 Ed25519 签名（`mygo-update-file-2`）。

### 签名密钥配置

所有签名私钥仅保存在 GitHub Secrets 与维护者离线备份中，严禁进入代码仓库：

- **特权助手构建包签名**：`EASYTIER_MYGO_SIGNING_KEY`（由 `go run ./tools/sign keygen` 生成，可选配后量子 ML-DSA-65 种子 `EASYTIER_MYGO_SIGNING_PQ_KEY`）为 `bundle.json` 生成 `bundle.sig`，供已安装特权助手对照内置公钥 `internal/bundlesig/release.pub` 校验自更新。
- **桌面应用在线自更新签名**：`MYGO_UPDATER_PRIVATE_KEY`（由 `go tool mygo keygen` 生成，公钥位于 `mygo.json` → `updates.publicKey`）对各平台更新归档、增量差分包与 `update-<os>-<arch>.json` 清单进行签名。
- **macOS 应用与镜像签名**：`EASYTIER_MYGO_MACOS_CERT_P12` 与 `EASYTIER_MYGO_MACOS_CERT_PASSWORD` 在临时钥匙串中导入 Apple Development 证书并注入 `MYGO_SIGN`，打包后依次通过 `hdiutil verify` 与 `codesign --verify --deep --strict` 校验。
- **Android APK 正式签名**：`EASYTIER_MYGO_ANDROID_KEYSTORE`（Base64）、`EASYTIER_MYGO_ANDROID_KEYSTORE_PASSWORD`、`EASYTIER_MYGO_ANDROID_KEY_ALIAS` 与 `EASYTIER_MYGO_ANDROID_KEY_PASSWORD` 完成正式版 APK 签名并通过 `apksigner` 校验（切勿重新生成 Android 签名密钥库，否则已安装客户端将无法覆盖升级）。

## 原生 macOS 运行器与 Linux 宿主 Darwin 辅助验证

EasyTier MyGo 将权威的原生 macOS 构建签名与轻量、免 Apple SDK 的 Linux 宿主 Darwin 交叉验证清晰分离：

- **原生 macOS 运行器承担的工作（`ci.yml`、`release.yml`、`tailscale-macos.yml`）**：完整的 Xcode / Apple SDK 与 AppKit CGO 编译、macOS 原生单元测试与 LaunchDaemon 特权助手冒烟测试、Apple Development 代码签名（`codesign` 强化运行时）、`.app` 与 `.dmg` 正式打包，以及 `tailscale-v<version>` 独立内核构建（`tailscale-macos.yml` 先在 Linux 上筛选缺失版本，确有新版本需要编译时才启动 macOS 运行器，且独立标签绝不占用 GitHub `Latest` 标记）。
- **Linux 宿主 Darwin 验证承担的工作与边界（`macos-under-linux.yml`）**：
  - **免 SDK 的 `CGO_ENABLED=0` Darwin 编译与 Mach-O 核验**：在 Linux 上以 `CGO_ENABLED=0` 为 `darwin/arm64` 与 `darwin/amd64` 交叉编译链接 `./cmd/easytier-mygo`，并通过 [`owngoal-dev/xcodebuild-linux-action-arm64`](https://github.com/owngoal-dev/xcodebuild-linux-action-arm64/releases) 核验生成的 Mach-O 文件头与目标架构。即使未启用常驻实验开关，也可随时在 `main` 上手动触发 `hosted-arm64` 或 `hosted-x64`，在 GitHub 托管 Linux 运行器上完成单次核验。
  - **自动跟踪最新稳定版验证器**：每次运行自动查询上游发布列表并选取已发布的最高 `vX.Y.Z` 正式版标签（涵盖新主版本，自动排除草稿、预发布/预览版与工具链归档），同时将本次解析到的标签与提交哈希记录在任务摘要中。由于该路径不含 Apple SDK 与 CGO 框架，涉及 AppKit/CGO 的代码、Apple 代码签名以及正式发布产物上传始终由原生 macOS 运行器独立完成。
  - **可选的隔离一次性 Linux ARM64 客体测试（`configured` 路径）**：受仓库变量 `MYGO_MACOS_UNDER_LINUX` 控制（默认 `off` 关闭；`manual` 允许手动运行；`shadow` 随 `main` 推送并行运行）。仅当另行授权的独立一次性自建 Linux ARM64 运行器（`mygo-apple-lab`）显式设置了 `MYGO_APPLE_LAB_APPROVED=true` 时才允许启动客体测试：默认 `adapter` 驱动调用 `/opt/mygo-lab/bin/macos-under-linux`（传入 `--source`、`--output` 与 `--commit`）；`MYGO_APPLE_LAB_DRIVER=idroid` 则使用预置的隔离客体 `/opt/mygo-lab/guest/root` 与配套 `/opt/mygo-lab/guest/build-ikernel/ikernel`。探针按同一份检出源码记录的摘要核验启动器完整性，获取客体排他锁，并要求 `./internal/version` 中的 `TestOlder` 实际运行通过。运维方在部署前须自行核实适用的 Apple 授权合规要求，并在单次任务结束后销毁该运行器。

## 运行器选择策略

所有工作流默认使用 GitHub 托管运行器。仓库变量 `MYGO_MACOS_ARM64_RUNNER`、`MYGO_MACOS_X64_RUNNER` 与 `MYGO_LINUX_ARM64_RUNNER` 可为对应平台选择 `github` 或 `self-hosted`，`MYGO_MACOS_RELEASE_RUNNER` 则用于为 `release.yml` 单独指定签名用 Mac。

- **派发前空闲检测与自动回退**：配置只读令牌 `MYGO_RUNNER_READ_TOKEN` 后，派发前检查脚本会查询在线自建运行器清单。当 `MYGO_RUNNER_FALLBACK=github`（默认值）且无空闲合规自建机时，任务自动回退至同平台 GitHub 托管运行器；设为 `stop` 则直接报错终止。任务一旦派发即进入对应运行器队列（若主机在排队期间离线，取消并重跑即可）。
- **单职责一次性自建运行器**：自建运行器应采用隔离的一次性环境且仅向受信任工作流开放（外部 Pull Request 始终保留在 GitHub 托管运行器上运行，注册运行器前须先配置仓库/组织级访问控制，不能仅凭标签做安全隔离）。除系统、架构与 `self-hosted` 标签外，每台工作机仅承担单一角色标签：常规测试使用 `mygo-native`，正式发布签名使用 `mygo-release`，隔离的 Linux ARM64 客体任务使用 `mygo-apple-lab`。

## 上游版本同步流程

每次开始开发变更前均先运行 `go run ./tools/deps check`。当 MyGo、EasyTier 或 Tailscale 发布新稳定版时，在单独的一次提交中统一完成升级与验证：

1. **更新锁定清单**：执行 `go run ./tools/deps update`（将 MyGo 更新至最新标签，将 EasyTier `bundled` 更新至最新稳定版或指定 `-easytier <tag>`，并将 `third_party/tailscale.json` 中的 Tailscale `pinned` 更新至最新稳定版或指定 `-tailscale <version>`）。
2. **MyGo UI 迁移审查**：若 MyGo 版本升级，运行 `go tool mygo migrate-ui .`（随后加 `-write`），人工逐处复查响应式信号绑定与 `ui.For` 列表稳定身份键。
3. **EasyTier 实测验证**：运行 `go run ./tools/deps fetch`；若 EasyTier 版本变更则从真实内核重新录制 `internal/coreadapter/testdata` 夹具，运行 `TestLiveCore`（`EASYTIER_CLI`、`EASYTIER_RPC`）及完整本地门禁，全部通过后才将新标签加入 `third_party/easytier.json` 的 `tested` 列表。
4. **Tailscale 契约审查与实测**：同步升级 Android 所用的 `go.mod` `tailscale.com` 依赖（`GOWORK=off go get tailscale.com@vX.Y.Z && go mod tidy`），对照审阅 [LocalAPI v0 契约](tailscale-upstream.md#localapi-契约)（端点、首选项、IPN 总线、启动标志与分发根密钥），从一次性实例重新录制 `internal/tailscaleadapter/testdata` 未登录夹具，运行 `TestLiveLocalAPI`、`TestLiveTailscaleEngine` 与 `TestLiveTailscaleInstall`，确认通过后更新 `tailscaleadapter.ReferenceVersion`（仅在 `/localapi/v0/` 实际路径改变时才调整 `LocalAPIVersion`）。
5. **文档同步**：同步更新 [README.md](README.md) 与 `doc/en-us/README.md` 中的锁定版本表，运行 `go run ./tools/checkdocs` 确认双语结构一致，并在发版时将核查版本与日期记入 [version-history.md](version-history.md)。
