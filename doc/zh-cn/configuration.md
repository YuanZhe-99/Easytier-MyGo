# 配置

## 原文文档

每个网络都是一份 TOML 原文：EasyTier 自己的格式，或者 Tailscale 网络所用的本应用的小格式（[Tailscale 文档](#tailscale-文档)）。原文是唯一事实：任何地方都不会解析出模型再序列化覆盖用户的文件，因此注释、未知字段和格式都会保留。

- **Revision** 是文本的 SHA-256。保存时要写明编辑所基于的 revision；不一致则以冲突失败，文件保持不变。
- **写入**是原子的，并会先备份之前的内容（每份文档保留十个备份）。
- **允许保存无效草稿。** 激活时会拒绝它们，并先用所选内核的 `--check-config` 预检。内核会不说明原因就拒绝的值，由应用先检查并指出：不是 UUID 的 `instance_id`（包括空值），以及带有 CIDR 前缀长度或不是有效 IP 地址的 `exit_nodes` 条目。

## 表单投影

表单编辑的是文档的投影（`configdoc.Values`）。`configdoc.Changes` 计算用户改动的字段，`configdoc.ApplyValues` 只改写这些字段所在的文本片段；每次写入后都会重新解析结果。表单无法表示的结构只能用原文编辑。

表单会显示 `instance_id`。它为空或缺失时，会填入一个新的 UUID，并在下次保存时写入；一个按钮可以把它换成新的。新建网络时也会生成一个。

ACL 规则在 TOML 编辑器中编辑；结构化 ACL 编辑器会在后续版本回归。

## 内核版本与 EasyTier mini

投影能读取 EasyTier 2.6 与 2.7 的文档：两种格式的 VPN 入口（客户端地址段或具名客户端）、`tcp_stun_servers`、`socket_mark` 和 `prefer_peer_relay`。编辑器会指出网络所用内核无法运行的设置（`configdoc.VersionConflicts`）：2.7 及以后是 2.6 的入口格式，2.7 之前是 2.7 新增的设置。“优先使用已有中继”只在 2.7 内核上、或文档已设置时提供。

**mini 副本。** EasyTier mini 会静默忽略文档中的许多设置。“创建 mini 副本”（`network.mini-copy`）不修改原网络，而是根据其已保存的文档新增一个名为 “<名称> (mini)” 的网络（名称已被占用时为 “(mini 2)” 等），移除 mini 会忽略的设置（`configdoc.StripForMini`）并换上新的 `instance_id`；原网络保留，作为备份。在 mini 副本的编辑器里，提示会列出 mini 仍会忽略的设置，mini 不支持的行也会注明。

## Tailscale 文档

Tailscale 网络（引擎为 `tailscale` 的 `network.create`，或 `easytier-mygo-ctl tailscale create`）从 `tsdoc.Template()` 开始。`tsdoc.Parse` 拒绝未知键，因此拼写错误或 EasyTier 的设置绝不会悄无声息地不起作用：

| 键 | 默认值 | 含义 |
|---|---|---|
| `mode` | `"userspace"` | `"userspace"`：无需管理员权限，程序经代理访问 tailnet。`"tun"`：给整台电脑一个网络设备；仅特权助手可用，每台电脑一个这样的网络（[run-modes.md](run-modes.md)）。 |
| `hostname` | `""` | 节点在 tailnet 中的名称（`""`：电脑名）；最多 63 字节。`easytier-mygo-ctl tailscale hostname` 可设置它（只改写这一个值，`tsdoc.SetHostname`）并应用；MagicDNS 名称随之改变，除非设备已在 Tailscale 管理后台中改过名。 |
| `port` | `0` | 直连所用的 UDP 端口（`0`：每次启动时选一个空闲端口）。 |
| `socks5`、`http_proxy` | `""` | 供程序使用的代理监听地址；仅用户态模式、仅回环地址，两者不能相同。 |
| `accept_routes` | `false` | 使用其他节点共享的子网路由。 |
| `advertise_routes` | `[]` | 本节点共享的网络；不能带主机位，不能是 `/0`。 |
| `advertise_exit_node` | `false` | 把本节点提供为出口节点（加入 `0.0.0.0/0` 和 `::/0`）。 |
| `shields_up` | `false` | 拒绝所有入站连接。 |
| `control_url` | `""` | 高级：自己的控制服务器，例如 Headscale（PLAN.md D9）。只能用 HTTPS（纯 HTTP 仅限本机），不能含用户名、密码或查询参数；Tailscale 自己的地址视为 `""`。只在节点未登录时设置；已登录的节点保留原服务器，并在下次登录前报告 `control_changed`。 |

daemon 在每次启动后、每分钟一次、以及后端被外部停止时，把这些作为 tailscaled 首选项强制执行（`tsdoc.Prefs`），同时强制执行受管的几项：仅在用户态模式下由 tailscaled 内部应答 MagicDNS（`CorpDNS`）、关闭 Tailscale 自带的更新器、打开无人值守模式（`ForceDaemon`）。tailscaled 拒绝的首选项会把内核标记为失败，因此新 revision 会回滚。登录、出口节点和 DNS 来源都不是文档设置：登录通过 `tailscale.login`（登录 URL 或 auth key）和 `tailscale.logout` 完成，账户（状态、登录名、tailnet、节点名、密钥到期时间、控制服务器）在 `NetworkStatus.Tailscale` 中报告；出口节点是整台计算机的选择（见下文“出口节点”）。

## 保存与应用

保存只写入文档。应用是单独的显式操作：用已保存 revision 的冻结副本重启该网络的内核。如果新 revision 在宽限期内失败，daemon 会回到上一个已应用的 revision 并说明原因。

**启动时的投影。** MyGo DNS 接管 EasyTier 的 MagicDNS 期间（[dns.md](dns.md)），revision 中设置了 `[flags] accept_dns = true` 的内核会用一份副本启动，副本中只有该值改为 `false`（`<state>/run/<id>/core.toml`，0600，由 `configdoc.SetBool` 改写，其余文本保持原样）。出口节点也以同样方式投影（见下文“出口节点”）；新建的 EasyTier 模板默认设置 `[flags] disable_relay_data = true`（Android 在未显式设为 `false` 时也会随 `relay_network_whitelist = ""` 一同投影写入）。revision、文档以及编辑器显示的内容都不变。

## 出口节点

本机同一时间只使用一个出口节点，跨所有网络和引擎（PLAN.md D7）。这个选择保存在 `<state>/exit.json`（`localapi.ExitChoice`：网络、节点、节点名称、“允许访问局域网”），从不写进文档。`exit.list` 返回它以及每个运行中网络的所有候选，`exit.set` 修改它，`easytier-mygo-ctl exit list | use NETWORK NODE|list [--allow-lan] | off` 两者都能做。

- **候选。** Tailscale 网络中自荐为出口节点的节点（`PeerInfo.ExitOption`，按 `PeerInfo.NodeID` 选择）；只有 TUN 网络的可以选，用户态网络的列为 `proxy-only`。EasyTier 网络的在线对端（能力未知，因为 EasyTier 不通告它；由 `network.exit-test` 检测），以及其文档的 `exit_nodes` 作为一个故障切换条目（节点 `list`）。mini 内核（`mini`）或没有虚拟网卡的网络（`no-tun`）不能被选择。
- **Tailscale** 网络通过 tailscaled 的出口节点首选项（`ExitNodeID`、“允许访问局域网”）获得这个选择，与其他首选项一起强制执行；用户态网络的出口节点一律清空。修改立即生效。
- **EasyTier** 网络通过其内核启动用的副本获得它：被选中的网络保留其文档的 `exit_nodes`（节点 `list`）或换成选中的对端；其他网络启动时都不带 `exit_nodes`。修改涉及的网络会重启；文档从不改变。“允许访问局域网”只对 Tailscale 有效。
- **路由。** 只有被选中的网络可以掌管本机的出口路由（`daemonExitLease`）；不再被选中的网络会失去它们。把本节点提供为出口节点仍是每个网络自己的设置。
- **底层连接。** 当 EasyTier 出口节点承载本机流量时，让它自己的节点继续走物理路径的 `/32` 路由，也覆盖其他运行中的网络（`Daemon.underlayFor`）：它们配置的节点（主机名会被解析）、已打开连接的远端，以及 Tailscale 网络的直连节点端点——除非已有更具体的路由（本地网络、另一个网络的网段）覆盖该地址。Tailscale 网络的 DERP 中继地址未知，会经过出口节点；选择 tailnet 出口节点时，其他网络的流量同样如此（这些路由由 tailscaled 自己安装）。
- **从 0.3.x 升级。** 首次启动时根据文档创建 `exit.json`：恰好一个 EasyTier 网络带 `exit_nodes` 且开启自动路由时，它成为这个选择；有多个时不做选择，并由一条说明（`ExitPage.Notice`）列出它们，直到用户选择。
- **DNS。** 当 tailnet 全局出口节点承载本机流量且未被自定义上游覆盖时，其他名称经该节点的 DNS 代理解析（[dns.md](dns.md)）。自定义 DNS 条目也可以各自选择 `direct`（绕过全局出口直连）或独立的 DNS 专属 `exit` 节点（融合模式、Android Tailscale 或带 SOCKS5 的用户态 Tailscale 网络），且不会安装整机全局出口路由；同一网络不能同时为全局流量和自定义 DNS 使用两个不同的出口节点。

## 路由重叠

有虚拟网卡的网络会把一些网段路由进本机：EasyTier 网络是它自己的网段和其他节点共享的子网（mini 没有子网），Tailscale TUN 网络在登录后是 Tailscale 的网段（`100.64.0.0/10`、`fd7a:115c:a1e0::/48`），其他节点共享的子网仅在开启 `accept_routes` 时才路由。用户态和 `no_tun` 网络不路由任何网段。当这样的网段与本机的某个本地网络（已启用、且不是运行中网络自己的网卡）或另一个运行中网络的网段重叠时，本机只能访问其中之一，由系统的路由顺序决定。daemon 在网络状态中报告每处重叠（`NetworkStatus.Overlaps`，`internal/routemap`）；网络页面以提示条显示，`easytier-mygo-ctl list` 为每处重叠打印一行 `overlap:`。不拒绝、也不更改任何东西：重叠可能无害（在家时共享的家庭子网），只有用户知道。

## 密钥

`network_secret` 与安全模式私钥在表单中遮蔽显示，从不写入日志、API 快照或诊断包，也不会持久化到用户文档、其冻结副本和内核启动所用的副本以外的地方（均为状态目录中的 0600 文件）。

Tailscale 文档不含密钥。网络的身份（`tailscaled.state`）位于 `<state>/identities/<id>/`（0700；文件 0600），最多保留五个备份，分别在登录后、密钥变化后和更换内核前生成。缺失、为空或损坏的文件会在 tailscaled 启动前从最新的完好备份恢复，因为空文件会让 tailscaled 创建一个新节点；损坏且没有完好备份时阻止启动，文件保持原样。只有删除网络才会删除身份；登出会删除其备份，因为那时备份里的节点已不被控制服务器接受。auth key 只用于一次登录，从不保存、写入日志或放进错误信息。
