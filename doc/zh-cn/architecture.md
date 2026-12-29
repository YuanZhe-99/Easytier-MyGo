# 架构设计

EasyTier MyGo 将非特权的用户交互界面与后台网络生命周期管理清晰解耦：无状态的原生图形界面与命令行工具通过本地 IPC 套接字连接后台守护进程，由守护进程统一托管 EasyTier 与 Tailscale 引擎、执行健康探针与有限恢复、提供 MyGo DNS 与出口路由管理，并签发本地 TLS 证书。

## 进程拓扑

| 进程 | 二进制 | 运行身份 | 核心职责 |
|---|---|---|---|
| **GUI** | `easytier-mygo` | 当前普通用户（绝不提权） | 主窗口、托盘快捷面板、首次启动引导与设置面板。纯本地 API 客户端，自身不持有网络权威状态。 |
| **Daemon** | `easytier-mygo-svc` | 当前用户（免授权）或 `root` / `LocalSystem`（特权助手） | 管理网络配置，为每个已连接网络启动独立引擎进程，执行健康检查与有限恢复，运行 MyGo DNS、融合路由与出口路由，识别 MyGo 设备与本地服务（[same-computer.md](same-computer.md)），提供隔离的 App 组网助手服务（[app-assistant.md](app-assistant.md)），对外暴露本地 API。 |
| **EasyTier 内核** | `easytier-core` + `easytier-cli` | 继承自 Daemon | 每个运行中的 EasyTier 网络对应一个进程，始终使用同一发布版本的配套内核与管理 CLI。 |
| **Tailscale 内核** | `tailscaled`（+ `tailscale`） | 继承自 Daemon | 每个运行中的 Tailscale 网络对应一个独立实例，拥有专属状态文件、套接字/管道与 UDP 端口（[tailscale-upstream.md](tailscale-upstream.md)）。 |
| **控制 CLI** | `easytier-mygo-ctl` | 当前普通用户 | 覆盖全部本地 API 能力的可脚本化命令行客户端。 |

在桌面端（Windows、macOS 与 Linux），守护进程根据运行方式（[run-modes.md](run-modes.md)）运行在两种权限环境之一：作为 GUI 子进程启动的用户态守护进程（**免授权**），或在操作系统一次性注册的系统级特权助手（**随界面**与**后台服务**）。两种形态共享完全一致的本地 API 与状态机，仅权限边界、存储路径和生命周期不同。

在 **Android** 端，图形界面、守护进程、`libeasytier_ffi.so`、内嵌 Tailscale 引擎（`tsnet`）与 App 组网助手（`BridgeService`）运行在同一个应用进程内，既可共用单张 Android `VpnService` 虚拟网卡（`tun0`），也可在纯用户态无系统 VPN 协同模式下与第三方 VPN 并存（[android.md](android.md)、[app-assistant.md](app-assistant.md)）。

## 代码包职责

| 包路径 | 职责说明 |
|---|---|
| `internal/health` | 无副作用的健康状态机：健康判定、故障归因与有限恢复预算计算。 |
| `internal/configdoc` | EasyTier 原文 TOML 文档管理：SHA-256 修订号、带冲突检查的原子保存、滚动备份与按字节区间无损改写的表单投影。 |
| `internal/coreadapter` | 只读回环 RPC 观测器（`v2.7.2`）与带超时的 `easytier-cli` JSON 解码及结构化错误分类。 |
| `internal/tailscaleadapter` | 面向 `tailscaled` LocalAPI v0 的精简 HTTP 客户端，带超时控制、错误分类与敏感信息脱敏（[tailscale-upstream.md](tailscale-upstream.md)）。 |
| `internal/telemetry` | 单调字节计数器速率差分与固定容量环形曲线缓冲；采样缺口与计数器重置保持可见。 |
| `internal/localapi` | 基于 `AF_UNIX` 套接字的按行 JSON 版本化协议、增量流式会话、内核对端凭据鉴权与默认拒绝权限分级。 |
| `internal/tsdoc` | Tailscale 网络 TOML 文档校验与受管首选项投影（[configuration.md](configuration.md)）。 |
| `internal/tsstate` | Tailscale 设备身份（`tailscaled.state`）：滚动备份、启动前完整性校验、跨守护进程迁移与 Windows SID 归属转换。 |
| `internal/systs` | 以只读方式检测 Windows、macOS 与 Linux 上单独安装的官方 Tailscale 客户端状态。 |
| `internal/tsbuild` | 在隔离临时环境中从官方标签源码编译 `tailscaled` 与 `tailscale`（用于 macOS 发布 CI 及应用内“在本机构建”）。 |
| `internal/profiles` | 网络配置持久化存储：原文文档、引擎类型、内核版本固定、期望运行意图与冻结的已应用修订。 |
| `internal/supervisor` | 单网络工作线程：驱动引擎实例（`supervisor.Engine`：桌面子进程或 Android 进程内库）、健康探测、30 秒应用确认与失败自动回滚、日志过滤合并及崩溃恢复。 |
| `internal/daemon` | 顶层协调器：管理工作线程集合、运行方式与独立/融合网络模式切换（`mode_independent.go`、`mode_fusion.go`）、会话增量推送与 API 处理器。 |
| `internal/helper` | 跨 Windows SCM、macOS `launchd` 与 Linux `systemd` 的特权助手安装、状态检查、卸载与校验自更新。 |
| `internal/bundlesig` | 用于特权助手安装、自更新及 macOS Tailscale 构建包的 Ed25519（及可选 ML-DSA-65）清单签名与校验。 |
| `internal/fsutil` | 校验共用 `MyGo-Helper/fsutil` `os.Root`、符号链接/挂载点、受信任系统二进制与管理员 ACL 边界的回归测试包。 |
| `internal/sdnotify` | Linux `systemd` 就绪通知与套接字激活支持。 |
| `internal/certmanager` | 内置私有 CA、经由 Tailscale 获取 Let's Encrypt 证书、原子续期、系统信任库检查与管理员批准的重载 Hook（[certificates.md](certificates.md)）。 |
| `internal/exitroute` | 带崩溃恢复日志的双半段默认路由（`0.0.0.0/1`、`128.0.0.0/1`）、物理默认网关 `/32` 底层绕行路由同步与外网连通性探测。 |
| `internal/routemap` | 运行中 TUN 网络与本机物理局域网之间的 CIDR 路由重叠只读检测。 |
| `internal/dnsmanager` | MyGo DNS：跨网络名称注册表、支持直连/出口分流与四种策略的 UDP/TCP/DoT/DoH 转发器，以及各操作系统 DNS 路由接入（[dns.md](dns.md)）。 |
| `internal/samehost` | 统一 `4x4` `NodeID` + Ed25519 电脑身份、TCP 25880 端口地址归属与本地服务签名证明，以及多路径节点延迟探测（[same-computer.md](same-computer.md)）。 |
| `internal/appbridge` | App 组网助手（`mygo-netbridge/v1`）服务端：隔离的桌面 `bridge.sock` 与 Android `Os.socketpair` 连接、零密钥网络与节点快照、本地服务注册表、待机唤醒租约、SOCKS5 TCP/UDP 流桥接与入站虚拟端口转发（[app-assistant.md](app-assistant.md)）。 |
| `internal/netmux` | 融合多网络三层分发器：无锁 `atomic.Pointer` `RouteTable`（一级节点主机路由、二级优先级 CIDR 路由、三级出口路由）、无状态 RFC 1624 NAT、冲突感知自动选址、桌面 `native`（`wireguard-go`）与 [sing-tun](https://github.com/SagerNet/sing-tun) 单 TUN 网卡后端、Android 无系统 VPN gVisor `UserspaceStack`、自动识别 SOCKS5 + HTTP CONNECT 代理、Android 多网络按需待机唤醒与同一台电脑连接分摊。 |
| `internal/phonehost` | Android 进程内守护进程宿主、`VpnService` 与无系统 VPN 用户态协同调度、唤醒保活租约门控及手机网络策略（受信任的 Wi-Fi、仅限 Wi-Fi、分应用 VPN、按需待机）。 |
| `internal/androidvpn` | 基于 Kotlin 的 MyGo 原生模块，实现 Android `VpnService`、`BridgeService`（Binder `Os.socketpair` + 多证书 SHA-256 白名单）、`MyGoIdentityProvider`（`4x4` `NodeID` 共识）、前台服务通知、快捷设置磁贴、开机/更新广播接收器与粘性会话恢复。 |
| `internal/etffi` | 通过纯 Go `dlopen` 绑定 EasyTier Android 原生动态库（`libeasytier_ffi.so`）。 |
| `internal/tsengine` | Android 进程内 Tailscale 引擎（`tsnet`），经零系统调用内存隧道 `MemTun` 直连 `netmux`。 |
| `internal/gui` | 基于响应式信号的桌面与移动端界面、App 组网助手交互面板、托盘快捷面板、首次启动引导与会话状态同步。 |
| `locales` | 内嵌 ARB 多语言词条目录（`en`、`zh-Hans`、`zh-Hant`、`ja`）与生成的类型化消息访问接口。 |
| `internal/version` | 唯一产品版本号常量与语义化版本比较工具。 |
| `third_party` | 内嵌的 EasyTier 与 Tailscale 版本清单及分发签名根公钥。 |
| `tools/*` | 上游依赖检查与拉取（`deps`）、构建包/安装包签名（`sign`）、macOS Tailscale 编译打包（`tsbuild`）与双语文档结构检查（`checkdocs`）。 |

### 共用基础模块

EasyTier MyGo 通过 `go.mod` 引入三个 MIT 许可的共用 Go 基础模块，承载跨应用复用的界面外壳、特权服务与组网助手协议原语：

| 模块路径 | 引入子包 | 在 EasyTier MyGo 中的职责 |
|---|---|---|
| `github.com/YuanZhe-99/MyGo-UI` | `chrome`, `forms`, `mobile`, `theme`, `tour`, `tray`, `uitest` | 无系统标题栏桌面窗口外壳（`DesktopShell`）、模态层与悬浮提示（Toast）、Material 3 自适应移动端导航（`NavigationIsland`、`SideRail`、折叠屏半开铰链检测、预测式返回）、主题令牌、托盘点击路由、首次启动引导框架与离屏渲染测试辅助（[gui.md](gui.md)）。 |
| `github.com/YuanZhe-99/MyGo-Helper` | `bundlesig`, `fsutil`, `localipc`, `service`, `signcli` | Ed25519 / ML-DSA-65 清单与归档签名校验、基于 `os.Root` 的原子写入、防符号链接/挂载点有界读取、固定系统工具解析、`RaiseFileLimit`、Windows/Unix 管理员目录 ACL 加固、内核对端凭据校验，以及经过签名核验的特权助手安装与自更新（[run-modes.md](run-modes.md)）。 |
| `github.com/YuanZhe-99/MyGo-Network` | `nodeid`, `netkey`, `bridge` | 基于系统安装指纹与 Android 跨 APK 共识钩子的确定性 64 位 `4x4` `NodeID` 派生、`mygo-same-net` 网络成员密钥派生与不可逆 `PublicID()` 摘要，以及 `mygo-netbridge/v1` 按行 JSON 与流转发 IPC 协议（[same-computer.md](same-computer.md)、[app-assistant.md](app-assistant.md)）。 |

## 网络生命周期、路由不变量与轮询

当用户期望某个网络连接（`run`）**且**当前运行方式允许运行时（存在活动 GUI 会话，或已开启后台服务），守护进程即启动该网络的工作线程。桌面端 EasyTier 实例从 `25888` 端口向上显式分配管理 RPC 端口。应用新配置时先执行启动前静态校验，再以冻结配置副本重启引擎；若在 30 秒确认窗口内失败则自动回退到上一版可用修订。切换运行方式或网络模式时，必须等待旧工作线程全部停妥后才启用新工作线程；若切换失败则保留原有工作线程并按持久化意图恢复。

### 路由与数据包归属不变量
- **融合地址管理**：地址分配归属于各分发器路由快照，`fusion-addresses.json` 仅缓存成功生效的自动选址结果。特权助手在启用前及合并宿主网络变更后检查本机接口、系统路由、对端地址与已接受子网，更换网卡前先撤回受管出口路由，并在新后端启动失败时尝试恢复原后端。默认 `native` 与可选 [`sing-tun`](https://github.com/SagerNet/sing-tun) 后端共用一致的并发限流、按网络拨号器与路由查找；`fusion_tun_backend`、`fusion_stack`、`fusion_ipv4` 与 `fusion_ipv6` 均为可选配置，运行状态实时返回生效前缀及助手支持的 `sing_stacks` 能力。
- **融合模式数据包分发（`internal/netmux`）**：阻塞读包返回后立即核验当前链路挂载状态；更换宿主 TUN、替换网络链路、进入待机或删除网络都会立即使旧读取协程失效。若休眠期间网络优先级变更导致目的地改归另一网络，唤醒前排队的旧包会被安全丢弃，新包立即按新优先级转发。
- **崩溃安全的出口路由日志（`internal/exitroute`）**：修改内核路由表（含第一条 `/1` 半段默认路由）前必须先将恢复记录落盘；更换或拆除 TUN 时，只有操作系统确认旧双半段路由已删除后才清除恢复记录；若网卡上仅存在单条非本实例管理的 `/1` 路由，一律视为冲突而不强行覆盖。当物理默认网关或网卡切换时，受管 `/32` 绕行路由在同一轮同步中原子迁移至新网关，绝不误删第三方路由（Linux 卸载时匹配原 `metric`，macOS 严格检查路由套接字返回码）。

### 自适应轮询与性能预算
- **按需分离的流量采样与健康检查**：可见图表订阅请求 1 秒采样间隔；其余健康网络常规轮询间隔为 10 秒（桌面界面隐藏后放宽至 30 秒），已停止与按需待机的工作线程则彻底暂停周期采集。最后一个图表订阅释放后立即停止生成流量点并重置速率基线，不影响各自独立的健康、路由与恢复触发器。新建与替换的工作线程自动继承当前订阅需求。
- **分引擎观测节奏**：桌面 EasyTier 对已识别的官方 `v2.7.2` 完整版与 mini 核心复用持久只读回环 RPC 连接，其他构建使用配套 CLI；常规观测轮次启动间隔不少于 2 秒，故障时先按 1 秒快速确认再逐步退避至 10 秒（进程退出与用户指令立即响应）。桌面 Tailscale 将 `WatchIPNBus` 通知按 250 ms 合并保留尾部更新；连接或读取失败从 500 ms 退避至 15 秒，收到事件并稳定运行 30 秒后重置退避，收到显式拒绝则终止监听。
- **精准作用域变更发布**：工作线程发布快照后，读取方在私有副本上补充节点与 DNS 元数据。`OnPublished` 精准标记受影响的消费方——仅健康状态变化时通知控制会话，DNS 变动刷新名称注册表，路由变动更新融合分发器，工作线程替换时全量刷新；单纯的计数器递增、采样时间戳或链路延迟波动既不触发 `OnPublished` 也不触发 `OnChange`。

## 内核版本与无人值守更新

- **EasyTier 内核管理**：`internal/cores` 负责管理随应用内置的默认内核（`third_party/easytier.json`）、按需从 GitHub Releases 下载的官方版本（按 ETag 缓存、校验 SHA-256，并在 Windows/Linux 下用内置 `upx` 预解压），以及经管理员批准导入的自定义构建（`helper add-core`）。每个版本带配套 `easytier-cli` 存放在 `<state>/cores/<tag>/`，通过项目实测验证的版本标注为“已测试”（`tested`）。
- **EasyTier mini**：按需从 `EasyTier/easytier-mini` 下载并与同标签完整版 `easytier-cli` 配对存放于 `<state>/cores/mini-<tag>/`。仅通过**创建 mini 副本**（`profiles.Profile.Mini`）建立的网络在其上运行，固定使用 `15888` 端口（整机同一时间最多运行一个 mini 网络），不受全局 EasyTier 内核切换影响。
- **桌面端 Tailscale 内核**：独立存放在 `<state>/cores/tailscale/<version>/`，与 EasyTier 内核互不影响。Linux 下载官方 `.tgz`，Windows 以无提权 `msiexec /a` 提取官方 `.msi`，同时校验 SHA-256 与追溯至 `third_party/tailscale.json` 根公钥的官方分发签名；macOS 支持签名的 **MyGo 构建**、本地源码编译（**在本机构建**）与 **Homebrew** 导入（[tailscale-upstream.md](tailscale-upstream.md)）。未固定版本的网络自动运行在已安装的最新版本上，升级前逐一备份 `tailscaled.state`；正在被任何网络或工作线程使用的版本禁止删除。
- **分引擎无人值守更新**：两个引擎的自动安装默认均处于关闭状态（`Settings.EasyTierUpdates`、`Settings.TailscaleUpdates`），各自拥有独立的渠道（**稳定版**或**含预发布版**）与安装时段（**任意时间**或本机 `0–23` 时整点窗口，每 10 分钟巡检一次）。开启后，EasyTier 升级要求此前在线的所有 EasyTier 网络在 2 分钟内全部恢复健康，否则自动切回旧内核；Tailscale 升级在确认旧进程完全退出并完成升级前身份快照后逐个迁移未固定版本的网络，任一网络失败即全部退回旧版本并恢复升级前备份的 `tailscaled.state`。触发过回退的版本会被记录并跳过，直至上游发布更新版本；当有内核更新正在执行或将在 15 分钟内到期时，桌面应用自身的自动更新会主动等待（`coresHold`），绝不中途打断内核升级。

## 本地 API

- **帧边界与传输机制**：基于本地 `AF_UNIX` 套接字传输逐行 JSON。读取器以小缓冲区起步，仅在单行消息跨越缓冲区时按需扩容，严格执行 1 MiB 请求上限与 8 MiB 响应上限（均含末尾换行符）；超限帧立即关闭连接且绝不回显消息内容。普通请求采用短连接；`session.attach` 首帧返回会话 ID、完整状态摘要及最近最多 50 条事件，后续帧携带完整摘要并按游标增量推送事件与流量点（工作线程替换时重置对应流量游标）。可见流按 500 ms 合并状态变更，仅在存在流量订阅需求时才每秒检查新采样点并跳过空采样帧。
- **界面订阅同步**：每个 GUI 会话通过单一写入协程串行发送 `session.watch`，仅保留最新需求。需求修订号维护在客户端，仅由匹配的同步应答确认；状态存疑时主动关闭会话并在重连后重放需求，静默可见会话则会定期主动探测存活。可见节点详情每 2 秒批量刷新（切换页面立即取消过期请求），打开的托盘快捷面板独立订阅已连接网络汇总速率，系统休眠挂起时暂停全部界面订阅。
- **协议版本（`ProtocolVersion = 2`）**：客户端与服务端在每次请求时双向核验 `version`，所有枚举均以可读字符串传输。在同一主协议版本内新增可选字段或请求类型保持向后兼容（旧守护进程对未知请求返回 `"unknown request"`）；只有改变既有字段语义时才递增 `ProtocolVersion`。Tailscale 内核与更新接口同时返回 `tailscale_api`（`version: "v0"`、`reference: "1.106.6"`），使界面与命令行无需依赖已安装内核即可展示适配器接口依据。
- **内核级对端凭据鉴权**：权限判定完全依据操作系统内核提供的连接对端凭据（Windows 使用 `SIO_AF_UNIX_GETPEERPID` 与令牌 SID/提权/完整性校验，macOS 使用 `LOCAL_PEERCRED`，Linux 使用 `SO_PEERCRED` + `SO_PEERGROUPS`，Android 使用应用沙盒专属 UID），绝不信任请求体自称的身份。所有请求均经默认拒绝白名单按只读、写入和提权管理员三级放行。
- **物理隔离的 App 组网助手端点**：其他支持该功能的 MyGo 应用在桌面端连接 `bridge.sock`、在 Android 端连接 `BridgeService`（`Os.socketpair`），绝不触碰 `ctl.sock`，仅能访问脱敏网络与节点元数据、服务/保活会话及 SOCKS5/入站数据流（[app-assistant.md](app-assistant.md)）。
- **引擎自身 RPC 边界**：`easytier-core` 的 `--rpc-portal` 监听在本机回环 TCP 端口（`127.0.0.1:25888+`），面向单用户个人桌面设计；本应用严格保护自身的控制套接字与特权助手边界，不对上游 EasyTier 回环 RPC 额外承诺访问隔离。

## 跨模块基本准则

- **状态变更具备事务性**：删除网络前必须先确认工作线程已停止，停止或落盘失败时保留配置与身份供重试；写入守护进程设置失败时保持内存中的原运行方式与内核选择不变，并回滚已触发的系统后台服务开关。
- **内核日志过滤合并与短写恢复**：supervisor 先逐条脱敏过滤引擎日志，再将相邻记录合并写入 `core.log`，字节容量上限与按行轮转均以过滤后输出为准。若发生部分写入（短写），下一次写入或关闭会从首个未写入字节精准续写，并在关闭时如实上报最终刷盘或关闭错误（上游引擎进程各自独立管理其内部日志队列）。
- **健康语义是严格的产品契约**：只有 `local-fault` 与 `unresponsive` 可触发自动重启，用户的手动停止永远优先（[health-monitoring.md](health-monitoring.md)）。
- **绝不将陈旧数据伪装为实时状态**：每份快照均携带采样时间戳，会话断开或数据过期立即显示为**未知**。
- **密钥绝不外泄**：`network_secret`、私钥、Tailscale Auth Key 与登录链接在进入缓存、日志、API 响应或事件存储前一律脱敏清空，且绝不跨越 `mygo-netbridge/v1` App 组网助手边界（仅公布不可逆的 `PublicNetID` 摘要）；`tailscaled.state` 仅在经授权切换运行方式时在两个守护进程之间迁移，且迁出方随即删除原副本。
- **配置始终保持无损原文 TOML**：详见 [configuration.md](configuration.md)。
- **单内核单实例**：遇到多实例 CLI 输出一律显式报告 `ErrMultiInstance`，绝不勉强解析。
