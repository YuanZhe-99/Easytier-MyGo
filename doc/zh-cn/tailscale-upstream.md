# Tailscale 上游契约

本文档记录 EasyTier MyGo 所依赖的 [Tailscale](https://tailscale.com) LocalAPI 接口契约、官方安装包签名验证链、macOS 源码构建流水线、`tailscaled` 运行参数及 Android `tsnet` 内嵌引擎行为。当前适配器使用 **LocalAPI v0**，接口参考实现为 **Tailscale 1.106.6**。

## 许可证与声明

Tailscale 源码与官方二进制遵循 **BSD-3-Clause** 许可证（与 GPL-3.0 兼容）。桌面端 `internal/tailscaleadapter` 仅复制了少量附带 BSD 版权头的数据结构（旁附 `LICENSE.tailscale`），避免引入整个 `tailscale.com` 庞大依赖树；Android 端直接链接 `tailscale.com`（`tsnet`），所有二进制发行包均在 `resources/NOTICE` 中完整附上 BSD-3-Clause 声明。EasyTier MyGo 是独立开发的第三方客户端，与 Tailscale Inc. 无隶属或关联关系。

## 官方发布包与签名验证

官方发布渠道清单位于 `https://pkgs.tailscale.com/{stable,unstable}/?mode=json`（稳定版次版本号为偶数）。每个安装包均附带 `<file>.sha256` 与 `<file>.sig`（对文件内容 `BLAKE2s-256` 摘要拼接 64 位小端文件长度后的 Ed25519 签名，由 `/distsign.pub` 中的分发签名密钥签发，而 `/distsign.pub` 本身由 `third_party/tailscale.json` 锁定的根公钥经 `/distsign.pub.sig` 签名背书）。

| 平台 | 官方安装包格式 | 提取文件与方式 |
|---|---|---|
| **Windows** | `tailscale-setup-<v>-<arch>.msi` | 通过 `msiexec /a` 提取 `tailscaled.exe`、`tailscale.exe` 与 `wintun.dll`（无需管理员权限，不注册系统服务） |
| **Linux** | `tailscale_<v>_<arch>.tgz` | 解压提取 `tailscaled` 与 `tailscale` |
| **macOS** | 仅发布带系统扩展的图形应用，无官方独立 `tailscaled` 压缩包 | 使用签名的 MyGo 构建、**在本机构建**或导入 Homebrew 版本（见下文 [macOS](#macos)） |

`go run ./tools/deps check` 自动对比 `third_party/tailscale.json`（`pinned`）与上游最新稳定版。桌面端首次安装自动选用守护进程列出的最新可下载稳定版（以 `pinned` 作为回退基准），不设人为白名单限制；已安装版本切换、固定版本、发布渠道、签名哈希校验、身份备份与失败回退机制对所有版本一致生效。

### macOS

由于官方 macOS 版 Tailscale 将后端封装在绑定了官方 Team ID 的系统网络扩展（System Extension）中，无法多开独立实例，macOS 上的 Tailscale 内核来自以下三种受支持来源（记录于 `TailscaleCore.Origin`）：

| 来源 | 获取方式 | 完整性校验机制 |
|---|---|---|
| **MyGo 构建**（`mygo-build`） | GitHub 工作流 `tailscale-macos.yml` 每日为 Apple silicon 与 Intel 编译固定版本及最新稳定版（`tools/tsbuild`），发布为 `tailscale-v<version>` Release（绝不标为 `latest`）下的 `tailscale-mygo_<v>_darwin_<arch>.tgz` | 校验 SHA-256 后，再用内置发布公钥验证 Ed25519 签名（`bundlesig.VerifyPackage`） |
| **在本机构建**（`built-here`） | 应用内点击**在本机构建**（`cores.install` 带 `build`），自动从 `go.dev` 下载最新稳定版 Go（校验官方 SHA-256）并在本机编译 | 通过 `proxy.golang.org` 与 `sum.golang.org` 透明日志逐字节校验官方打标源码 |
| **Homebrew**（`homebrew`） | 复制本机 Homebrew Cellar 中已安装的 `tailscaled` 与 `tailscale`（`brew install tailscale`） | 由 Homebrew 负责校验；导入特权助手必须由管理员显式运行 `easytier-mygo-svc helper add-tailscale` |

无论在 CI 还是本机执行编译，`internal/tsbuild` 均在完全隔离的沙盒环境中拉取 `tailscale.com@v<version>`（固定 `GOENV=off`、`GOTELEMETRY=off`、`CGO_ENABLED=0 -trimpath`，所有 `HOME`、`GOPATH`、模块与编译缓存均收纳在临时目录 `<cores>/tailscale/.build` 内，注入与 Homebrew 一致的 `-mygo` 版本戳）。开启**保留构建工具**（`Settings.KeepTailscaleBuild`）可保留 Go 工具链与模块编译缓存（约 2 GB），使后续版本升级编译仅需十余秒；关闭开关即刻清理目录。当上游刚发布新稳定版而 `tailscale-macos.yml` 尚未完成构建发布时，**设置 › Tailscale** 会将其标为**尚未构建**（`not_built`），用户可立即点击**在本机构建**，或稍候预编译包就绪后直接点击安装。

## LocalAPI 契约

适配器的 `LocalAPIVersion`（`"v0"`）指定 `/localapi/v0/` HTTP 路径前缀，`ReferenceVersion`（`"1.106.6"`）记录当前代码对照审阅的上游参考实现版本。实际安装运行的 `tailscaled` 版本可以高于或低于参考版本——只要下列所需端点、字段与语义保持兼容即可正常工作（`/localapi/v0/` 路径与 `Tailscale-Cap` 能力编号本身并不承诺未来所有版本永久兼容；若未来某版本不兼容，会按常规健康检查失败与自动回退流程安全处理）。

桌面工作线程通过各实例专属的 Unix 套接字或 Windows 命名管道通信（`Host: local-tailscaled.sock`，单次请求超时 5 秒；Windows 严格校验命名管道必须归当前守护进程账户独占）；Android 端在进程内直接通过 `tsnet.Server.LocalClient()` 调用同一套 HTTP 契约。

| 端点 | 用途 | 适配器方法 |
|---|---|---|
| `GET status`（`?peers=false`） | 读取本机节点状态、登录账号与 tailnet、节点列表、健康警告、待打开 `AuthURL` 及 `CertDomains` | `Status` |
| `GET` / `PATCH prefs` | 读取与强制同步受管首选项（`…Set` 掩码字段） | `Prefs`, `EditPrefs` |
| `POST start` | 启动后端状态机（可选携带一次性 Auth Key） | `Start` |
| `POST login-interactive` | 请求交互式浏览器登录链接（经 IPN 总线推送 `BrowseToURL`） | `LoginInteractive` |
| `POST logout` | 注销当前设备身份并退出登录 | `Logout` |
| `GET dns-config` | 获取 tailnet MagicDNS 后缀、额外记录、分流 DNS 路由与全局解析服务器 | `DNSConfig` |
| `GET derpmap` | 获取当前 DERP 中继节点映射（供融合模式配置物理网关底层绕行路由） | `DERPMap` |
| `GET dns-query?name=&type=` | 经由当前用户态实例直接执行 DNS 查询并返回原始 DNS 报文 | `DNSQuery` |
| `GET watch-ipn-bus?mask=N` | 长连接事件流，实时推送后端状态、登录链接、节点与健康状态变更 | `WatchIPNBus` |
| `GET cert/<domain>?type=pair&min_validity=D` | 获取或续期该节点的 Let's Encrypt TLS 私钥与证书链（3 分钟超时） | `CertPair` |

所有请求错误均按 `tailscaleadapter.KindOf` 结构化归类：`unavailable`（套接字不存在）、`unreachable`、`timeout`、`denied`（403）、`not-found`（404）、`no-netmap`（503 未登录前）、`rejected`（4xx 参数被拒）、`server`（5xx）、`parse` 以及 `rate-limited`（证书接口 429，解析 `Retry-After`）。所有日志与报错信息均经过 `Redact` 自动抹除 Auth Key（`tskey-…`）、私钥（`privkey:…`、`nlpriv:…`）及登录链接。

## 登录流程

`Client.SignIn` 与官方 `tailscale up` 流程保持一致，同时兼容官方控制服务器与自建 Headscale：

1. 未传入 Auth Key 且未指定强制重登（`Force`）时，若 `status` 中已存在待完成的 `AuthURL`、节点已处于 `Running` 或正在等待管理员批准设备，直接原样返回当前状态，绝不重复刷新冲掉用户正在浏览器中打开的链接。
2. 否则先订阅 `watch-ipn-bus` 事件流，通过 `PATCH prefs` 写入 `WantRunning` 与控制服务器地址，调用 `POST start`（如有 Auth Key 则一并传入），随后按需调用 `POST login-interactive`（在自建 Headscale 及全新节点上，仅调用 `start` 节点仍会停留在 `NeedsLogin`，必须配合 `login-interactive` 推进状态机）。
3. 最多等待 20 秒，返回首个到达的结果：登录链接（`BrowseToURL`）、登录完成（`Running`）、等待管理员批准（`NeedsMachineAuth`）或后端报错。OAuth 客户端密钥（`tskey-client-…`）会被直接拦截并提示改用 Auth Key。

## 启动与管理 tailscaled

`supervisor.NewTailscale` 为桌面端每个 Tailscale 网络启动独立参数的 `tailscaled` 进程：

| 启动标志 | 传入值 |
|---|---|
| `--state`, `--statedir` | `<state>/identities/<id>/data/tailscaled.state` 及其所在目录 |
| `--socket` | 该网络专属的 `AF_UNIX` 套接字（`0700` 目录）或限制账户权限的 Windows 命名管道（[run-modes.md](run-modes.md)） |
| `--port` | 文档配置的 UDP 监听端口（`0` 表示自动分配空闲端口） |
| `--tun` | `userspace-networking`（免授权与融合模式），或 `MyGo Tailscale` / `tsmygo0` / `utun`（特权助手独立 TUN 模式） |
| `--socks5-server`, `--outbound-http-proxy-listen` | 文档配置的本地代理地址（融合模式下自动分配回环 SOCKS5 桥接端口） |
| `--encrypt-state=false`, `--hardware-attestation=false` | 当二进制支持这些 TPM 相关参数时显式关闭，避免 TPM 重置或备份恢复导致设备身份失效 |
| `--windows-mode=dev` | Windows 专用：允许绑定自定义命名管道并将管道访问权限严格限制为当前守护进程账户 |

supervisor 针对上游 `tailscaled` 关键特性的处理：
- **空状态文件与防误建新节点**：当 `tailscaled.state` 缺失或为空文件时，上游 `tailscaled` 会静默注册一台全新的重复设备；因此 supervisor 在每次启动前都会先做完整性检查，发现缺失或损坏优先从滚动备份自动恢复（`internal/tsstate`）。
- **Windows 无人值守持久化与账户 SID 归属**：在 Windows 上，一旦没有活跃 LocalAPI 连接且未开启 `ForceDaemon`（无人值守模式），`tailscaled` 会自动切回空白后台配置并丢失首选项；此外，Windows `tailscaled` 在 `_profiles` 中按系统账户 SID 隔离登录配置，用户账户与 `LocalSystem` 互相看不见对方创建的配置。因此每个受管实例均强制开启 `ForceDaemon`，且 `tsstate.Identity.Adopt` 在每次启动前先备份状态再将配置归属 SID 平滑过户给当前守护进程账户，确保切换运行方式后保持同一已登录节点。
- **macOS 出口节点路由保护**：macOS 上独立运行的 `tailscaled` 在 TUN 模式下使用 `userspaceBSDRouter`（调用不带 `-ifscope` 的 `/sbin/route`），开关 `ExitNodeID` 时可能误删物理网卡 `en0` 的全局默认路由与局域网路由。因此独立模式禁止在 macOS 上选择 Tailscale TUN 出口节点（`macos-fusion-required`）；开启**融合模式**后，`tailscaled` 安全运行于用户态并启用 `ExitNodeID`，由工作线程收集控制面、DERP 中继与直连节点地址写入物理网关 `/32` 绕行路由（`Worker.Underlay()`），由 `internal/exitroute` 托管双半段默认路由，并通过 LocalAPI `/localapi/v0/dns-query` 转发 `ExitDNS`。

## Android 内嵌引擎

在 Android 上，`internal/tsengine` 将 `tailscale.com/tsnet` 直接编译进单进程应用（[android.md](android.md)）：

- **零系统调用 `MemTun`**：使用自定义纯内存 `wireguard-go/tun.Device`（`tsengine.MemTun`，MTU 1280，遵循 `tun.ReadPacketSpacing` 间距规范）直连 `netmux.PacketLink`，无需为每个引擎额外创建内核套接字对或拷贝缓冲。
- **兼容禁用 Netlink 的真机**：显式链接 `tailscale.com/feature/androidbin`，解决普通应用在绝大多数 Android 真机上调用 `net.Interfaces` 触发 `netlinkrib: permission denied` 导致节点无法启动的问题。
- **隐私保护与快速重连**：固定设置 `TS_NO_LOGS_NO_SUPPORT=true` 禁止上传日志，身份持久化在网络专属目录（热重启约 1.7 秒即可恢复 `Running`），且在控制面长连接闲置超时后自动重新申请新登录链接。
