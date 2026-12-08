# MyGo DNS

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

按以下顺序：

1. `mygo.internal` 下的名称：由注册表应答，否则“名称不存在”。绝不转发。
2. 运行中网络的反向区域内的名称：由注册表应答，否则“名称不存在”。绝不转发。
3. 转发规则后缀下的名称（最长后缀优先）：发往该规则的服务器。用户的规则优先于任何 tailnet。
4. tailnet 后缀下的名称（最长优先）：先看是否为该 tailnet 自己的名称，否则发往其分流 DNS 服务器；没有服务器的后缀（MagicDNS 后缀）对其余名称回答“名称不存在”。
5. tailnet 在其后缀之外的额外记录：由注册表应答。
6. 旧区域内的名称：有运行中的网络发布时由注册表应答；绑定到当前不应答的网络时为“名称不存在”；否则发往本机的服务器。`www.et.net` 这类公网名称照常解析。
7. 其他名称：发往本机的服务器，或被选来应答其他所有名称的 tailnet。只有开启“接管全部 DNS”时，或路由切换的一瞬间，名称才会这样到达解析器。

转发的查询发往配置的服务器，否则发往本机自己的服务器（见下文），绝不发往解析器自身、`127.0.0.0/8`、Tailscale 的 `100.100.100.100` 或 EasyTier 的 `100.100.100.101`。服务器按顺序询问；上一个 300 毫秒内未应答时开始询问下一个，因此一台失效的服务器不会让查询失败。应答按其 TTL 缓存（最多 5 分钟；“名称不存在”最多 1 分钟）。本机服务器给出的应答若把公网名称指向运行中网络的地址，会被丢弃（DNS 重绑定）。

## Tailscale 网络

Tailscale 网络在已登录且运行时（`NetworkStatus.Tailscale` 状态为 `Running`，密钥未过期）提供名称。通过本应用登出或停止网络会立刻撤走一切；密钥过期或在别处登出则在该网络的下一次检查时撤走（最多 10 秒）。在节点开始运行时以及之后每 30 秒读取一次其 tailscaled 的 DNS 配置（`dns-config`）（PLAN.md D5）：

- **它的节点**和其他网络的节点一样获得 `<host>.<network>.mygo.internal` 名称。
- **它自己的名称**（各节点的 MagicDNS 名称和 tailnet 的额外记录，仅 `A`/`AAAA`）由解析器应答；MagicDNS 后缀会路由到解析器。
- **分流 DNS** 后缀路由到解析器并转发：用户态网络经它自己的 tailscaled（`dns-query`，它知道 tailnet 的服务器，并经 tailnet 访问它们）；TUN 网络直接发往服务器，先普通 DNS，再 DNS-over-HTTPS。从不使用 Tailscale 的 `100.100.100.100`、回环地址或出口节点的 DNS 代理（`http://`），因此本机的 DNS 从不依赖 tailscaled。经 tailnet 得到的应答不做重绑定过滤：其私有服务器本就会返回私有地址。
- **全局服务器**（“Override local DNS”）默认关闭。可在设置 › DNS 或用 `dns tailnet-upstream` 选一个 Tailscale 网络，在它运行期间由其全局服务器应答其他所有名称（用户态模式下经其 tailscaled）；它停止后改回本机的服务器。
- **出口节点。** 当本机的出口节点是承载本机流量的 tailnet 节点时（[configuration.md](configuration.md)），其他所有名称经该节点的 DNS 代理解析（`NetworkDetail.Tailnet.ExitDNS`：经 HTTP 发往该节点 tailnet 地址的 DNS，规则 `exit`），而不是本机的服务器，这样查询与流量从同一处离开；失败时应答 `SERVFAIL`，不会回退。`tailnet_upstream` 的选择仍然优先。
- **绝不**：tailnet 不能应答或路由 `mygo.internal` 和 `arpa` 下的任何名称（PLAN.md D9）。两个 tailnet 声明同一后缀或名称即为冲突，列在 `dns status` 中，双方都得不到它。搜索域只显示（`NetworkDetail.Tailnet.Domains`），从不应用。不路由 tailnet 地址的反向区域，因此 Tailscale 自己的应用继续应答它们。
- 本机上的 Tailscale 自带应用若登录了同一 tailnet，也会把同一后缀路由到它的解析器；两边应答的名称相同。

Tailscale 下发的网络 DNS 在 `NetworkDetail.Tailnet` 中（后缀、分流路由、全局服务器、搜索域、额外记录）；`dns status` 会列出每个 tailnet 的路由。

## 系统 DNS

只有特权助手会路由本机的 DNS。免授权方式下名称依然存在（“查询”和 `dns query` 可以解析），但系统不会有任何改动。只有在 MyGo DNS 开启且至少有一个网络运行时，解析器才提供服务并设置路由；否则它设置的一切都会被移除。

| 系统 | 机制 | 解析器 | 移除方式 |
|---|---|---|---|
| Linux | 在虚拟接口 `etmdns` 上设置 systemd-resolved 的链路配置：DNS 服务器、`~zone` 路由域（接管全部 DNS 时为 `~.` 并设为默认路由），关闭 LLMNR、mDNS、DNSSEC 与 DNS over TLS | `etmdns` 上的 `169.254.53.53:53` | 删除 `etmdns`，其配置随之消失 |
| Windows | `HKLM\SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig` 下的 NRPT 规则，键名为 `{00000000-5b7f-4e2a-9c1d-e7a5…}`（每个正向区域以及接管全部 DNS 的 `.` 各自单独成一条规则，避免其他程序的冲突规则连带丢弃无关区域；反向区域另按最多 50 个分组；前导零排在随机 GUID 之前，例如残留的 EasyTier MagicDNS 规则；旧前缀 `{6d3c8e1a-5b7f-4e2a-9c1d-e7a5…}` 的键也会一并清理），然后刷新计算机策略（`RefreshPolicyEx`，使 DNS 客户端重新读取 NRPT），再执行 `ipconfig /registerdns` 与 `/flushdns` | `127.0.0.153:53` | 删除带此前缀的键 |
| macOS | 带本应用标记头的 `/etc/resolver/<zone>` 文件；接管全部 DNS 时在动态存储中加一条补充项（`scutil`） | `127.0.0.1:53` | 删除带标记的文件和该条目 |
| Android | 应用的 VPN：DNS 服务器为 `100.100.100.53`，由 `netmux` 转给解析器；以及各网络的搜索域（[android.md](android.md)） | 应用内的回环端口 | VPN 关闭 |

- Linux 仅在 `/etc/resolv.conf` 指向 resolved 的存根（或 `nsswitch.conf` 先查询 `resolve`）且 resolved 能应答时受支持；否则不做任何改动并显示原因。若组策略自带 NRPT 规则，Windows 会拒绝（此时 Windows 忽略本地规则表）。
- 本机自己的服务器：resolved 的上游（`/run/systemd/resolve/resolv.conf`）、已启用网络适配器的 DNS 服务器（Windows）、`/etc/resolv.conf`（macOS）、手机的网络连接（Android）。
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
| `all` | false | 接管全部 DNS：本机的所有查询都交给解析器 |
| `upstreams` | — | 转发名称使用的服务器（`ip` 或 `ip:port`）；留空则使用本机自己的服务器 |
| `rules` | — | `{suffix, servers}`：后缀下的名称发往各自的服务器；`mygo.internal` 不能转发 |
| `aliases` | — | `{alias: target}`：用户自己在 `mygo.internal` 下的名称；网络自己的名称优先于别名 |
| `tailnet_upstream` | — | 一个 Tailscale 网络，在它运行期间由其全局服务器应答其他所有名称；为空：本机自己的服务器 |

## 本地 API 与 CLI

所有 `dns.*` 请求都属于写权限：状态中包含最近的查询。

| 请求 | 参数（`Request.DNS`） | 应答 |
|---|---|---|
| `dns.status` | — | `Response.DNS`（`dnsmanager.Status`：状态、已路由的区域、服务器、网络、名称、冲突、最近 100 次查询） |
| `dns.set` | `settings` | 应用后的状态 |
| `dns.query` | `name`、`type`（默认 `A`） | `Response.DNSQuery`：应答，以及给出应答的规则和服务器 |
| `dns.bind` | `name`、`Request.Network` | 状态；该旧名称保留给此网络 |
| `dns.label` | `label`、`Request.Network` | 状态；网络的名称改为 `<label>.mygo.internal`；`label` 为空则跟随网络名称（`NetworkInfo.LabelAuto`） |

MyGo DNS 解析某网络时，`NetworkStatus.DNSZone` 与 `PeerInfo.DNSName` 给出该网络的区域和各节点的名称；节点行复制的就是这个名称（[gui.md](gui.md)）。

```bash
easytier-mygo-ctl dns status
easytier-mygo-ctl dns query nas.home.mygo.internal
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
