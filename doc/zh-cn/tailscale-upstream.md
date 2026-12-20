# Tailscale 上游

本页说明应用依赖的接口和真实 tailscaled 的验证记录。适配器使用 **LocalAPI v0**，参考实现为 **Tailscale 1.106.6**。

## 许可

Tailscale 的代码与二进制采用 BSD-3-Clause，与 GPL-3.0 兼容。`internal/tailscaleadapter` 不导入 tailscale.com（约 550 个模块），而是复制了少量结构体；这些代码带有版权声明，旁边放有 `LICENSE.tailscale`，`resources/NOTICE` 也为二进制发行版重复了该声明。名称仅用于说明支持的对象；不使用其标志；EasyTier MyGo 与 Tailscale Inc. 无关联。

## 发布与校验

`https://pkgs.tailscale.com/{stable,unstable}/?mode=json` 给出某个通道的最新版本（稳定版的次版本号为偶数）。每个包都有 `<file>.sha256` 与 `<file>.sig`。签名是对文件的 blake2s-256 加上文件长度（小端 uint64）所做的 ed25519 签名，签名密钥来自 `/distsign.pub`，而它本身由 `third_party/tailscale.json` 中固定的某个根密钥签名（`/distsign.pub.sig`；根密钥复制自 tailscale.com 的 `clientupdate/distsign/roots`）。旧版本仍可按文件名下载。

| 平台 | 包 | 提取内容 |
|---|---|---|
| Linux | `tailscale_<v>_<arch>.tgz` | `tailscaled`、`tailscale` |
| Windows | `tailscale-setup-<v>-<arch>.msi`（386 为 `x86`） | 经 `msiexec /a` 得到的 `tailscaled.exe`、`tailscale.exe`、`wintun.dll`；该命令不需要管理员权限，也不安装任何东西 |
| macOS | 只有带系统扩展的图形应用；没有独立的 tailscaled | 同一版本的 MyGo 构建（见下文） |

`tools/deps check` 对比发行包固定版本与最新稳定版。桌面首次安装选择 daemon 提供的可下载版本中最新的稳定版，固定版本也可用于回退。已有安装、用户指定版本、发布通道、包校验、备份和回滚规则均保留。Tailscale 不使用按发行版本划分的兼容白名单。

### macOS

Tailscale 的 macOS 应用把后端运行在带 Tailscale 团队签名的系统扩展里，无法作为多个独立实例运行，因此 macOS 的内核来自以下三处之一（`internal/cores`，记录为内核的来源）：

| 来源 | 方式 | 校验 |
|---|---|---|
| MyGo 构建（`mygo-build`） | 工作流 `tailscale-macos.yml` 每天为 Apple 芯片和 Intel 构建固定版本与最新稳定版本（`tools/tsbuild`），并发布为 GitHub release `tailscale-v<version>`（从不标为 latest；应用更新只认 `v` 开头的标签）：`tailscale-mygo_<v>_darwin_<arch>.tgz`，内含 `tailscaled`、`tailscale` 和 Tailscale 的 `LICENSE`，旁边是 `.sha256` 与 `.sig`。“安装”会下载它。 | SHA-256，然后是发布密钥（`bundlesig.VerifyPackage`：对域前缀加包的 SHA-256 所做的 ed25519 签名）；没有该密钥的开发构建会拒绝它 |
| 本机构建（`built-here`） | “在本机构建”（带 `build` 的 `cores.install`）下载最新稳定版 Go（按 go.dev 给出的 SHA-256 校验），在这台 Mac 上编译该版本 | 源码本身，见下文 |
| Homebrew（`homebrew`） | “使用”会复制 Homebrew 的 `tailscaled` 与 `tailscale`（`brew install tailscale`，版本取自其 Cellar 路径） | 不校验：由 Homebrew 负责；助手只接受管理员运行的 `easytier-mygo-svc helper add-tailscale` |

构建（`internal/tsbuild`，无论在 CI 还是本机）从 Go 模块代理获取 `tailscale.com@v<version>`，并经 sum.golang.org 校验，因此与 Tailscale 打了标签的源码逐字节一致；那里只有打了标签的（稳定）版本。它以 `CGO_ENABLED=0 -trimpath` 编译 `./cmd/tailscaled` 和 `./cmd/tailscale`，并像 Homebrew 那样写入版本（`version.shortStamp`、`version.longStamp=<v>-mygo`、提交号）。每个 go 命令都使用一套完整的独立环境：`GOENV=off`、`GOTELEMETRY=off`、`GOFLAGS=-modcacherw`、固定的 `GOPROXY`/`GOSUMDB`，`HOME`、`GOPATH`、模块与构建缓存和临时文件都放在一个临时目录下（本机为 `<cores>/tailscale/.build`），结束后删除，中断的构建留下的目录也会删除。开启“保留构建工具”（`Settings.KeepTailscaleBuild`）时只删除输出和临时文件：Go 工具链保留（go.dev 列出更新的稳定版本时替换；无法访问 go.dev 时直接使用），下载的模块和构建缓存也保留，因此下一次构建只下载和编译有变化的部分。关闭后会删除它们；内核列表会报告它们的大小（`build_tools`）。本机构建运行时约需 2 GB（保留时更多，并缓慢增长），耗时数分钟；本地 API 客户端最多等待 45 分钟。CI 发布前还会运行本机架构的 `tailscale version` 并检查代码签名；程序使用应用的 Apple Development 证书签名，未经公证（内核管理器下载的文件不带隔离标记）。

自动更新在下一个 MyGo 构建发布后下载它（尚未构建的版本会跳过，直到发布）；开启“在这台 Mac 上构建新版本”（`CoreUpdatePolicy.Build`）时，则在本机编译最新的稳定版本，保留了构建工具时就使用它们。已安装的最新版本是 Homebrew 的副本时不会更新（`homebrew`）。预发布版本没有打标签的源码，因此 macOS 上不提供。
检查发布版本时，最新的稳定版本在其 MyGo 构建发布前也会列出，并标记为 `not_built`（`TailscaleLatest` 连同 `ErrNotBuilt` 返回它）：可以立即在本机构建，构建发布后才出现“安装”。

## LocalAPI 契约

适配器的 `LocalAPIVersion` 决定 HTTP 路径。`ReferenceVersion` 记录本次审阅的上游参考实现，实际安装的内核版本可以与它不同。Android 通过应用内的 `tsnet.Server.LocalClient()` 使用同一 HTTP 契约，具体内嵌实现由 `go.mod` 中的 `tailscale.com` 依赖决定。

上游 [handlerForPath](https://github.com/tailscale/tailscale/blob/v1.106.6/ipn/localapi/localapi.go#L309-L327) 匹配 `/localapi/v0/`。[Go 客户端](https://github.com/tailscale/tailscale/blob/v1.106.6/client/local/local.go#L4-L10)逐方法说明稳定性。`Tailscale-Cap` 响应头表示能力编号。仅凭该编号或 `v0` 路径前缀，无法保证每个未来构建都保留所需端点、字段、参数及语义。满足这些条件的版本可用。端点缺失、偏好设置被拒或响应不兼容时，仍按实际错误处理。

每个受管的 tailscaled 都有自己的 socket；daemon 通过 `tailscaleadapter.Client` 与之通信：`/localapi/v0/` 下的 HTTP/1.1 与 JSON，主机名 `local-tailscaled.sock`，每个请求一个连接（5 秒），IPN bus 为长连接流。在 Windows 上，客户端以重叠 I/O 打开命名管道（超时可用），并且只有当本账户拥有该管道、其访问列表也不允许其他人时才使用它。

| 端点 | 用途 | Client |
|---|---|---|
| `GET status`（`?peers=false`） | 节点、tailnet、对端、健康状态、登录 URL | `Status` |
| `GET` / `PATCH prefs` | 读取偏好；修改标记了 `…Set` 的项 | `Prefs`, `EditPrefs` |
| `POST start` | 启动后端，可附带 auth key | `Start` |
| `POST login-interactive` | 请求登录 URL（以 `BrowseToURL` 送达） | `LoginInteractive` |
| `POST logout` | 登出（身份随之失效） | `Logout` |
| `GET dns-config` | tailnet 的原始 DNS 设置 | `DNSConfig` |
| `GET derpmap` | tailnet 的 DERP 中继映射表（融合模式底层绕行路由） | `DERPMap` |
| `GET dns-query?name=&type=` | 经该实例解析；原始 DNS 应答 | `DNSQuery` |
| `GET watch-ipn-bus?mask=N` | 状态、偏好、健康状态与 status 的变化 | `WatchIPNBus` |
| `GET cert/<domain>?type=pair&min_validity=D` | 本节点的 Let's Encrypt 证书（3 分钟） | `CertPair` |

失败会被分类（`tailscaleadapter.KindOf`）：`unavailable`（没有 socket）、`unreachable`、`timeout`、`denied`（403）、`not-found`（404，较旧的 tailscaled）、`no-netmap`（503）、`rejected`（其他 4xx，附 tailscaled 给出的原因）、`server`（5xx）、`parse`、`rate-limited`（`cert` 返回的 429，`Retry-After` 存入 `Error.RetryAfter`）。

证书（依据 v1.106.3 源码，尚未对 Let's Encrypt 实际运行）：`cert/<domain>` 需要写权限或证书权限，返回私钥 PEM，后接证书链 PEM（叶子证书，然后是中间证书）；客户端在一个 PEM 结束行与下一个开始行相接处把两者分开，与 Tailscale 自己的客户端相同。tailscaled 只接受 status 中 `CertDomains` 里的名称（本节点自己的 `<host>.<tailnet>.ts.net`，只有在 tailnet 管理后台开启 HTTPS 证书时才会列出），把证书和 ECDSA P-256 私钥缓存在其状态目录下（`certs/`），并在收到请求时续期：Let's Encrypt 的续期窗口（ARI）开启时续期，否则在有效期过去三分之二后续期，续期在后台进行，同时返回缓存的证书；`min_validity` 大于剩余有效期时立即续期。错误为纯文本，状态码 500（"your Tailscale account does not support getting TLS certs"、"invalid domain …"），Let's Encrypt 的速率限制返回 429。

机密：auth key 只进入 `start` 请求，绝不进入错误信息；消息都经过 `Redact`（`tskey-…`、`privkey:…`、`nlpriv:…`）。登录 URL 绝不写入日志。偏好中的密钥材料（`"Config"`）不会被解码。

## 登录

`Client.SignIn` 按 `tailscale up` 的方式进行：

1. 没有 auth key 且没有 `Force` 时，待处理的登录 URL（`status` → `AuthURL`）原样返回，正在运行的节点视为已完成，等待批准的节点如实报告；不会重启任何东西，因此再次请求绝不会替换别人正在打开的 URL。
2. 否则先订阅 IPN bus，设置 `WantRunning` 与控制服务器（`PATCH prefs`），调用 `start`（有 auth key 时带上），然后调用 `login-interactive`：没有 key 时总是调用；有 key 时，在节点还没有 node key 或设置了 `Force` 时调用。`start` 只是把 key 交给 tailscaled；不调用 `login-interactive`，新节点会一直停在 `NeedsLogin`（在 Headscale 上发现；`tailscale up` 也这样做）。
3. 等待（20 秒）以下最先出现的一项：登录 URL（`BrowseToURL`）、`Running`、`NeedsMachineAuth`（需要管理员批准设备）或错误（`ErrMessage`，去掉 key）。对正在运行的节点强制登录时，等待新的 URL。

已在 Headscale 0.29.8 上验证（2026-12-03，在容器中，`control_url` 为 `http://127.0.0.1:…`）：一个节点用 auth key 登录，另一个经登录 URL 登录并用 `headscale auth register` 批准；两者都运行并能看到对方。这类节点的状态中没有 `CertDomains`，其 tailnet 名称是 Headscale 报告的名称。

拒绝 OAuth 客户端密钥（`tskey-client-…`）：把它换成 auth key 需要 Tailscale 的 API，只有其 CLI 会这样做。登出（`logout`）同时会取消待处理的登录。daemon 以 `tailscale.login` 与 `tailscale.logout`（写入级）提供这些操作；URL 和 key 只出现在该请求及其应答中，绝不进入状态、日志或事件。

## 运行 tailscaled

Tailscale 引擎（`supervisor.NewTailscale`）以如下参数启动每个网络的 tailscaled：

| 参数 | 值 |
|---|---|
| `--state`、`--statedir` | `<state>/identities/<id>/data/tailscaled.state` 及其所在目录 |
| `--socket` | 网络的 socket 或命名管道（[run-modes.md](run-modes.md)） |
| `--port` | 文档的 `port`（`0`：任意空闲端口） |
| `--tun` | `userspace-networking`，TUN 模式下为 `tsmygo0` / `MyGo Tailscale` / `utun` |
| `--socks5-server`、`--outbound-http-proxy-listen` | 文档设置了代理时 |
| `--encrypt-state=false`、`--hardware-attestation=false` | 构建中有这两个参数时（带 TPM 的构建），这样 TPM 重置或恢复备份都不会让身份失效 |
| `--windows-mode=dev` | Windows：使用自己的 socket，管道只对 daemon 的账户开放 |

`TS_LOGS_DIR` 让 tailscaled 自己的日志缓冲留在身份的数据目录中。可选参数按每个二进制从 `tailscaled --help` 读取一次。daemon 从不在命令行上传递 auth key。

引擎所依赖的事实（1.104.7 源码，1.106.3 与 1.106.4 中未变）：

- 状态文件为空或缺失时，tailscaled 会作为新节点启动（`store.NewFileStore`）；不是 JSON 的文件会使其退出。daemon 会先从备份恢复这两种情况。
- 在 Windows 上，没有 LocalAPI 客户端连接时，tailscaled 会切换到“后台配置文件”：没有无人值守模式（`ForceDaemon`）时它会断开连接，并丢弃尚未保存的配置文件的首选项。daemon 的每个请求各用一个连接，所以每个受管实例都打开 `ForceDaemon`（在其他系统上没有作用）。
- 在 Windows 上，Tailscale 的系统策略（`HKLM\SOFTWARE\Policies\Tailscale`）作用于电脑上的每个 tailscaled，包括受管实例。
- 在 Windows 上，状态中 `_profiles` 的每个配置文件都写明所有者（`LocalUserID`：账户的 SID，LocalSystem 为空）；账户的当前配置文件是 `_current/<SID>`，LocalSystem 的是 `_current-profile`，`server-mode-start-key` 指明无人值守启动使用的配置文件。某个账户连接时，属于其他账户的配置文件会被隐藏：tailscaled 切换到一个新的空配置文件并删除 `server-mode-start-key`。因此在用户 daemon 与助手之间迁移的状态看起来像已退出登录，直到改换所有者（0.3.9 中切换运行方式时观察到，2026-12-03）；引擎在每次启动前改换所有者（[run-modes.md](run-modes.md)）。
- 在 macOS 上，独立 `tailscaled` 的 TUN 模式使用 `userspaceBSDRouter`（不带 `-ifscope` 的 `/sbin/route add/delete`）。在该路由器上设置或清除 `ExitNodeID` 会删除物理网卡的全局 `default` 与局域网路由，导致必须重启 Wi-Fi。因此在独立模式下，本应用在 macOS 上阻止选择 Tailscale TUN 出口节点（`macos-fusion-required`，在 `daemon/exit.go` 与 `supervisor/tailscale.go` 双重强制）；在**融合模式**下，`tailscaled` 强制以 `--tun=userspace-networking` + `--socks5-server=127.0.0.1:<port>`、`CorpDNS=true` 与允许 `ExitNodeID` 运行，同时由 `internal/exitroute` 安全管理双半段默认路由（`0.0.0.0/1` + `128.0.0.0/1`）与 `/32` 底层绕行路由，绝不触碰 `en0` 的默认路由。由于 `--tun=userspace-networking` 在 `tailscaled` 内部关闭了 `netns`，Tailscale worker 会通过 `Worker.Underlay()` 收集控制面主机、`log.tailscale.io`、活跃 `DERPMap` 节点 IPv4、`CurAddr`、`PeerRelay` 及活跃/出口对端 `Addrs`，使所有加密底层流量保持走物理网关，同时 `dnsmanager` 通过 `tailscaled` 的 LocalAPI `/localapi/v0/dns-query`（`ViaInstance`）转发 `ExitDNS`，而非经系统 TCP 直拨对端 PeerAPI。
- 桌面 Tailscale 引擎订阅 `WatchIPNBus`（`tailscale.watchIPNBus`，`SetNotify` → `Worker.Refresh`），即使窗口隐藏到托盘后轮询放慢，后端状态、健康告警、登录 URL 与节点/出口变化也能立即刷新。

## 已验证的行为

tailscaled 1.104.7、1.106.3 与 1.106.4，linux-arm64 官方压缩包，用户态模式，从未登录（2026-12-02 与 2026-12-04；fixture 位于 `internal/tailscaleadapter/testdata`，已于 2026-12-12 从 1.106.5 重新采集）：

- 使用其他主机名的请求被以 403 拒绝；未知端点返回 404。
- 没有网络映射时，`dns-config` 返回 503 与文本 `no netmap`；`dns-query` 仍会应答（空应答，没有解析器）。
- `PATCH prefs` 返回完整的偏好集合；无效路由（带主机位）被以 400 和 `{"Error": …}` 拒绝，而无效的标签名在本地被接受（由控制服务器判定）。
- IPN bus 的 mask 是十进制数；第一条消息以数字携带状态（`2` = NeedsLogin），并带有偏好、status 与健康警告。
- socket 以 0666 权限创建，因此受管的 socket 放在 0700 目录中；状态文件为 0600，其目录（`--statedir`）包含 `tailscaled.state` 与一个 DNS 缓存。
- 用户态模式不配置系统 DNS（`dns: OScfg: {}`）。

引擎配合 tailscaled 1.104.7，用户态模式，从未登录（2026-12-02），在 WSL Debian 13 arm64 与 Windows 11 arm64 上（旁边有一个正在运行的 Tailscale 服务，未被触动）：

- 用户 daemon 自行安装 1.104.7（已校验），以上述参数启动每个网络的 tailscaled（Linux 上两个同时运行，互不冲突），并报告 `needs-login`。
- 用 Tailscale 自己的 CLI 经网络的 socket 或管道读回的首选项与文档及受管值一致；新的主机名和路由随 revision 生效。没有 `ForceDaemon` 时，Windows 在下一次连接上又显示 Tailscale 的默认值；有了它，修改会保留。
- `kill -9` 后 worker 会重启 tailscaled；状态文件损坏且没有备份时阻止启动、文件保持原样；有备份时会恢复，损坏的文件被移到一旁。
- 停止后不留下 tailscaled；删除网络会删除其身份目录。

迁到 1.106.3（2026-12-02）：1.104.7 与 1.106.3 之间，LocalAPI 处理器、tailscaled 的参数和签名根密钥都没有变化；首选项新增 `Tailnet`（登录提示，未使用），IPN 总线新增 `NodeGUIVisibility`（未请求）。在 WSL 测试 daemon 中安装 1.106.3 后，已登录的网络迁到该版本，身份已先备份：节点不变，仍保持登录，其对端、MagicDNS 名称、分流 DNS 路由、出口节点候选和强制执行的首选项都与之前相同。MSI（Windows arm64）与压缩包（Linux arm64）安装均已校验。

迁到 1.106.4（2026-12-04）：1.106.3 与 1.106.4 之间，LocalAPI 处理器、tailscaled 的参数和签名根密钥都没有变化；对端状态和 IPN 总线的对端状态新增 `Protocol`（`wg-v1`，后量子混合会话为 `wg-v1-ts-pqh-v1`；未使用）。未登录的 fixture 只有版本、会话 ID 和时间不同。两个 WSL 测试网络都迁到该版本：节点不变，仍保持登录，对端、出口节点候选以及经 MyGo DNS 解析的 MagicDNS 名称都与之前相同。MSI（Windows arm64）与压缩包（Linux arm64）安装均已校验。

迁到 1.106.5（2026-12-12）：1.106.4 与 1.106.5 之间，tailscaled 的参数和签名根密钥都没有变化，客户端使用的 LocalAPI 处理器也没有变化；对端状态新增 `LastProtocol`（未使用），`serve-config` 在 Tailscale 沙盒化的 macOS 应用上拒绝路径和套接字处理器，该应用还另外发布一个只读的 LocalAPI 令牌（`internal/systs` 不读取任何令牌）。未登录的 fixture 只有版本、会话 ID、时间和 DNS 查询 ID 不同，`TestLiveLocalAPI` 对它通过。MSI（Windows arm64）与压缩包（Linux arm64）安装均已校验。Android 引擎的 `tailscale.com` 随之更新，可为 android/arm64 构建。没有迁移已登录的网络（桌面测试身份已于 2026-12-04 删除）。

迁到 1.106.6（2026-12-19），LocalAPI 处理器、偏好、状态、IPN 通知、守护进程参数和签名根密钥与 1.106.5 一致。已校验两种 ARM64 签名发行包。从 Linux 压缩包重新采集六份未登录的样本，仅版本、会话 ID、警告时间和标记、DNS 请求 ID 改变。真实适配器和用户态引擎以临时身份通过测试，Android 已验证禁止 netlink 后启动、内存隧道和启动失败清理。尚未验证已登录身份升级。

登录（WSL Debian 13 arm64，2026-12-02，维护者的 tailnet，用户态模式，开启 shields up；夹具 `status-signedin.json` 与 `dns-config-signedin.json`，已脱敏）：

- `tailscale.login` 返回一个 `login.tailscale.com/a/…` URL；再次请求返回同一个 URL。应用新 revision 会重启 tailscaled，之后会生成新的 URL。
- 维护者登录后：已连接，16 个对端中 10 个在线，经 DERP 中继；状态中带有账户信息（登录名、tailnet、节点名、密钥到期时间），并立即写入一份身份备份（`signed-in`）。
- 对已登录节点应用新的主机名会重启它：地址不变，无需重新登录，也没有新备份（节点密钥未变），其 MagicDNS 名称随新主机名改变。
- 强制登录在节点继续运行的同时返回新的 URL；登出后节点处于 `NeedsLogin`，备份被删除，状态文件保留。
- 从外部关闭的 MagicDNS（实机适配器测试所致）在下一次首选项检查时被重新打开。

MyGo DNS 配合已登录的用户态网络（WSL，用户 daemon，2026-12-02）：`dns status` 列出了 tailnet 的 MagicDNS 后缀（由其自己的名称应答）和 Tailscale 的 `ts.net` 路由（经其 tailscaled）；对端的 MagicDNS 名称由注册表应答 `A` 和 `AAAA`，该后缀下不存在的名称返回“名称不存在”，对端的 `<host>.<network>.mygo.internal` 名称返回其 tailnet 地址，`ts.net` 名称经 tailscaled 的 `dns-query` 解析（34 毫秒）。登出：在本版本修复之前，名称会保留到下一次检查；现在登录和登出会立即检查（`Worker.Refresh`，有单元测试）。未运行：TUN 网络的直接转发与 DNS-over-HTTPS 转发，以及 tailnet 后缀的系统路由（都需要助手）。

## Android 上的引擎（1.106.4）

在 Android 上，引擎链接进应用自己的 Go 程序（PLAN.md，第 5 阶段），而不是以 tailscaled 运行。2026-12-04 在 arm64 Android 16 模拟器上验证，以测试节点登录维护者的 tailnet：

- `tsnet.Server.Tun` 接受来自 Tailscale 的 wireguard-go 分支的自定义 `tun.Device`。它的 `Read` 把数据包填入同一块缓冲区，并在数据包之前、之间和之后各留出 `tun.ReadPacketSpacing`（64）字节。v0.6.0 起通过零系统调用的内存桥 `tsengine.MemTun`（批量 1，MTU 1280，直接对接 `netmux.PacketLink`）取代了先前的内核 `AF_UNIX` socketpair，不再打开内核 TUN，也没有额外套接字系统调用开销。
- 经由该设备：向 tailnet 中一台服务器发送的 20 个 ICMP 回显全部收到回复，平均 43.7 ms。开启 shields up 的节点一个也不回复（它不接受任何入站连接）。
- 身份保存在状态目录中：重启后 1.7 秒进入 Running，无需重新登录。引擎在应用进程内（应用用户，而非 shell）也能启动，直到等待登录这一步。
- `TS_NO_LOGS_NO_SUPPORT=true` 使引擎不上传日志。
- 登录时会向控制服务器发出一个长时间等待的请求。在模拟器上，这个请求空闲约 15 分钟后被静默断开；之后给出的批准再也没有送达，只能换新链接。应用在一个链接等待过久时会申请新链接。
- 只含引擎的程序为 19.5 MB（已去除符号）。
- tsnet 的网络监视器用 Go 的 `net.Interfaces` 列出网卡，而大多数手机不允许应用这样做
  （`tsnet: route ip+net: netlinkrib: permission denied`，见于维护者的手机；模拟器允许）。程序不链接
  `tailscale.com/feature/androidbin` 时，节点永远无法启动。链接之后，一个被 seccomp 过滤器禁止使用
  netlink 的测试程序启动了新节点，并在 1.3 秒内得到登录链接（模拟器，2026-12-04）。
- 在应用中，引擎是 `internal/tsengine`（[android.md](android.md)）。导入 `tailscale.com` 会把模块的 Go 版本提高到 1.27.4；桌面版本不链接它。
