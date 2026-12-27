# EasyTier MyGo 文档

EasyTier MyGo 是面向 **Windows、macOS、Linux 与 Android（Beta）** 的跨平台原生 [EasyTier](https://github.com/EasyTier/EasyTier)、EasyTier mini 与 [Tailscale](https://tailscale.com) 客户端，基于 Go 与 [MyGo](https://github.com/egoist/mygo) 构建。

`doc/en-us/` 为英文源文档，`doc/zh-cn/` 为结构完整对应的简体中文文档。

## 使用指南与开发参考

| 文档 | 面向读者 | 内容概览 |
|---|---|---|
| [user-guide.md](user-guide.md) | 一般用户 | 下载安装、选择运行方式、添加 EasyTier 与 Tailscale 网络、DNS、出口节点、本地 HTTPS 证书、CLI 速查与故障排查 |
| [run-modes.md](run-modes.md) | 用户与开发者 | 三种权限运行方式（免授权、随界面、后台服务）、独立模式与融合模式、融合网卡后端（原生与 `sing-tun`）、特权助手授权与安全边界 |
| [configuration.md](configuration.md) | 用户与开发者 | 无损 TOML 原文配置、表单投影、EasyTier 与 Tailscale 参数说明、保存与应用、出口节点、路由重叠与密钥保护 |
| [dns.md](dns.md) | 用户与开发者 | MyGo DNS 域名体系、解析优先级、DoH/DoT 安全上游、单服务器直连与出口分流、查询策略、各系统 DNS 接入与清理 |
| [certificates.md](certificates.md) | 用户与开发者 | 内置私有 CA、经由 Tailscale 获取 Let's Encrypt 证书、自动续期、重载 Hook、系统信任库与助手管理员授权 |
| [same-computer.md](same-computer.md) | 用户与开发者 | 统一 `4x4` 节点 ID、单网与多网节点及服务自动识别、友好显示名称、路径探测与融合模式下的加权连接分摊 |
| [app-assistant.md](app-assistant.md) | 用户与开发者 | App 组网助手（`mygo-netbridge/v1`）、零密钥暴露安全边界、桌面 `bridge.sock`、Android 无系统 VPN 协同（与 Clash 并存）、唤醒保活租约与外部应用接入指南 |
| [android.md](android.md) | 用户与开发者 | Android 单进程客户端（Beta）：多网络融合 VPN、无系统 VPN 用户态协同模式、内嵌双引擎、按需待机省电、受信任的 Wi-Fi、分应用 VPN 与构建签名 |
| [architecture.md](architecture.md) | 开发者 | 进程拓扑、代码包职责划分、网络生命周期与轮询、内核版本管理、本地 API 协议与跨模块不变量 |
| [health-monitoring.md](health-monitoring.md) | 开发者 | 健康状态模型、EasyTier 与 Tailscale 探针观察项、故障归因、重试预算与有限自动恢复 |
| [gui.md](gui.md) | 开发者 | 桌面与移动端界面规范：窗口外观、侧边栏与顶部选项卡、网络面板、配置表单、设置面板、首次启动引导、节点行与托盘快捷面板 |
| [platform-notes.md](platform-notes.md) | 用户与开发者 | Windows、macOS、Linux 与 Android 各平台系统集成实现细节、测试验证覆盖范围与已知限制 |
| [easytier-upstream.md](easytier-upstream.md) | 开发者 | EasyTier CLI 输出契约、发布包结构、跨版本配置兼容性、EasyTier mini、Android FFI 动态库与已验证行为 |
| [tailscale-upstream.md](tailscale-upstream.md) | 开发者 | Tailscale LocalAPI v0 契约、安装包签名校验、macOS 源码构建流水线、`tailscaled` 启动参数与 Android `tsnet` 集成 |
| [development.md](development.md) | 开发者 | 开发环境要求、本地验证命令、隔离守护进程调试循环与实测集成测试开关 |
| [packaging.md](packaging.md) | 开发者 | 各平台打包产物、macOS 代码签名、内置二进制资源、开源许可证合规与厂商标志维护流程 |
| [ci-cd.md](ci-cd.md) | 维护者 | GitHub Actions 工作流、发布签名密钥配置与上游依赖版本同步流程 |
| [translation-guide.md](translation-guide.md) | 贡献者 | `doc/en-us/` 与 `doc/zh-cn/` 的镜像结构规范、写作风格与中英术语对照表 |
| [version-history.md](version-history.md) | 用户与开发者 | 历次版本发布说明及锁定的上游版本记录 |
| [functions/INDEX.md](functions/INDEX.md) | 开发者 | 按包组织的职责速查表与核心入口类型、函数索引 |

## 当前锁定的上游版本

| 组件 | 版本 | 权威定义位置 |
|---|---|---|
| Go | 1.27.5 | `go.mod` |
| MyGo | v1.0.0-beta.17 | `go.mod` |
| MyGo-UI / MyGo-Helper / MyGo-Network | v0.3.1 / v0.1.2 / v0.4.0 | `go.mod` |
| [sing-tun](https://github.com/SagerNet/sing-tun) | v0.9.7-0.20261226025453-ff57fbc3f01b | `go.mod` |
| EasyTier（内置） | v2.7.2 | `third_party/easytier.json` |
| Tailscale（桌面默认固定版本 / Android `tsnet`） | 1.106.6 / v1.106.6 | `third_party/tailscale.json` / `go.mod` |
| Tailscale LocalAPI / 参考实现版本 | v0 / 1.106.6 | `internal/tailscaleadapter/client.go` |
