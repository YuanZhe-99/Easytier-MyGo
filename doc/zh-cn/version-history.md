# 版本历史

项目于 2026-10-16 从 0.1.0 重新开始。此前继承的历史（直到 0.10.80）保存在 git tag `archive/v0.10.80` 下，不再延续。

## 0.11.0（2026-12-27）

- Android 在受信任的 Wi-Fi 上后台启动或切换 VPN 时，继续暂停本机组网引擎。路由器已加入 EasyTier 和 Tailscale 时，手机可沿用路由器提供的路由。支持该功能的应用能识别暂停状态，避免重复组网。
- 在各网络详情页通过**允许应用在后台被连**控制空闲时的入站连接。组网助手支持按网络唤醒。无需求时暂停后台节点探测，切网时丢弃旧链路的唤醒包。配置允许时，EasyTier 客户端默认按需建立对等连接，首次连接可能稍慢。
- **复制活动统计**可查看应用流量和唤醒情况，无需定时采样。本地控制请求按需分配缓冲区。建议保留系统电池优化，后台连接异常时再考虑豁免。
- 更新 MyGo-Network 至 `v0.4.0`。已核对 Go `1.27.5`、MyGo `v1.0.0-beta.17`、MyGo-UI `v0.3.1`、MyGo-Helper `v0.1.2`、EasyTier `v2.7.2` 和 Tailscale `1.106.6`，版本均未变化。

## 0.10.1（2026-12-27）

- 修复关闭设置后 Windows 最大化按钮的贴靠布局有时无法显示的问题。
- 更新 MyGo-UI 至 `v0.3.1`。核对 Go `1.27.5`、MyGo `v1.0.0-beta.17`、MyGo-Helper `v0.1.2`、MyGo-Network `v0.3.2`、EasyTier `v2.7.2`、Tailscale `1.106.6`。

## 0.10.0（2026-12-26）

- 可用快捷键打开设置，在设置上方拖动窗口，在窄窗内打开目录搜索。语言、外观和导航采用统一布局。重新查看引导的入口移至“关于与更新”。
- 网络详情优先显示当前速率与节点，展开流量图可查看历史。数据过期后隐藏旧读数。添加网络和编辑配置时保留独立的操作区，含私钥的证书导出另有风险提示。
- 托盘说明退出是否会断开网络。Android 将外观、VPN、网络和通知分组。更新 MyGo-UI 至 `v0.3.0`。核对 MyGo-Network `v0.3.2`、MyGo-Helper `v0.1.2`、Go `1.27.5`、MyGo `v1.0.0-beta.17`、EasyTier `v2.7.2` 和 Tailscale `1.106.6`。

## 0.9.1（2026-12-26）

- 修复 Windows 融合模式在默认后端和 sing-tun 之间切换时报“网络上存在重复名称”的问题。两个后端现在共用同一份经过校验的 Wintun DLL。请同时更新应用与特权助手，无需更改计算机名、工作组或原有网络配置。
- 将 sing-tun 固定到上游提交 `ff57fbc3f01b`，采用其 Windows DLL 加载方式。已核对 MyGo `v1.0.0-beta.17`、EasyTier `v2.7.2` 和 Tailscale 稳定版 `1.106.6`，版本均未变化。

## 0.9.0（2026-12-26）

- 桌面和 Android 融合模式会复用本机地址，与其他网络冲突时自动换址。网卡重连可能中断现有连接。EasyTier 和 Tailscale 各自的节点地址保持不变。
- 使用桌面特权助手时，可在**设置 › 运行方式 › 融合网卡**选择自动或手动地址，并试用 sing-tun。默认仍使用原生网卡后端和 gVisor。Windows 的两个后端均使用 Wintun。Linux 和 macOS 还可选择系统或混合协议栈。独立模式和免授权代理保持不变。
- `easytier-mygo-ctl fusion status` 显示当前地址前缀和可用协议栈。使用 `fusion adapter native gvisor auto` 可恢复默认配置。
- 引入 sing-tun `v0.9.6`，将 MyGo-Network 升级至 `v0.3.2`，避免端点发现误发布本机融合网卡地址。已核对 Go `1.27.5`、MyGo `v1.0.0-beta.17`、MyGo-UI `v0.2.0`、MyGo-Helper `v0.1.2`、EasyTier `v2.7.2` 和 Tailscale 稳定版 `1.106.6`，版本均未变化。

## 0.8.6（2026-12-26）

- 监督器合并写入过滤后的日志。发生短写时，下次写入或关闭从首个未写入字节继续，覆盖日志轮转场景。上游日志与审计设置保持原样。
- 证书审批失败后清理临时文件。地址列表达到上限时优先保留手动选择，并兼顾不同网络。
- MyGo-Network 升至 `v0.3.1`，MyGo 升至 `v1.0.0-beta.17`。已核对 Go `1.27.5`、MyGo-Helper `v0.1.2`、MyGo-UI `v0.2.0`、EasyTier `v2.7.2` 与 Tailscale 稳定分发版 `1.106.6`，版本未变。

## 0.8.5（2026-12-26）

- **DNS 隐私与缓存**。[MyGo DNS](dns.md) 不会把未匹配的 `.local` 查询和本地地址反向查询发往公共上游。仍可为特定子域和反向解析区域指定服务器。同一网络和策略下的相同查询会合并处理。网络连接、DNS 设置、名称记录或路由变化时，UDP 代理会清除旧缓存。
- **桌面网络状态**。对于能识别的官方 EasyTier v2.7.2 完整版和 mini 版，桌面端复用本地只读 RPC 连接检查状态，减少启动命令行工具的次数。其他版本继续使用配套的命令行工具。若节点有响应，但对等节点或路由信息采集失败，该网络的健康状态会显示为未知，内核不会仅因此重启。
- **后台功耗**。关闭图表后会取消对应的流量订阅。桌面窗口隐藏后，健康网络的检查频率降低。[Android](android.md) 上的空闲网络可暂停轮询，同时继续接收策略允许的入站连接。仅监视网络能力时，无需持续轮询。
- **应用按网络连接**。[App 组网助手](app-assistant.md) 分别记录每条路径上已验证的服务、网络和地址。应用为代理连接指定网络后，如果该路径失效，即使其他网络有相同地址，也不会自动切换过去。
- **访问规则与 Windows 驱动**。注册服务和识别设备时，不再自动向用户明确设置的 EasyTier `tcp_whitelist` 添加端口。若网络限制入站访问，请检查所需的服务端口和设备识别端口 TCP `25880`。即使连接来自本机回环地址，也请保留应用身份验证。Windows 会报告 Wintun 网卡配置故障，重试时保留现有网卡和共享驱动。
- **依赖版本**。MyGo-UI 升至 v0.2.0，MyGo-Helper 升至 v0.1.2，MyGo-Network 升至 v0.3.0。2026-12-26 核对发布清单，MyGo v1.0.0-beta.16、EasyTier v2.7.2 和 Tailscale 1.106.6 均未变更。

## 0.8.4（2026-12-26）

- **修复 Windows 15 秒 `WinTun: Failed to setup adapter (problem code: 0x1F, ntstatus: 0xC00002F0)` 崩溃循环并覆盖融合模式**（[platform-notes.md](platform-notes.md#windows)）：Windows 内核子进程现以 `CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP` 启动并在停止时先发送优雅的 `CTRL_BREAK_EVENT`（含 Session 0 Windows 服务 `AttachConsole` 兜底）以便 `easytier-core` 与 `tailscaled` 正常关闭卸载 Wintun 网卡，仅在超时后才回退 `TerminateProcess`；`RequestHelperUpdate` 的 `drain()` 回调在 `SelfUpdate` 退出前同步关闭桌面融合模式进程内 `"EasyTier MyGo"` Wintun 网卡（`stopFusion`），更新失败回滚时自动重新拉起融合层；新增 `supervisor.HealBrokenWintun`，通过 Win32 `setupapi.dll` + `cfgmgr32.dll` 按硬件 ID `Wintun` 与 `SWD\WINTUN\` 扫描 `GUID_DEVCLASS_NET` 清除故障/残留 Wintun PnP 节点（绝不触碰健康运行中的网卡），并在 `wintun` 服务 `ImagePath` 缺失或出现新鲜 Wintun 安装故障（`0x1F` / `0xC00002F0` / `0x00000002`）且无健康活跃 Wintun 网卡时，通过跨语言 System32 `pnputil.exe` 精准清理损坏的 `WireGuard LLC` `wintun.inf` DriverStore 驱动包——覆盖特权启动、EasyTier/Tailscale TUN 启动前与桌面融合 TUN 创建/单次自动重试全路径。
- **导出诊断包附带脱敏 `core.log` 尾部日志**（[platform-notes.md](platform-notes.md#windows)）：新增 `supervisor.ReadCoreLogTail`（扩展 `ScrubDetail` 全面过滤 `network_secret`、Tailscale `tskey-`/`privkey:`/`nlpriv:` 密钥、登录链接、PEM 私钥块、Bearer 令牌与凭据 URL，每网络上限 30 行 / 4 KiB）、`localapi.RequestCoreLogs`、GUI 导出 `easytier-mygo-diagnostics-*.json` 顶层 `core_logs` 字段以及 `easytier-mygo-ctl diagnostics` 子命令。
- **Android 后台被连电源策略与实时三层省电状态界面**（[android.md](android.md#生命周期)、[app-assistant.md](app-assistant.md#按需待机唤醒租约与跨网服务发现)）：新增 `Policy.InboundPower`（默认 `wifi_or_charging`、可选 `always` 与 `sleep`）并接入零轮询充电状态监听（`BatteryManager.isCharging` + `ACTION_POWER_CONNECTED` / `ACTION_POWER_DISCONNECTED`），在默认策略下移动数据未充电时自动转入三级 `StateStandby` 深度休眠，回到 Wi-Fi 或接通充电器时自动恢复二级 `PassiveInbound`（绝不误唤醒受信任 Wi-Fi 上暂停的网络）；在 Android **设置 › App 组网助手**中新增实时三层省电状态卡片（第一层活跃运行 / 第二层被动入站省电·零轮询 / 第三层深度休眠·零耗电及通俗原因说明）与**后台被连电源策略**底部选择面板（并同步关联至**设置 › VPN › 省电策略**），完整适配全部四种语言（`en`、`zh-Hans`、`zh-Hant`、`ja`）。
- 2026-12-26 检查：MyGo v1.0.0-beta.16（已检查，未变）/ EasyTier v2.7.2（已检查，未变）/ Tailscale 1.106.6（已检查，未变）。

## 0.8.3（2026-12-25）

- **修复 EasyTier 与 Android 端 `25880` 端口及动态注册服务入站可达性**（[same-computer.md](same-computer.md#自动识别协议)、[android.md](android.md#双引擎运行机制)、[app-assistant.md](app-assistant.md#共享数据面与-android-无系统-vpn-协同)）：在 Android EasyTier 启动副本中自动投影 `flags.no_tun = false` 与 `flags.use_smoltcp = false`，确保即便导入桌面 `no_tun` 配置，`libeasytier_ffi` 仍始终经由 `SetTunFD` 将入站数据包送入 `netmux` / `UserspaceStack`；在桌面独立 `no_tun` 模式下自动投影 `flags.use_smoltcp = true`；在显式配置了非空 EasyTier `tcp_whitelist` 时自动合并 `25880` 与当前注册的动态 TCP 兄弟服务端口；新增 `UserspaceStack.SetServiceProxyTCP`，使 Android 模式 B（`android_userspace`）与模式 A 下被分应用排除的兄弟应用在动态注册端口上自动接收入站叠加网 TCP 连接（同时保持 `tun0` 直通、`listen.accept` 优先级，并修复服务端回包端口残留于 `UserspaceStack.outFlows` 的问题）；为 `easyTierKey` 与 `sameNets` 增加启动回退以避免首次连接漏检。
- **渐进退避识别、按需 `ResolveQuery.Refresh`、`Hostname`/`Platform` 透传与服务去重**（[same-computer.md](same-computer.md#自动识别协议)、[app-assistant.md](app-assistant.md#功能概述)）：将未认证节点固定的 5 分钟重试改为 `5 s → 15 s → 45 s` 渐进退避并在 3 次重试后彻底停止周期探测（节点重连或切为直连时自动复位）；新增 `Daemon.RefreshPeers`（`1.2 s` 有界并行探测）并接入 `bridge.Resolve`（支持 `ResolveQuery.Refresh` 及按 `NodeID`/`Service` 未命中时的按需刷新）；在 `bridge.PeerRecord` 中透传原始叠加网 `Hostname` 与归一化 `Platform` 且严格保持 `SameHostVerified` 密码学核验边界；在 `internal/appbridge` 中按 `(AppID, Service)` 去重并始终以最新注册的动态端口取代旧端口。
- **Android 三级省电调度（`Active` / `PassiveInbound` / `StateStandby`）与 Binder 冷却缓存**（[android.md](android.md#生命周期)、[app-assistant.md](app-assistant.md#按需待机唤醒租约与跨网服务发现)）：新增二级 `PassiveInbound` 调度（`Policy.ShouldSleepFor`、`Hub.HasRegisteredServices`、`Worker.SetPausePoll`），在 Android 退入后台且零活动租约但存在已注册入站服务时保持底层组网套接字在线以承接电脑端入站连接，同时彻底解除所有外出 `samehost` 定时器与 supervisor 周期 `Collect()` / 状态轮询（`nextWake == 0`）；将内部 TCP `25880` 流量排除出 `netmux` `TrackActivity` 与待机唤醒统计；将 `BridgeService.kt` 的 `NodeID` 共识触发移至服务创建期并同步 `MyGoIdentityProvider.kt` 10 分钟内存冷却缓存。
- 升级 `github.com/YuanZhe-99/MyGo-UI` 至 `v0.1.3`（修复分栏设置页行文字折行挤压）与 `github.com/YuanZhe-99/MyGo-Network` 至 `v0.2.1`。
- 2026-12-25 检查：MyGo v1.0.0-beta.16（已检查，未变）/ EasyTier v2.7.2（已检查，未变）/ Tailscale 1.106.6（已检查，未变）。

## 0.8.2（2026-12-25）

- **修复 App 组网助手本机完整主机 FQDN 与 MyGo DNS `Names` 过滤**（[app-assistant.md](app-assistant.md#功能概述)）：修复 `daemonBridgeProvider.Networks()`（`internal/daemon/appbridge.go`）未调用 `decorateDNS` 且仅填充裸域后缀的问题，改为随 `SelfIPv4`/`SelfIPv6` 同步发布本机节点（`peer.Local`）的完整可连主机 FQDN——Tailscale 下填充 `<主机>.<tailnet>.ts.net`（优先 `peer.NodeName`，为空时回退 `<label(host)>.<suffix>`），EasyTier 在启用 `accept_dns` 或 MyGo DNS 服务该网络时填充 `<主机>.<zone>`（自定义 `tld_dns_zone` 或默认 `<主机>.et.net`）以保证未安装 EasyTier MyGo 的独立 Tailscale/EasyTier 对端仍可直接连通，MyGo DNS 下填充 `<主机>.<网络>.mygo.internal`；未连接或无有效主机标签时返回空字符串，绝不发布裸域后缀（`et.net`、`<tailnet>.ts.net`、`<网络>.mygo.internal`）；同步修复 `dnsmanager.Manager.Names()`（`internal/dnsmanager/manager.go`）排除 Tailscale `Tailnet` 记录，避免 `peer.DNSName` 与 `ScopedDomain` 被 `.ts.net` 域名覆盖。
- 升级 `github.com/YuanZhe-99/MyGo-Network` 至 `v0.1.4`。
- 2026-12-25 检查：MyGo v1.0.0-beta.16（已检查，未变）/ EasyTier v2.7.2（已检查，未变）/ Tailscale 1.106.6（已检查，未变）。

## 0.8.1（2026-12-25）

- **Android 官方 APK 签名证书白名单与双向实时 `Node ID` 热更新共识**（[android.md](android.md#组件结构)、[app-assistant.md](app-assistant.md#统一-4x4-节点-id)）：在 `MyGoCertAllowlist.kt`（`DEFAULT_OFFICIAL_SHA256`）中预置经核验的官方正式版 APK X.509 活跃签名证书（`apkContentsSigners`）SHA-256 指纹；将 `MyGoIdentityProvider.kt` 升级为双通道发现（`queryIntentContentProviders` + `getInstalledPackages(GET_PROVIDERS)` 扫描 `*.mygo.netid`）与双向**最早时间戳胜出**同步（携带 `caller_node_id` / `caller_created_at_ms` 及 `+5 min` 时钟偏移保护，持久化 `self_android_id` 始终绑定本应用本地 `ANDROID_ID`）；在 `BridgeService.onTransact` 鉴权通过后异步触发非阻塞 `MyGoIdentityConsensus.resolve` 对齐；打通 `Event("nodeid")`、`RequestNodeIDChanged` 与 `Push.NodeID` 实时热更新链路，收敛至更早节点 ID 时立即同步刷新 `phonehost`、守护进程、`samehost`、`appbridge`（`Status.NodeID` / `watch`）与 Android 界面，无需重启应用。
- **Android 电池优化豁免与定制系统关联启动引导**（[android.md](android.md#生命周期)、[app-assistant.md](app-assistant.md#按需待机唤醒租约与跨网服务发现)）：在 `mygo.json` 与 `AndroidManifest.xml` 中声明 `REQUEST_IGNORE_BATTERY_OPTIMIZATIONS`，新增 `VPN.BatteryOptimizationIgnored()` 与 `VPN.RequestIgnoreBatteryOptimizations()`（使用 `FLAG_ACTIVITY_NEW_TASK` 并在受限定制 ROM 上依次回退至 `ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS` 与 `ACTION_APPLICATION_DETAILS_SETTINGS`），回到前台或打开 **App 组网助手** 时自动刷新状态；在全部四种语言（`en`、`zh-Hans`、`zh-Hant`、`ja`）中提供电池受限醒目警示卡片、一键设为无限制按钮以及 HyperOS/MIUI、ColorOS、OriginOS、MagicOS 等定制系统的**允许自启动与关联启动**说明（设为无限制后亦保留简洁排查提示）。
- 升级 `github.com/YuanZhe-99/MyGo-Network` 至 `v0.1.3`。
- 2026-12-25 检查：MyGo v1.0.0-beta.16（已检查，未变）/ EasyTier v2.7.2（已检查，未变）/ Tailscale 1.106.6（已检查，未变）。

## 0.8.0（2026-12-24）

- **跨桌面与 Android 统一 `4x4` 节点 ID**（[same-computer.md](same-computer.md#电脑-id)、[app-assistant.md](app-assistant.md#统一-4x4-节点-id)）：集成 `github.com/YuanZhe-99/MyGo-Network@v0.1.0`（`nodeid`），使桌面免授权（`HostUser`）、特权助手（`HostHelper`）与 Android（`HostAndroid`，基于 `MyGoIdentityProvider` 绑定 `ANDROID_ID` 的跨 APK 最早时间戳胜出共识及当前活跃签名证书 SHA-256 白名单核验）计算并展示完全一致的 `4x4` **本机节点 ID**（`Info.NodeID`、`Computers.Self`，桌面与手机端设置支持一键**复制**），同时保持 `<state>/computer.json` 真随机 `Ed25519` 密钥独立用于融合模式多路径所有权验签。
- **全模式单网与多网节点及服务识别**（[same-computer.md](same-computer.md#自动识别协议)、[gui.md](gui.md#节点行)）：将向后兼容的 TCP `25880` 端口（`samehost`）节点识别扩展至独立模式、融合模式、单张网络对端与 Android 端（无连接或处于 `StateStandby` 待机时彻底解除定时器保持零唤醒），仅在询问方通过 `reqAuth` 证明同网 `NetKey` 成员身份后才返回经 `mygo-same-ext/2` 签名的 `NodeID` 与本地已注册 `Services[]`，在节点行与**设置 › 同一台电脑**（**已识别的 MyGo 设备**）中展示对端**节点 ID** 与服务徽标，同时严格保持多路径连接分摊仅限融合模式下同一 `Ed25519` 公钥核验的 `>= 2` 条路径。
- **App 组网助手（`mygo-netbridge/v1`）**（[app-assistant.md](app-assistant.md)、[gui.md](gui.md#设置)、[user-guide.md](user-guide.md)）：新增 `internal/appbridge`，在桌面端提供独立 `bridge.sock`、在 Android 端提供 `BridgeService`（基于 Binder `Os.socketpair` 描述符，零本地 TCP 端口暴露），与管理端口 `ctl.sock` 严格物理隔离并遵循零密钥暴露原则（仅发布不可逆的 `netkey.NetKey.PublicID()` 公开摘要供防重复建网仲裁），支持只读状态/节点/DNS 查询、绑定连接生命周期的 `service.register` 服务登记与 `lease.acquire` 待机唤醒租约、流劫持 SOCKS5（`CONNECT` 与无端口流内分帧 `UDP ASSOCIATE`），配套**设置 › App 组网助手**页面、侧边栏/图标栏/顶部选项卡/托盘快捷面板状态指示与 `easytier-mygo-ctl assistant` 命令。
- **Android 无系统 VPN 协同模式**（[android.md](android.md#无系统-vpn-协同模式模式-b)、[app-assistant.md](app-assistant.md#共享数据面与-android-无系统-vpn-协同)）：新增常驻挂载于 `Mux.SetLocalStack` 的纯内存 gVisor `netmux.UserspaceStack`、`Proxy.ServeSOCKS5Stream` 与入站虚拟端口转发（`listen.accept`），支持在 Clash 等第三方 VPN 占用系统 `VpnService` 触发 `onRevoke` 时自动降级或通过**无系统 VPN 协同模式**开关（`Settings.AndroidUserspaceHub`）在纯用户态下持续为其他支持该功能的 MyGo 应用提供共享网络（`android_userspace`），并在接入应用申请保活租约时立即唤醒处于 `StateStandby` 的休眠网络。
- 升级 `github.com/egoist/mygo` 至 `v1.0.0-beta.16`，引入 `github.com/YuanZhe-99/MyGo-Network` `v0.1.0`。
- 2026-12-24 检查：MyGo v1.0.0-beta.16（由 v1.0.0-beta.15 更新）/ EasyTier v2.7.2（已检查，未变）/ Tailscale 1.106.6（已检查，未变）。

## 0.7.3（2026-12-23）

- **修复桌面融合模式自环路由风暴与并发限流保护**（[run-modes.md](run-modes.md#网络模式独立模式与融合模式)）：修复 Windows、macOS 与 Linux 桌面特权融合模式下的严重自环放大缺陷——此前向融合 TUN 笼统下发整个 `100.64.0.0/10`、`fd7a:115c:a1e0::/48`、未启用 `accept_routes` 的 Tailscale `PrimaryRoutes` 以及 EasyTier 整段本机 `/24` 网段，会导致用户态引擎（`tailscaled --tun=userspace-networking` 与 `easytier-core` `socks5_proxy`）在访问未匹配 IP 时回退至操作系统 `SystemDial`，经由融合 TUN 以全新临时源端口无限自环，进而耗尽主机临时端口与 CPU。桌面融合模式现仅安装在线远端节点的精确 `/32` 与 `/128` 主机路由、同一台电脑已断开路径的故障转移主机路由，以及显式接受的共享子网（Tailscale 严格遵循 `accept_routes`，网络进入 `StateFailed` 时同步撤回后端路由）；在 `netmux` 中禁止未匹配 CGNAT/ULA 与融合自身地址落入三级出口兜底（`RouteTable.LookupPacket`、`isExitRoutable`）；对仅支持 TCP 的后端同步丢弃非 53 端口 UDP；在 `TUNBridge` 中施加全局及按目标限流（UDP 并发流上限与 TCP 并发拨号上限）并在 `TUNBridge.Close` 时立即中止活跃 UDP 转发；同步修正融合模式下的局域网重叠检测（`routeNetwork` / `decorateOverlaps`）使其与实际安装的精确路由一致。
- **同一台电脑 TCP 自动故障转移与 UDP 协议安全**（[same-computer.md](same-computer.md#连接分摊)）：新增 `RouteTable.ResolveCandidates`，使 `TUNBridge` 与 `Proxy` 在首选路径 TCP 拨号失败时自动依次尝试其余可用路径；`Mux.SetComputers` 通过 `OnChange` 为已断开路径保留 `/32` 与 `/128` 故障转移系统路由；禁止将直接发往在线 EasyTier 节点的 UDP 改道至 Tailscale，并在多路径分摊 UDP 时自动排除仅支持 TCP 的后端。
- **Windows 与 macOS 融合 TUN 路由机制优化**（[platform-notes.md](platform-notes.md)）：将 Windows 融合 TUN（`internal/netmux/tun_windows.go`）中逐条派生 `netsh.exe` 及依赖英文报错文本的路由操作替换为原生 Win32 `iphlpapi.dll` IPv4/IPv6 调用（`CreateIpForwardEntry2` / `DeleteIpForwardEntry2`），并补齐 Windows IPv6 的 `mtu=1280` 与 `metric=1` 配置；macOS（`internal/netmux/tun_darwin.go`）对 `/32` 与 `/128` 单机主机路由改为向 `/sbin/route` 传入 `-host`。
- **DNS 上游检测短缓存、TCP 连接上限与 Windows 句柄释放**（[dns.md](dns.md#上游服务器安全-dns-与查询策略)）：在 Windows、macOS 与 Linux 上为系统上游 DNS 扫描加入 2 秒串行短缓存（在路由、设置、网络切换及上游 `SERVFAIL` 时立即失效刷新）；为 `dnsmanager.Server` 的 TCP 服务端增加并发连接上限（`maxTCPConns = 128`）并使信号量等待响应关闭信号；修复 Windows 上 `supervisor.killGroup` 未调用 `p.Release()` 导致的进程句柄泄漏。
- 2026-12-23 检查：MyGo v1.0.0-beta.15（已检查，未变）/ EasyTier v2.7.2（已检查，未变）/ Tailscale 1.106.6（已检查，未变）。

## 0.7.2（2026-12-23）

- **内置默认升级至 EasyTier v2.7.2 与协议支持**（[easytier-upstream.md](easytier-upstream.md)、[configuration.md](configuration.md)）：将桌面端与 Android 的默认内置 EasyTier 内核由 `v2.6.4`（桌面）/ `v2.7.1`（Android）统一升级至稳定版 `v2.7.2`，基于 `v2.7.2` 重新采集内置 `internal/coreadapter/testdata` 夹具（保留 `v2.6.4`、`v2.7.0` 与 `v2.7.1` 夹具），并在实测组网与操作者路径验证通过后将 `v2.7.2` 与 `easytier-mini` `v2.7.2` 标为已测试。
- **兼容 EasyTier 2.7.2 DERP 叠加节点与端口转发备注**（[easytier-upstream.md](easytier-upstream.md)）：新增 `coreadapter.FeatureFlags` 以安全解码 `PeerFeatureFlag` 中的非布尔字段（如 `uint32` 类型的 `overlay_owner_peer_id`），避免节点或对端查询失败；在设备计数与节点列表中排除无地址 DERP 叠加路由节点，同时保留其环形隧道计数器供流量图统计；在无损表单投影中完整读取与回写 `[[port_forward]]` 的可选 `comment` 备注（`configdoc.PortForward.Comment`），并在创建 EasyTier mini 副本时自动剥离 `derp://` 节点与端口转发规则。
- **节点行右侧对齐与远端 EasyTier 版本显示**（[gui.md](gui.md#节点行)）：将 EasyTier 的丢包率提示（`≥ 2%`）移至 `peerPathChip` 左侧并按需显示，使所有远端节点的路径/延迟胶囊与本机**已作为出口**徽标严丝合缝右对齐且丢包变化时不位移；新增其他设备的 EasyTier 版本展示（自动省略提交哈希，如 `v2.7.2`），同时在节点行与路径悬浮提示中呈现，可在 EasyTier 节点列表**排序 ▾ › 显示 EasyTier 版本**、桌面端**设置 › 常规**与 Android **设置 › 应用**中随时开关（`Prefs.ShowPeerVersion`）。
- **移动端导航修复**：修复 Android 端延迟徽标排版面板在返回导航时的边界保护（`internal/gui/phone.go`）。
- 升级 `golang.org/x/crypto` 至 `v0.62.0`。
- 2026-12-23 检查：MyGo v1.0.0-beta.15（已检查，未变）/ EasyTier v2.7.2（由桌面 v2.6.4 与 Android v2.7.1 更新）/ Tailscale 1.106.6（已检查，未变）。

## 0.7.1（2026-12-23）

- **内容面板上下边距对称**（[issue #11](https://github.com/YuanZhe-99/Easytier-MyGo/issues/11)、[gui.md](gui.md#窗口)）：macOS 下侧边栏顶部按钮与顶部选项卡继续对齐红绿灯中心线，浮动内容面板（`App.pane`，含首次启动引导）现统一在全平台保持上、右、下对称的 8 pt 边距，`paneHeader` 控件在 44 pt 顶栏内垂直居中。
- **延迟徽标排版选项与实时预览**（[issue #11](https://github.com/YuanZhe-99/Easytier-MyGo/issues/11)、[gui.md](gui.md#节点行)、[gui.md](gui.md#设置)）：节点路径与延迟胶囊（`peerPathChip`）默认改为单行**横向**并排，同时保留双行**堆叠**布局（`Prefs.PathBadge`），可在桌面端**设置 › 常规**与 Android **设置 › 应用**中切换并实时预览；两种排版均保留固定宽度文字槽，数值刷新时不抖动且不闪烁悬浮提示。
- 升级 `github.com/egoist/mygo` 至 `v1.0.0-beta.15`，`github.com/YuanZhe-99/MyGo-UI` 至 `v0.1.1`。
- 2026-12-23 检查：MyGo v1.0.0-beta.15（已更新）/ EasyTier 桌面 v2.6.4 与 Android v2.7.1（已检查，未变）/ Tailscale 1.106.6（已检查，未变）。

## 0.7.0（2026-12-19）

- [同一台电脑](same-computer.md)优先使用已有别名或易读的设备名。`Mac-mini.local` 和 `MacBook-Pro.local` 分别显示为 **Mac mini** 和 **MacBook Pro**。同名设备用路径地址区分，识别与路由规则不变。
- Tailscale 移除 Beta 标识。设置、Android 关于页及命令行显示 [LocalAPI v0](tailscale-upstream.md#localapi-契约) 及其参考实现 Tailscale 1.106.6。桌面首次安装选择可下载的最新稳定版。兼容性取决于所需调用和行为。EasyTier 和 mini 保留原有版本标识。
- 共享控件及本地服务工具使用 MyGo-UI 和 MyGo-Helper v0.1.0，Go 为 1.27.5。授权、恢复、路由与 VPN 策略仍由 EasyTier 负责。
- 2026-12-19 检查，MyGo 升至 v1.0.0-beta.14，桌面固定的发行版和 Android 内嵌的 Tailscale 升至 1.106.6。EasyTier 桌面 v2.6.4、Android v2.7.1 均未变。
- 默认网关或网卡变化后，[出口路由](architecture.md)管理器在同一轮检查中迁移对端的绕行路由。若已有单条非托管的半段默认路由，则报告冲突。即使新 TUN 已配置好，更换 TUN 时也会及时移除旧路由记录。Linux 清理时保留 metric 不同的并存路由。
- [Android 待机期间](android.md#dns)若本地 DNS 监听器未能恢复，`mygo.internal` 及命中网络区域的名称留在本地。其他名称仍可由手机当前网络的 DNS 解析。
- [MyGo DNS](dns.md) 会重试未完成的清理，更改网卡或解析器文件前先核对归属。融合模式会丢弃旧链路迟到的数据包，以及目的地址已改由其他网络处理的排队数据包。[证书续期](certificates.md)在写入前检查任务是否已取消或被替换。
- [Android](android.md) 在开机、覆盖安装或进程退出后，先核对保存的连接意愿、授权和链路策略再恢复 VPN，手动停止优先。隐藏网络名称时保留前台服务及其断开操作。

## 0.6.8（2026-12-14）

- **修复打开托盘快捷面板后主窗口所有按键无反应**（[gui.md](gui.md#托盘)）：修复 0.6.6 引入的缺陷——桌面托盘快捷面板（`App.trayPanelView`）此前调用 `App.initSignals()` 覆盖了主窗口的 `App.sig`/`App.uiCtx`，并在关闭面板时将其置空，导致主窗口所有按钮失灵、底部提示条与节点列表停留在旧状态直到重启。快捷面板现改用独立的轻量信号子集（`trayPanelSignals`、`App.initTraySignals`）与 `App.sig` 一同同步，首帧直接快照最新状态（即使主窗口此前处于隐藏状态），并在关闭时取消复制反馈定时器。
- MyGo v1.0.0-beta.13 / EasyTier v2.6.4（桌面）与 v2.7.1（Android）/ Tailscale 1.106.5（2026-12-14 检查，均未变）。

## 0.6.7（2026-12-14）

- **修复 Windows 提权助手对端管理员身份识别**（[run-modes.md](run-modes.md#助手的安全规则)、[certificates.md](certificates.md#特权助手)）：修复 Windows 本地 API 对端凭据检查（`internal/localapi/peercred_windows.go`）在主令牌上调用 `CheckTokenMembership`（`tok.IsMember`）因 `ERROR_NO_IMPERSONATION_TOKEN` 恒失败、导致 UAC 提权后的 `helper renew-cert` 与 `helper approve-cert -renew` 被误判为非管理员并拒绝续期的问题；现改用 `GetTokenGroups` 配合 `IsElevated` 检查 `BUILTIN\Administrators` 的 `SE_GROUP_ENABLED` 且非 `SE_GROUP_USE_FOR_DENY_ONLY` 标志。
- **修复 Windows 特权助手 PowerShell Hook 受限环境**（[certificates.md](certificates.md#hook)）：`restrictedHookPlatformEnv` 现由 Win32 系统 API 固定填入 `SystemDrive`、`ProgramData`、`ProgramFiles`，并将 `PSModulePath` 设为 `<System32>\WindowsPowerShell\v1.0\Modules` 位于 `<ProgramFiles>\WindowsPowerShell\Modules` 之前（避免 PowerShell 5.1 搜索用户可写模块目录、在工作目录创建字面 `%SystemDrive%` 目录，或在冷缓存机器上扫描第三方 SDK 模块超过 30 秒导致内置 cmdlet 超时），同时保留安全的宿主 `PSModuleAnalysisCachePath`（或 `LOCALAPPDATA`），并为 `powershell.exe` 传入 `-NoLogo -InputFormat None`。
- MyGo v1.0.0-beta.13 / EasyTier v2.6.4（桌面）与 v2.7.1（Android）/ Tailscale 1.106.5（2026-12-14 检查，均未变）。

## 0.6.6（2026-12-14）

- **与窗口相接的圆角**（[gui.md](gui.md#窗口)）：在 Windows 和 Linux 上，小窗（包括首次运行的引导）的四个角都取 4 点而不是 14 点（`paneCorner`、`paneTightRadius`），与窗口的角相接的那个角不再鼓出窗口的弧线，左右两侧也始终一致；macOS 保持 14 点，浮在变暗窗口上的设置面板与对话框不变。
- **桌面托盘快捷面板与双击打开主窗口**（[gui.md](gui.md#托盘)）：单击桌面托盘/菜单栏图标现可切换挂在图标旁的原生快捷面板（`App.trayPanelView`、`mygo.NewFlyout`，macOS 使用 `NSPopover`，Windows 11 使用 DWM 圆角浮层），展示运行方式、实时总速率、出口节点快捷关闭与融合代理复制、单网络开关与 IP 复制，以及打开/全部断开/退出；双击托盘图标（`trayClickRouter`）直接打开并聚焦主窗口且不闪现面板；右键（macOS 含 Ctrl 点击）仍弹出原生菜单。
- **Android VPN 状态通知开关与清除自动恢复**（[android.md](android.md#生命周期)、[gui.md](gui.md#手机)）：在“设置 › 应用”新增**VPN 状态通知**开关（`Policy.HideStatusNotification`、`VPN.SetStatusNotification`，同步持久化到 `SharedPreferences` 以覆盖冷启动/开机自启）。开启时（默认），即使用户划掉或点击“全部清除”（Android 14+），也会经 `ACTION_RESTORE_NOTIFICATION` 自动恢复该通知；关闭时隐藏常驻状态通知。
- **Android 始终开启 VPN + 受信任 Wi-Fi 休眠保壳**（[android.md](android.md#生命周期)）：在开启始终开启的 VPN 时连入受信任的 Wi-Fi，活跃网络改为进入休眠/待机（`RequestSleep` / `Policy.DecideFor` / `Policy.Slept`），系统 VPN 保持为无路由、无 DNS 的空壳（仅 `100.100.100.53/32`），不拦截流量与 DNS、不产生保活开销；离开受信任的 Wi-Fi 后唤醒已休眠网络并恢复路由与 DNS。未开启始终开启的 VPN 时行为不变，连入受信任的 Wi-Fi 仍自动断开网络并关闭 VPN。
- **Android 内置 EasyTier 升级至 v2.7.1，macOS 与 Linux 标注 v2.7.1 已测试**（[easytier-upstream.md](easytier-upstream.md)、[ci-cd.md](ci-cd.md)）：在 `third_party/easytier.json` 中新增 `android_bundled` / `android_source`（`v2.7.1`）与 `tested_by_os`（`darwin`、`linux`、`android`）（`Manifest.BundledFor`、`Manifest.IsTested`），更新 `release.yml` 的 Android `libeasytier_ffi.so` 构建与手机端“关于”页至 `v2.7.1`，同时桌面 Windows 继续内置稳定版 `v2.6.4`（且 Windows 上 `v2.7.1` 仍标为未测试）；`internal/coreadapter` 新增 `SecureAuthLevel` 兼容 v2.7 字符串枚举解码。
- **证书续期 Hook 与特权助手体验修复**（[certificates.md](certificates.md#特权助手)、[gui.md](gui.md#设置)）：
  - 在添加/编辑证书对话框中支持续期后操作二选一：**命令** 或 内联 **PowerShell 脚本**（Windows）/ **Shell 脚本**（macOS、Linux，`Hook.Script`）。
  - `certmanager.Approve` 现会为内联脚本以及位于用户目录中的文本脚本在 `<state>/certs/hooks/<job-id>/` 下保存管理员独占的不可变快照（`ApprovedFile.Snapshot`），消除 TOCTOU 的同时无需用户将脚本迁出用户目录（仍校验原脚本 SHA-256，并继续拒绝用户目录中的原生二进制）。
  - Windows 的 `fsutil.TrustedPATH` 补入 `System32\WindowsPowerShell\v1.0` 以确保受限 Hook 中直接调用 `powershell.exe` 可正常解析；新增绑定网络被删除时的 `ErrNetworkMissing` 检测、`JobStatus.NeedsApproval` 与一键**批准并续期**（`helper approve-cert -renew`）、修复 `renewCertJob` 续期失败时误弹成功提示，并通过 Windows 一次性命名管道（`-err-pipe`）在 UAC 失败时显示真实错误原因。
- 将 MyGo 从 `v1.0.0-beta.12` 升级到 `v1.0.0-beta.13`；`mygo migrate-ui` 仍仅提示 `internal/gui/style.go` 中已在绑定内的同一处信号读取，未作改动。
- MyGo v1.0.0-beta.13 / EasyTier v2.6.4（桌面）与 v2.7.1（Android）/ Tailscale 1.106.5（2026-12-14 检查；桌面 EasyTier 与 Tailscale 未变）。

## 0.6.5（2026-12-12）

- **macOS 上的 Tailscale 新版本在 MyGo 构建之前就会显示**（[tailscale-upstream.md](tailscale-upstream.md#macos)、[gui.md](gui.md)）：检查发布版本时，Tailscale 最新的稳定版本在其 MyGo 构建发布前不会列出，因此即使开启“在这台 Mac 上构建新版本”也看不到新版本。现在它会列出（`ReleaseInfo.NotBuilt`），只有“在本机构建”，并说明构建发布后才能安装；`TailscaleLatest` 连同 `ErrNotBuilt` 保留版本号。首次安装会跳过它。
- **Tailscale 节点使用在管理控制台中选定的名称**（[gui.md](gui.md)）：在那里改过名的节点在节点列表、其排序和出口节点选项中显示该机器名（`PeerInfo.Name`、`TailnetName`）；使用自动名称的节点仍显示其主机名。
- MyGo 从 `v1.0.0-beta.11` 升级到 `v1.0.0-beta.12`；`mygo migrate-ui` 指出 `internal/gui/style.go` 中一处信号读取，它已在绑定之内，因此未作改动。
- Tailscale 固定为 1.106.5（Android 引擎的 `tailscale.com` 也是）：fixture 已重新采集，`TestLiveLocalAPI` 以及 MSI 与压缩包安装均通过；在已登录的网络迁到该版本之前不加入 `tested`。
- MyGo v1.0.0-beta.12 / EasyTier v2.6.4 / Tailscale 1.106.5（2026-12-12 检查；EasyTier 未变）。

## 0.6.4（2026-12-11）

- **特权助手安全加固**（[run-modes.md](run-modes.md#助手的安全规则)、[certificates.md](certificates.md#特权助手)、[dns.md](dns.md#系统-dns)）：
  - **IPC 权限与对端身份校验：** 本地 API 由黑名单升级为默认拒绝的操作白名单（`localapi.IsKnownRequest`、`Access.Allows`）；在 Windows 上即使共享 operator SID 也拒绝 Low/Untrusted 完整性、受限令牌、AppContainer 沙箱与未提权管理员，并通过 Win32 `SetNamedSecurityInfo` 将助手 socket DACL 原生锁定为 `SYSTEM`、`Administrators` 与 operator SID；在 Linux 上对照 `SO_PEERCRED` 核验 `/proc/<pid>/status` 的真实/有效 UID/GID，防止 PID 复用伪造附属组；特权助手的 `shutdown` 仅限 root/`SYSTEM`/已提权管理员，会话监听更新绑定到所属账户。
  - **Windows 与 Unix 文件系统加固：** 移除 `icacls` 子进程，改用原生 Win32 `fsutil.LockDownAdminDir`（启用 `SeTakeOwnershipPrivilege` 夺取所有权并递归施加受保护显式 DACL，彻底堵住 `%ProgramData%` 预创建目录保留所有权/权限的提权路径）；通过 Win32 Known Folders 与 `GetSystemDirectory` 解析 `ProgramFiles`/`ProgramData`/`System32`（不再信任 `os.Getenv`）；在助手目录、socket 创建、卸载（`removeWithParent`）与证书写入（`os.OpenRoot`、基于 `GetFinalPathNameByHandleW` 的 `fsutil.ResolveRealPath`）中全面拒绝 NTFS Junction 与符号链接；为 macOS 与 Windows 补齐排他状态锁（`lockState`）；加固压缩包解包（Windows 反斜杠 Zip Slip、符号链接、大小上限）与网络/内核 ID 校验。
  - **代码执行与 DNS 安全：** 特权助手严格禁用 `PATH` 回退查找配套二进制（`easytier-core`、`easytier-cli`、`upx`）；所有特权 OS 工具改由 `fsutil.SystemBin` 从固定系统目录解析，在 Windows 上调用 `SetDllDirectory("")` 加固 DLL 搜索顺序，并使用 `-buildvcs=false` 与受限 `PATH` 编译 Tailscale；`checkHelperSafety` 改为失败关闭并拦截 `netns`、嵌套危险键、Unix `rpc_portal`、路径穿越 `dev_name` 与非法 `tld_dns_zone`（启动前对冻结修订版再次复检）；通过 `ValidZone` 校验、`os.OpenRoot` 写入与直接标准输入调用 `/usr/sbin/scutil` 关闭 macOS `/etc/resolver` 路径穿越风险；GUI 提权命令优先运行已安装的管理员所有 `helper.SvcPath()`。
  - **证书 Hook 加固：** `helper approve-cert` 对所有引用的 Hook 可执行文件与脚本固定 SHA-256 摘要（`Approval.Files`），拒绝相对路径、不存在路径与非管理员可写脚本，并让未认领待生效批准在 15 分钟后过期（`PendingApprovalTTL`）；写入证书前与执行 Hook 前复检批准与哈希，降级或删除任务自动撤销批准，并新增 `helper revoke-cert` 显式撤销；特权助手中非管理员对带命令任务执行 `cert.renew -force` 需管理员授权（`helper renew-cert`，GUI 无缝衔接），非管理员触发的 Hook 受冷却间隔（`DefaultHookCooldown`）限速；受限 Hook 使用受限系统 `PATH`/环境且永不以用户可写 `out_dir` 作为工作目录；禁止 `cert_mode`/`key_mode` 设置可执行权限位。
  - **安装与自更新完整性：** `bundlesig.Files` 纳入 Windows 驱动/DLL（`wintun.dll`、`Packet.dll`、`WinDivert64.sys`）；首次 `helper install` 强制验证签名或 macOS 代码签名（发布构建链接 `bundlesig.RequireSigned()`，未签名开发构建需 `--allow-unsigned`）；自更新要求严格更新 SemVer 版本（`version.Newer`）、串行加锁、校验 ELF/PE/Mach-O 平台架构头（`VerifyExecutablePlatform`）、通过 `os.OpenRoot` 读取，并在 Windows 部分写入失败时事务回滚。
- 补充覆盖 `fsutil`、`localapi`、`bundlesig`、`certmanager`、`helper`、`daemon`、`dnsmanager`、`cores`、`profiles` 与 `version` 的跨平台安全回归测试（已在 Windows 11 ARM64 与 WSL Linux ARM64 实跑通过，并完成 Linux/macOS/Windows amd64/arm64 交叉编译与 `go vet` 检查）。
- MyGo v1.0.0-beta.11 / EasyTier v2.6.4 / Tailscale 1.106.4（2026-12-11 检查；均未变）。

## 0.6.3（2026-12-11）

- **提示消息浮在设置之上**（[gui.md](gui.md#窗口)）：提示消息原先画在小窗底部，会被请求它的设置面板压暗、挡住。现在每条消息都是窗口底部居中、放在自己叠加层里的卡片，最宽 520 点，带圆角和阴影；卡片周围的点击会穿透下去（`App.toastView`）。
- **提示文字不再闪烁**（[gui.md](gui.md#顶部选项卡)）：侧边栏的行、图标栏的图标块和顶部选项卡原先以整个网络状态作键，每次速率更新都会重建；节点列表则整体重建。现在各行按身份只创建一次（`navItem`、`App.peerList`），状态、文字、颜色和提示文字随每次更新就地变化。
- **数字变化不再推动布局**（[gui.md](gui.md#视觉语言)）：速率、节点的延迟和丢包、状态胶囊和运行方式的文字都放在与其最宽取值等宽的位置里，数字使用等宽数字（`textSlot`）；丢包无论是否显示都保留位置。延迟达到一秒起改用秒显示（`formatLatency`）。
- **节点路径改为“灯 + 短词”**（[gui.md](gui.md#节点行)）：绿色“直连”、橙色“中继”、红色“离线”、灰色“空闲”，下方是延迟，文字保持中性色；跳数、DERP 区域或节点中继、延迟和丢包写在胶囊的提示文字中（`peerPathChip`）。
- Dependabot：`golang.org/x/sys` 0.51.0（#8）；`actions/setup-java` 与 `actions/cache` v6（#7）。
- Go 1.27.5 与 `golang.org/x/net` v0.65.0（同时升级 `x/crypto` v0.61.0、`x/term` v0.49.0、`x/text` v0.45.0），消除 Go 安全通告 GO-2026-7038、-7049、-7051 和 -7052。
- 将 MyGo 从 `v1.0.0-beta.10` 升级到 `v1.0.0-beta.11`；`mygo migrate-ui` 没有改动。
- MyGo v1.0.0-beta.11 / EasyTier v2.6.4 / Tailscale 1.106.4（2026-12-11 检查；EasyTier 与 Tailscale 未变）。

## 0.6.2（2026-12-10）

- **Windows DNS 不再让整台电脑无法解析**（[issue #6](https://github.com/YuanZhe-99/Easytier-MyGo/issues/6)、[dns.md](dns.md#系统-dns)）：开启“接管全部 DNS”时，只有路由前与路由后检查均通过后（`Manager.checkAllPre`、`Manager.checkAllPost`）——DNS 客户端自己的查询能到达解析器（`Prober`，通过 `DnsQuery`）、应答其他名称的服务器有应答，且写入 `.` 后的即时随机数探测确认未与其他 VPN 或 DNS 代理形成转发环路（`PauseLoop`，不再每分钟反复闪断）——其他所有名称才会路由到解析器，并且只在检查持续通过期间如此；否则只路由 MyGo DNS 自己的区域，其他名称按未使用 MyGo DNS 时的方式交给本机的服务器，“设置 › DNS”和 `dns status` 会说明原因（`Status.AllPaused`）。转发的名称连续失败三次时会重新检查；网络连接或出口节点上线后会立即唤醒暂停检查（`Manager.NotifyNetworkChange`）。
- Windows：网卡上游选择（`selectWindowsUpstreams`）排除 EasyTier MyGo 自身 TUN 并按 metric 优先选择带默认网关的物理网卡（排在第三方代理 TUN 等虚拟网卡之前）；链路本地 IPv6 DNS 服务器（例如路由器的 `fe80::1`）保留其接口（`dnsServerAddr`）。
- **有序自定义 DNS、安全 DNS（DoH 与 DoT）、独立出口节点路由与多查询策略**（[dns.md](dns.md#上游服务器安全-dns-与查询策略)、[gui.md](gui.md)）：
  - 有序上游列表（`Settings.UpstreamList`），默认第 1 条保留动态占位项**系统默认 DNS**（`kind: "system"`，切换网络自动跟随），支持调整顺序、移除与恢复，并向后兼容旧版 `Settings.Upstreams`。
  - 自定义服务器支持普通 UDP/TCP、**DNS-over-TLS**（`tls://`，RFC 7858）与 **DNS-over-HTTPS**（`https://`，RFC 8484，复用 HTTP/2 连接池），域名型地址内置无环自举解析并支持可选手动引导 IP。
  - 按条目选择连接方式：**直连**（默认，经 `BindDirectDial` 套接字绑定物理默认网卡，绕过活跃全局出口且不改系统路由表）或**出口节点**（在融合模式、Android Tailscale 或带 SOCKS5 的用户态 Tailscale 网络下可独立于全局出口任选可用出口节点，或跟随当前全局出口；不可用时自动直连兜底并在界面清晰警示）。
  - 四种查询策略（`Settings.UpstreamStrategy`）：`fallback`（顺序优先，默认，遇到 `SERVFAIL`/`REFUSED` 也会回退）、`strict`（严格顺序）、`parallel`（并发）与 `fastest`（自动择优，EWMA 延迟）。
  - 全运行方式支持：只读系统 DNS 探测（`DefaultUpstreams`）在**免授权**方式下同样可用且不修改系统 DNS；免授权融合模式下开启“接管全部 DNS”后，统一融合代理（`ResolveHost`）直接使用配置好的上游列表、安全 DNS、策略与独立出口。
- MyGo v1.0.0-beta.10 / EasyTier v2.6.4 / Tailscale 1.106.4（2026-12-10 检查；均未变）。

## 0.6.1（2026-12-10）

- **macOS 红绿灯按钮**（[gui.md](gui.md)）：窗口改用 `TitleBarHiddenInset`，不再写死 `TrafficLightPosition`，由 AppKit 把红绿灯按钮放在系统标准的内缩位置，窗口圆角随之一致。侧边栏顶部一行、图标栏、顶部选项卡栏、首次运行的窄条和小窗标题栏都按报告的标题栏对齐（`titleBarMetrics`）：以红绿灯中心线（`Bottom` − 7）为竖直中心，高度从 `Bottom` 推导，而不是 macOS 26 和 27 报告的约 67 点的 `Height`，图标栏宽 `Left` + 4；全屏时不再为它们留位置。
- **Linux 窗口按钮：** 与 Windows 相同，隐藏桌面自带的按钮，由界面绘制最小化、最大化和关闭，不再压住小窗和选项卡栏的控件。
- **顶部选项卡**（[gui.md](gui.md)）：“设置 › 常规 › 导航”可选侧边栏或顶部选项卡（`Prefs.NavLayout`）：每个网络一个带状态点的胶囊、“+”添加网络，右侧是活动记录、外观、设置和运行方式；栏上所有空白处都能拖动窗口。
- **网络顺序：** 拖动胶囊、侧边栏中的行或图标栏中的图标块即可调整网络顺序，将要放入的一侧显示插入条；顺序保存在 `gui.json`（`Prefs.NetworkOrder`），侧边栏、图标栏和选项卡共用。
- **Windows 上的测试：** 界面测试不再写入用户真实的 `gui.json` 或自定义托盘图标；它们原先使用 `%AppData%`，而设置 `HOME` 和 `XDG_CONFIG_HOME` 并不能改变这个位置。
- 将 MyGo 从 `v1.0.0-beta.8` 升级到 `v1.0.0-beta.10`；`mygo migrate-ui` 没有改动。
- MyGo v1.0.0-beta.10 / EasyTier v2.6.4 / Tailscale 1.106.4（2026-12-10 检查；EasyTier 与 Tailscale 未变）。

## 0.6.0（2026-12-08）

- **融合多网络模式**（[run-modes.md](run-modes.md)、[android.md](android.md)）：在桌面默认**独立模式**（`independent`）之外新增清晰分离的**融合模式**（`Settings.NetworkMode = "fusion"`），并将**融合模式设为 Android 默认**。EasyTier MyGo 统一管理单个虚拟网络（`internal/netmux`：桌面特权助手为单个 TUN `etmygo0` / `utun` / `EasyTier MyGo`，Android 为 `tun0`，免授权为单个回环自动识别 SOCKS5 TCP+UDP + HTTP CONNECT 代理 `127.0.0.1:10808`），强制参与的 EasyTier 与 Tailscale 引擎在其后以用户态运行，且不修改保存的原文档。任意数量的 EasyTier 与 Tailscale 网络（包括同网段如两个 `10.126.126.0/24` EasyTier 网络或多个 `100.64.0.0/10` tailnet）通过一级 O(1) 精确远端节点 `/32`+`/128` 主机路由（基于 `atomic.Pointer` 的无锁 `RouteTable`，实测 `50.56 ns/op, 0 B/op, 0 allocs/op`）、二级按用户 `Settings.NetworkPriority` 排序的最长前缀 CIDR 路由、可见的 `RouteConflict` 冲突提示以及 DNS 网络提示消歧（`Manager.ResolveHost` + 按优先级解析反向 `PTR`）无缝合并。新增桌面“设置 › 运行方式 › 网络模式 / 融合代理 / 网络优先级 / 地址冲突”、Android 任意 N 网络主页列表（解除 1+1 上限）+ 冲突横幅 +“设置 › 网络优先级”，以及 `easytier-mygo-ctl fusion status|mode|proxy|priority`。
- **修复 macOS Tailscale 出口节点断网崩溃**（[tailscale-upstream.md](tailscale-upstream.md)、[run-modes.md](run-modes.md)）：定位独立 `tailscaled` 在 macOS TUN 模式下的出口节点故障根因（`userspaceBSDRouter` 在关闭/重配时会删除 `en0` 的全局默认与局域网路由）。在 macOS 独立模式下阻止选择 Tailscale TUN 出口节点（`macos-fusion-required`，在 daemon 与 supervisor 双重强制）；在融合模式下，`tailscaled` 保持用户态并启用 `ExitNodeID`，由 `internal/exitroute` 安全管理双半段默认路由（`0.0.0.0/1` + `128.0.0.0/1`）+ `/32` 底层绕行路由 + MyGo DNS `ExitDNS`。
- **同一台电脑（Beta）并入融合模式**（[same-computer.md](same-computer.md)）：将同一台电脑发现与加权多路径分摊归入融合模式专属功能（`netmux.DialBackend` + `netmux.SetComputers`），同时支持特权 TUN 与免授权代理，退役独立的 `internal/balancer` `mygobal0` 旁路 TUN，并在独立模式下报告 `BalanceNeedsFusion`。
- **极致省电与 Android `MemTun`：** 以零系统调用内存桥 `tsengine.MemTun` 取代 `tsengine` 的内核 `AF_UNIX` `pairTun`，并以 `internal/netmux` 取代 `internal/vpnmux`（固定 `FusionIPv4`/`FusionIPv6` + 无状态 RFC 1624 NAT + N 网络零重建待机）；停用空闲期的 2 秒 `same.go` 定时器与 60 秒 `dnsmanager` 重试定时器；为桌面 Tailscale 接入推送式 `WatchIPNBus`，并在桌面会话隐藏到托盘时切换为 `IdleInterval`（30 秒）低频巡检。
- **融合模式（Beta）与出口节点（Beta）稳定性修复**（[run-modes.md](run-modes.md)、[easytier-upstream.md](easytier-upstream.md)、[health-monitoring.md](health-monitoring.md)、[gui.md](gui.md)）：在全部界面语言中为**融合模式（Beta）**与**出口节点（Beta）**加上 Beta 标注；串行化融合出口路由同步并为 `exitroute.Manager` 加锁（消除快速切换出口时的并发 map 崩溃）、过滤非公网节点 `Addrs` 以免物理 `/32` 绕行覆盖网格路由、在 daemon 启动与 `helper uninstall` 时通过 `supervisor.CleanupOrphans` 清理 macOS 孤儿内核、修复 `Worker.recover()` 重试目标配置；在 daemon 启动时显式提升子进程继承的 `RLIMIT_NOFILE`（`supervisor.RaiseFileLimit`，并在 macOS LaunchDaemon 与 Linux systemd 单元中配置 `SoftResourceLimits` / `LimitNOFILE=65536`）以避免 `easytier-core` 继承 launchd 默认 256 文件描述符上限、在 `netmux.relayTCP` 中将单侧 `FIN` 后的空闲排空限制为 5 秒以规避 EasyTier SOCKS5 `CLOSE-WAIT`/`FIN-WAIT-2` 泄漏（上游 issue #2930）、在三级出口路由中过滤不可路由目标（`isExitRoutable` 与 EasyTier IPv6 出口）、在短暂 `StateStarting`/`StateFailed` 期间保留 `/32` 底层绕行路由（`Daemon.underlayFor`）防止回环、在内核恢复健康后立即取消已安排的恢复计时器（`health.Engine.BeginRecovery` + `Worker.check`），并将 `core-not-answering` 日志文案修正为无法连接而非已停止。
- 将 MyGo 从 `v1.0.0-beta.4` 升级到 `v1.0.0-beta.8`，应用 `mygo migrate-ui`，并修正 `tools/deps update`（`mygoUpdateTarget`）使其沿预发布序列更新 MyGo 而非回退到旧的稳定标签。
- MyGo v1.0.0-beta.8 / EasyTier v2.6.4 / Tailscale 1.106.4（2026-12-08 检查；EasyTier 与 Tailscale 未变）。

## 0.5.2（2026-12-07）

- 将 MyGo 从 `v0.11.1` 升级到 `v1.0.0-beta.4`（[gui.md](gui.md)）：把 `internal/gui` 迁移到基于信号的保留式视图（`appSignals`、`App.initSignals`、`App.syncSignals`、`ui.Show` / `ui.For` / `ui.Dynamic` / `ui.DynamicOn`、`style.Palette` / `style.LightDark`、`dialogOverlay` / `phoneSheetOverlay` / `phoneActionSheetOverlay`），并重新生成 `locales/catalog_gen.go`（`i18n.Say`）以支持实时切换界面语言。
- 更新了 `tools/deps` 的 SemVer 2.0.0 预发布版本比较逻辑（`newerTag`），并更新 Go 模块依赖（`golang.org/x/crypto` `v0.60.0`、`github.com/ProtonMail/go-crypto` `v1.5.2`、`github.com/cloudflare/circl` `v1.6.5`、`github.com/klauspost/compress` `v1.20.5`、`github.com/ulikunitz/xz` `v0.5.18`、`golang.org/x/oauth2` `v0.38.0`）。
- MyGo v1.0.0-beta.4 / EasyTier v2.6.4 / Tailscale 1.106.4（2026-12-07 检查；EasyTier 与 Tailscale 未变）。

## 0.5.1（2026-12-06）

- 菜单栏 / 托盘图标样式（[gui.md](gui.md)，GitHub issue #5）：设置 › 通用 › 语言和外观新增托盘图标选择器，支持**彩色**、**单色**（随系统栏明暗自动着色的模板图标）、**白色**（纯白图标及镂空警告角标）和**自定义**（选择 PNG/JPEG/GIF 图片，自动规范缩放为 64×64 透明图标并可选设为模板图标）；设置保存在 `gui.json` / `tray-icon.png`，文件缺失或损坏时自动回退到彩色图标。
- 同一台电脑（[same-computer.md](same-computer.md)）：Beta 阶段现默认关闭（`Settings.NoBalance` 默认值为 `true`，JSON 不再带 `omitempty`，开启后的设置可在重启后保持）。
- macOS 上的同一台电脑（[same-computer.md](same-computer.md)、[platform-notes.md](platform-notes.md)）：在 `internal/balancer` 中实现 macOS 原生分摊连接，使用助手自己的 `utun`、按网络配置的接口作用域（`-ifscope`）主机路由、`SOCK_RAW` + `IP_HDRINCL` + `IP_BOUND_IF` 入站回包直通（`Balancer.passthrough`、`prepareRawIPv4`），以及针对 macOS `/sbin/route` 返回 0 却写路由套接字报 `File exists` 的错误文本检查。已在 macOS 27.2.1 arm64 上以 root 实测通过（`TestDarwinLiveBalancer`：出站 TCP 7/13 分摊、保持对端 IP 的入站回包直通、出站 ICMP ping、0/10 故障切换与无残留路由清理）。
- MyGo v0.11.1 / EasyTier v2.6.4 / Tailscale 1.106.4（2026-12-06 检查，未变）。

## 0.5.0（2026-12-06）

- Android 应用（Beta，[android.md](android.md)），arm64，Android 10 及以上：一个进程中包含界面、daemon、EasyTier 的库和 Tailscale 的引擎；一个 EasyTier 网络和一个 Tailscale 网络共用一个 VPN，分发器按目标地址路由，MyGo DNS 位于 `100.100.100.53`，VPN 授权、带“断开”的通知、快捷设置磁贴、始终开启的 VPN、撤销、受信任的 Wi-Fi、仅限 Wi-Fi、不经过 VPN 的应用。本地 API 宿主类型 `android`（新增，版本 2 不变）。Go 1.27.4（tsnet）。
- Android 界面：添加网络（加入、带粘贴和导入文件的导入、登录 Tailscale）、登录，以及设置 › DNS、出口节点、外观、导航、语言和关于，都以全屏或面板打开；面板不再使窗口卡死；登录 Tailscale 网络能连到应用内的节点。
- Android：在不允许应用使用 netlink 的手机上，Tailscale 网络也能启动（此前以“netlinkrib: permission denied”失败，始终不显示登录）；启动失败时不再把数据包套接字关闭两次。
- Android 界面：VPN 卡片上的开关可打开或关闭全部网络；设置 › 应用中有连接通知开关；受信任的 Wi-Fi 可以输入名称，有“离开后重新连接”，并说明始终开启的 VPN 下 VPN 为何保留；导入配置在文档很长时“创建”仍留在屏幕上。
- Android 冷启动渲染与配置预检：默认以可见状态创建窗口使 `SurfaceWindow` 在首次绘制前完成挂载，同时启动时以 `App.SetVisible(false)` 保持后台零唤醒；接入 `Power.OnResume`/`Power.OnSuspend` 并监听全部活动手机网络；通过 `libeasytier_ffi` 的 `parse_config`（`LibPreflight`）做配置预检而非启动桌面 CLI，修复保存/应用报错 `exec: no command`。
- Android 省电、默认不转发与按需待机：Android 非 mini EasyTier 网络默认投影 `flags.disable_relay_data = true` 与 `flags.relay_network_whitelist = ""`，并在网络页提供醒目开关（`NetworkStatus.RelayDisabled`）；按流统计（`internal/vpnmux/wake.go`）过滤未请求的入站探测包（如桌面端 `samehost`）、TCP 断开/纯 ACK 与发现广播，空闲后进入按需待机（`network.sleep` / `network.wake`、`StateStandby`、`Policy.IdleMinutes` 默认 5 分钟、息屏 30 秒、Doze 立即休眠），收到出站用户数据包或匹配域名的 DNS 查询时选择性唤醒并将其他域名转至底层 DNS；空闲 worker 停止定时器（`nextWake == 0`），隐藏会话抑制 500 ms 推送，后台暂停界面重绘与详情轮询，`applyLoop` 防抖合并更新并用 `UpdateStatus` 更新通知，路由规范排序且双引擎并行启动，`tsengine` 接入 `NetMon.InjectEvent()` 并限制日志大小；受信任的 Wi-Fi 接入 `FLAG_INCLUDE_LOCATION_INFO`、`ACCESS_BACKGROUND_LOCATION` 授权引导及 `TrustedStayOff` 触发修复；共用页面使用“本手机”措辞。
- Android 双引擎并发连通与唤醒可靠性：将 VPN 地址收窄为主机前缀（IPv4 `/32`、IPv6 `/128`），避免 `table main` `/10` 路由污染；在 `internal/vpnmux/nat.go` 中实现按网络 IPv4/IPv6 与 ICMPv4 错误包源地址 NAT；使用非阻塞写（`MSG_DONTWAIT`）防止单个引擎阻塞他人；丢弃发往 `100.100.100.53` 的非 UDP/53 流量；补充跨子网 EasyTier 节点 `/32` 路由并从 Android DNS 中省略未路由的 EasyTier IPv6 地址；唤醒期间保留已保存路由，等待真实非中继 EasyTier 节点就绪后再标记唤醒与 DNS 就绪，并在唤醒后短暂重试 `NXDOMAIN`/`SERVFAIL`。
- 发布打包与文档：在 `.github/workflows/release.yml` 中加入 Android Beta APK（`easytier-mygo-<version>-android-arm64.apk`）构建与签名任务，更新 `README.md` 标明 Android、Tailscale 与“同一台电脑”为 Beta，并更新 APK 许可证声明。
- 设置：“同一台电脑”页面与 Tailscale 一样标注为 Beta。
- 设置表单：宽度小于 600 px 时，若行的标签与控件放不下，控件会移到标签下方。
- MyGo v0.11.1 / EasyTier v2.6.4 / Tailscale 1.106.4（2026-12-06 检查，未变；Tailscale 于 2026-12-04 从 1.106.3 迁到 1.106.4：LocalAPI 未变，fixture 已重新采集，实测检查通过，已加入 tested）。

## 0.4.2（2026-12-03）

- 同一台电脑（[same-computer.md](same-computer.md)）：当另一台运行 EasyTier MyGo 的电脑同时在本机的两个网络中时，无需配对即可识别为同一台电脑。每个 daemon 都有电脑 ID，并在其虚拟地址的 25880 端口上应答：对所询问的地址签名，并附上只有该网络成员才能生成的标签。特权助手询问其 TUN 网络上的节点，每 10 秒探测每条路径，并把本机发往任一地址的新连接分摊到可用的路径上（使用自己的网卡、用户态 TCP/IP 协议栈，并经所选网络重新建立连接；Linux 和 Windows；macOS 只显示）。网络停止后，它的地址仍可经由另一条路径访问。新增：设置 › 同一台电脑、节点列表中的“与 … 上的是同一台电脑”、`path-changed` 事件、`easytier-mygo-ctl computers`；本地 API `computers`、`PeerInfo.Computer`、`Settings.NoBalance` 与 `NoBalanceComputers`。已在 Linux 网络命名空间中验证（[platform-notes.md](platform-notes.md)）；Windows 只经过单元测试。
- Windows：当进程本身以完整管理员身份运行时（已提升，或像 CI 运行器那样关闭了 UAC；在那里 0.4.1 的默认所有者检查仍会拒绝测试管道），管道检查也接受由 Administrators 组拥有的管道。管理员本来就能控制这样的进程，因此不会让新的人进来；受限令牌永远不接受它。已有单元测试；管理员情形在 CI 上运行。
- `helper uninstall --purge` 已在真实助手上运行（WSL，[platform-notes.md](platform-notes.md)）：它会列出将被删除身份的网络，只有输入 `yes` 或带 `--yes` 时才继续。已修复：来自 `/dev/null` 的输入被当作终端，因此清除时会询问而不是提示使用 `--yes`（仍会拒绝）；Linux 上 `/run` 下的空 socket 目录现在也会删除。
- macOS 上的 Tailscale（[tailscale-upstream.md](tailscale-upstream.md)）：“保留构建工具”会保留“在本机构建”所用的 Go 工具链、Tailscale 源码和构建缓存，以后的构建只下载和编译有变化的部分（go.dev 有更新的稳定版 Go 时替换工具链；关闭该选项会删除它们；页面显示它们的大小）。“在这台 Mac 上构建新版本”让自动安装在本机编译最新的稳定版本，而不是下载 MyGo 构建。现在由这个开关决定：自动更新不再因为已安装的最新版本是在本机构建的就在本机构建。本地 API：`Settings.KeepTailscaleBuild`、`CoreUpdatePolicy.Build`、`Response.BuildTools`；命令行：`ts-keep-tools`、`ts-auto-build`。
- MyGo v0.11.1 / EasyTier v2.6.4 / Tailscale 1.106.3（2026-12-03 检查，未变）。

## 0.4.1（2026-12-03）

- Tailscale（Beta）设置：本机装有 Tailscale 自己的应用时，一行只读信息显示它的版本、是否在运行以及它的网络设备是否启用（`internal/systs`：Windows 服务及其卸载项，Linux 的软件包、程序和默认 socket，macOS 的应用、其网络扩展和 Homebrew 的 tailscaled；不运行、不启动、不改动任何东西）。比正在使用的版本更旧的发布版本会说明降级的限制。检测器的解析已有单元测试，该行已在所有语言下渲染；在 Windows 11 和 WSL Debian 上运行（都没有安装 Tailscale 自己的程序）时正确报告未安装（不会把助手的 `MyGo Tailscale` 适配器当成它）；macOS 检测已交叉编译，未实际运行。
- CI：Windows 管道检查接受由账户默认所有者拥有的管道（提升权限的进程为 Administrators 组，CI 运行器就是这样）；daemon 测试把状态放在短路径目录中，以满足 macOS 的 socket 长度限制；冒烟测试改为读取 0.4.0 新增 ENGINE 列之后的状态列。用户模式冒烟测试已在 WSL 上通过。
- macOS 上的 Tailscale（PLAN.md D1）：Tailscale 没有为 macOS 发布独立的 tailscaled，因此内核现在来自以下三处之一（[tailscale-upstream.md](tailscale-upstream.md)）：MyGo 构建（工作流 `tailscale-macos.yml` 每天用 Tailscale 打了标签的源码构建固定版本与最新稳定版本，进行代码签名并用发布密钥为包签名；“安装”会下载并校验它）、在本机构建（由 `internal/tsbuild` 用它自己下载的 Go 工具链在 Mac 上编译同一份源码；所有内容都放在一个临时目录中，结束后删除），以及复制 Homebrew 的 tailscaled（助手只能由管理员通过 `easytier-mygo-svc helper add-tailscale` 完成）。自动更新跟随正在使用的来源。本地 API：`Request.Build`、用于 Tailscale 的 `cores.add`；命令行：`ts-cores`、`ts-releases`、`ts-install`、`ts-build`、`ts-homebrew`、`ts-remove`。已验证：单元测试（签名、未构建的版本、来源、隔离环境）；`tools/tsbuild` 在 WSL 上为两种 Mac 架构构建了 1.106.3，用临时密钥签名的包按 macOS 的方式通过内核管理器安装成功，换用其他密钥时被拒绝；“在本机构建”通过一个临时 Linux daemon 的 API 运行（3 到 4.5 分钟，Go 由 daemon 下载，`tailscale version` 为 1.106.3 并带 Tailscale 的提交号，没有留下临时目录，daemon 状态目录之外没有写入任何东西）；macOS 页面按各来源渲染正常。尚未在 Mac 上运行，工作流也尚未在 GitHub 上运行。
- 未安装 Tailscale 内核时用 Tailscale 添加网络（M2.8）：在 WSL 中对一个没有内核的临时 daemon 运行；“创建”下载了 1.106.3，校验后启动网络，显示“需要登录”。已修复：Tailscale 标签页名称为空时提示填写“网络名称”，而该页并没有这一项；现在只提示填写名称。
- 测试中编造的 Tailscale 密钥分成两段书写，密钥扫描不再报告它们；GitHub 关于它们的四条报告已按“用于测试”关闭。
- MyGo v0.11.1 / EasyTier v2.6.4 / Tailscale 1.106.3（2026-12-03 检查，未变）。

## 0.4.0（2026-12-03）

- 设置：引擎页面改名为 EasyTier 和 Tailscale（Beta）。内核自动更新可以在选定的小时内进行（“安装时间”，与应用自身的相同），也可以在任意时间进行；两个引擎和应用在同一小时时，先 EasyTier，再 Tailscale，应用的自动安装等到没有内核更新正在运行或即将到期时才进行（`cores.updates` 报告 `running` 和 `next`；`easytier-mygo-ctl auto-update … [any|HOUR]`）（[architecture.md](architecture.md)）。时间安排与等待已有单元测试；已由界面测试渲染；在 WSL 的临时 daemon 上，用命令行设定小时后，`cores.updates` 报告下次检查在该小时，且在该小时之外没有下载任何东西。
- 引擎模型：每个网络记录自己的引擎（`profiles.Profile.Engine`，已有网络为 EasyTier），worker 通过 `supervisor.Engine` 驱动它，本地 API 报告它（`NetworkStatus.Engine`）。EasyTier 网络的行为不变。
- `internal/tailscaleadapter`：tailscaled 的 LocalAPI 客户端，已在 tailscaled 1.104.7 上验证（[tailscale-upstream.md](tailscale-upstream.md)）；Tailscale 的 BSD 声明写入 `resources/NOTICE`。
- 内核管理支持 Tailscale 内核：从 pkgs.tailscale.com 安装某个版本，经官方公布的 SHA-256 与分发签名校验（根密钥固定在 `third_party/tailscale.json`）；Linux 用压缩包，Windows 用 MSI 并以 `msiexec /a` 解包；各版本并存以便回滚。已用 1.104.7 在 Windows（arm64 MSI）与 Linux（arm64 压缩包）上验证。`tools/deps check` 会报告 Tailscale。
- Tailscale 网络（引擎 `tailscale`）：每个网络一个自己的 tailscaled，有自己的状态、socket 或管道以及端口；用户态模式无需权限，TUN 模式仅在助手中（每台电脑一个，不与 Tailscale 自己的应用并存）；一份小的 TOML 文档（`internal/tsdoc`），其首选项由 daemon 强制执行，支持应用与回滚；按后端状态判断健康（登录过程绝不触发重启）。身份受到保护（`internal/tsstate`）：从不用 TPM 加密，登录后、密钥变化后和更换内核前备份，从备份恢复而不会变成新节点，切换运行方式时迁移（而不是复制）。网络运行在固定的或最新的 Tailscale 版本上；内核请求按引擎区分；`easytier-mygo-ctl tailscale …`。Windows 上使用无人值守模式，否则 tailscaled 会在请求之间丢掉首选项。已在 WSL Debian 13 与 Windows 11（arm64）上验证，未登录。
- Tailscale 登录与账户：`tailscale.login`（登录 URL，或从标准输入读取的 auth key；不会替换待处理的 URL；支持强制重新认证；等待管理员批准）和 `tailscale.logout`（同时取消待处理的登录，并删除身份备份）。URL 和 key 绝不进入状态、日志或事件；拒绝 OAuth 客户端密钥。每个网络的账户（状态、登录名、tailnet、节点名、密钥到期时间、控制服务器）都在其状态中。自定义控制服务器（例如 Headscale，`control_url`，仅 HTTPS）在下次登录时生效。`easytier-mygo-ctl tailscale login | logout | accounts | hostname`。已在 WSL Debian 13 上登录维护者的 tailnet 验证；已登录的夹具已脱敏。
- tailnet 接入 MyGo DNS：已登录的 Tailscale 网络的节点获得 `mygo.internal` 名称，其 MagicDNS 名称和额外记录由 MyGo DNS 应答，其分流 DNS 被转发（用户态网络经它自己的 tailscaled，TUN 网络直接发往服务器，含 DNS-over-HTTPS），从不经过 `100.100.100.100`；用户规则优先，两个 tailnet 声明同一后缀即为冲突，`mygo.internal` 下的名称不会被占用。可选一个 tailnet 应答其他所有名称（`tailnet_upstream`，默认关闭）。登录和登出会立即更新名称。已用 WSL 上已登录的用户态网络验证。
- 整台计算机只用一个出口节点，跨引擎：这个选择保存在 `<state>/exit.json`，从不写进文档。Tailscale 网络通过出口节点首选项获得它（仅 TUN 网络），EasyTier 网络通过其内核启动用的副本获得它（其他网络启动时都不带 `exit_nodes`）；只有被选中的网络可以掌管出口路由。0.3.x 中恰好一个网络经出口节点路由时保留它；有多个时交给用户选择，并给出说明。当 tailnet 出口节点承载流量时，其他名称经它的 DNS 代理解析。`exit.list` / `exit.set`，`easytier-mygo-ctl exit list | use | off`；GUI 的“用作出口节点”设置这个选择。已在 WSL 上用已登录的用户态网络验证（列出候选、选择其中一个因仅代理被拒绝、清除选择）；经出口节点的实际路由尚未运行。
- Tailscale 网络的界面（[gui.md](gui.md)）：“添加网络”可选 EasyTier 或 Tailscale（没有已安装的 Tailscale 时下载一个已测试的版本，然后连接并登录）；登录对话框（设备名称、浏览器或 auth key、控制服务器警告、带“复制”和“打开”的链接）；需要登录、自定义控制服务器和密钥即将过期的提示条；Tailscale 表单与未连接时的摘要；tailnet 节点显示直接、节点中继与 DERP；“设置 › Tailscale”（带登录与登出的账户、版本）和“设置 › 出口节点”（本机跨网络唯一的出口节点）。已由界面测试以四种语言和两种主题渲染；尚未对运行中的 daemon 实际操作。
- 按引擎的内核更新（PLAN.md D6）：EasyTier 与 Tailscale 各有更新渠道（稳定版或预发布版）和无人值守安装，默认关闭。开启时 daemon 每天安装该渠道的最新版本，确认它重启的每个网络，有网络失败时回退（Tailscale：所有已迁移的网络连同身份一起回退，并删除新版本）；被回退的版本在出现更新的版本前会被跳过。关闭时，界面的每日检查跟随该渠道，并且现在也会通知更新的 Tailscale。“设置 › EasyTier 内核”和“设置 › Tailscale”显示策略和上次自动更新；`cores.updates`，`easytier-mygo-ctl updates | auto-update`。已在 WSL 上用临时 daemon 验证（Tailscale 1.104.7 → 1.106.3，从预发布渠道安装 EasyTier v2.7.1）；也做了真实回退（M2.10，见下）。
- Tailscale 与 MyGo、EasyTier 一样跟随稳定版：有较新版本时 `tools/deps check` 的 `-strict` 失败，`tools/deps update` 固定到它。已迁到 1.106.3（已测试：重新采集 LocalAPI fixture，Linux 与 Windows 上的适配器与安装实测，已登录的测试网络迁到该版本）。
- 第 2 阶段验收（M2.10），在 WSL Debian 13 与 Windows 11 arm64 上：两个 Tailscale 网络登录两个不同的 tailnet，旁边有两个 EasyTier 网络，全部已连接；状态、socket 或管道以及端口各自独立；各 tailnet 的 DNS 名称互不混用；tailscaled 进程被结束和 daemon 重启后账户都保留；路由不变。真实的更新失败会回退两种引擎（Tailscale 连同身份）。修复：内核更新失败后，即使失败的版本已退出，之前的版本现在也会立即启动；此前网络会一直处于失败状态，直到恢复重启，并且会用掉一次恢复机会。在 WSL 的助手中：Tailscale 以 TUN 模式运行，身份迁入并迁出，每台电脑一个 TUN 的限制生效，经 tailnet 出口节点的路由与 DNS，一个 EasyTier TUN 网络及其无人值守更新；卸载后没有留下任何东西。Windows 上的 TUN 仍待运行（[platform-notes.md](platform-notes.md)）。`run-modes.md` 不再声称 EasyTier 设备使用 `etm` 前缀：除非文档设置了 `dev_name`，设备由内核命名。
- 通过 Tailscale 获取 Let's Encrypt 证书（M3.1）：`issuer` 为 `tailscale` 的证书任务从网络的 tailscaled 获取本节点自己的 `<host>.<tailnet>.ts.net` 证书（`tailscaleadapter.Client.CertPair`），连同 Let's Encrypt 的证书链一起写入；仅限使用 Tailscale 控制服务器的 Tailscale 网络，仅限其状态提供的名称（`tailscale.cert_domain`）；续期跟随 tailscaled，失败后有限次重试；`cert job-set -issuer tailscale` 会显示公开日志提示。（[certificates.md](certificates.md)）。已在 WSL 测试节点上对 Let's Encrypt 实际运行：约半分钟由 Let's Encrypt 签发，仅含节点自己的名称，完整证书链可以验证，私钥匹配；无变化的检查不改动文件，强制检查会重写文件并运行命令；其他网络的任务和额外名称会被拒绝。这次运行发现了两个问题，现已修复并有回归测试：守护进程重启后，仍在启动的网络被算作失败并等待一小时；主动请求的检查也要等完这段时间。现在只有自动检查会退避，网络停止或正在启动都不算失败。
- 界面中 Tailscale 网络的证书（M3.2）：证书对话框提供“签发者”，默认 Let's Encrypt（Tailscale），也可选本机的证书颁发机构；选择 Let's Encrypt 时显示 Tailscale 提供的名称和公开日志提示，而不是名称、地址和有效期。只要存在 Tailscale 网络，没有证书颁发机构时也可以添加证书；每张证书显示签发者，失败后显示下一次重试的时间。`tailscale accounts` 会显示 HTTPS 证书是否开启（[gui.md](gui.md)）。
- Headscale（M2.5，2026-12-03）：两个测试节点登录到 WSL 容器中的 Headscale 0.29.8，一个用 auth key，一个经登录 URL；在那里 Let's Encrypt 证书会被拒绝。已修复：只给 auth key 时新节点永远不会登录；现在把 key 交给 tailscaled 后会再请它登录，与 `tailscale up` 一样（[tailscale-upstream.md](tailscale-upstream.md)）。使用自定义控制服务器时，`tailscale accounts` 不再显示 HTTPS 证书关闭。也在界面中操作过（新建、控制服务器、经浏览器和 auth key 登录、登出）；界面中修复了：添加网络后登录对话框的标题、账户未知时就显示“已登录”（现在显示“正在完成登录”）、对不会过期的密钥给出过期建议，控制服务器一栏现在说明本机回环地址可以不用 HTTPS。
- 节点列表：“排序”菜单（名称、状态、地址、EasyTier 延迟），Tailscale 网络还可“隐藏离线节点”；对所有网络都会记住（[gui.md](gui.md)）。已修复：点击包含表单的对话框（证书、添加网络、DNS、登录）外部会关闭它并丢掉已输入的内容；现在只有 ×、“取消”和 Escape 会关闭它。过长的 tailnet 名称会超出信息块，过长的标题栏副标题会截断网络名称：放不下的文字现在以“…”结尾。已由界面测试渲染；排序已有单元测试。
- Windows 上的修复：在运行方式之间迁移的 Tailscale 网络回来时显示未登录，因为 tailscaled 会隐藏属于其他账户的配置文件。现在每次启动都把已登录的配置文件交给 daemon 的账户，回来的是同一个节点；被 0.3.9 弄成未登录的网络会在下次启动时恢复（[run-modes.md](run-modes.md)）。已用状态文件做单元测试；尚未对已安装的助手运行。
- 免授权方式下的证书：“设置 › 证书”以只读方式显示助手的证书颁发机构和证书，并说明它们在这种方式下不会续期；仍可导出它们的证书颁发机构。助手现在只在其daemon处于使用中时续期，而不是仅仅保持运行时（[certificates.md](certificates.md)）。已由界面测试渲染；续期条件已有单元测试。
- 跨网络的底层绕行（M3.3）：当 EasyTier 出口节点承载本机流量时，其他运行中网络的节点和直连连接与出口网络自己的节点一样继续走物理路径（[configuration.md](configuration.md)）。已有单元测试；尚未运行（需要 EasyTier 出口节点）。
- 路由重叠（M3.3）：运行中 TUN 网络的网段（它自己的、Tailscale 的、其他节点共享的子网）与本地网络或另一个运行中网络重叠时，会在其状态（`NetworkStatus.Overlaps`）、网络页面和 `easytier-mygo-ctl list` 中报告；不拒绝、也不更改任何东西（[configuration.md](configuration.md)）。已在 WSL 上用临时的 root daemon 运行。
- 修复：切换回「免授权」时，如果用户 daemon 中还留着之前迁移时留下的 EasyTier 网络，Tailscale 网络（连同身份）会留在助手中；之后带 `--purge` 移除助手会删除这些设备。现在它们总会迁移（[run-modes.md](run-modes.md)）。已有回归测试；尚未用已安装的助手运行。
- `helper uninstall --purge` 会列出将被删除 Tailscale 身份的网络，并要求输入 `yes`（或带 `--yes`；没有终端时不带 `--yes` 一律拒绝）（M2.4，[run-modes.md](run-modes.md)）。已有单元测试；尚未对已安装的助手运行。
- MyGo v0.11.1 / EasyTier v2.6.4 / Tailscale 1.106.3（2026-12-02 检查；MyGo 已更新，其界面迁移无改动；2026-12-03 再次检查，未变）。

## 0.3.7（2026-12-01）

- Windows：修复当 `DnsPolicyConfig` 中存在字典序排在 MyGo 之前的冲突 NRPT 规则（例如残留的 EasyTier MagicDNS `.et.net` 规则）时，MyGo DNS 的 `.mygo.internal` 与反向区域被 Windows 整条丢弃的问题。现在每个正向区域与接管全部 DNS 的 `.` 各自单独成一条 NRPT 规则，反向区域另按每条最多 50 个分组，键名前缀改为带前导零的 `{00000000-5b7f-4e2a-9c1d-e7a5…}`，同时继续清理旧前缀 `{6d3c8e1a-5b7f-4e2a-9c1d-e7a5…}` 的键。已在存在 EasyTier MagicDNS 残留规则的 Surface Laptop（Windows 11）上验证通过。
- MyGo v0.11.0 / EasyTier v2.6.4（2026-12-01 检查）。

## 0.3.6（2026-12-01）

- Windows：MyGo DNS 规则现在会生效。助手写入了 NRPT 规则，但 DNS 客户端没有重新读取（`ipconfig` 不会重新加载 NRPT），因此在部分电脑上名称只能在应用内解析。助手现在每次修改后都会刷新计算机策略（`RefreshPolicyEx`）。
- 网络在 MyGo DNS 中的标签默认跟随网络名称，因此重命名网络时其名称随之改变。在“设置 › DNS”或用 `dns label` 设置的标签保持不变；清空后重新跟随名称。0.3.5 根据名称保存的标签会在启动时清除。
- 测试：DNS 监听在第一次之后改用随机端口，因为 Windows 会成段保留 TCP 端口。
- MyGo v0.10.0 / EasyTier v2.6.4（2026-12-01 检查，未变）。
## 0.3.5（2026-11-30）

- MyGo DNS（`internal/dnsmanager`，[dns.md](dns.md)）：所有运行中网络共用一个解析器。每台电脑获得 `<host>.<network>.mygo.internal` 名称（每个网络一个标签，唯一且重命名后保持不变），虚拟地址提供反向记录。配置开启 `accept_dns` 的网络保留 `<host>.et.net` 名称，按记录逐条解析，其他 `et.net` 名称（`www.et.net`）照常转发到上游。两个节点占用的名称不予解析，并显示为冲突；旧名称绑定到它的网络。别名、转发规则、自定义上游服务器和“接管全部 DNS”均为可选。转发的应答会缓存；服务器依次询问，间隔 300 毫秒；重绑定的应答会被丢弃。
- 系统 DNS 路由只由特权助手设置：Linux 通过虚拟接口 `etmdns` 使用 systemd-resolved，Windows 使用 NRPT 规则，macOS 使用 `/etc/resolver` 文件。有网络运行时生效，并在以下时机移除：daemon 停止时、崩溃后的下一次启动时、Linux 单元的 `ExecStopPost=… dns-cleanup`，以及 `helper uninstall`。
- MyGo DNS 接管期间，内核用投影副本以 `accept_dns = false` 启动（`supervisor.Config.Project`、`<state>/run/<id>/core.toml`），用户的配置不变。开启或关闭 MyGo DNS 时，受影响的网络重启一次。证书在保留旧名称的同时加入 MyGo 名称。
- 本地 API（仍为版本 2）：`dns.status`、`dns.set`、`dns.query`、`dns.bind` 与 `dns.label`（写权限）；`NetworkStatus.DNSZone`、`PeerInfo.DNSName` 与 `PeerInfo.IPv6`；`easytier-mygo-ctl dns …`。适配器读取路由的虚拟 IPv6（`ipv6_addr`），并修复了 `interface_ipv6s` 的解码。
- 界面：设置 › DNS（状态、开关、网络及其名称和重命名、冲突、服务器与规则、查询）；节点行复制 MyGo 名称（`en`、`zh-Hans`、`zh-Hant`、`ja`）。
- 多内核规划的 Phase 0：上游调研（EasyTier `accept_dns`、Tailscale 多实例、LocalAPI、发布资产、各系统按域名分流 DNS）记录在 `PLAN.md` 中。
- 已验证：在装有 Debian 13 与 systemd-resolved 的 Intel NUC 上用真实 TUN 网络验证；在 Windows 11 ARM64 上验证 NRPT 适配器（[platform-notes.md](platform-notes.md)）。
- MyGo v0.10.0 / EasyTier v2.6.4（2026-11-30 已检查，无变化）；UPX v5.3.1。
## 0.3.4（2026-11-28）

- 修复 Linux 出口节点路由解析（`internal/exitroute`）：`parseNetlinkRoute` 现在为传给 `syscall.ParseNetlinkRouteAttr` 的消息补齐 `Header.Type = unix.RTM_NEWROUTE`，解决此前因 `EINVAL` 静默丢弃全部内核 IPv4/IPv6 路由、导致 Linux 无法下发出口分流与绕行路由的问题。新增 netlink 报文解析回归测试（`TestParseNetlinkRoute`），并加强 `TestDefaultBackendListSmoke` 在 Linux 上断言至少读到一条 IPv4 路由。
- MyGo v0.10.0 / EasyTier v2.6.4（2026-11-28 已检查，无变化）；UPX v5.3.1。

## 0.3.3（2026-11-28）

- 出口节点操作系统路由管理（`internal/exitroute`）：在启用虚拟网卡的网络配置了 `exit_nodes` 且开启自动接管（默认开启，可按网络关闭）时，特权助手会通过虚拟网卡托管双半段默认路由（`0.0.0.0/1` 与 `128.0.0.0/1`）以及底层对端节点的 `/32` 物理网关绕行路由，同时保留原有 `0.0.0.0/0` 路由与对端 `proxy_cidrs`。支持 8 秒离线 fail-open 宽限期、单网络互斥租约（`daemonExitLease`）与基于 `exitroute.json` 的启动残留路由清理，并提供 Windows（`iphlpapi.dll`）、Linux（`NETLINK_ROUTE`）与 macOS（`netstat`/`route`）纯 Go 后端。
- 配置校验、本地 API 与命令行：`configdoc.ParseExitNodes` 拒绝 `exit_nodes` 中的 `/掩码` CIDR 写法及非 IP 项；`profiles.Store.SetExitAutoRoute` 持久化单网络自动接管开关（`ExitAutoRouteOff`）；`localapi` 新增 `ExitNodeStatus`、`ExitTestResult`、`PeerInfo.ExitNode`、`network.exit-auto-route` 与 `network.exit-test`（以及 `easytier-mygo-ctl exit-auto-route` / `exit-test`）。
- 界面与多语言：新增出口节点状态提示条（生效时带 **测试出口** 与 **编辑**，并针对 `peer-offline`、`no-tun`、`mini`、`no-route`、`conflict`、`route-failed` 给出原因与快捷操作）、IPv6 旁路与本机提供出口提示、节点列表标签（`出口节点` / `提供出口`）及右键 **设为出口节点** / **取消作为出口节点**、未连接摘要展示、侧边栏 `出口` 标记，以及编辑页自动接管开关与即时校验（`en`、`zh-Hans`、`zh-Hant`、`ja`）。
- MyGo v0.10.0 / EasyTier v2.6.4（2026-11-28 已检查，无变化）；UPX v5.3.1。

## 0.3.2（2026-11-28）

- 修复 Windows 切换运行方式卡死与不生效问题（#4）：移除隐藏 PowerShell `Start-Process` 提权路径，改为直接调用绑定 GUI 窗口句柄的 Win32 `ShellExecuteExW`（`runas`），使 UAC 弹窗前台显示、通过 `ERROR_CANCELLED` 跨系统语言识别取消授权、严格上报非零退出码，并支持超时取消，不再无限转圈。
- 用户态 daemon 停止与切换协调：`userDaemon.stop` 现在通过本地 socket 发送 `RequestShutdown`（修复 Windows 使用 `--parent-pid` 导致关闭管道无效的问题）并在超时后兜底结束进程；`connectLoop` 在模式切换期间暂停重连，切换完成后立即重连。
- Windows 特权助手安装与启动完善：`switchMode` 在助手已安装但未运行（`!Active`）时触发安装/恢复，并等待 `ctl.sock` 实际就绪；`helper.Install` 兼容 `StopPending`、重装时恢复服务配置、等待服务 socket 就绪，消除 `icacls`/`version` 控制台闪窗，并将服务日志写入 `%ProgramData%\EasyTier MyGo\state\helper.log`。
- “设置 › 运行方式”现在在面板内直接内联显示切换或助手报错，不再被设置页遮罩挡住。
- MyGo v0.10.0 / EasyTier v2.6.4（2026-11-28 已检查，无变化）；UPX v5.3.1。

## 0.3.1（2026-11-27）

- 内置 EasyTier 内核回退至最新稳定版 `v2.6.4`（因 `v2.7.1` 在 Windows 上出现 WinTun 创建超时回归）；测试仍保留覆盖 `v2.7.0` 与 `v2.7.1` 适配器夹具。
- 内核日志（`core.log`）：完整版内核现在以 `--console-log-level error` 运行，`coreLog` 过滤掉 `INFO` 等非 `ERROR` 记录并原地严格限制单个 `core.log` 上限为 10 MiB（不再保留 `.1` 轮转文件），启动时自动收缩历史超大日志。
- Windows 特权助手自更新（`SelfUpdate`）现在先停止运行中的内核并等待 2 秒后再退出重启，避免 Job Object 直接强杀内核并立即与重启后的新内核冲突。
- GUI：重连 daemon 会话时替换先前的事件与流量历史，不再在助手重启后重复追加。
- MyGo v0.10.0 / EasyTier v2.6.4（由 v2.7.1 回退，2026-11-27 检查）；UPX v5.3.1。

## 0.3.0（2026-11-27）

- 为 MagicDNS 名称提供 HTTPS 证书（[certificates.md](certificates.md)）：daemon 运行一个私有证书颁发机构（生成 ECDSA P-256 或 RSA，或导入已有的；可导出证书，或连同私钥一起导出），为网络的 MagicDNS 名称、主机名和虚拟 IP 以及你自己的名称保持服务器证书有效（SAN 支持通配符和 IP，默认 90 天，最长 397 天）。文件（`cert.pem`、`fullchain.pem`、`key.pem`）原子写入你选择的文件夹；证书在启动时、每 6 小时以及网络名称或地址、CA 变化时续期；续期后运行的命令（例如 `caddy reload`）只在写入新证书后带超时运行，命令失败不会撤销证书。
- 应用中的“设置 › 证书”，以及终端中的 `easytier-mygo-ctl cert …`。让这台电脑信任 CA 是一条要以管理员身份运行的命令（提权时由 `cert trust install` 运行）；应用从不为此请求管理员权限，daemon 也从不修改系统信任库。
- 在特权助手中，证书自选的文件夹或命令需要管理员批准（`easytier-mygo-svc helper approve-cert`；应用在保存时请求一次授权），每次写入或运行命令前都会再次检查；命令以管理员身份运行。
- 本地 API：在协议版本 2 内新增 `cert.*` 请求（写权限级别）。
- MyGo v0.10.0 / EasyTier v2.7.1（2026-11-27 已检查，无变化）。
## 0.2.5（2026-11-21）

- 内置 EasyTier 内核由 v2.6.4 更新为 v2.7.1（上游在 GitHub 上仍将 2.7.1 标为预发布）；在 v2.7.1 上重新采集适配器夹具（保留 v2.6.4 与 v2.7.0 夹具），并将 v2.7.1 标为已测试。
- 内置 EasyTier 版本高于 GitHub 最新正式版 tag 时，`tools/deps check` 显示 `ahead of latest`，不再使 `-strict` 失败。
- MyGo v0.10.0（由 v0.7.1 更新）/ EasyTier v2.7.1（由 v2.6.4 更新，2026-11-21 检查）；更新 Go 模块依赖。

## 0.2.4（2026-10-28）

- 为 EasyTier 2.7.0 做好准备（内置内核仍是 v2.6.4；2.7.0 仍是预发布）：表单可以读写 2.7 的 VPN 入口（具名客户端）、`tcp_stun_servers`、`socket_mark` 和“优先使用已有中继”（在 2.7 内核上提供）；编辑器会指出网络所用内核版本会拒绝或忽略的设置。v2.7.0 现已标为已测试。
- 修复：应用已保存的文档时，用的是后备内核而不是所选内核来检查，因此 2.7 的文档可能被错误的版本拒绝（或 2.6 的文档被错误接受）。
- EasyTier mini，可选，从不内置：在“设置 › EasyTier 内核 › EasyTier mini”中下载（连同同一发布的 `easytier-cli`，两者都经校验）。网络编辑器中的“创建 mini 副本”会新增不含 mini 所忽略设置的 “<名称> (mini)”，原网络保留作为备份；mini 副本运行在最新的 mini 上，同一时间一个，其编辑器会标出 mini 不支持的项。`easytier-mygo-ctl` 新增 `mini-releases`、`install-mini` 与 `mini-copy`。
- MyGo v0.7.1 / EasyTier v2.6.4（2026-10-28 已检查，无变化）。

## 0.2.3（2026-10-28）

- macOS：登录时打开现在会在托盘中启动。登录项启动时没有命令行参数，而界面在 macOS 能告知之前就询问是否为登录时打开，所以窗口总会打开。
- 应用更新可以自动安装：关于与更新 › 自动安装更新——关闭（默认）、空闲时（15 分钟未使用键盘或鼠标），或每天在所选的那一小时内。窗口关闭到托盘时安装的更新，重启后仍在托盘中。
- MyGo v0.7.1（由 v0.6.4 更新）/ EasyTier v2.6.4（2026-10-28 已检查，无变化）；打包用 UPX v5.3.0。

## 0.2.2（2026-10-25）

- 首次运行引导：电脑采用统一视角，固定从左前上方看、不带透视、画得更大，系统标志端正地平放在顶面（Apple 标志略大），阴影更柔和。Windows Dev Kit 与 Mac mini 不再画接口；Linux 迷你主机保留凹槽，改画在可见的两个面上。电脑下方的文字和“虚拟网卡”标签相应下移。
- MyGo v0.6.4 / EasyTier v2.6.4（2026-10-25 已检查，无变化）。

## 0.2.1（2026-10-25）

- 首次运行：一段六步的引导取代了欢迎页——虚拟网卡、三种运行方式并排对比、开机与登录、保持在线，最后做出选择。每一步都有动画插图：本机以透视画成 Windows Dev Kit、Mac mini 或迷你主机，顶面印着所运行系统的标志。“跳过”以“免授权”方式开始；在“设置 › 运行方式 › 重看引导”中可以再看一遍。引导中可以设置“登录时打开”和界面语言。
- MyGo v0.6.4（由 v0.6.3 更新；Go 1.27.3）/ EasyTier v2.6.4（2026-10-25 已检查，无变化）。

## 0.2.0（2026-10-24）

- 新界面：侧边栏画在窗口材质上（Windows 11 用 Mica，macOS 用侧边栏材质），内容是一个浮起的小窗，它的标题栏就是窗口的标题栏。0.1.7 的标题栏条已移除；Windows 的窗口按钮画在标题栏里，macOS 的红绿灯按钮位于侧边栏上方，Linux 保留桌面自己的按钮。
- 侧边栏：网络带图标块和状态点，底部有活动记录、浅色/深色切换、设置和运行方式；可收成图标栏。
- 网络小窗：标题栏中有编辑和连接/断开；未连接的网络显示其配置（绝不包含密钥）；没有当前数据时只显示“没有当前数据”。后台服务的问题以卡片显示在标题栏下方。
- 编辑与添加网络：每个字段一行并带一句说明，标题栏中有“表单 | TOML”和“保存 / 保存并应用”，“删除网络”在最后。日志改为按天分组的活动记录。
- 设置改为盖住窗口的面板，带搜索，并重新分组：偏好 › 常规；本机 › 运行方式、EasyTier 内核；EasyTier MyGo › 关于与更新（“高级”并入其中的“诊断”）。
- 首次运行：运行方式是可选择的图块，只有一个“继续”按钮。
- MyGo v0.6.3（由 v0.6.2 更新）/ EasyTier v2.6.4（2026-10-24 已检查，未变化）。

## 0.1.7（2026-10-22）

- 窗口标题栏成为界面的一部分：顶部一条带应用标签的标题栏条代替系统标题栏，系统的窗口按钮位于其中（macOS 上是红绿灯按钮；Windows 上是带贴靠布局的标题按钮）。拖动标题栏条可移动窗口，双击可最大化，全屏时隐藏。
- 托盘：图标颜色随深色或浅色的菜单栏、任务栏变化。
- Linux：`.deb` 与 `install.sh` 不再需要 WebKitGTK（MyGo 的 `linux.webview`）。
- MyGo v0.6.2（由 v0.5.5 更新）/ EasyTier v2.6.4（已检查，未变化）。

## 0.1.6（2026-10-17）

- macOS：重新安装特权助手（“更新特权助手”横幅）后，助手可能没有运行：`launchctl bootout` 在旧任务移除之前就返回，随后的 `bootstrap` 失败。现在安装会等待旧任务结束并重试；已安装但未运行的助手会显示带“启动特权助手”的横幅。
- macOS：助手按代码签名自更新（新的可执行文件必须满足已安装副本的指定要求），因此此后的更新无需管理员批准。更新 0.1.5 及更早的助手还需批准一次。
- 网络页：没有来自后台服务的当前数据时，状态显示为“未知”，并隐藏流量、信息块和节点，而不是继续显示最后上报的“已连接”。
- MyGo v0.5.5 / EasyTier v2.6.4（已检查，未变化）。

## 0.1.5（2026-10-17）

- macOS：应用改用维护者的 Apple Development 证书（Team ID `982C6JDNCS`）签名，不再是 ad hoc 签名，因此 macOS 会在更新后保留隐私授权。从更早版本首次更新时会再请求一次。应用仍未经过公证：下载的副本需要移除一次隔离属性（[platform-notes.md](platform-notes.md)）。
- macOS：更新特权助手需要管理员批准，因为代码签名改变了其构建包清单所覆盖的文件。
- MyGo v0.5.5 / EasyTier v2.6.4（已检查，未变化）。

## 0.1.4（2026-10-16）

- 节点列表：机器风格的主机名显示为友好名称（`macbook-pro` → MacBook Pro，`Intel-NUC8i5BEH` → Intel NUC8i5BEH）；行的提示文字是原始主机名。
- 节点列表：主机名指向已知厂商、产品线、操作系统或服务商（Apple、Intel、Linksys、Windows 等）时，头像显示该厂商的标志；内置 63 个标志，来源见 `internal/gui/assets/logos/SOURCES.md`。
- 节点列表：右键点击节点可复制其 IP 地址、MagicDNS 名称（开启 `accept_dns` 时）或主机名；鼠标悬停时地址旁会出现复制按钮。
- 安全：特权助手的签名自更新先校验用户可写应用文件夹中的包，再重新读取其中每个文件来复制，因此以同一用户身份运行的程序可以在两次读取之间换入自己的二进制，使其被安装并以 root/SYSTEM 运行。现在助手只读取每个文件一次，并安装它所校验的那些字节（Windows、macOS、Linux）。
- MyGo v0.5.5 / EasyTier v2.6.4（已检查，未变化）。

## 0.1.3（2026-10-16）

- macOS：关闭窗口到托盘时也会隐藏程序坞图标；可在“设置 → 通用”中关闭。最小化时保留程序坞图标。
- 网络表单显示实例 ID：为空或缺失时换成新的 UUID，并有按钮重新生成。新建网络时也会生成一个。
- MyGo v0.5.5 / EasyTier v2.6.4（已检查，未变化）。

## 0.1.2（2026-10-16）

- 应用可从 GitHub 自行更新：每日检查（可关闭），以及“设置 → 关于”中的“检查更新”；更新经过签名（`MYGO_UPDATER_PRIVATE_KEY`），按需就地安装。软件包管理器安装的版本仍由它更新。
- Windows：特权助手误以为自己没有特权，拒绝所有带虚拟网卡的网络（“需要特权助手”）；现在改为检查进程令牌。向助手添加自定义内核也有同样的问题。
- 窗口底部的错误提示看不见（文字颜色未设置）；现在是红底白字。
- 不是 UUID 的 `instance_id` 会先被指出，而不是由内核不说明原因地拒绝。
- 更换了构建包签名密钥（`internal/bundlesig/release.pub`）：0.1.0 与 0.1.1 的助手只认旧密钥，因此把它们更新到 0.1.2 时需要一次管理员授权。
- MyGo v0.5.5 / EasyTier v2.6.4（已检查，未变化）。

## 0.1.1（2026-10-16）

- Windows：应用安装在含空格的路径下（默认的 `…\Programs\EasyTier MyGo`）时，从 GUI 安装特权助手会失败：管理员命令把构建包路径拆开了。现在参数按 Windows 命令行规则加引号。
- 欢迎页会显示运行方式选择失败的原因，而不是没有任何反应。
- MyGo v0.5.5 / EasyTier v2.6.4（已检查，未变化）。

## 0.1.0 — 重构后的首个版本（2026-10-16）

- 重置基线：删除继承的测试、测量脚本、验收文档和 ACL 编辑引擎；重写文档。
- 标识改为 `com.yuanzhe.easytiermygo`，模块改为 `github.com/YuanZhe-99/Easytier-MyGo`。
- MyGo v0.5.5 / EasyTier v2.6.4（2026-10-16 检查）。
- 获取 EasyTier 发布二进制时解除 UPX 压缩（每次 CLI 调用的 CPU 从约 250 ms 降到 3 ms）。
- 新运行时：网络存储、带应用回滚的每网络监管器、带会话的本地 API v2、运行方式（免授权/随界面/后台）以及 Linux 特权助手。
- 主动启动后的健康宽限期从 45 s 降到 15 s。
- 新 GUI：带实时流量图的仪表盘、含连接详情的节点列表、表单与 TOML 编辑、运行方式、内核管理、托盘、四种语言、浅色与深色主题。
- 安装包：Linux tar.gz 与 `.deb`、Windows 安装程序与便携 zip（x64、ARM64）、macOS 磁盘映像；签名的构建包让特权助手无需弹窗即可自更新。
- macOS 与 Windows 后端：已实现，CI 冒烟测试使用 `no_tun` 网络；已在真机验证（Apple M1 上的 macOS 27，包括 TUN 下的助手；Windows 11 ARM64 上的用户态 daemon 与助手，`no_tun`）。
- 尚未包含：结构化 ACL 编辑器、TCP/DNS 探测、持久化流量历史、监视外部内核。
- 内核管理：选择内置内核、下载官方版本（按需包含预发布）或添加自定义构建；内置 upx 5.2.1；适配器可读取 v2.6 与 v2.7 的输出。
