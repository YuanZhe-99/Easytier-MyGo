# MyGo DNS

Windows 区分 NRPT 注册表分支不存在和读取出错。检查或清理失败时持续显示错误并重试。macOS 遇到域名冲突时保留其他程序的解析器文件。清理时拒绝重定向的解析器目录，即便文件清理失败也会尝试撤销动态存储条目。

即使关闭 DNS 或停止最后一个网络，清理失败后仍会重试。在系统确认清理完成前，状态显示失败。Linux 助手使用或删除 `etmdns` 前核验设备类型和归属别名。旧版虚拟网卡通过原解析器地址和 `/32` 前缀识别。保留与其同名的其他设备。

守护进程为所有网络运行同一个 DNS 解析器（`internal/dnsmanager`）。它为每个运行中网络的电脑提供名称，继续解析曾使用 EasyTier MagicDNS 的网络的旧名称，转发其他所有名称，并把本机对这些名称的查询路由给自己。在 MyGo DNS 接管期间，EasyTier 自带的 MagicDNS 不再修改系统 DNS。

## 名称

| 名称 | 何时解析 | 示例 |
|---|---|---|
| `<host>.<network>.mygo.internal` | 始终，适用于每个运行中的网络 | `nas.home.mygo.internal` |
| `<host>.<zone>` | 网络的配置中有 `[flags] accept_dns = true`；`<zone>` 为其 `tld_dns_zone`，默认 `et.net` | `nas.et.net` |
| 用户在 `mygo.internal` 下设置的别名 | 始终；以 `CNAME` 指向目标，目标是运行中网络的名称时一并给出其地址 | `files.mygo.internal` → `nas.home.mygo.internal` |
| 虚拟地址的反向记录（`PTR`） | 地址属于运行中的网络 | `2.126.126.10.in-addr.arpa` → `nas.home.mygo.internal` |
| tailnet 自己的名称：`<node>.<tailnet>.ts.net` 及其额外记录 | 其 Tailscale 网络已登录并在运行（[Tailscale 网络](#tailscale-网络)） | `nas.tail1234.ts.net` |

- `<host>` 是节点主机名的小写形式，字母和数字以外的连续字符替换为 `-`；其他文字的名称以 IDNA 编码（`dnsmanager.Label`）。Tailscale 节点的 `<host>` 是其 MagicDNS 名称的第一个标签，它在所属 tailnet 内唯一。旧的 `<zone>` 名称沿用 EasyTier 的规则：主机名保持原样，且只有它是单个 DNS 标签时才发布（`dnsmanager.LegacyLabel`）。
- `<network>` 是网络的标签。默认跟随网络名称，按创建顺序在各网络之间保持唯一（`home`、`home-2`），因此重命名网络时其名称随之改变。在“设置 › DNS”或用 `dns label` 设置的标签（`profiles.Profile.DNSLabel`）在重命名后保持不变；清空后重新跟随网络名称。0.3.5 保存的标签若与名称生成的标签相同，会在启动时清除，该网络从此跟随名称（`migrateDNSLabels`）。`.internal` 已由 ICANN 保留给私有用途，因此这些名称不会与公网名称冲突。
- 应答包含节点的虚拟 IPv4（`A`）和 IPv6（`AAAA`），TTL 为 10 秒。包含本机自己的节点，不包含公共中继服务器。
- **重名不会合并。** 被两个不同节点占用的名称不予解析，并作为冲突列出（“设置 › DNS”、`dns status`）。同一节点以相同地址出现两次，只算一个名称。
- **旧名称绑定到网络。** 第一个单独占用某个旧名称的网络保留它（`<state>/dns/bindings.json`）。该网络停止时，此名称应答“名称不存在”，且绝不转发；其他网络占用它时视为冲突，直到用户选择网络（`dns.bind`）。删除网络会同时删除它的绑定。
- 名称只来自运行中的网络。网络停止、失败或被删除时，其名称立即消失；不会用旧数据应答。
- **独立模式与融合模式共用。** MyGo DNS 对两种网络模式一视同仁：`<host>.<network>.mygo.internal` 用网络标签区分不同网络，Tailscale 各自的 `*.tailXXXX.ts.net` 后缀也互不冲突。在融合模式下，碰撞虚拟 IP 的反向 `PTR` 查询按 `Settings.NetworkPriority` 决定归属（`Registry.SetPriority`）；融合 SOCKS5/HTTP 代理通过 `Manager.ResolveHost` 解析域名并获取所属网络提示，使发往 `<host>.<network>.mygo.internal` 的连接即使在另一网络 IP 优先级更高时也能准确到达被覆盖的节点（而未知私有域名返回 NXDOMAIN，绝不泄露给上游）。
- **空闲省电：** 当系统 DNS 关闭、不可用、空闲或健康（`StateOff`、`StateUnavailable`、`StateIdle`、`StateActive`）时，`Manager.Run` 会停用 60 秒系统 DNS 重试定时器，仅在系统 DNS 配置失败或不受支持时启用。

## 查询由谁应答

[Android 待机](android.md#dns)时，本地解析器停止监听后，VPN 仍可收到查询。如果监听器仍不可用，`Mux.answerDNS` 对 `mygo.internal` 区域及查询到达时匹配的网络后缀在本地返回 `SERVFAIL`。客户端可以重试，底层网络不会收到这些名称。解析器运行时按以下顺序处理。

1. `mygo.internal` 下的名称：由注册表应答，否则“名称不存在”。绝不转发。
2. 运行中网络的反向区域内的名称：由注册表应答，否则“名称不存在”。绝不转发。
3. 转发规则后缀下的名称（最长后缀优先）：发往该规则的服务器。用户的规则优先于任何 tailnet。
4. tailnet 后缀下的名称（最长优先）：先看是否为该 tailnet 自己的名称，否则发往其分流 DNS 服务器；没有服务器的后缀（MagicDNS 后缀）对其余名称回答“名称不存在”。
5. tailnet 在其后缀之外的额外记录：由注册表应答。
6. 旧区域内的名称：有运行中的网络发布时由注册表应答；绑定到当前不应答的网络时为“名称不存在”；否则发往本机的服务器。`www.et.net` 这类公网名称照常解析。
7. 其他名称：有序上游列表（`upstream_list`，默认第 1 条为动态 `system` 占位项，实时跟随本机默认 DNS 服务器）、被选来应答其他所有名称的 tailnet（`tailnet_upstream`），或在未配置自定义上游时使用当前生效的 Tailscale 全局出口节点 DNS 代理。只有开启“接管全部 DNS”时（桌面特权助手模式下接管整机查询；免授权融合模式下在统一 SOCKS5/HTTP 代理内经 `ResolveHost` 生效），或路由切换的一瞬间，名称才会这样到达解析器。

转发的查询绝不发往解析器自身（`127.0.0.153`、`169.254.53.53`）、回环 53 端口、Tailscale 的 `100.100.100.100` 或 EasyTier 的 `100.100.100.101`。

## 上游服务器、安全 DNS 与查询策略

“其他名称”使用有序的上游条目列表（`Settings.UpstreamList`；旧版 `Settings.Upstreams` 会在读取时自动映射为直连自定义条目以保持向后兼容）：

- **动态系统默认 DNS（`kind: "system"`）：** 默认位于第 1 位，从不把网卡的当前 IP 写死进列表。每次查询都会实时读取本机当前的 DNS 服务器（`DefaultUpstreams` / `System.Upstreams`），因此切换 Wi-Fi、有线或蜂窝网络时自动切换。它支持调整顺序、在至少保留一条自定义服务器时移除，以及随时一键恢复。
- **自定义 DNS 服务器（`kind: "custom"`）：** 支持普通 UDP（`1.1.1.1`、`8.8.8.8:53`、`[2606:4700:4700::1111]:53`、`udp://...`）、TCP（`tcp://...`）、**DNS-over-TLS**（`tls://1.1.1.1`、`tls://dns.google:853`，RFC 7858）与 **DNS-over-HTTPS**（`https://1.1.1.1/dns-query`、`https://dns.google/dns-query`，RFC 8484，复用 HTTP/2 连接池且不走系统代理）。域名型 DoT 与 DoH 绝不调用操作系统解析器（避免在开启“接管全部 DNS”时递归死循环）：优先使用用户可选填写的 `bootstrap` 引导 IP，否则经直连系统 DNS（或在走出口节点时经该出口节点自身）执行无环自举解析。
- **直连与独立出口节点路由（`route`）：** 默认为 **`direct`（直连）**，通过套接字接口绑定到物理默认路由网卡（`BindDirectDial`：Windows `IP_UNICAST_IF` / `IPV6_UNICAST_IF`、Linux `SO_BINDTODEVICE`、macOS `IP_BOUND_IF` / `IPV6_BOUND_IF`；Android 本身已被排除在 `VpnService` 之外），因此在全局出口开启时也能真正绕过全局出口直连而不污染系统路由表（局域网、链路本地和虚拟网段目标保持不绑定）。选择 **`exit`（出口节点）** 时，**仅将**该自定义 DNS 服务器的查询经所选出口节点发出（`exit_network`、`exit_node`，留空表示跟随当前全局出口）——独立于本机的全局出口选择：
  - **桌面融合模式**（特权 TUN 与免授权代理）下，任意运行中的 Tailscale 网络（支持 UDP/TCP/DoT/DoH）和非 mini 的 EasyTier 网络（IPv4 TCP DNS/DoT/DoH，经 EasyTier 仅支持 TCP 的 SOCKS5 桥接时自动将 UDP 升级为 RFC 1035 TCP）均可独立承载 DNS 出口，绝不安装整机双半段默认路由，也不显示全局出口徽标（`IsGlobalExit`）。
  - **Android**（始终融合模式）下，Tailscale 网络通过 `tsnet.Server.Dial` 独立拨号；EasyTier 支持跟随当前全局出口。
  - **桌面独立模式**下，可使用当前生效的全局出口或配置了 `socks5` 的用户态 Tailscale 网络；独立于全局出口的 TUN 出口需要切换至融合模式。
  - 单个引擎实例底层同一时间只能配置一个出口节点，因此禁止同一网络同时使用两个不同的出口节点（全局与 DNS，或两条 DNS 条目之间；`checkDNSExitConflicts`）。
  - **直连兜底：** 每当走出口节点的自定义 DNS 条目所选出口离线、网络停止、当前模式不可用或应答失败时，该条目会自动回退为直连（`QueryLog.DirectFallback`、`Status.UpstreamStates`），并在“设置 › DNS”中以警告样式明确提示。
- **查询策略（`Settings.UpstreamStrategy`）：**
  - `fallback`（默认，**顺序优先**）：按列表顺序询问，上一条超过 300 毫秒未答复、失败或返回 `SERVFAIL` / `REFUSED` 时并发启动下一条。
  - `strict`（**严格顺序**）：必须等当前条目失败、超时或返回 `SERVFAIL` / `REFUSED` 后才询问下一条（第 1 条为高延迟出口节点时避免提前向备用直连服务器泄漏查询）。
  - `parallel`（**并发**）：同时向全部条目发起查询，采用最先到达的有效应答（`NOERROR` 或 `NXDOMAIN`）并立即取消其余请求。
  - `fastest`（**自动择优**）：按条目记录指数滑动平均（EWMA）响应耗时（含失败冷却与周期重探），自动优先使用最快的健康条目并在失败时回退。

应答按策略和具体路径分别缓存，有效期取其 TTL（最多 5 分钟；“名称不存在”最多 1 分钟）。上游服务器给出的应答若把公网名称指向运行中网络的地址，会被丢弃（DNS 重绑定）。

## Tailscale 网络

Tailscale 网络在已登录且运行时（`NetworkStatus.Tailscale` 状态为 `Running`，密钥未过期）提供名称。通过本应用登出或停止网络会立刻撤走一切；密钥过期或在别处登出则在该网络的下一次检查时撤走（最多 10 秒）。在节点开始运行时以及之后每 30 秒读取一次其 tailscaled 的 DNS 配置（`dns-config`）（PLAN.md D5）：

- **它的节点**和其他网络的节点一样获得 `<host>.<network>.mygo.internal` 名称。
- **它自己的名称**（各节点的 MagicDNS 名称和 tailnet 的额外记录，仅 `A`/`AAAA`）由解析器应答；MagicDNS 后缀会路由到解析器。
- **分流 DNS** 后缀路由到解析器并转发：用户态网络经它自己的 tailscaled（`dns-query`，它知道 tailnet 的服务器，并经 tailnet 访问它们）；TUN 网络直接发往服务器，先普通 DNS，再 DNS-over-HTTPS。从不使用 Tailscale 的 `100.100.100.100`、回环地址或出口节点的 DNS 代理（`http://`），因此本机的 DNS 从不依赖 tailscaled。经 tailnet 得到的应答不做重绑定过滤：其私有服务器本就会返回私有地址。
- **全局服务器**（“Override local DNS”）默认关闭。可在设置 › DNS 或用 `dns tailnet-upstream` 选一个 Tailscale 网络，在它运行期间由其全局服务器应答其他所有名称（用户态模式下经其 tailscaled）；它停止后改回本机的服务器。
- **出口节点。** 当本机的出口节点是承载本机流量的 tailnet 节点且未配置自定义上游时（[configuration.md](configuration.md)），其他所有名称经该节点的 DNS 代理解析（`NetworkDetail.Tailnet.ExitDNS`：经 HTTP 发往该节点 tailnet 地址的 DNS，规则 `exit`），而不是本机的服务器，这样查询与流量从同一处离开；失败时应答 `SERVFAIL`，不会回退。`tailnet_upstream` 或显式配置的自定义上游列表（各条目自行决定 `direct` 或 `exit`）优先级更高。
- **绝不**：tailnet 不能应答或路由 `mygo.internal` 和 `arpa` 下的任何名称（PLAN.md D9）。两个 tailnet 声明同一后缀或名称即为冲突，列在 `dns status` 中，双方都得不到它。搜索域只显示（`NetworkDetail.Tailnet.Domains`），从不应用。不路由 tailnet 地址的反向区域，因此 Tailscale 自己的应用继续应答它们。
- 本机上的 Tailscale 自带应用若登录了同一 tailnet，也会把同一后缀路由到它的解析器；两边应答的名称相同。

Tailscale 下发的网络 DNS 在 `NetworkDetail.Tailnet` 中（后缀、分流路由、全局服务器、搜索域、额外记录）；`dns status` 会列出每个 tailnet 的路由。

## 系统 DNS

只有特权助手会路由本机的 DNS。免授权方式下系统不会有任何改动（`StateUnavailable`），但只读的系统 DNS 探测（`DefaultUpstreams`）依然可用，因此“查询”、`dns query`，以及开启融合模式与“接管全部 DNS”后的统一融合代理（`Manager.ResolveHost`）均可使用配置好的上游列表、安全 DNS、查询策略与独立出口路由。只有在 MyGo DNS 开启且至少有一个网络运行时，解析器才提供服务并设置路由；否则它设置的一切都会被移除。

| 系统 | 机制 | 解析器 | 移除方式 |
|---|---|---|---|
| Linux | 在虚拟接口 `etmdns` 上设置 systemd-resolved 的链路配置：DNS 服务器、`~zone` 路由域（接管全部 DNS 时为 `~.` 并设为默认路由），关闭 LLMNR、mDNS、DNSSEC 与 DNS over TLS | `etmdns` 上的 `169.254.53.53:53` | 删除 `etmdns`，其配置随之消失 |
| Windows | `HKLM\SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig` 下的 NRPT 规则，键名为 `{00000000-5b7f-4e2a-9c1d-e7a5…}`（每个正向区域以及接管全部 DNS 的 `.` 各自单独成一条规则，避免其他程序的冲突规则连带丢弃无关区域；反向区域另按最多 50 个分组；前导零排在随机 GUID 之前，例如残留的 EasyTier MagicDNS 规则；旧前缀 `{6d3c8e1a-5b7f-4e2a-9c1d-e7a5…}` 的键也会一并清理），然后刷新计算机策略（`RefreshPolicyEx`，使 DNS 客户端重新读取 NRPT），再执行 `ipconfig /registerdns` 与 `/flushdns` | `127.0.0.153:53` | 删除带此前缀的键 |
| macOS | 带本应用标记头的 `/etc/resolver/<zone>` 文件（区域经 `ValidZone` 校验并通过 `os.OpenRoot` 原子写入）；接管全部 DNS 时在动态存储中加一条补充项（经标准输入直接调用 `/usr/sbin/scutil`，不经 shell 或临时文件） | `127.0.0.1:53` | 删除带标记的文件和该条目 |
| Android | 应用的 VPN：DNS 服务器为 `100.100.100.53`，由 `netmux` 转给解析器；以及各网络的搜索域（[android.md](android.md)） | 应用内的回环端口 | VPN 关闭 |

- Linux 仅在 `/etc/resolv.conf` 指向 resolved 的存根（或 `nsswitch.conf` 先查询 `resolve`）且 resolved 能应答时受支持；否则不做任何改动并显示原因。若组策略自带 NRPT 规则，Windows 会拒绝（此时 Windows 忽略本地规则表）。
- 本机自己的服务器：resolved 的上游（`/run/systemd/resolve/resolv.conf`，只读模式下回退读取 `/etc/resolv.conf`）、已启用网络适配器的 DNS 服务器（Windows：拥有默认网关的物理网卡按路由 metric 升序排在虚拟/TUN 网卡之前，跳过 EasyTier MyGo 自身创建的 TUN，`selectWindowsUpstreams`；链路本地 IPv6 服务器，例如路由器的 `fe80::1`，保留其接口，`dnsServerAddr`）、`/etc/resolv.conf`（macOS）、手机的网络连接（Android）。
- **“接管全部 DNS”仅在可行时生效。** 只有路由前与路由后检查均通过后（`Manager.checkAllPre`、`Manager.checkAllPost`），其他所有名称才会路由到解析器（即上文的 `.`）：在 Windows 上，向 DNS 客户端（程序使用的途径）查询一个无人使用的名称 `_probe-<随机>.mygo.internal`，解析器必须收到这次查询（`Prober`；也可能有其他 VPN 或防火墙在处理 DNS）；应答其他名称的服务器必须在 4 秒内应答对根域名服务器的查询；并且在写入 `.` 之后立即向上游发送带唯一随机数的探测查询（`_loop-<随机>.invalid`），确认开启 `.` 没有与其他 VPN 或 DNS 代理形成回流死循环。任一检查失败或检测到环路时，`.` 会暂不写入或立即毫秒级撤回，只保留 MyGo DNS 自己的区域路由，其他名称继续交给本机服务器，避免拖垮整机 DNS。状态会说明原因（`Status.AllPaused`：`unreachable`、`no-answer` 或 `loop`；“设置 › DNS”中的警告行、`dns status`）。检查在即将路由全部名称时、设置更改后、暂停期间重试时（`loop` 状态会等待设置或本机上游变化后再重检，绝不每分钟反复闪断）、网络连接成功或出口节点上线时（`Manager.NotifyNetworkChange`，避免后台服务开机后干等 60 秒），以及连续三个转发名称失败时（最多每 10 秒一次）进行。当 tailnet 全局出口节点承载本机流量且未被自定义上游覆盖时，它的 DNS 途径视为通过：其他名称绝不会绕过出口节点回落到别处。
- **不留残余。** 守护进程停止时移除自己的路由。启动时先清除之前的守护进程留下的设置。在 Linux 上，助手的单元每次停止后还会运行 `easytier-mygo-svc dns-cleanup`（`ExecStopPost`），因此崩溃不会把名称留给已不存在的解析器；`helper uninstall` 也会运行它。MyGo DNS 未写入的设置（其他链路、其他 NRPT 规则、其他 resolver 文件）一律不碰。
- 自己做 DNS 解析的程序（开启安全 DNS 的浏览器、Windows 上的 `nslookup`、macOS 上的 `dig`）看不到这些名称。

## EasyTier 自带的 MagicDNS

MyGo DNS 接管期间（已开启且系统适配器受支持），配置中开启了 `accept_dns` 的网络会在关闭它的情况下启动：内核使用冻结修订版的副本 `<state>/run/<id>/core.toml`（0600）启动，其中只改了 `accept_dns`（`supervisor.Config.Project`）。用户的配置及其修订版保持不变，`accept_dns = true` 让网络保留旧名称，改由 MyGo DNS 解析。关闭 MyGo DNS，或在无法路由的电脑上，内核按原配置启动。开启或关闭 MyGo DNS 时，使用 MagicDNS 的运行中网络会重启一次。EasyTier mini 没有 MagicDNS。

## 证书

MyGo DNS 开启时，网络的证书任务会在原有名称（`<host>`、`<host>.<zone>`、虚拟 IPv4）之外加入 `<host>.<network>.mygo.internal`；不会删除任何名称，因此已有的 `https://nas.et.net` 继续使用它的证书（[certificates.md](certificates.md)）。名称只在它自己的证书中改变；DNS 绝不会把一个名称重定向为另一个。

## 设置

保存在 `<state>/dns/settings.json`：

| 字段 | 默认值 | 含义 |
|---|---|---|
| `off` | false | 关闭 MyGo DNS：不做路由，EasyTier 的 MagicDNS 按各配置运行 |
| `all` | false | 接管全部 DNS：在可行时，本机的所有查询都交给解析器（[系统 DNS](#系统-dns)）；免授权融合模式下在统一代理内启用上游解析 |
| `upstream_list` | `[system]` | 有序上游条目列表（`{kind: "system"|"custom", address, bootstrap, route: "direct"|"exit", exit_network, exit_node, exit_name}`） |
| `upstream_strategy` | `fallback` | `upstream_list` 的查询策略：`fallback`（顺序优先，300 毫秒阶梯）、`strict`（严格顺序）、`parallel`（并发）或 `fastest`（自动择优） |
| `upstreams` | — | 旧版扁平服务器列表（`upstream_list` 为空时自动映射为直连自定义条目） |
| `rules` | — | `{suffix, servers}`：后缀下的名称发往各自的服务器；`mygo.internal` 不能转发 |
| `aliases` | — | `{alias: target}`：用户自己在 `mygo.internal` 下的名称；网络自己的名称优先于别名 |
| `tailnet_upstream` | — | 一个 Tailscale 网络，在它运行期间由其全局服务器应答其他所有名称；为空则使用 `upstream_list` |

## 本地 API 与 CLI

所有 `dns.*` 请求都属于写权限：状态中包含最近的查询。

| 请求 | 参数（`Request.DNS`） | 应答 |
|---|---|---|
| `dns.status` | — | `Response.DNS`（`dnsmanager.Status`：状态、已路由的区域、“接管全部 DNS”是否暂停及原因、实时系统 DNS、上游列表与兜底状态、DNS 出口候选、网络、名称、冲突、最近 100 次查询） |
| `dns.set` | `settings` | 应用后的状态 |
| `dns.query` | `name`、`type`（默认 `A`） | `Response.DNSQuery`：应答，以及给出应答的规则、服务器、出口网络或直连兜底信息 |
| `dns.bind` | `name`、`Request.Network` | 状态；该旧名称保留给此网络 |
| `dns.label` | `label`、`Request.Network` | 状态；网络的名称改为 `<label>.mygo.internal`；`label` 为空则跟随网络名称（`NetworkInfo.LabelAuto`） |

MyGo DNS 解析某网络时，`NetworkStatus.DNSZone` 与 `PeerInfo.DNSName` 给出该网络的区域和各节点的名称；节点行复制的就是这个名称（[gui.md](gui.md)）。

```bash
easytier-mygo-ctl dns status
easytier-mygo-ctl dns query nas.home.mygo.internal
easytier-mygo-ctl dns strategy parallel
easytier-mygo-ctl dns upstream-add https://1.1.1.1/dns-query --direct
easytier-mygo-ctl dns upstream-add tls://dns.google --bootstrap 8.8.8.8 --exit NETWORK-ID:10.126.126.5
easytier-mygo-ctl dns upstream-move 2 1
easytier-mygo-ctl dns upstream-remove 3
easytier-mygo-ctl dns rule-add corp.example 10.8.0.53
easytier-mygo-ctl dns alias files.mygo.internal nas.home.mygo.internal
easytier-mygo-ctl dns all on
easytier-mygo-ctl dns label NETWORK-ID lab
easytier-mygo-ctl dns label NETWORK-ID
easytier-mygo-ctl dns bind nas.et.net NETWORK-ID
easytier-mygo-ctl dns tailnet-upstream NETWORK-ID
easytier-mygo-ctl dns off
```

## 限制

- 不路由 IPv6 反向区域；网络的反向区域按八位边界覆盖其 IPv4 范围（最多 256 个区域）。
- Linux 需要 systemd-resolved；没有它的 NetworkManager、普通 `resolv.conf` 与其他本地解析器都会显示为不支持。
- “接管全部 DNS”直接转发到本机的服务器，因此对到达解析器的名称，不会遵循其他链路自己的路由（例如 Windows 或 macOS 上 VPN 的搜索域）。
- tailnet 中仅供出口节点使用的解析器不予采用；出口节点承载本机流量期间使用它自己的 DNS 代理。
