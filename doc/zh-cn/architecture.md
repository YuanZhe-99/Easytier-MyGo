# 架构

macOS 添加路由前不会删除其他路由。删除时带上记录中的接口或网关，命令成功退出但路由套接字报告错误时仍反馈失败。已不存在的路由视为清理完成。

融合模式在阻塞读包返回后核验当前连接。更换主机 TUN、更换网络链路、休眠或移除网络都会使原读取端失效。若优先级变化使目的地址改由另一网络处理，则丢弃唤醒前排队的旧包。新包立即按新优先级路由。

出口路由在修改内核路由前写入恢复记录，覆盖第一条半段默认路由。唤醒时管理器复查实际路由表，保留已有主机路由，补回丢失的托管绕行路由。清理失败时保留恢复记录和当前管理器持有的租约，启动或再次清理时重试。更换 TUN 前先确认旧的双半段默认路由已移除。若两条预设的半段默认路由都生效，管理器可以直接使用，无需接管。后端成对安装和移除两条路由，因此即使在选定的 TUN 上，只要已有一条非本实例管理的 `/1` 且另一条缺失，就会报告冲突。

更换 TUN 时，内核确认旧的两条半段默认路由已移除后，管理器立即从恢复记录中移除这两条路由。即使新 TUN 的两条路由都已配置好，无需再次安装，也要更新记录。写入失败时报告错误，重试时只更新记录，避免再次删除旧网卡上的路由。

物理默认网关或网卡变化时，管理器将当前 `/32` 路由与恢复记录中的**原路由**逐条核对。匹配的绕行路由在同一轮同步中迁移到新网关。若已有其他路由覆盖该主机，管理器只撤回自己的旧路径，不把其他路由纳入恢复记录。Linux 删除路由时还指定原 metric，保留目标相同但 metric 不同的并存路由。

## 进程

| 进程 | 二进制 | 运行身份 | 职责 |
|---|---|---|---|
| GUI | `easytier-mygo` | 当前用户，永不提权 | 窗口、托盘、设置。是 daemon 的客户端，自身不持有网络状态。 |
| Daemon | `easytier-mygo-svc` | 当前用户（免授权方式）或 root/SYSTEM（特权助手） | 管理网络配置，为每个运行中的网络启动一个引擎进程（`easytier-core` 或 `tailscaled`），监测健康，执行有限恢复，解析各网络的名称（MyGo DNS），识别在多个网络上出现的同一台电脑并把连接分摊过去（[same-computer.md](same-computer.md)），提供本地 API。 |
| 内核 | `easytier-core` + `easytier-cli` | 继承 daemon | EasyTier 网络本身及其管理 CLI，始终是同一 release 的配套组合。 |
| Tailscale | `tailscaled`（+ `tailscale`） | 继承 daemon | 每个 Tailscale 网络一个，有自己的 socket、状态与端口；从不使用 Tailscale 自己的安装（[tailscale-upstream.md](tailscale-upstream.md)）。 |
| 控制 CLI | `easytier-mygo-ctl` | 当前用户 | 可脚本化的本地 API 客户端。 |

Daemon 按运行方式（[run-modes.md](run-modes.md)）运行在两种权限环境之一：GUI 的用户态子进程，或在系统中一次性注册的特权助手。两者的 API 与行为相同，只有授权、路径和生命周期不同。在 Android 上，GUI、daemon 和两个引擎都运行在应用的同一个进程中，共用一个 VPN（[android.md](android.md)）。

## 包

| 包 | 职责 |
|---|---|
| `internal/health` | 无副作用的健康引擎：判定、归因、有限恢复决策。 |
| `internal/configdoc` | 原文 TOML 文档：revision、带冲突检查的原子保存、备份、无损表单投影。 |
| `internal/coreadapter` | 对 `easytier-cli` 输出的类型化、有界封装与错误分类。 |
| `internal/tailscaleadapter` | 单个 tailscaled 的 LocalAPI 的精简、有界客户端，带错误分类（[tailscale-upstream.md](tailscale-upstream.md)）。 |
| `internal/telemetry` | 由计数器计算速率，并保存带序号的曲线环形缓冲；缺口与重置保持可见。 |
| `internal/localapi` | 经本地 socket 传输、带版本的按行 JSON 协议，会话推送，按对端凭据授权。 |
| `internal/tsdoc` | Tailscale 网络文档：校验，以及 daemon 强制执行的首选项（[configuration.md](configuration.md)）。 |
| `internal/tsstate` | Tailscale 网络的设备身份：备份、启动前恢复、在两个 daemon 之间迁移。 |
| `internal/systs` | 以只读方式检测本机上 Tailscale 自己的安装：是否安装、版本、是否运行、网络设备（[run-modes.md](run-modes.md)）。 |
| `internal/tsbuild` | 在隔离的临时环境中用 Tailscale 打了标签的源码编译 tailscaled 与命令行（macOS 内核：发布 CI 与“在本机构建”）（[tailscale-upstream.md](tailscale-upstream.md)）。 |
| `internal/profiles` | 网络存储：原文文档、元数据（含引擎与 Tailscale 版本固定）、运行意图、冻结的已应用 revision。 |
| `internal/supervisor` | 每个网络一个 worker：引擎进程、检查、有限恢复、带回滚的应用、流量。引擎相关部分位于 `supervisor.Engine` 之后：EasyTier（完整版与 mini）和 Tailscale；引擎作为子进程运行，在 Android 上则作为进程内的库运行（`runner`）。 |
| `internal/daemon` | 宿主：worker、运行方式判断、清晰分离的独立模式与融合模式（`mode_independent.go`、`mode_fusion.go`）、会话、API 处理。 |
| `internal/helper` | 安装、卸载与检查特权助手（Linux：systemd）。 |
| `internal/bundlesig` | 签名并校验助手用来自更新的应用包（Linux、Windows；macOS 校验代码签名）；校验过的文件以字节返回，绝不重新读取。 |
| `internal/sdnotify` | systemd 通知与 socket 激活。 |
| `internal/certmanager` | 私有 CA、为网络名称签发 TLS 证书、通过 Tailscale 网络的 tailscaled 获取 Let's Encrypt 证书、续期、Hook、系统信任库（[certificates.md](certificates.md)）。 |
| `internal/exitroute` | 操作系统默认路由巡检、托管双半段默认路由（`0.0.0.0/1`、`128.0.0.0/1`）、底层 `/32` 绕行路由、残留路由清理与出口节点外网探测。 |
| `internal/routemap` | 运行中的 TUN 网络路由进本机、且与本地网络或彼此重叠的网段；只报告，从不更改（[configuration.md](configuration.md)）。 |
| `internal/dnsmanager` | MyGo DNS：所有运行中网络的名称、tailnet 自己的名称与分流 DNS、解析器与转发器（普通 DNS 与 DNS-over-HTTPS），以及把本机 DNS 路由给它（systemd-resolved、NRPT、resolver 文件）（[dns.md](dns.md)）。 |
| `internal/samehost` | 本机的电脑 ID、证明某个地址属于哪台电脑的 25880 端口应答、向节点询问与探测（[same-computer.md](same-computer.md)）。 |
| `internal/netmux` | 融合多网络分发器：基于 `atomic.Pointer` 的无锁 `RouteTable`（一级对端主机路由、二级按 `NetworkPriority` 排序的最长前缀 CIDR 路由与冲突追踪、三级出口回落）、无状态 `FusionIPv4`/`FusionIPv6` NAT、泛化 N 网络 Android 按需待机与唤醒、桌面单 TUN 的 gVisor 桥接（`etmygo0` / `utun` / `EasyTier MyGo`）、自动识别 SOCKS5（TCP+UDP）+ HTTP CONNECT 且带 DNS 网络提示消歧的单端口代理，以及内置的同一台电脑连接分摊。 |
| `internal/phonehost` | Android：应用进程中的 daemon、通过 `netmux` 构建的 VPN、手机自己的设置（受信任的 Wi-Fi、仅限 Wi-Fi、不经过 VPN 的应用）（[android.md](android.md)）。 |
| `internal/androidvpn` | Android 的 `VpnService`、通知和快捷设置磁贴，作为 Kotlin 写的 MyGo 原生模块。 |
| `internal/etffi` | 在 Android 上打开的 EasyTier C 库（`libeasytier_ffi.so`）。 |
| `internal/tsengine` | 进程内的 Tailscale 引擎（tsnet），仅 Android，经零系统调用 `MemTun` 桥接到 `netmux`。 |
| `MyGo-Helper/fsutil` | 原子写入（含 `os.Root` 作用域写入）、JSON 文档、有界防符号链接读取、受信任系统可执行文件解析与仅管理员路径/ACL 校验。 |
| `internal/gui` | GUI：连接 daemon、会话、视图、托盘。 |
| `internal/version` | 唯一的产品版本。 |
| `third_party` | 内嵌的 EasyTier 发布清单。 |
| `tools/deps` | 维护上游固定版本、下载内置内核。 |

网络在用户希望连接**并且**运行方式允许时才运行：有 GUI 会话连接，或助手处于后台方式。每个运行中的网络有自己的内核，管理端口从 25888 起显式分配。应用已保存的文档时先运行内核的 `--check-config`，再用冻结副本重启内核；如果新 revision 在确认窗口（30 s）内失败，worker 会回到之前运行的 revision。

会话正在显示该网络（或其内核尚不健康）时每秒检查一次，窗口可见但显示其他网络时每 10 s 一次，所有桌面会话都隐藏到托盘时降至每 30 s 一次（`IdleInterval`、`Worker.SetIdle`；Android 后台为 60 s）；一次 `node` 与一次 `-v peer` 查询同时供健康判定与流量使用，桌面 Tailscale 引擎同时订阅 `WatchIPNBus`，使状态、对端、出口与登录变化可立即触发刷新。

## 性能

目标：仪表盘打开并每秒刷新时，daemon 与 GUI 合计每个网络不超过单核 5 %；隐藏到托盘时不超过 1 %。会话以增量推送接收变化（最多每 500 ms 一次），曲线保存在固定大小的环形缓冲中，一次 `node` 加一次 `-v peer` 查询同时供健康判定与流量使用。实测数值见 [platform-notes.md](platform-notes.md)。

## 内核

Daemon 运行设置中所选的内核：内置内核（默认）、按请求下载的官方版本，或自定义构建。`internal/cores` 从 GitHub API 读取发布列表（按 ETag 缓存），在请求时或由无人值守更新（见下文）下载，校验官方公布的 SHA-256，并用内置的 `upx` 解压 UPX 压缩的可执行文件。每个内核及其配套 CLI 位于 `<state>/cores/<tag>/`。切换内核会让运行中的网络在新内核上重启。`third_party/easytier.json` → `tested` 中的版本标为已测试。特权助手自行下载官方内核；给助手添加自定义构建只能通过 `easytier-mygo-svc helper add-core`，并需要管理员批准。

EasyTier mini（[easytier-upstream.md](easytier-upstream.md)）是可选的，从不内置：内核管理从 `EasyTier/easytier-mini` 下载它，连同完整版同 tag 的 `easytier-cli`，两者都经校验，放在 `<state>/cores/mini-<tag>/`。它从不是所选内核。只有作为 mini 副本创建的网络（`profiles.Profile.Mini`、`network.mini-copy`）才在其上运行；这些网络总是使用最新安装的 mini，不受内核切换影响，只用 `-c` 在 mini 固定的 15888 端口启动，用 `configdoc.Parse` 代替 `--check-config` 检查，并且同一时间只运行一个（`Daemon.checkMini`）。原网络保持不变。

桌面 Tailscale 内核（[tailscale-upstream.md](tailscale-upstream.md)）单独安装在 `<state>/cores/tailscale/<version>/`（tailscaled、tailscale，Windows 上还有 `wintun.dll`），因此 EasyTier 的内核列表与切换永远看不到它们。内核管理按请求从 pkgs.tailscale.com 安装某个版本（`Manager.InstallTailscale`）：包的 SHA-256 必须与官方公布的一致，其分发签名必须能追溯到 `third_party/tailscale.json` 中固定的根密钥。Linux 使用压缩包；Windows 使用 MSI，以 `msiexec /a` 解包（仅提取）；macOS 没有官方的独立 tailscaled。安装一个版本时保留其他版本，因此网络可以回滚到其中之一。Tailscale 网络运行在它固定的版本上（`network.core`、`profiles.Profile.TailscaleCore`），否则运行在已安装的最新版本上；安装新版本会把未固定的网络逐个迁移过去，迁移前先备份各自的身份；有网络在用的版本不能删除。EasyTier 的内核切换从不影响 Tailscale 网络。特权助手自行下载并校验 Tailscale 内核，与 EasyTier 内核相同。

GUI 和 CLI 使用 MyGo 本地协议 **2**。Tailscale 内核列表、发布列表及 `cores.updates` 响应可附带一个 `tailscale_api` 对象，其中 `version` 为适配器接口版本（`v0`），`reference` 为参考实现（`1.106.6`）。尚未安装内核时也可查看。只有 EasyTier 返回 `tested` 布尔值，包括明确的 `false`。daemon 忽略旧 Tailscale 更新记录的 `untested` 标记，保留更新历史和失败版本保护。`ts-cores`、`ts-releases`、`tailscale cores`、`tailscale releases` 和 `updates` 会报告接口依据。`computers` 条目可附带 `display_name`，原 `name` 和 `id` 保持不变。

内核更新（PLAN.md D6）在 daemon 设置中按引擎各有一项策略（`Settings.EasyTierUpdates`、`TailscaleUpdates`）。可以选择稳定版或同时包括预发布版（EasyTier 的预发布版、Tailscale 的 unstable 线），无人值守安装默认关闭。关闭时不下载任何东西，界面的每日检查读取该渠道的发布版本，每个版本只通知一次。开启后，daemon（`Daemon.runCoreUpdates`）每天检查一次，启动两分钟后以及开关打开时立即检查。当渠道的最新版本比正在运行的版本新时安装它，从不降级。EasyTier 安装后像在设置中选择一样选中它，此前在线的每个 EasyTier 网络都必须在两分钟内在其上重新连上，否则重新选中之前的内核。已选用的自定义构建从不被替换，EasyTier mini 也不以这种方式更新。已安装 Tailscale 时，未固定版本的网络逐个迁到新版本，每个都要确认。有一个失败时，所有已迁移的网络都退回之前的版本，并恢复更换前备份的身份（`Worker.RollBackBinaries`、`tsstate.Identity.Restore`）。所有网络回退成功后才删除新版本。两种引擎回退时，都会立即在之前的版本上启动每个应当运行的网络，包括进程已被失败版本留在退出状态的网络。被回退的版本会被跳过，直到出现更新的版本。下载失败则第二天再试。各引擎上次的结果保存在 `<state>/core-updates.json`（`cores.updates`）。

工作线程等旧进程退出后再保存升级快照，包含退出时的最后一次写入。身份文件损坏或备份失败会阻止切换。回退到当前版本时保留现有身份。恢复失败时保留备份供重试。时钟读数重复时也保留早先的副本。切换中途取消请求时，恢复操作有独立的超时限制，结果会一并报告回退错误。固定版本失败时保留原选择。

内核管理器同时保护已选版本、固定版本以及各工作线程实际使用的可执行文件。Tailscale 版本号可带或不带 `v`，保留目录名的大小写变体也受到保护。内核切换期间，创建或删除网络及身份变更会返回忙碌。手动断开仍可用。每次重启清空旧地址、节点与流量速率。本地故障、进程无响应及采集失败均不能作为升级成功的依据。

桌面网络模式切换要等全部旧工作线程停止内核后才替换工作线程。Windows 助手更新先验证签名包，确认所有内核停止后才替换文件。切换失败时保留旧工作线程，并按持久化意愿恢复。Windows 更新成功后，内核等服务重启再运行。

每个引擎的自动安装可以在任意时间进行（距上次检查满一天），也可以限定在电脑本地时间的某一小时内（`CoreUpdatePolicy.Daily`、`Hour`；`updateDue`）；循环每十分钟看一次，因此几分钟的运行不会错过整个小时。两个引擎同时到期时，先 EasyTier 后 Tailscale，每个都确认或回退之后才开始下一个。`cores.updates` 还报告 `Running` 和 `Next`（下次检查的时间，`nextUpdate`），界面自身的自动安装会在有内核更新正在运行或 15 分钟内到期时等待（`coresHold`），因此为应用更新而重启绝不会打断内核更新。daemon 在设定的小时内没有运行时，等到第二天。

## 本地 API

- 传输：Unix 域 socket（Windows 命名管道在计划中）；按行 JSON，带 `version` 字段。每个连接一个请求，会话（`session.attach`）除外：它保持连接并接收推送（网络状态、新的流量点、新事件），最多每 500 ms 一次。错误带代码（`not-found`、`conflict`、`invalid-config`、`needs-helper` 等）。
- 双方都检查 `localapi.ProtocolVersion`。枚举以名称传输。改变字段含义必须升级版本；新增字段和请求则不必（0.2.4 在版本 2 内新增了 `network.mini-copy` 与 mini 相关字段，0.3.5 新增了 `dns.*` 请求、`NetworkStatus.DNSZone`、`PeerInfo.DNSName` 与 `PeerInfo.IPv6`，0.4.0 新增了 `NetworkStatus.Engine` 与 `CorePin`、`PeerInfo.Offline` 与 `OS`、`Request.Engine`（Tailscale 网络与内核）与 `Request.Identity`，`network.core` 和 `network.identity` 请求，以及 `tailscale.login`（`Request.Login`、`Response.Login`）、`tailscale.logout` 与 `NetworkStatus.Tailscale`，`PeerInfo.NodeName`、`NetworkDetail.Tailnet` 以及 DNS 设置 `tailnet_upstream`，`exit.list` 与 `exit.set` 请求（`Request.Exit`、`Response.Exit`），`PeerInfo.NodeID` 与 `ExitOption` 以及 `TailnetDNS.ExitDNS`，更新策略 `Settings.EasyTierUpdates` 与 `TailscaleUpdates`（含 `Daily` 和 `Hour`）以及 `cores.updates` 请求（`Response.Updates`，含 `Running` 和 `Next`），`NetworkStatus.Overlaps`，0.4.0 之后新增了 `Request.Build`（在本机构建 Tailscale 版本）、用于 Tailscale 的 `cores.add`（Homebrew 的）以及 Tailscale 内核来源 `mygo-build`、`built-here` 与 `homebrew`，之后又新增 `Settings.KeepTailscaleBuild`、`CoreUpdatePolicy.Build` 与 `Response.BuildTools`，0.4.2 新增 `computers` 请求（`Response.Computers`）、`PeerInfo.Computer`、`Settings.NoBalance` 与 `NoBalanceComputers`（[same-computer.md](same-computer.md)），随后新增 `network.sleep`、`network.wake`、`StateStandby`（`standby`）与 `Request.Hidden` 以支持 Android 按需待机和后台抑制推送，0.6.0 新增 `NetworkMode`（`independent` / `fusion`）、`Settings.NetworkMode`、`Settings.NetworkPriority`、`Settings.FusionProxy`、`Info.Fusion`、`Push.Fusion`（`FusionStatus`、`RouteConflict`）与 `BalanceNeedsFusion`；旧 daemon 会以 “unknown request” 回应新请求）。
- 授权来自操作系统提供的对端凭据，绝不来自请求内容。默认拒绝的操作白名单、只读/写入分级及提权管理员校验（拒绝 Windows 受限/AppContainer/低完整性令牌与 Linux PID 复用伪造附属组）保护本应用的控制入口。
- 内核自己的 `--rpc-portal`（回环 TCP）是另一个入口，本机用户都能访问；本应用不声称将其关闭。

## 跨模块规则

删除网络前必须确认工作线程已停止。若停止或保存列表失败，保留原网络及身份供重试。设置写入失败时，内存中的内核选择与运行方式维持原值。若系统后台设置已经变更，则请求恢复原值，并报告恢复时发生的错误。

- **健康语义是产品契约**——见 [health-monitoring.md](health-monitoring.md)。
- **绝不把陈旧数据当作当前状态。** 每个快照都带采样时间；GUI 会标出过期数据和断开的连接。
- **密钥绝不外传。** `easytier-cli node` 返回含 `network_secret` 的完整 TOML；在缓存、记录日志或经 API 发送之前就被清空。事件详情在存储前脱敏。Tailscale 网络的身份（`tailscaled.state`，含私钥）留在它自己的目录里；唯一的例外是切换运行方式：经授权的本地 API 把它迁移到另一个 daemon（先 `network.identity`，再带着它 `network.create`），之后源端删除自己的副本。tailscaled 的输出在写入 `core.log` 之前去掉登录 URL 和密钥。
- **配置是原文文档**——见 [configuration.md](configuration.md)。
- **一个内核一个实例。** 多实例的 CLI 输出报告为 `ErrMultiInstance`，绝不误解析。
