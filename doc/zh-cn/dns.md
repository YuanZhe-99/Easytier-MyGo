# MyGo DNS

守护进程内置统一的跨网络本地 DNS 解析器（`internal/dnsmanager`），为所有运行中的 EasyTier 与 Tailscale 网络设备提供清晰一致的域名解析，兼容旧版 EasyTier MagicDNS 域名，整合 Tailscale MagicDNS 与分流 DNS，支持普通及加密上游服务器（DoT / DoH）与智能分流策略，并在操作系统层面安全管理与清理 DNS 路由规则。

## 域名体系

| 域名形式 | 何时应答 | 示例 |
|---|---|---|
| `<host>.<network>.mygo.internal` | 始终应答（覆盖每一个运行中的 EasyTier 与 Tailscale 网络） | `nas.home.mygo.internal` |
| `<host>.<zone>` | EasyTier 网络文档配置了 `[flags] accept_dns = true` 时（`<zone>` 为 `tld_dns_zone`，默认 `et.net`） | `nas.et.net` |
| `mygo.internal` 下的用户自定义别名 | 始终应答；返回指向目标的 `CNAME`，目标在线时一并附带其 `A`/`AAAA` 地址记录 | `files.mygo.internal` → `nas.home.mygo.internal` |
| 虚拟 IPv4 反向解析（`PTR`） | 该虚拟地址归属于某个运行中的网络时 | `2.126.126.10.in-addr.arpa` → `nas.home.mygo.internal` |
| tailnet 自有域名（`<node>.<tailnet>.ts.net` 及额外记录） | 对应 Tailscale 网络已登录且处于运行状态时（见[Tailscale 网络](#tailscale-网络)） | `nas.tail1234.ts.net` |

- **主机标签（`<host>`）**：由节点主机名转为小写并将连续非字母数字字符替换为 `-` 生成（非 ASCII 字符使用 IDNA 编码，`dnsmanager.Label`）。Tailscale 节点的 `<host>` 取其唯一 MagicDNS 名称的首段标签。旧版 `<zone>` 域名保持与上游 EasyTier 一致的规则：仅当原始主机名本身是单个合法 DNS 标签时才发布（`dnsmanager.LegacyLabel`）。
- **网络标签（`<network>`）**：默认跟随网络显示名称自动生成，重名网络按创建顺序自动加后缀区分（`home`、`home-2`）；修改网络名称时域名自动随之更新。在**设置 › DNS**或通过 `easytier-mygo-ctl dns label` 手动指定标签后则固定不变，清空后恢复跟随网络名。`.internal` 为 ICANN 保留的私有顶级域，绝不会与任何公网域名冲突。
- **记录类型与 TTL**：应答返回节点的虚拟 IPv4（`A`）与 IPv6（`AAAA`）记录，TTL 为 10 秒，包含本机自身节点，不包含公共 EasyTier 中继服务器。
- **重名冲突保护**：若两个不同节点声称拥有同一个名称，MyGo DNS 绝不盲目合并或猜测，而是拒绝应答并在**设置 › DNS**与 `dns status` 中列为重名冲突（同一节点在多条路由中上报相同地址视为同一节点）。
- **旧版域名网络绑定**：首个单独声明某个旧版 `<host>.<zone>` 名称的网络会自动绑定该名称（`<state>/dns/bindings.json`）。当该网络停止运行时，查询该名称直接在本地返回 `NXDOMAIN`，绝不外泄到上游公共 DNS；若另一网络也声明同名，则标记为冲突，直至用户手动指定归属网络（`dns.bind`）。删除网络时同步清除其绑定记录。
- **仅基于实时在线状态**：所有记录均来自当前运行中的网络；网络一旦停止、故障或删除，其域名立即撤回，绝不用陈旧缓存应答。
- **独立模式与融合模式一致共享**：两种网络模式共享同一套域名解析机制。在融合模式下，重叠虚拟 IP 的反向 `PTR` 查询遵循 `Settings.NetworkPriority` 网络优先级，且融合 SOCKS5/HTTP 代理通过 `Manager.ResolveHost` 解析域名并获取所属网络提示，使访问 `<host>.<network>.mygo.internal` 能精准路由至被低优先级遮蔽的节点。

## 查询匹配优先级

解析器运行期间，收到的 DNS 查询按以下固定优先级依次匹配：

1. **`mygo.internal` 域下的名称**：直接由实时注册表应答，不存在则返回 `NXDOMAIN`；绝不向上游转发。
2. **本地保护范围**：优先匹配运行中网络的反向域与已登记的精确 `PTR`，随后按下述规则处理 `.local` 与本地地址反查。
3. **用户转发规则**（最长后缀优先）：转发至该规则指定的 DNS 服务器；用户自定义规则优先级高于所有 tailnet。
4. **tailnet 域名后缀**（最长后缀优先）：先匹配该 tailnet 的自有节点记录，否则转发至其分流 DNS 服务器；若属于无分流服务器的 MagicDNS 后缀且无匹配节点，则本地返回 `NXDOMAIN`。
5. **tailnet 后缀之外的额外记录**：由实时注册表直接应答。
6. **旧版 EasyTier 域名后缀**：运行中网络已发布时由注册表应答；已绑定到当前未运行网络时本地返回 `NXDOMAIN`；其余未绑定的同后缀公网域名（如 `www.et.net`）正常转发至系统上游 DNS。
7. **其他所有普通域名**：按有序上游列表（`upstream_list`，默认首项为动态**系统默认 DNS**）、用户指定的全局 `tailnet_upstream`，或（未配置自定义上游时）当前生效的 Tailscale 全局出口节点 DNS 代理进行转发。

本地保护范围涵盖 `local` 本身及其子域、IPv4 私网/共享地址/链路本地/环回/`0.0.0.0/8` 的反向域，以及 IPv6 唯一本地/链路本地/未指定/环回地址的反向域。精确的内网记录和绑定优先应答；只有显式指定某个 `local` 子域或完全落在受保护反向区间内的子分区，才允许通过用户规则或 tailnet 分流委派，宽泛的 `arpa` 规则、全局出口与默认上游均不能接管其余受保护查询。未匹配的 `.local` 返回非权威 `REFUSED`（交由系统多播 mDNS 处理），未知本地地址反查返回 `NXDOMAIN`，且 tailnet 额外记录不能占用公网地址的 `PTR`。

上述策略同时适用于到达 MyGo DNS 的查询及解析器启用期间的 `ResolveHost`；操作系统级路由范围更收敛，不会接管整个 `.local` 域。[Android 待机](android.md#dns)期间若本地监听尚未恢复，`netmux` 对 `mygo.internal` 与命中网络后缀的查询返回 `SERVFAIL`，其余普通名称可直走物理网络 DNS。所有转发查询均内置防环过滤，绝不发往解析器自身监听地址（`127.0.0.153`、`169.254.53.53`）、本机回环 53 端口、Tailscale 的 `100.100.100.100` 或 EasyTier 的 `100.100.100.101`。

## 上游服务器、安全 DNS 与查询策略

“其他名称”使用有序上游服务器列表（`Settings.UpstreamList`）进行解析：

- **动态系统默认 DNS（`kind: "system"`）**：默认排在第一位，绝不硬编码当前网卡的固定 IP。本机物理网卡 DNS 服务器检测（`DefaultUpstreams` / `System.Upstreams`）内置 2 秒短周期并发合并缓存，并在网络切换、路由或设置变更以及上游返回 `SERVFAIL` 时立即失效刷新，既能自动跟随 Wi-Fi、有线网与蜂窝数据切换，又避免高并发查询反复扫描操作系统网卡与路由表；支持随时调整排序、移除（至少存在一条自定义上游时）或重新添加。
- **自定义与安全加密 DNS（`kind: "custom"`）**：全面支持普通 UDP（`1.1.1.1`、`8.8.8.8:53`、`[2606:4700:4700::1111]:53`、`udp://...`）、TCP（`tcp://...`）、**DNS-over-TLS**（`tls://1.1.1.1`、`tls://dns.google:853`，RFC 7858）以及基于 HTTP/2 连接池的 **DNS-over-HTTPS**（`https://cloudflare-dns.com/dns-query`、`https://dns.google/dns-query`，RFC 8484）。使用域名配置的 DoT / DoH 服务器绝不回调操作系统解析器（避免开启“接管全部 DNS”时产生死循环），而是优先使用可选填写的**引导 IP**（`bootstrap`），未填写时自动通过直连物理系统 DNS（或所选出口节点）完成无环引导解析。
- **单服务器直连与独立出口分流（`route`）**：
  - **`direct`（直连，默认）**：直接将外发套接字绑定到物理默认网关网卡（`BindDirectDial`：Windows 使用 `IP_UNICAST_IF` / `IPV6_UNICAST_IF`，macOS 使用 `IP_BOUND_IF` / `IPV6_BOUND_IF`，Linux 使用 `SO_BINDTODEVICE`；Android 应用本身已排除在 `VpnService` 之外），无需改动系统路由表即可真正绕过全局出口节点。
  - **`exit`（经出口节点）**：仅将该自定义 DNS 服务器的查询流量经由指定出口节点转发（可指定具体的 `exit_network` 与 `exit_node`，或留空以跟随当前全局出口节点），与整机全局出口设置完全解耦——桌面融合模式下支持任意运行中的 Tailscale 与非 mini EasyTier 网络（经 EasyTier TCP SOCKS5 出口时自动将 UDP DNS 升级为 RFC 1035 TCP DNS），Android 支持任意 Tailscale 网络（`tsnet.Server.Dial`）及跟随全局出口，桌面独立模式支持全局出口与配置了 `socks5` 的用户态 Tailscale 网络。同一网络不能同时绑定两个不同的出口节点（`checkDNSExitConflicts`）。
  - **自动直连兜底**：当某条配置了出口路由的自定义 DNS 所选出口离线、停止或无响应时，该条目会自动回退为物理直连（`QueryLog.DirectFallback`、`Status.UpstreamStates`）并在**设置 › DNS**中显示兜底提示，避免整机断网。
- **四种查询策略（`Settings.UpstreamStrategy`）**：
  - `fallback`（**顺序优先**，默认）：按列表顺序依次查询；当前服务器失败、返回 `SERVFAIL`/`REFUSED` 或超过 300 ms 仍未应答时立即并发尝试下一条。
  - `strict`（**严格顺序**）：严格等待当前服务器彻底失败或超时后才查询下一条（适合首条上游走高延迟跨国出口节点、避免抢先触发备用上游的场景）。
  - `parallel`（**并发**）：同时向所有配置的上游发起查询，采用最快返回的确定性结果（`NOERROR` 或 `NXDOMAIN`）并取消其余请求。
  - `fastest`（**自动择优**）：持续统计各上游服务器的指数加权移动平均延迟（带故障冷却与定期探测），自动优先选用当前延迟最低的健康上游。
- **响应缓存、重绑定防护与在途请求合并**：正向记录按响应 TTL 缓存（上限 5 分钟），空应答与 `NXDOMAIN` 取 SOA TTL、最小记录 TTL 与 60 秒中的最小值缓存，并按查询策略与实际出口路径隔离；取消、超时、实例转发与直连兜底结果不写入响应缓存。若公共上游返回的地址落入当前运行中虚拟网络的私有网段，结果会被直接丢弃以防范 DNS 重绑定攻击。在同一策略代次、解析规则、网络、后缀、上游顺序与路径下，等价问题自动共享单次在途上游请求（忽略事务 ID 与域名大小写，保留查询类别、标志与 EDNS 选项；各调用方维持各自超时上限，最后一位调用方离开时取消底层请求，应答返回时恢复各调用方原始问题、事务 ID 并扣除已过 TTL）。
- **生命周期运行指标（`Manager.Metrics()`）**：内部指标仅返回脱敏累计计数，不含任何域名或端点信息：`UpstreamRequests` 统计实际提交的上游请求（含重试、引导查询与实例移交），`ProbeRequests` 单列统计绕过缓存与合并的自检探测，`SystemProbes` 统计系统 DNS Client 探针，`CacheHits` 与 `Coalesced` 分别统计缓存命中与复用在途请求的次数；各指标衡量解析管线的不同阶段，不可直接相加当作用户查询量。

## Tailscale 网络

已登录且正常运行的 Tailscale 网络（状态为 `Running` 且密钥未过期）会自动接入其 tailnet DNS 配置（启动、收到 IPN 总线通知及每 30 秒刷新 `dns-config`）：

- **双域名自动注册**：每个节点同时获得 `<host>.<network>.mygo.internal` 以及 `<node>.<tailnet>.ts.net` MagicDNS 域名（含 tailnet 额外记录）。
- **分流 DNS（Split DNS）**：管理后台配置的分流域名后缀自动路由至 MyGo DNS，用户态与融合模式下经由该实例的 LocalAPI `dns-query` 转发，独立 TUN 模式下直连分流服务器（支持普通 DNS 与 DoH）。企业内网分流服务器返回的私有地址不做 DNS 重绑定过滤。
- **全局 tailnet DNS（`tailnet_upstream`）**：可在**设置 › DNS**或通过 `dns tailnet-upstream` 指定某一个运行中的 Tailscale 网络，由其全局 DNS 服务器解析所有其他公网域名。
- **出口节点 DNS 代理**：当整机流量经由某个 Tailscale 全局出口节点转发且未配置自定义上游时，公共域名查询自动通过该出口节点的 `ExitDNS` 代理完成，失败时返回 `SERVFAIL` 而不旁路外泄。
- **命名空间隔离**：tailnet 不得接管 `mygo.internal` 或 `arpa` 域；两个不同 tailnet 同时声明相同分流后缀时会在 `dns status` 中报告冲突。

## 系统 DNS

只有桌面端特权助手或 Android `VpnService` 会配置操作系统级 DNS 路由。在**免授权**方式下，系统 DNS 设置保持原样不变（`StateUnavailable`），但只读系统上游检测（`DefaultUpstreams`）、命令行 `dns query`、界面**查询测试**以及免授权融合模式代理内部域名解析（开启“接管全部 DNS”时的 `Manager.ResolveHost`）均可正常使用。

| 操作系统 | 系统接入机制 | 本地监听地址 | 归属校验与清理方式 |
|---|---|---|---|
| **Windows** | 注册表 `HKLM\...\Dnscache\Parameters\DnsPolicyConfig` 下的 NRPT 规则（键名前缀 `{00000000-5b7f-4e2a-9c1d-e7a5…}`），仅在变更时调用常规 `RefreshPolicyEx` | `127.0.0.153:53` | 仅删除带本应用专属前缀的注册表项；严格区分 NRPT 分支不存在与注册表读取错误，清理失败时保留错误状态持续重试 |
| **macOS** | `/etc/resolver/<zone>` 域名文件（通过 `os.OpenRoot` 与 `ValidZone` 原子写入并附带专属标识头），接管全部 DNS 时附加 `scutil` 动态存储补充项 | `127.0.0.1:53` | 仅删除带本应用标识头的文件（即使后缀同名也绝不触碰第三方程序的 resolver 文件），拒绝被重定向的 `/etc/resolver` 目录并同步撤回动态存储项 |
| **Linux** | 在专属虚拟网卡 `etmdns` 上配置 `systemd-resolved` 链路路由域（`~zone`，接管全部 DNS 时为 `~.`） | `etmdns` 上的 `169.254.53.53:53` | 修改或删除 `etmdns` 前核验 dummy 网卡类型与归属别名，绝不误删非本应用创建的同名网卡 |
| **Android** | `VpnService` DNS 地址（优先使用 `100.100.100.53`，遇到冲突时换址）及网络搜索域，由 `netmux` 转发至内置解析器 | 应用进程内回环端口 | VPN 接口关闭时由系统自动释放 |

- **幂等规则协调与解析代次失效**：各系统适配器先规范化域名集合，仅修复自有规则偏差并完好保留其他第三方条目（常规同步不清空系统全局 DNS 缓存）。Windows 逐项比对自有 NRPT 键的域名、服务器与选项，先写新项再删旧项，若策略刷新失败则先完整回滚恢复旧规则再重新请求刷新；macOS 跳过内容一致的自有文件，并在首次同步与服务器变更时更新专属动态存储项；Linux 按网卡索引记录已应用步骤以跳过重复命令。每当主机链路、DNS 设置、名称注册表或路由表推进解析代次时，活动的融合 UDP 代理关联会立即清空缓存的解析结果与未命中记录并丢弃旧代次的迟到应答，主机链路切换也会同步触发一次系统 DNS 规则复核。
- **带防环保护的“接管全部 DNS”**：全局通配路由（`.` / `~.`）仅在路由前与路由后双向自检通过时才会维持（`checkAllPre`、`checkAllPost`）：Windows 下先验证系统 DNS Client 查询能否真正到达本地解析器（`Prober`），再验证上游服务器能否在 4 秒内正常应答根域名服务器查询，并在挂载 `.` 后立即发送一次性随机探测域名（`_loop-<random>.invalid`）确认未与第三方 VPN 或 TUN 代理形成转发死循环。一旦任一检查未通过或检测到环路，会立即撤回全局 `.` 路由（仅保留 `mygo.internal`、`et.net`、`ts.net` 等虚拟内网域名路由，公网域名直走系统原有 DNS），并在**设置 › DNS**中清晰说明暂停原因（`unreachable`、`no-answer` 或 `loop`）。
- **Windows DNS Client 探针生命周期**：Windows 优先调用支持取消的 `DnsQueryEx`（旧版本系统回退至同步 `DnsQuery`），管理器最长等待 1.5 秒；取消后直至底层原生回调完成前仍保留唯一探针槽位，成功结果复用一个重试周期，失败结果最多复用 10 秒。
- **异常恢复与卸载清理**：最后一个网络停止、崩溃后重新启动或卸载特权助手时均会自动清理自有规则（遇临时失败持续重试，Linux 另在 `ExecStopPost` 中执行 `easytier-mygo-svc dns-cleanup`）。
- **自带独立解析器的程序**：绕过操作系统解析器的程序（如开启内置安全 DNS 的浏览器、Windows 的 `nslookup`、macOS 的 `dig`）会直接向其目标服务器发包，除非显式指定查询 MyGo DNS 监听地址，否则不会经过系统分流规则。

## 与 EasyTier 自带 MagicDNS 的协同

在支持系统 DNS 路由的平台上启用 MyGo DNS 后，文档中配置了 `[flags] accept_dns = true` 的 EasyTier 网络在启动时会使用运行时投影副本（`<state>/run/<id>/core.toml`）将 `accept_dns` 设为 `false`。用户保存的原始 TOML 文档仍保持 `accept_dns = true`（指示 MyGo DNS 为该网络发布 `<host>.<zone>` 域名），同时避免 EasyTier 内核自带的 DNS 服务争抢系统 DNS 配置。关闭 MyGo DNS 后会自动恢复 EasyTier 原生 MagicDNS 行为。

## 与证书模块的联动

开启 MyGo DNS 期间，绑定到某网络的证书任务（[certificates.md](certificates.md)）会自动将该节点的 `<host>.<network>.mygo.internal` 域名加入证书使用者备用名称（SAN），同时保留原有的 `<host>`、`<host>.<zone>` 与虚拟 IPv4，确保既有 HTTPS 地址平滑兼容。

## 设置字段

保存在 `<state>/dns/settings.json`：

| 字段 | 默认值 | 说明 |
|---|---|---|
| `off` | `false` | 关闭 MyGo DNS：不挂载系统 DNS 路由，EasyTier MagicDNS 按各网络原文档执行 |
| `all` | `false` | **接管全部 DNS**：在自检与防环检查通过期间将本机全部 DNS 查询（或免授权融合代理内的域名解析）交由 MyGo DNS 处理 |
| `upstream_list` | `[system]` | 有序上游服务器列表（`{kind: "system"|"custom", address, bootstrap, route: "direct"|"exit", exit_network, exit_node, exit_name}`） |
| `upstream_strategy` | `"fallback"` | `upstream_list` 的查询策略：`fallback`（顺序优先）、`strict`（严格顺序）、`parallel`（并发）或 `fastest`（自动择优） |
| `upstreams` | — | 旧版扁平上游列表（当 `upstream_list` 为空时自动迁移为直连自定义上游条目） |
| `rules` | — | 按后缀转发规则（`{suffix, servers}`）；`mygo.internal` 禁止向外部转发 |
| `aliases` | — | `mygo.internal` 下的用户自定义别名映射 `{alias: target}`（运行中网络的真实节点名优先于别名） |
| `tailnet_upstream` | `""` | 可选指定的 Tailscale 网络 ID，其在线期间使用该 tailnet 的全局 DNS 解析其他公网域名 |

## 本地 API 与命令行

因 `dns.status` 包含近期查询历史，所有 `dns.*` 本地 API 请求均属于写入权限级别。

| 请求类型 | 参数（`Request.DNS`） | 返回结果 |
|---|---|---|
| `dns.status` | — | `Response.DNS`（`dnsmanager.Status`：运行状态、已挂载域、全局接管暂停原因、实时系统 DNS、上游状态、可用 DNS 出口、各网络域、重名冲突与最近 100 条查询记录） |
| `dns.set` | `settings` | 应用新设置后的最新 `dnsmanager.Status` |
| `dns.query` | `name`、`type`（默认 `A`） | `Response.DNSQuery`（解析结果、命中规则、应答服务器、所经出口网络或直连兜底标记） |
| `dns.bind` | `name`、`Request.Network` | 将旧版 `<host>.<zone>` 域名绑定至指定网络后的最新状态 |
| `dns.label` | `label`、`Request.Network` | 设置该网络的 `<label>.mygo.internal` 标签（传空字符串恢复自动跟随网络名） |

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

## 限制说明

- 反向解析路由仅按字节边界覆盖各网络的 IPv4 网段（每个网络最多 256 个反向域），不挂载 IPv6 反向解析域（`ip6.arpa`）。
- Linux 自动配置系统 DNS 依赖 `systemd-resolved`；未使用 `systemd-resolved` 的纯 `/etc/resolv.conf` 环境不会改动系统文件，状态页会明确提示不支持系统自动路由。Windows 若存在组策略下发的 NRPT 规则，系统会忽略本地 NRPT 表，届时也会如实提示。
- 开启**接管全部 DNS** 直接向物理网卡上游服务器转发时，Windows 或 macOS 上其他第三方 VPN 网卡自带的专属搜索域不会再生效，如有需要可添加为后缀转发规则。
