# EasyTier MyGo 文档

EasyTier MyGo 是面向 **Windows、macOS、Linux 与 Android（Beta）** 的跨平台原生 [EasyTier](https://github.com/EasyTier/EasyTier)、EasyTier mini 与 [Tailscale](https://tailscale.com) 客户端，基于 Go 与 [MyGo](https://github.com/egoist/mygo) 构建。

`doc/en-us/`（[English Documentation](../en-us/README.md)）为英文源文档，`doc/zh-cn/` 为结构完整对应的简体中文镜像文档。

## 按读者分类阅读导航

### 用户与产品评估

| 文档 | 内容概览 |
|---|---|
| [user-guide.md](user-guide.md) | 下载安装、首次启动引导、桌面运行方式、独立模式与融合模式、添加 EasyTier 与 Tailscale/Headscale 网络、DNS、出口节点、同一台电脑、App 组网助手、Android 省电与分流策略、本地 HTTPS 证书、CLI 速查、本地数据与身份存储、更新、卸载与故障排查 |
| [run-modes.md](run-modes.md) | 三种权限运行方式（免授权、随界面、后台服务）、独立模式与融合模式、融合网卡后端（`native` 与 `sing-tun`）、对端凭据鉴权机制与特权助手安全规则 |
| [configuration.md](configuration.md) | 无损 TOML 原文配置、按区间改写的表单投影、EasyTier 与 Tailscale 参数说明、保存与 30 秒确认应用、全局出口节点、路由重叠检测与密钥/身份保护 |
| [dns.md](dns.md) | MyGo DNS 域名体系（`*.mygo.internal`、`*.et.net`、`*.ts.net`）、解析匹配优先级、本地保护范围、UDP/TCP/DoT/DoH 上游、单服务器直连与出口分流、四种查询策略及各系统 DNS 接入与清理 |
| [certificates.md](certificates.md) | 内置私有 CA、经由 Tailscale 获取 Let's Encrypt 证书、原子自动续期、系统根信任库工具、重载 Hook 与特权助手管理员审批 |
| [same-computer.md](same-computer.md) | 统一 `4x4` 节点 ID 与 `computer.json` Ed25519 身份、TCP 25880 端口归属与服务发现协议、多网络路径探测及融合模式下的加权连接分摊 |
| [android.md](android.md) | Android 单进程客户端（Beta）：多网络融合 VPN（`tun0`）、无系统 VPN 用户态协同模式（`BridgeService`）、内嵌 `libeasytier_ffi.so` 与 `tsnet`、三级流量感知按需待机、受信任的 Wi-Fi、分应用 VPN 与 APK 构建 |
| [platform-notes.md](platform-notes.md) | Windows、macOS、Linux 与 Android 各平台系统集成实现细节、自动化与实测覆盖范围及当前已知限制 |

### 外部应用接入与架构设计

| 文档 | 内容概览 |
|---|---|
| [app-assistant.md](app-assistant.md) | App 组网助手（`mygo-netbridge/v1`）、零密钥暴露安全边界、桌面 `bridge.sock`、Android 双数据面并存、按网络唤醒保活租约及通过 `MyGo-Network` 接入外部 MyGo 应用指南 |
| [architecture.md](architecture.md) | 进程拓扑、仓库代码包与共用基础模块（`MyGo-UI`、`MyGo-Helper`、`MyGo-Network`）、路由与自适应轮询不变量、内核版本管理、本地 API 协议与跨模块准则 |
| [functions/INDEX.md](functions/INDEX.md) | 单包单行的全仓库 Go 代码包目录、核心职责与关键入口声明索引 |
| [health-monitoring.md](health-monitoring.md) | 健康状态五维模型、EasyTier 与 Tailscale 探针观察项、故障归因、重试预算、有限恢复规则与持久化事件 |
| [gui.md](gui.md) | 桌面与移动端界面设计：无边框窗口外壳、侧边栏与顶部选项卡、网络面板、配置表单、设置目录与搜索、首次启动引导、节点行、托盘快捷面板及 ARB 多语言 |
| [easytier-upstream.md](easytier-upstream.md) | EasyTier 发布清单、回环 RPC 观测器与 CLI JSON 契约、v2.6/v2.7 配置与编码兼容、EasyTier mini、Android `libeasytier_ffi.so` C ABI 与运行时投影 |
| [tailscale-upstream.md](tailscale-upstream.md) | Tailscale LocalAPI v0 契约、官方 MSI/压缩包签名验证链、macOS 独立内核来源（`MyGo 构建`、`在本机构建`、`Homebrew`）、`tailscaled` 启动参数与 Android `tsnet`（`MemTun`） |

### 开发、打包、持续集成与版本历史

| 文档 | 内容概览 |
|---|---|
| [development.md](development.md) | 开发环境依赖、增量与完整本地验证命令、隔离守护进程调试循环及按需启用的实测集成测试套件 |
| [packaging.md](packaging.md) | `scripts/build.sh` 构建流水线、`.github/distribution.json` 公开下载包命名与签名自动更新流、macOS 代码签名、内置二进制、开源许可证与离线厂商标志 |
| [ci-cd.md](ci-cd.md) | GitHub Actions 工作流（`ci.yml`、`release.yml`、`macos-under-linux.yml`、`tailscale-macos.yml`、`upstream.yml`）、Linux 宿主 Darwin 验证、单职责自建运行器、签名密钥与上游版本同步流程 |
| [translation-guide.md](translation-guide.md) | `doc/en-us/` 与 `doc/zh-cn/` 双语结构对等规范、行文风格与英中术语对照表 |
| [version-history.md](version-history.md) | 历次版本发布变更说明与上游锁定版本记录 |

## 当前锁定版本

| 组件 | 版本 | 权威定义位置 |
|---|---|---|
| EasyTier MyGo | 0.11.0 | `internal/version/version.go`、`mygo.json` |
| Go | 1.27.5 | `go.mod` |
| MyGo | v1.0.0-beta.18 | `go.mod` |
| MyGo-UI / MyGo-Helper / MyGo-Network | v0.3.1 / v0.1.2 / v0.4.0 | `go.mod` |
| [sing-tun](https://github.com/SagerNet/sing-tun) / [sing](https://github.com/SagerNet/sing) | v0.9.7-0.20261226025453-ff57fbc3f01b / v0.9.7-0.20261221041315-4600cb2a55be | `go.mod` |
| EasyTier（内置） | v2.7.2 | `third_party/easytier.json` |
| UPX（Windows 与 Linux 内置） | v5.3.1 | `third_party/upx.json` |
| Tailscale（桌面默认固定版本 / Android `tsnet`） | 1.106.6 / v1.106.8 | `third_party/tailscale.json` / `go.mod` |
| Tailscale LocalAPI / 参考实现版本 | v0 / 1.106.6 | `internal/tailscaleadapter/client.go` |
