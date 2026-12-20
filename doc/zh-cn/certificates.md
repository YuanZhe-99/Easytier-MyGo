# 证书管理

虚拟内网域名（如 `laptop.et.net` 或 `nas.home.mygo.internal`）无法从公共证书颁发机构获取证书。桌面端守护进程内置自动证书管理器（`internal/certmanager`），支持两种证书签发方式：

1. **内置私有证书颁发机构（CA）**：为虚拟网络的 MagicDNS 名称、MyGo DNS 名称、主机名、虚拟 IP 及自定义域名自动签发 TLS 服务端证书，到期前自动续期，原子写入 Caddy、Nginx 或容器挂载目录并执行重载 Hook。访问方设备只需一次性信任该私有 CA 证书即可。
2. **通过 Tailscale 申请 Let's Encrypt 证书**：经由已登录 Tailscale 网络的 `tailscaled` 为节点自身的 `<host>.<tailnet>.ts.net` 域名自动申请和续期公网受信任 TLS 证书（见[通过 Tailscale 获取 Let's Encrypt 证书](#通过-tailscale-获取-lets-encrypt-证书)），写入相同格式的文件并执行相同的重载 Hook。

## 证书颁发机构（CA）

- **创建**：默认生成 10 年有效期（可选 1–30 年）的 ECDSA P-256 根证书（也支持 RSA 2048 与 RSA 4096），限定仅签发终端证书（`IsCA: true`，路径长度 `0`），带 CRL 签发用途与 `SubjectKeyId`。
- **导入**：支持导入未加密的 PEM 格式 CA 证书及配套私钥（PKCS #8、PKCS #1 或 SEC 1），保存前严格校验公私钥匹配性、CA 基本约束及当前有效期。
- **替换**：已有 CA 时重新生成或导入必须显式确认替换（`replace`）；旧文件会备份为 `ca.crt.old` 与 `ca.key.old`，随后所有私有 CA 证书任务立即基于新 CA 重新签发。
- **导出**：可仅导出公开的 CA 证书（用于安装到手机、浏览器或其他电脑），也可单独选择导出包含私钥的完整 PEM 文件（以 `0600` 权限写入，并提示任何持有私钥者均可签发受信任证书）。

相关文件存放在 `<state>/certs/`：`ca.crt`（`0644`）、`ca.key`（`0600`）、`jobs.json`、`state.json` 以及默认输出目录 `out/<job-id>/`。

## 系统信任库

向操作系统根信任库写入根证书会影响整机所有程序，因此后台守护进程绝不代客静默修改系统信任库。**设置 › 证书**页面会检测当前 CA 是否已被本机信任，并提供一键复制的管理员安装命令；在终端执行 `easytier-mygo-ctl cert trust install|uninstall|status` 时，若已提权则直接调用系统工具安装，未提权则不作任何改动并打印完整提权命令。

| 操作系统 | 检测依据 | 安装命令 | 已信任判定方式 |
|---|---|---|---|
| **Windows** | 内置支持 | `certutil -addstore -f Root <ca.crt>` | `certutil -store Root <SHA-1>` |
| **macOS** | 内置支持 | `security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain <ca.crt>` | 系统钥匙串 `security find-certificate -a -Z` 包含该 SHA-1 |
| **Debian、Ubuntu、Alpine** | `/etc/os-release` 或 `update-ca-certificates` | 复制至 `/usr/local/share/ca-certificates/<name>.crt` 并运行 `update-ca-certificates` | 系统 CA 证书束包含该 CA |
| **RHEL、CentOS、Fedora** | `/etc/os-release` 或 `update-ca-trust` | 复制至 `/etc/pki/ca-trust/source/anchors/<name>.crt` 并运行 `update-ca-trust extract` | 系统 CA 证书束包含该 CA |
| **openSUSE** | `/etc/os-release` | 复制至 `/etc/pki/trust/anchors/<name>.crt` 并运行 `update-ca-certificates` | 系统 CA 证书束包含该 CA |
| **Arch Linux** | `/etc/os-release` 或 `trust` | `trust anchor --store <ca.crt>` | 系统 CA 证书束包含该 CA |

写入系统的文件名采用 `easytier-mygo-ca-<SHA256前8位十六进制>`，替换 CA 时绝不会覆盖旧 CA 文件。注意 macOS 即使在 `sudo` 下也会弹出系统钥匙串确认框；Firefox 默认使用自带根证书库，需开启 `security.enterprise_roots.enabled` 才会读取系统根证书。

## 证书任务

每项证书任务（`jobs.json` 中的 `certmanager.Job`）负责持续维护磁盘上的一组证书文件：

| 字段 | 默认值 | 说明 |
|---|---|---|
| `issuer` | 本机私有 CA（`""`） | 留空表示使用本机私有 CA；设为 `"tailscale"` 表示通过该网络的 `tailscaled` 申请 Let's Encrypt 证书 |
| `network` | — | 可选绑定的网络 ID，自动纳入该网络运行时的名称：`<hostname>`、`<hostname>.<zone>`（开启 `accept_dns` 时）、`<host>.<network>.mygo.internal`（开启 MyGo DNS 时）及虚拟 IPv4 地址 |
| `dns_names`, `ips` | — | 附加的 SAN 域名（支持单级前缀通配符如 `*.laptop.et.net`）与 IP 地址 |
| `out_dir` | `<state>/certs/out/<id>` | 输出目标绝对路径（不存在时以 `0755` 自动创建） |
| `cert_file`, `fullchain_file`, `key_file` | `cert.pem`, `fullchain.pem`, `key.pem` | 输出文件名（设为 `-` 可省略单独证书或完整链文件） |
| `cert_mode`, `key_mode` | `0644`, `0600` | Unix 下的非可执行八进制文件权限（上限 `0666`，如 `0640` 便于容器服务组读取） |
| `validity_days` | `90` | 证书有效天数（上限 `397` 天，符合 Apple 与 Chrome 的 TLS 寿命上限） |
| `renew_before_days` | `30` | 到期前续期时间窗口（若不足总有效期的三分之一则按三分之一计算） |
| `key_type` | `ecdsa-p256` | 终端证书密钥算法（`ecdsa-p256`、`rsa-2048` 或 `rsa-4096`） |
| `hook` | 关闭 | 写入新证书后可选执行的命令或内联脚本 |

签发的证书将全部域名与 IP 写入 X.509 使用者备用名称（SAN），扩展密钥用法限定为服务端认证（`ExtKeyUsageServerAuth`），截止时间不超过签发 CA 的有效期，`fullchain.pem` 由终端证书与上级 CA 依次拼接而成。

当绑定的网络暂时断开时，证书管理器会保留最后一次观测到的名称和虚拟地址，不会因临时停网而缩减 Web 服务正在使用的证书域名；若绑定的网络从未成功运行过，任务会保持 `waiting` 等待状态，直至该网络首次连上（除非显式强制续期 `cert renew -force`）。

## 自动续期

证书管理器在守护进程启动时、运行期间每 6 小时、绑定网络上报新域名或新地址后 1 分钟内、修改任务或更换 CA 时立即执行检查，也支持通过 `cert.renew` 手动触发。每轮检查均在独立的可取消上下文中排队并重新读取最新任务配置：修改或删除任务会立即取消在途检查，杜绝迟到的网络响应写入过期文件或误执行旧 Hook。

命中以下任一条件时即重新签发并落盘：

| 原因代码 | 触发条件 |
|---|---|
| `missing` | 任一应输出的证书、完整链或私钥文件缺失 |
| `corrupt` | 现有文件无法解析、公私钥不匹配，或 `cert.pem` 与 `fullchain.pem` 中的终端证书不一致 |
| `ca-changed` | 现有证书无法通过当前私有 CA 校验 |
| `san-changed` | 目标 SAN 域名或 IP 集合与现有证书不一致 |
| `expiring` | 剩余有效期进入续期窗口（或已过期） |
| `forced` | 用户显式发起强制续期 |
| `renewed` | 仅限 Let's Encrypt：`tailscaled` 返回了比磁盘文件更新的证书 |

若以上均未触发（`none`），则不改写任何文件，也不运行 Hook。写入新证书时先在目标目录创建临时文件并 `fsync` 落盘，全部写妥后才按顺序原子重命名覆盖旧文件（最后替换 `key.pem`），中途失败则保留原有文件完好无损。自动检查仅在当前运行方式允许运行网络期间执行（`Options.Active`）；关闭界面暂停期间到期的检查会在下次会话连接时立即补执行。

## 通过 Tailscale 获取 Let's Encrypt 证书

将任务的 `issuer` 设为 `"tailscale"` 时，守护进程向所绑定 Tailscale 网络自己的 `tailscaled` 请求 Let's Encrypt 公共证书（`CertPair`）：

- **域名范围与前置条件**：仅签发该节点自身的 `<host>.<tailnet>.ts.net` 域名，且需在 Tailscale 管理后台开启 HTTPS 证书功能（状态中存在 `CertDomains`）。仅支持官方 Tailscale 控制服务器（不支持自建 Headscale），且不接受额外自定义域名、IP 或有效期参数（由 Let's Encrypt 统一签发 90 天 ECDSA P-256 证书）。
- **证书透明度（CT）公开提示**：Let's Encrypt 会将签发的每张证书公开记录在证书透明度日志中，图形界面与 `cert job-set` 首次配置前均会明确提示域名将被公开。
- **续期与限流退避**：由 `tailscaled` 按 ACME ARI 窗口或三分之二生命周期自动向 Let's Encrypt 续期；每当 `tailscaled` 缓存的证书更新（或剩余寿命不足六分之一触发主动刷新）时，本应用同步更新目标目录文件并触发 Hook。手动点击**立即续期**会重写当前有效证书并执行 Hook，不会重复提交 ACME 订单消耗限流配额。遇到临时错误时按 1、2、4…最长 24 小时指数退避重试（HTTP 429 时严格遵守 `Retry-After`）。

## Hook

重载 Hook 仅在新证书成功写入磁盘后执行，支持两种形式：
- **命令行**（macOS/Linux 使用 `sh -c`，Windows 使用 `cmd /C` 或 `powershell.exe`，或直接传入不含 shell 的参数数组）；
- **内联脚本**（`Hook.Script`：Windows 下为 PowerShell 脚本，macOS 与 Linux 下为 POSIX Shell 脚本）。

命令文本中的 `{{CERT_PATH}}`、`{{KEY_PATH}}`、`{{FULLCHAIN_PATH}}` 与 `{{OUT_DIR}}` 会自动替换，并同步注入环境变量 `EASYTIER_MYGO_CERT_PATH`、`EASYTIER_MYGO_KEY_PATH`、`EASYTIER_MYGO_FULLCHAIN_PATH`、`EASYTIER_MYGO_OUT_DIR`（脚本快照执行时额外提供 `EASYTIER_MYGO_HOOK_ORIG_DIR`）。超时时间按整秒校验（默认 30 秒，上限 600 秒），超时后终止整个 Unix 进程组或 Windows 进程树。最近 16 KiB 输出与退出码会记录在任务状态与日志中；Hook 执行失败只会标记警告，绝不回滚已写入的新证书。

## 特权助手

由于特权助手以 `root` 或 `LocalSystem` 高权限运行，而操作者进程为普通用户权限，为防止非特权进程借机写入任意系统目录或以管理员身份执行未授权命令，特权助手中的证书任务如需自定义 `out_dir` 或启用 Hook，必须先获得管理员显式批准：

- **管理员批准（`helper approve-cert`）**：在图形界面保存此类任务时会自动调起单次系统提权提示（命令行打印 `easytier-mygo-svc helper approve-cert -file JOB.json`，加 `-renew` 可在一次提权中同时完成批准与立即续期）。批准过程会解析真实规范路径以穿透符号链接与 NTFS 挂载点（`fsutil.ResolveRealPath`），拒绝用户可写的原生二进制程序，锁定所引用脚本文件的 SHA-256 摘要（`Approval.Files`），并将内联脚本及用户目录下的文本脚本复制到管理员独占的只读快照目录 `<state>/certs/hooks/<job-id>/` 中执行，彻底消除 TOCTOU 篡改风险。未认领的待生效批准在 15 分钟后自动作废（`PendingApprovalTTL`），也可通过 `helper revoke-cert -id JOB_ID` 主动撤销。
- **全流程校验**：证书输出通过 `os.OpenRoot` 目录句柄安全写入（`WriteOutputsVerified`）。一旦 `out_dir`、文件名、权限、Hook 命令或脚本内容（SHA-256 不匹配）发生变更，任务即标记 `JobStatus.NeedsApproval` 并拒绝写入与执行，直至点击**批准并续期**重新授权；仅修改 SAN 域名或有效天数无需重新批准。
- **强制续期提权与冷却限频**：在特权助手中对带 Hook 的任务执行强制续期（`cert.renew -force`）需要管理员权限（`helper renew-cert -id JOB_ID`），常规触发的 Hook 亦受 1 分钟最小冷却间隔保护（`DefaultHookCooldown`）。受限 Hook 始终在净化后的系统 `PATH`（`fsutil.TrustedPATH`）与安全管理员工作目录下运行，杜绝当前目录 DLL / 命令劫持。
- **免授权方式下的只读展示**：免授权方式下用户态守护进程以当前用户身份运行，无需额外批准。若系统中已安装的特权助手持有 CA 或证书任务，切回免授权方式时**设置 › 证书**会以只读模式展示助手中的证书状态并提供导出与信任命令。

## 本地 API 与命令行

所有 `cert.*` 请求均属于写入权限级别。

| 请求类型 | 参数（`Request.Cert`） | 返回结果 |
|---|---|---|
| `cert.status` | — | `Response.Cert`（`certmanager.Status`） |
| `cert.ca.generate` | `ca`, `replace` | 重新检查所有任务后的最新状态 |
| `cert.ca.import` | `cert_pem`, `key_pem`, `replace` | 重新检查所有任务后的最新状态 |
| `cert.ca.export` | `with_key` | `Response.CertExport` |
| `cert.job.set` | `job`（按 ID 新增或替换） | 检查该任务后的最新状态 |
| `cert.job.remove` | `job_id` | 最新状态（磁盘上已生成的证书文件保留不删） |
| `cert.renew` | `job_id`（留空表示全部任务）, `force` | 最新状态 |

```bash
easytier-mygo-ctl cert ca-generate -cn "Home CA"
easytier-mygo-ctl cert trust install          # installs if elevated, else prints exact command
easytier-mygo-ctl cert job-set -id web -network NETWORK-ID -dns '*.laptop.et.net' \
  -out "$HOME/certs/web" -hook 'caddy reload --config /etc/caddy/Caddyfile'
easytier-mygo-ctl cert status
easytier-mygo-ctl cert renew -force web
easytier-mygo-ctl cert ca-export home-ca.crt  # distribute to phones and other computers
easytier-mygo-ctl cert job-set -id ts-web -issuer tailscale -network TAILSCALE-NETWORK-ID \
  -out "$HOME/certs/ts-web"                    # Let's Encrypt via Tailscale
```
