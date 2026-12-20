# EasyTier MyGo 文档

**本文档是代码的权威说明。** `doc/en-us/` 为源文本，`doc/zh-cn/` 逐文件镜像。计划与待办不写在这里；有进行中的多步计划时，只写在仓库根目录的 `PLAN.md` 中。

EasyTier MyGo 是 [EasyTier](https://github.com/EasyTier/EasyTier)、EasyTier mini 与 [Tailscale](https://tailscale.com) 的原生客户端，使用 Go 与 [MyGo](https://github.com/egoist/mygo) 编写。Linux 是主平台。Windows 与 macOS 后端为实验性质，已在真机上部分验证。Android 应用（Beta，arm64，Android 10 及以上）在单个 VPN 下同时运行两个引擎（见 [platform-notes.md](platform-notes.md) 与 [android.md](android.md)）。

[0.7.0](version-history.md) 显示[易读的设备分组标题](same-computer.md#显示名称)和 [Tailscale 接口依据](tailscale-upstream.md#localapi-契约)。融合模式、出口节点和同一台电脑保留 Beta 标识。

| 文档 | 内容 |
|---|---|
| [architecture.md](architecture.md) | 进程、包、本地 API、跨模块规则 |
| [run-modes.md](run-modes.md) | 三种运行方式、独立模式与融合模式、特权助手、授权 |
| [health-monitoring.md](health-monitoring.md) | 健康状态术语、策略、有限恢复 |
| [configuration.md](configuration.md) | 原文配置、表单投影、保存与应用 |
| [certificates.md](certificates.md) | 私有 CA、为 MagicDNS 名称签发 TLS 证书、续期、Hook、信任库 |
| [dns.md](dns.md) | MyGo DNS：所有网络的名称、有序上游与安全 DNS（DoH/DoT）、直连与出口路由、查询策略、系统 DNS 路由、清理 |
| [same-computer.md](same-computer.md) | 多个网络上的同一台电脑：电脑 ID、识别、路径、分摊连接 |
| [android.md](android.md) | Android 应用：一个进程、融合模式共用一个 VPN、DNS、生命周期、手机自己的设置、构建 |
| [gui.md](gui.md) | 窗口、侧边栏、顶部选项卡、网络小窗、编辑、设置、首次运行、节点行、文案、图表、托盘、语言 |
| [easytier-upstream.md](easytier-upstream.md) | EasyTier CLI 契约、发布资产与已验证的怪癖 |
| [tailscale-upstream.md](tailscale-upstream.md) | Tailscale LocalAPI 契约、许可与已验证的行为 |
| [platform-notes.md](platform-notes.md) | 各平台的实现与验证情况 |
| [development.md](development.md) | 环境、命令、开发循环 |
| [ci-cd.md](ci-cd.md) | 工作流、上游升级流程、发布 |
| [packaging.md](packaging.md) | 发布产物、附带的二进制、许可证、厂商标志 |
| [translation-guide.md](translation-guide.md) | 镜像规则与术语表 |
| [version-history.md](version-history.md) | 各版本及其固定的上游版本 |
| [functions/INDEX.md](functions/INDEX.md) | 各包的职责与关键声明 |

## 固定版本

| 组件 | 版本 | 唯一来源 |
|---|---|---|
| Go | 1.27.5 | `go.mod` |
| MyGo | v1.0.0-beta.14 | `go.mod` |
| EasyTier（内置） | v2.6.4（桌面）/ v2.7.1（Android） | `third_party/easytier.json` |
| Tailscale 桌面回退版本 / Android `tsnet` | 1.106.6 / v1.106.6 | `third_party/tailscale.json` / `go.mod` |
| Tailscale LocalAPI / 参考实现 | v0 / 1.106.6 | `internal/tailscaleadapter/client.go` |
