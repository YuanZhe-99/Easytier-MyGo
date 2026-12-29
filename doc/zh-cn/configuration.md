# 配置管理

## 原文文档

每个网络配置都保存为纯文本 TOML 文档：EasyTier 网络使用 EasyTier 原生配置格式，Tailscale 网络使用本应用精简定义的 TOML 格式（见下文[Tailscale 配置文档](#tailscale-配置文档)）。原始文本始终是唯一事实来源——使用图形表单编辑时绝不会将整份文件反序列化后重写，因此手写的注释、键顺序、排版以及表单尚未覆盖的上游新字段都会完整保留。

- **修订哈希与冲突检查**：每次修订由文本的 SHA-256 哈希标识。保存时必须指明编辑所基于的修订版本；若磁盘文件已被外部或其他会话修改，保存会返回 `conflict` 冲突错误而不会覆盖他人修改。
- **原子写入与滚动备份**：所有保存操作均采用临时文件原子替换，并为每个网络自动保留最近 10 份历史备份。
- **草稿保存与启动前校验**：尚未填完或格式有误的草稿可以随时保存。只有在连接网络或应用新配置时才会执行启动前校验——包括检查 `instance_id` 是否为合法 UUID、`exit_nodes` 是否为不带网段前缀的纯 IP 地址、特权助手路径安全规则，以及调用 `easytier-core --check-config`（Android 上调用 `libeasytier_ffi` `parse_config`）。

## 表单投影

图形化配置表单编辑的是 TOML 文档的类型化投影（`configdoc.Values`）。点击保存时，`configdoc.Changes` 计算用户实际修改过的字段，`configdoc.ApplyValues` 仅精准改写这些字段在原文中的字节区间，并在写入前重新解析以确保生成的 TOML 语法合法。表单未展示的高级段落（如自定义 ACL 规则表）可在 **TOML** 选项卡中直接编辑，且在表单保存其他字段时原样保留。

新建 EasyTier 网络时会自动生成 UUID 格式的 `instance_id`；若导入的配置文件缺失或留空 `instance_id`，表单会在下次保存时自动补全，并提供**重新生成**按钮。

## 内核版本兼容与 EasyTier mini

表单投影同时兼容 EasyTier 2.6 与 2.7 的配置结构，包括两代 WireGuard 入口配置格式（2.6 的客户端网段 `client_cidr` 与 2.7 的具名客户端列表 `[[vpn_portal_config.clients]]`）、`tcp_stun_servers`、`socket_mark`、`prefer_peer_relay`、`derp://` 节点 URI 以及 `[[port_forward]]` 可选备注字段 `comment`。当文档使用了当前所选内核不支持或会忽略的字段时，`configdoc.VersionConflicts` 会在编辑器顶部给出明确提示。

**EasyTier mini 副本**：由于 EasyTier mini 会静默忽略大量不支持的高级配置而不报错，本应用绝不会原地将现有网络切换为 mini。点击**创建 mini 副本**（`network.mini-copy`）会基于已保存文档新建一个名为 `<原名称> (mini)` 的独立网络，自动剔除 mini 不支持的配置项（`configdoc.StripForMini`）并生成新的 `instance_id`，原网络完好保留。在 mini 副本的编辑器中，所有不被 mini 支持的选项均会以醒目颜色标注说明。

## Tailscale 配置文档

Tailscale 网络（`network.create` 指定引擎 `tailscale`，或执行 `easytier-mygo-ctl tailscale create`）以 `tsdoc.Template()` 为初始模板。`tsdoc.Parse` 拒绝任何未知键名，防止拼写错误或误粘贴的 EasyTier 配置被静默忽略：

| 键名 | 默认值 | 说明 |
|---|---|---|
| `mode` | `"userspace"` | `"userspace"` 无需管理员权限，通过本地代理（或融合模式）访问 tailnet；`"tun"` 在特权助手下创建整机虚拟网卡（独立模式下每台电脑限一个 Tailscale TUN 网络，见 [run-modes.md](run-modes.md)）。 |
| `hostname` | `""` | 向 tailnet 宣告的设备名（留空 `""` 时使用操作系统主机名，最长 63 字节）。`easytier-mygo-ctl tailscale hostname` 仅原地改写该字段并立即应用；除非在 Tailscale 管理后台手动重命名过设备，否则 MagicDNS 名称会随之更新。 |
| `port` | `0` | WireGuard 直连监听的 UDP 端口（`0` 表示每次启动自动选择空闲端口）。 |
| `socks5`, `http_proxy` | `""` | 用户态模式下供本地程序使用的 SOCKS5 与 HTTP 代理监听地址（仅限回环地址，且两者端口不得相同）。 |
| `accept_routes` | `false` | 是否接受 tailnet 内其他节点共享的子网路由。 |
| `advertise_routes` | `[]` | 本机向 tailnet 共享的子网 CIDR 列表（不得包含主机位，且不得为 `/0` 默认路由）。 |
| `advertise_exit_node` | `false` | 将本机作为出口节点提供给 tailnet（自动宣告 `0.0.0.0/0` 与 `::/0`）。 |
| `shields_up` | `false` | 拒绝来自 tailnet 其他设备的所有入站连接。 |
| `control_url` | `""` | 自定义控制服务器地址（如自建 Headscale）。必须使用 `https://`（仅本机回环地址允许 `http://`），且不含用户名、密码或查询参数。仅在未登录状态下修改会在下次登录时生效；已登录节点修改后会提示 `control_changed`，需重新登录切换服务器。 |

守护进程在实例每次启动后、每分钟定时巡检以及外部状态变动时，都会将这些字段连同受管不变量（仅在用户态开启内置 `CorpDNS`、关闭 Tailscale 自带更新器、开启 `ForceDaemon` 无人值守模式）同步为 `tailscaled` 首选项（`tsdoc.Prefs`）。若 `tailscaled` 拒绝某项首选项，当前修订即判定失败并自动回退。账号登录登出（`tailscale.login` / `tailscale.logout`）与全局出口节点选择不属于文档字段。

## 保存与应用

点击**保存**只会更新磁盘上的 TOML 文件，不会打断正在运行的网络。**应用**是独立的显式操作：守护进程为已保存的修订生成冻结副本并重启该网络的引擎；若新修订在 30 秒确认窗口内未能通过健康检查，supervisor 会自动回滚至原先正常运行的修订并报告失败原因。

**启动时运行时投影**：部分跨网络全局功能仅调整传给 `easytier-core` 的运行时临时副本（`<state>/run/<id>/core.toml`，权限 `0600`），磁盘上的原始文档与修订哈希保持不变：
- 当 MyGo DNS 接管系统 DNS 时（[dns.md](dns.md)），即使原文设有 `[flags] accept_dns = true`，运行时副本也会将其投影为 `false`，避免 EasyTier 内置 DNS 与 MyGo DNS 争抢系统配置。
- 全局出口节点功能仅将选定的出口 IP 投影到当前担任出口的 EasyTier 网络运行时副本中。
- 融合模式下，EasyTier 引擎运行时自动投影 `no_tun = true`、`use_smoltcp = true` 与本地回环 `socks5_proxy` 桥接地址。
- 新建 EasyTier 模板默认设置 `[flags] disable_relay_data = true`（Android 端除非原文显式设为 `false`，否则运行时也会默认投影该项）。

## 出口节点

整台电脑或手机在同一时刻最多启用一个跨引擎全局出口节点。当前选择保存在 `<state>/exit.json`（`localapi.ExitChoice`：网络 ID、节点标识、显示名称与 `allow_lan`），不修改任何网络的 TOML 文档，可通过**设置 › 出口节点**、`exit.list` / `exit.set` 或 `easytier-mygo-ctl exit list | use NETWORK NODE|list [--allow-lan] | off` 管理。

- **可选节点**：
  - **Tailscale**：tailnet 中宣告了出口能力的节点（`PeerInfo.ExitOption`，按 `NodeID` 选择）。独立模式下仅整机 TUN 网络的节点可选（用户态网络节点标为 `proxy-only`，且 macOS 需启用融合模式）；融合模式下任意运行中的 Tailscale 网络节点均可选作全局出口。
  - **EasyTier**：具备虚拟网卡或处于融合模式下的在线节点（因 EasyTier 协议不广播出口能力标志，可通过 `network.exit-test` 实测外网连通性），以及该网络文档中预设的 `exit_nodes` 故障转移列表（`list`）。EasyTier mini 与免授权独立模式下的 `no_tun` 网络不支持全局出口。
- **生效方式**：Tailscale 网络通过 LocalAPI 首选项（`ExitNodeID` 及**允许访问局域网**）即时生效；EasyTier 网络通过运行时配置投影为所选网络注入出口节点并清空其他 EasyTier 网络的 `exit_nodes`，仅按需重启受影响的网络实例，原始 TOML 文档绝不改动。
- **路由租约与底层绕行**：同一时刻只有选定的出口网络持有守护进程的出口路由租约（`daemonExitLease`）。`internal/exitroute` 在写入内核路由前会先落盘恢复日志，安装双半段默认路由（`0.0.0.0/1` 与 `128.0.0.0/1`），并自动为所有运行中网络的已配置对端地址、活动连接远端以及 Tailscale 直连/DERP 中继端点维护指向物理网关的 `/32` 绕行路由（`Daemon.underlayFor`），确保虚拟隧道底层流量绝不死循环进入出口隧道。
- **桌面路由协调与旁路主机名缓存（`exitroute.Manager`）**：启动时优先恢复崩溃日志；当没有需要检查状态的出口且无自有路由或待清理日志时，常规协调跳过系统路由表枚举（已配置出口时，即使关闭了自动路由仍可能读取路由表用于状态展示）。旁路主机名在管理器锁外共享单批最长 2 秒的 DNS 解析预算，仅允许最新同步代次提交结果：解析成功缓存 5 分钟，失败后等待 30 秒重试，替换下的旧地址最多额外保留 1 分钟宽限期，且撤回出口无需等待在途域名解析完成。
- **DNS 协同**：当全局流量经由 Tailscale 出口节点转发且未配置自定义上游列表时，公共域名查询会自动经由该出口节点的 DNS 代理（[dns.md](dns.md)）解析。此外，在**设置 › DNS**中还可以为单条自定义 DNS 服务器独立选择**直连**（绑定物理默认网关网卡）或专属**出口节点**，无需开启整机全局出口路由。

## 路由重叠

独立模式下拥有虚拟网卡的网络会向操作系统注入其虚拟网段及共享子网路由（EasyTier 为自身网段与对端 `proxy_cidrs`；Tailscale 登录且开启 `accept_routes` 后为 `100.64.0.0/10`、`fd7a:115c:a1e0::/48` 及共享子网）。一旦某个虚拟路由网段与本机活动的物理局域网网卡或其他运行中网络的路由发生重叠，守护进程会在 `NetworkStatus.Overlaps`（`internal/routemap`）中如实报告，在网络面板顶部展示提示卡片，并在 `easytier-mygo-ctl list` 中输出 `overlap:` 提示行。程序不会擅自拦截或篡改路由（例如人在家中时远端节点同时共享了家里同网段路由往往是正常配置）；如需同时连接多个重叠网段的网络，开启**融合模式**即可通过精确主机路由与网络优先级彻底消除冲突。

## 密钥与身份安全

- **EasyTier 密钥保护**：`network_secret` 与安全模式私钥在界面表单中默认遮盖，从 `easytier-cli node` 读取后在进入任何内存缓存、日志、API 响应、事件记录或诊断包之前即被清空，仅保存在状态目录内权限为 `0600` 的配置文件与运行时副本中。
- **Tailscale 设备身份与 Auth Key**：Tailscale 配置文档本身不含任何密钥。设备身份（`tailscaled.state`）存放在 `<state>/identities/<id>/`（目录权限 `0700`，文件权限 `0600`），并在登录成功、密钥轮换及内核升级前自动保存最多 5 份滚动备份。启动前若发现 `tailscaled.state` 缺失、为空或损坏，supervisor 会优先从最新可用备份恢复，绝不任由 `tailscaled` 因空状态文件静默注册重复新设备；若文件损坏且无可用备份则会安全中止启动并保留现场。登出账号时会一并清理已失效的身份备份；删除网络时才会移除身份目录。一次性 Auth Key 仅在单次 `start` 请求中传递，绝不落盘、记入日志或出现在错误信息中。
