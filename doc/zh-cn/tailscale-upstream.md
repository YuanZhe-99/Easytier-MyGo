# Tailscale 上游

本应用依赖 Tailscale 的哪些部分，以及在真实 tailscaled 上验证过什么。Tailscale 网络在 0.4.0 中逐步加入；尚未完成的部分见 `PLAN.md`。

## 许可

Tailscale 的代码与二进制采用 BSD-3-Clause，与 GPL-3.0 兼容。`internal/tailscaleadapter` 不导入 tailscale.com（约 550 个模块），而是复制了少量结构体；这些代码带有版权声明，旁边放有 `LICENSE.tailscale`，`resources/NOTICE` 也为二进制发行版重复了该声明。名称仅用于说明支持的对象；不使用其标志；EasyTier MyGo 与 Tailscale Inc. 无关联。

## 发布与校验

`https://pkgs.tailscale.com/{stable,unstable}/?mode=json` 给出某个通道的最新版本（稳定版的次版本号为偶数）。每个包都有 `<file>.sha256` 与 `<file>.sig`。签名是对文件的 blake2s-256 加上文件长度（小端 uint64）所做的 ed25519 签名，签名密钥来自 `/distsign.pub`，而它本身由 `third_party/tailscale.json` 中固定的某个根密钥签名（`/distsign.pub.sig`；根密钥复制自 tailscale.com 的 `clientupdate/distsign/roots`）。旧版本仍可按文件名下载。

| 平台 | 包 | 提取内容 |
|---|---|---|
| Linux | `tailscale_<v>_<arch>.tgz` | `tailscaled`、`tailscale` |
| Windows | `tailscale-setup-<v>-<arch>.msi`（386 为 `x86`） | 经 `msiexec /a` 得到的 `tailscaled.exe`、`tailscale.exe`、`wintun.dll`；该命令不需要管理员权限，也不安装任何东西 |
| macOS | 只有带系统扩展的图形应用 | 无：官方不发布独立的 tailscaled |

`tools/deps check` 会报告固定版本与最新稳定版本；较新的版本仅作提示，在实测通过后加入 `tested`。

## LocalAPI 契约

每个受管的 tailscaled 都有自己的 socket；daemon 通过 `tailscaleadapter.Client` 与之通信：`/localapi/v0/` 下的 HTTP/1.1 与 JSON，主机名 `local-tailscaled.sock`，每个请求一个连接（5 秒），IPN bus 为长连接流。在 Windows 上，客户端以重叠 I/O 打开命名管道（超时可用），并且只有当本账户拥有该管道、其访问列表也不允许其他人时才使用它。

| 端点 | 用途 | Client |
|---|---|---|
| `GET status`（`?peers=false`） | 节点、tailnet、对端、健康状态、登录 URL | `Status` |
| `GET` / `PATCH prefs` | 读取偏好；修改标记了 `…Set` 的项 | `Prefs`, `EditPrefs` |
| `POST start` | 启动后端，可附带 auth key | `Start` |
| `POST login-interactive` | 请求登录 URL（以 `BrowseToURL` 送达） | `LoginInteractive` |
| `POST logout` | 登出（身份随之失效） | `Logout` |
| `GET dns-config` | tailnet 的原始 DNS 设置 | `DNSConfig` |
| `GET dns-query?name=&type=` | 经该实例解析；原始 DNS 应答 | `DNSQuery` |
| `GET watch-ipn-bus?mask=N` | 状态、偏好、健康状态与 status 的变化 | `WatchIPNBus` |

失败会被分类（`tailscaleadapter.KindOf`）：`unavailable`（没有 socket）、`unreachable`、`timeout`、`denied`（403）、`not-found`（404，较旧的 tailscaled）、`no-netmap`（503）、`rejected`（其他 4xx，附 tailscaled 给出的原因）、`server`（5xx）、`parse`。

机密：auth key 只进入 `start` 请求，绝不进入错误信息；消息都经过 `Redact`（`tskey-…`、`privkey:…`、`nlpriv:…`）。登录 URL 绝不写入日志。偏好中的密钥材料（`"Config"`）不会被解码。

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

引擎所依赖的事实（1.104.7 源码）：

- 状态文件为空或缺失时，tailscaled 会作为新节点启动（`store.NewFileStore`）；不是 JSON 的文件会使其退出。daemon 会先从备份恢复这两种情况。
- 在 Windows 上，没有 LocalAPI 客户端连接时，tailscaled 会切换到“后台配置文件”：没有无人值守模式（`ForceDaemon`）时它会断开连接，并丢弃尚未保存的配置文件的首选项。daemon 的每个请求各用一个连接，所以每个受管实例都打开 `ForceDaemon`（在其他系统上没有作用）。
- 在 Windows 上，Tailscale 的系统策略（`HKLM\SOFTWARE\Policies\Tailscale`）作用于电脑上的每个 tailscaled，包括受管实例。

## 已验证的行为

tailscaled 1.104.7，linux-arm64 官方压缩包，用户态模式，从未登录（2026-12-02；fixture 位于 `internal/tailscaleadapter/testdata`）：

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
