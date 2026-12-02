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

每个受管的 tailscaled 都有自己的 socket；daemon 通过 `tailscaleadapter.Client` 与之通信：`/localapi/v0/` 下的 HTTP/1.1 与 JSON，主机名 `local-tailscaled.sock`，每个请求一个连接（5 秒），IPN bus 为长连接流。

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

## 已验证的行为

tailscaled 1.104.7，linux-arm64 官方压缩包，用户态模式，从未登录（2026-12-02；fixture 位于 `internal/tailscaleadapter/testdata`）：

- 使用其他主机名的请求被以 403 拒绝；未知端点返回 404。
- 没有网络映射时，`dns-config` 返回 503 与文本 `no netmap`；`dns-query` 仍会应答（空应答，没有解析器）。
- `PATCH prefs` 返回完整的偏好集合；无效路由（带主机位）被以 400 和 `{"Error": …}` 拒绝，而无效的标签名在本地被接受（由控制服务器判定）。
- IPN bus 的 mask 是十进制数；第一条消息以数字携带状态（`2` = NeedsLogin），并带有偏好、status 与健康警告。
- socket 以 0666 权限创建，因此受管的 socket 放在 0700 目录中；状态文件为 0600，其目录（`--statedir`）包含 `tailscaled.state` 与一个 DNS 缓存。
- 用户态模式不配置系统 DNS（`dns: OScfg: {}`）。
