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

macOS CI 使用系统自带的 `/bin/bash scripts/test-build.sh` 检查发布构建参数，测试期间不会下载文件或签名。只有 Linux 和 macOS 服务程序使用 `-tags with_gvisor`。Windows x64 和 ARM64 的助手冒烟测试在同一服务进程内从默认后端切换到 sing-tun，再切回默认后端，每一步均检查实际网卡地址。在 `main` 手动运行 `release.yml` 会生成可供核对的签名产物。仅在标签上运行时才会自动发布。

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
