# 用户指南

本指南介绍如何下载安装 EasyTier MyGo、选择权限运行方式与网络模式、连接 EasyTier 与 Tailscale 网络、配置 DNS 与出口节点、使用 Android 省电与分流策略、签发本地 HTTPS 证书、管理本地数据与更新，以及通过命令行控制后台服务。

## 1. 下载与安装

前往 [GitHub Releases](https://github.com/YuanZhe-99/Easytier-MyGo/releases) 下载对应平台的安装包：

| 平台 | 安装包文件 | 安装方式 |
|---|---|---|
| **Windows**（x64、ARM64） | `easytier-mygo-<version>-windows-<arch>-setup.exe` 或 `easytier-mygo-<version>-windows-<arch>-portable.zip` | 运行 `-setup.exe` 安装向导完成标准安装，或将便携版 `-portable.zip` 解压到任意你有权读写的目录。 |
| **macOS**（Apple silicon、Intel） | `easytier-mygo-<version>-darwin-<arch>-installer.dmg` | 打开 `.dmg` 镜像，将 **EasyTier MyGo** 拖入 `/Applications`（应用程序）。 |
| **Linux**（x64、ARM64） | `easytier-mygo_<version>_<arch>.deb` 或 `easytier-mygo-<version>-linux-<arch>.tar.gz` | 执行 `sudo apt install ./easytier-mygo_<version>_<arch>.deb`，或解压 `.tar.gz` 后运行 `./install.sh`（无需 root，安装至 `~/.local`）。若桌面环境使用系统托盘，建议安装 `libayatana-appindicator3-1`。 |
| **Android（Beta）**（ARM64，Android 10+） | `easytier-mygo-<version>-android-arm64.apk` | 在手机或平板上打开 APK 并允许安装。 |

### macOS Gatekeeper 首次启动说明

macOS 发布包使用 Apple Development 证书签名，未经过 Apple 公证流程。首次打开浏览器下载的应用时，若系统提示无法验证开发者，请在终端执行一次以下命令移除隔离属性：

```bash
xattr -dr com.apple.quarantine "/Applications/EasyTier MyGo.app"
```

## 2. 首次启动、界面偏好与运行方式（桌面端）

桌面端首次启动时会展示六步图文引导，直观说明虚拟网卡、三种运行方式、开机登录与休眠保活设置（随时可在**设置 › 关于与更新 › 帮助**中重看引导）。按 `Ctrl+,`（macOS 为 `⌘,`）或点击齿轮打开**设置 › 常规**，可切换界面语言（跟随系统、English、简体中文、繁體中文或日本語）、深浅色外观、**侧边栏 | 顶部选项卡**导航布局、托盘图标样式以及延迟徽标排版（**网络列表**分组提供实时预览）。在已连接的网络面板上点击**显示流量图**，可在节点列表上方展开 1 分钟、5 分钟与 15 分钟历史速率曲线。

在 Windows、macOS 和 Linux 上创建系统级虚拟网卡（TUN）需要管理员权限。EasyTier MyGo 绝不以管理员或 root 身份运行图形界面，而是在**设置 › 运行方式**中提供三种运行方式：

| 运行方式 | 管理员授权 | 虚拟网卡（TUN） | 网络何时保持连接 | 适用场景 |
|---|---|---|---|---|
| **免授权** | 从不弹窗 | 无（用户态 / 本地代理） | 图形界面运行期间 | 无管理员权限的受限电脑、快速测试或仅需本地代理出站访问 |
| **随界面** | 仅安装特权助手时授权一次 | 支持 | 图形界面打开期间（含最小化到托盘） | 笔记本电脑与个人桌面，退出应用即自动断开所有虚拟网络 |
| **后台服务** | 安装助手后切换无需再次授权 | 支持 | 开机即在后台持续运行，无需登录桌面 | 家庭服务器、无人值守主机以及需要随时远程连入的工作站 |

你可以随时在**设置 › 运行方式**中一键切换。已保存的网络配置与 Tailscale 设备身份会在用户态守护进程与特权助手之间自动平滑迁移。

### 独立模式与融合模式（Beta）

在桌面端**设置 › 运行方式 › 网络模式**中（Android 默认启用），可以选择多张运行中网络共享本机网络栈的方式：

- **独立模式**（桌面端默认）：每个开启虚拟网卡的 EasyTier 网络及最多一个整机 Tailscale 网络各自创建独立虚拟网卡，适合各网络网段互不重叠的常规场景。
- **融合模式（Beta）**：将所有运行中的 EasyTier 与 Tailscale 网络汇聚到**同一张**虚拟网卡（Windows 为 `EasyTier MyGo`、macOS 为 `utun`、Linux 为 `etmygo0`、Android 为 `tun0`）或**同一个**本地 SOCKS5 + HTTP CONNECT 代理端口（免授权方式下默认为 `127.0.0.1:10808`）。融合模式支持同时接入网段重叠的多个网络（如两个同为 `10.126.126.0/24` 的 EasyTier 网络或多个 Tailscale tailnet）、按自定义网络优先级裁决地址冲突、在 macOS 上安全使用 Tailscale 出口节点，以及启用**同一台电脑**多路径连接分摊。

在桌面特权助手模式下，可在**设置 › 运行方式 › 融合网卡**中保留默认 `native`（`wireguard-go`）后端或切换至可选的 [sing-tun](https://github.com/SagerNet/sing-tun) 后端（全桌面平台支持 `gVisor`，Linux 与 macOS 另支持 `System` 与 `Mixed` 协议栈），并保持**自动**选址以复用稳定本地地址并在遇到冲突时自动换址。若选择**手动**，请填写不带前缀长度的私有 IPv4 地址和以 `fd` 开头的 ULA IPv6 地址；`System` 与 `Mixed` 协议栈要求分别填写 `/30` 与 `/126` 子网中的第一个主机地址（例如 `172.29.253.1` 与 `fd42:9ada:7b6c::1`）。请在允许短暂重连时点击**保存并应用**，也可运行 `easytier-mygo-ctl fusion status` 查看当前生效前缀与支持的协议栈。详见[融合网卡设置](run-modes.md#融合网卡设置)。

## 3. 添加与配置网络

点击侧边栏或顶部选项卡中的 **+**（Android 上点击**添加网络**）即可新建或导入网络配置；按住侧边栏行、折叠图标或顶部选项卡胶囊拖动即可自定义显示顺序。

### EasyTier 与 EasyTier mini 网络
1. 在添加网络对话框中选择 **EasyTier**。
2. 填写用于界面区分的**显示名称**、与对端一致的**网络名称**和**网络密钥**、至少一个初始**节点**地址（如 `tcp://203.0.113.10:11010`），并选择是否启用**虚拟网卡**；如需预先设置设备名或中继选项可展开更多选项。
3. 也可以点击**导入文件…**直接导入现有的 EasyTier `.toml` 配置文件。
4. 点击**创建**，随后在网络面板中点击**连接**。

后续调整进阶参数时，点击面板右上角的**编辑配置**（铅笔按钮），可在结构化**表单**与带行号的 **TOML** 原文编辑器之间随时切换：
- **保存**：将草稿原子写入磁盘（即使尚未填写完整也可保存），带 SHA-256 修订冲突检查并自动保留最近 10 份滚动备份。
- **保存并应用**（或**立即应用**）：先执行静态预检，再以新配置重启该网络的引擎；若新配置在 30 秒健康确认期内失败，会自动回滚至上一版正常运行的配置。
- 在桌面端 EasyTier 表单的**内核**分组中点击**创建 mini 副本**，可基于已保存配置生成自动剥离不支持项的轻量 `<名称> (mini)` 独立网络，原网络配置完好保留。

### Tailscale 与 Headscale 网络
1. 在添加网络对话框中选择 **Tailscale**。
2. 填写**显示名称**、可选的**设备名**（向 tailnet 宣告的主机名），并选择**整机模式**（TUN，需特权助手或融合模式）或**仅代理**（用户态本地回环 SOCKS5 / HTTP 代理）。
3. 若接入自建 **Headscale** 或其他自定义控制服务器，请在登录前打开**编辑配置 › 高级**，填入**控制服务器**地址（`https://...`）。
4. 点击**连接**后再点击**登录**：
   - **浏览器登录**：自动在默认浏览器打开认证页面，同时提供**复制链接**按钮以便在其他设备上扫码或打开授权。
   - **Auth Key 登录**：粘贴一次性或可复用的 `tskey-auth-...` 密钥（仅在当次登录内存中传递给 `tailscaled`，绝不写入磁盘或日志）。

桌面端首次创建 Tailscale 网络时，若尚未安装 Tailscale 内核，程序会自动下载并校验最新稳定版。macOS 用户可在**设置 › Tailscale**中安装签名的 **MyGo 构建**、从官方标签源码**在本机构建**，或导入已安装的 **Homebrew** 版本。

## 4. DNS、出口节点、同一台电脑与应用共享

### 跨网络设备域名解析（`设置 › DNS`）
启用 **MyGo DNS** 后（随界面、后台服务及 Android 下默认开启），每个已连接网络中的设备都会自动获得固定规律的本地域名：
- `<设备>.<网络>.mygo.internal`：覆盖所有运行中的 EasyTier 与 Tailscale 节点，跨网络互不冲突且绝不外泄至公共 DNS。
- `<设备>.et.net`（或自定义 `tld_dns_zone`）：适用于配置了 `accept_dns = true` 的 EasyTier 网络。
- `<设备>.<tailnet>.ts.net` 及 tailnet 分流 DNS 域名：适用于已登录的 Tailscale 网络。
- 支持自定义 `mygo.internal` 别名（如 `nas.mygo.internal` → `synology.home.mygo.internal`）及域名后缀转发规则。

在桌面端右键点击任意节点行（Android 上点按节点）即可复制其虚拟 IP、DNS 域名或已核验的 `4x4` **节点 ID**。常规 `.local` 名称保留给系统局域网多播发现（`mDNS`）：除非你为特定的内网 `.local` 子域配置了分流转发规则，否则 MyGo DNS 对未匹配的 `.local` 查询返回非权威 `REFUSED`；同时即使开启**接管全部 DNS**，未知私网/本地反向查询（`in-addr.arpa` / `ip6.arpa`）也绝不会外发至公共上游。

### 自定义与安全上游 DNS（`接管全部 DNS`）
在**设置 › DNS**中开启**接管全部 DNS**后，普通公网域名查询也会经由 MyGo DNS 解析（内置路由前可达性探测与路由后防环探测，一旦检测到与第三方 VPN 或代理产生环路会自动暂停全局接管，保障本机正常上网）：
- 默认首项为动态**系统默认 DNS**，随 Wi-Fi、有线网与蜂窝数据切换自动刷新；可自由添加 UDP、TCP、**DNS-over-TLS**（`tls://1.1.1.1`、`tls://dns.google`）与 **DNS-over-HTTPS**（`https://cloudflare-dns.com/dns-query`、`https://dns.google/dns-query`）服务器（支持填写可选**引导 IP**）。
- 每条自定义上游均可独立选择**直连**（绑定物理默认网关网卡以绕过全局出口节点）或经由指定**出口节点**转发（所选出口离线时自动回退直连兜底）。
- 支持四种查询策略：**顺序优先**（300 ms 超时回退）、**严格顺序**、**并发**与**自动择优**（按实时平滑延迟自动优选）。

### 全局出口节点（`设置 › 出口节点`）
打开**设置 › 出口节点（Beta）**（或右键点击可用节点选择**用作出口节点**），即可将整台电脑或手机的互联网流量经由选定的 EasyTier 或 Tailscale 节点转发（Tailscale 支持**允许访问局域网**，EasyTier 支持一键**测试**外网连通性）。点击设置页、网络提示栏或桌面托盘快捷面板中的**不使用** / **关闭**即可恢复本地直连。

### 同一台电脑与 App 组网助手
- **同一台电脑（`设置 › 同一台电脑`）**：每台桌面与手机均生成一致的 `4x4` **本机节点 ID**（如 `e4a9 1c08 7b3d 2f10`），并通过 TCP `25880` 端口自动核验对端归属。当两台设备在**融合模式**下共享两张及以上活动网络时，开启**分摊连接**即可将本机新发起的外出连接按实时延迟与直连权重自动分摊到多条健康路径上（[same-computer.md](same-computer.md)）。
- **App 组网助手（`设置 › App 组网助手`）**：默认开启，让同一台电脑或手机上其他支持该功能的 MyGo 应用直接复用当前已连接的 EasyTier 与 Tailscale 网络、`4x4` **节点 ID**、MyGo DNS 域名与鉴权服务发现，无需各自重复建立点对点连接，也绝不暴露任何网络密钥（[app-assistant.md](app-assistant.md)）。

## 5. Android 使用与省电分流策略（Beta）

Android 客户端在单应用进程内以融合模式同时驱动任意数量的 EasyTier 与 Tailscale 网络（[android.md](android.md)）：

- **系统 VPN 模式与无系统 VPN 协同模式**：默认通过单张 Android `VpnService`（`tun0`）承载所有已连接网络。当手机需要同时运行 Clash、Sing-box 或企业 VPN 占用系统唯一 VPN 槽位时，可在**设置 › App 组网助手**中开启**无系统 VPN 协同模式**（开启组网助手期间若系统 VPN 被其他应用接管也会自动无缝切入该模式），让同系列支持该功能的 MyGo 应用在纯用户态下继续完整访问所有虚拟网络。
- **受信任的 Wi-Fi（`设置 › VPN › 受信任的 Wi-Fi`）**：若家中或办公室路由器（如 OpenWrt）本身已接入对应的 EasyTier 或 Tailscale 网络，可将该 Wi-Fi SSID 加入受信任列表（读取 SSID 需授予 Android 位置权限）：连入该 Wi-Fi 时自动暂停手机本地隧道以节省电量，离开 Wi-Fi 后自动恢复允许重连的网络。请另行确认路由器已开启转发，且在需要远端主动连入手机时具备回程路由与入站防火墙放行规则。
- **按网络仅限 Wi-Fi 与允许应用在后台被连**：进入任一网络详情页即可单独设置**仅限 Wi-Fi**（切到移动数据时自动暂停该网络）与**允许应用在后台被连**（控制空闲时同系列应用的服务登记是否让该网络保持后台在线；关闭后空闲网络可进入深度按需待机，休眠期间远端设备可能无法主动向手机发起新连接）。
- **按需待机、分应用 VPN 与快捷设置磁贴**：在**设置 › VPN › 省电策略**中可设置空闲进入按需待机的时长或**始终保持唤醒**，在**使用 VPN 的应用**中排除或限定特定应用，通过下拉通知栏**快捷设置磁贴**一键断开或恢复活动网络组，也可在系统设置中开启**始终开启的 VPN**（若配合受信任的 Wi-Fi 自动暂停使用，请勿同时开启系统的“阻断未使用 VPN 的连接”锁定模式）。

## 6. 本地 HTTPS 证书（`设置 › 证书`）

内网虚拟域名（如 `laptop.et.net`、`nas.home.mygo.internal`）无法向公共 CA 申请证书。桌面端内置自动证书管理器，同时支持**本机私有 CA** 与**通过 Tailscale 申请 Let's Encrypt 公共证书**（`*.ts.net`）。

所有操作均可在**设置 › 证书**图形界面完成，也可在终端执行：

```bash
# 1. Generate a 10-year ECDSA P-256 private CA (or import an existing one with `cert ca-import`)
easytier-mygo-ctl cert ca-generate -cn "Home Mesh CA"

# 2. Trust the CA on this computer (prints the exact elevated command if run without admin rights)
sudo easytier-mygo-ctl cert trust install -file ~/.local/state/easytier-mygo/certs/ca.crt

# 3. Export the CA certificate (`home-ca.crt`) to install on phones or other computers
easytier-mygo-ctl cert ca-export home-ca.crt

# 4. Create an auto-renewing certificate job for a network with a web-server reload hook
easytier-mygo-ctl list
easytier-mygo-ctl cert job-set -id web -network NETWORK-ID \
  -dns '*.laptop.et.net' -ip 192.168.1.20 \
  -out /srv/certs/web -hook 'caddy reload --config /etc/caddy/Caddyfile'
easytier-mygo-ctl cert status
```

目标目录会自动原子写入 `cert.pem`、`fullchain.pem`（终端证书 + CA 链）与 `key.pem`，并在到期前 30 天或绑定网络的主机名、虚拟 IP 变更时自动续期并触发重载命令。可直接供 Caddy 或 Nginx 引用：

```caddyfile
laptop.et.net, grafana.laptop.et.net {
	tls /srv/certs/web/fullchain.pem /srv/certs/web/key.pem
	reverse_proxy 127.0.0.1:3000
}
```

在特权助手模式（随界面或后台服务）下，自定义输出目录和重载 Hook 需要管理员一次性授权批准，防止非特权进程借机覆盖系统文件或执行未授权高权限命令；图形界面点击**批准并续期**会单次弹窗完成审批与签发，命令行则会输出对应的 `easytier-mygo-svc helper approve-cert` 命令。JSON 任务字段、Let's Encrypt 证书与内联 PowerShell/Shell 脚本详见 [certificates.md](certificates.md)。

## 7. 命令行工具速查（`easytier-mygo-ctl`）

桌面安装包附带 `easytier-mygo-ctl`，已安装特权助手时自动连接助手套接字，否则连接当前用户的守护进程套接字（可通过 `-socket PATH` 显式指定）：

| 常用任务 | 命令 |
|---|---|
| 查看网络列表、健康状态、虚拟 IP 与重叠路由 | `easytier-mygo-ctl list` |
| 查看守护进程信息、节点详情或健康事件日志 | `easytier-mygo-ctl info` / `detail ID` / `events` |
| 持续监听实时状态、流量采样与事件推送 | `easytier-mygo-ctl watch [ID...]` |
| 创建网络、生成 mini 副本或删除网络 | `easytier-mygo-ctl create NAME FILE.toml` / `mini-copy ID` / `delete ID` |
| 连接、断开、休眠、唤醒、应用新配置或重置重试 | `easytier-mygo-ctl connect|disconnect|sleep|wake|apply|retry ID` |
| 查看或带冲突检查原子保存 TOML 原文配置 | `easytier-mygo-ctl config ID` / `easytier-mygo-ctl save ID FILE.toml` |
| 管理 Tailscale 网络配置与账号登录登出 | `easytier-mygo-ctl tailscale create|login|logout|accounts|hostname ...` |
| 开关后台服务开机自启 | `easytier-mygo-ctl background on|off` |
| 切换独立模式 / 融合模式与调整网络优先级 | `easytier-mygo-ctl fusion status` / `fusion mode independent|fusion` / `fusion priority ID...` |
| 配置桌面融合网卡后端或免授权融合代理端口 | `easytier-mygo-ctl fusion adapter native|sing-tun gvisor|system|mixed auto|<ipv4> <ipv6>` / `fusion proxy HOST:PORT` |
| 管理跨引擎全局出口节点与外网连通性测试 | `easytier-mygo-ctl exit list` / `exit use NETWORK NODE|list [--allow-lan]` / `exit off` / `exit-test ID` |
| 查看、测试或配置 MyGo DNS | `easytier-mygo-ctl dns status` / `dns query NAME` / `dns strategy|upstream-add|rule-add|alias|all|off ...` |
| 管理 EasyTier 与 Tailscale 内核版本及自动更新 | `easytier-mygo-ctl cores` / `install-core TAG` / `use-core TAG` / `ts-cores` / `ts-install VER` / `updates` / `auto-update ...` |
| 管理同一台电脑多路径连接分摊 | `easytier-mygo-ctl computers` / `computers balance on|off` / `computers exclude|include KEY_ID` |
| 查看或开关 App 组网助手 | `easytier-mygo-ctl assistant [status|on|off|android-userspace on|off]` |
| 管理私有 CA、系统根信任库与 TLS 证书任务 | `easytier-mygo-ctl cert status|ca-generate|ca-import|ca-export|trust|job-set|job-remove|renew ...` |

## 8. 本地数据存储、更新与卸载

- **本地数据存放位置**：
  - **用户态守护进程（`免授权`）与界面偏好**：Windows 位于 `%LocalAppData%\easytier-mygo`，macOS 位于 `~/Library/Application Support/easytier-mygo`，Linux 位于 `~/.local/state/easytier-mygo`（界面偏好 `gui.json` 位于 `~/.config/easytier-mygo`），Android 位于应用私有沙盒 `files/` 目录。
  - **特权助手（`随界面`与`后台服务`）**：Windows 位于 `%ProgramData%\EasyTier MyGo\state`，macOS 位于 `/Library/Application Support/EasyTier MyGo/state`，Linux 位于 `/var/lib/easytier-mygo`。
  - 在 `<state>/` 目录下：`profiles/` 存放原文 TOML 配置与历史备份（权限 `0600`），`identities/<id>/` 存放 `tailscaled.state` 设备身份及最多 5 份滚动备份（`0700`/`0600`），`certs/` 存放私有 CA 与证书任务，`dns/` 存放 DNS 设置与旧版域名绑定，`computer.json` 存放守护进程 Ed25519 密钥对，`cores/` 存放下载的多版本内核。
- **应用与内核更新**：
  - **桌面应用本体**：可在**设置 › 关于与更新**中检查签名更新或开启自动安装（**空闲时**或**每天定时**），也可直接下载新版安装包覆盖安装；特权助手会自动校验签名完成平滑自更新，保留全部配置与设备身份。
  - **网络引擎内核（桌面端）**：可在**设置 › EasyTier** 与**设置 › Tailscale** 中按需下载、切换版本或开启分引擎自动更新（带 2 分钟健康确认与失败自动回滚）。Android 端双引擎随签名 APK 一体化更新。
- **干净卸载步骤**：
  - 若已安装特权助手，请先在**设置 › 运行方式**中切回**免授权**并点击**移除助手**，将网络配置与 Tailscale 设备身份迁回当前用户目录，同时干净移除系统服务及自有 DNS、出口路由规则。
  - 如需通过管理员终端卸载助手并永久清除助手状态目录中的配置与 Tailscale 身份，可运行 `easytier-mygo-svc helper uninstall --purge`。
  - 随后按各系统常规方式卸载客户端程序即可（Windows“设置 › 应用”、macOS 将 `EasyTier MyGo.app` 移入废纸篓、Linux 执行 `sudo apt remove easytier-mygo` 或 `~/.local/share/easytier-mygo/uninstall.sh`、Android 直接卸载应用）。

## 9. 故障排查与导出诊断包

- **流量图表暂停更新**：打开对应网络面板稍候新采样点到达即可。隐藏主窗口或离开当前网络页会释放 1 秒图表采样订阅（托盘快捷面板打开期间仍会订阅已连接网络汇总速率；桌面 EasyTier 常规观测轮次间隔至少 2 秒）。
- **服务在发现列表中可见但无法连入**：请确认对端服务正在监听（使用桌面回环转发时不能仅绑定物理局域网 IP）、EasyTier 网络若显式配置了 `tcp_whitelist` 已同时放行目标服务端口与同机识别所需的 TCP `25880` 端口，且所选网络已正常连接。桌面**免授权**方式在不满足回环转交条件时可能仅支持出站代理访问；Android 待机期间请先打开应用检查**允许应用在后台被连**、后台被连电源策略以及当前 Wi-Fi / 充电状态。
- **Windows 虚拟网卡创建失败**：若切换融合网卡后端提示名称重复，请在**设置 › 运行方式**确认应用本体与特权助手均已更新至同一版本，保留服务程序同目录下随包提供的 `wintun.dll`，并运行 `easytier-mygo-ctl fusion status` 核对当前生效后端。无需修改计算机名或工作组，也请勿手动删除系统共享 Wintun 驱动或其他 VPN 网卡；若仍失败，请导出诊断包并记录失败时间。
- **特权助手黄色提示横幅**：当主窗口顶栏下方提示特权助手未运行或版本较旧时，直接点击横幅上的**启动助手**或**更新助手**（或前往**设置 › 运行方式**）即可修复。
- **排查 Android 空闲耗电**：可在空闲时段前后分别打开**设置 › App 组网助手**点击**复制活动统计**，对比整机全链路 `uid_traffic` 收发包数/字节数（含引擎底层控制保活流量；`-1` 表示设备内核未提供该项统计）与本地融合分发器计数。跨越手机重启、计数重置或 `process_start_ms` 变化的数据不可直接相减；复制文本不含任何数据包内容、网络名、设备标识或对端地址。
- **导出脱敏诊断信息**：打开**活动 › 导出诊断信息…**或**设置 › 关于与更新 › 导出诊断信息…**，即可保存包含网络状态、近期健康事件以及守护进程与内核尾部日志的诊断压缩包（所有网络密钥、私钥、Auth Key 与登录链接均已自动脱敏剔除）。
