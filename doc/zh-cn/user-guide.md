# 用户指南

本指南介绍如何安装 EasyTier MyGo、选择运行方式、连接 EasyTier 与 Tailscale 网络、配置 DNS 与出口节点、签发本地 HTTPS 证书，以及通过命令行控制后台服务。

## 1. 下载与安装

前往 [GitHub Releases](https://github.com/YuanZhe-99/Easytier-MyGo/releases) 下载对应平台的安装包：

| 平台 | 安装包格式 | 安装方式 |
|---|---|---|
| **Windows**（x64、ARM64） | `easytier-mygo-<version>-windows-<arch>-setup.exe` 或 `.zip` | 运行 `.exe` 安装向导完成标准安装，或将便携版 `.zip` 解压到任意可写目录。 |
| **macOS**（Apple silicon、Intel） | `easytier-mygo-<version>-darwin-<arch>-installer.dmg` | 打开 `.dmg` 镜像，将 **EasyTier MyGo** 拖入 `/Applications`（应用程序）。 |
| **Linux**（x64、ARM64） | `.deb` 或 `.tar.gz` | 执行 `sudo apt install ./easytier-mygo_<version>_<arch>.deb`，或解压 `.tar.gz` 后运行 `./install.sh`（无需 root，安装至 `~/.local`）。若桌面环境使用系统托盘，建议安装 `libayatana-appindicator3-1`。 |
| **Android（Beta）**（ARM64，Android 10+） | `easytier-mygo-<version>-android-arm64.apk` | 在手机或平板上打开 APK 并允许安装。 |

### macOS Gatekeeper 首次启动说明

macOS 发布包使用 Apple Development 证书签名，未提交 Apple 公证。首次打开浏览器下载的应用时，如系统提示无法验证开发者，请在终端执行一次以下命令移除隔离属性：

```bash
xattr -dr com.apple.quarantine "/Applications/EasyTier MyGo.app"
```

## 2. 首次启动与选择运行方式（桌面端）

在设置的**常规**页选择语言和外观。默认跟随系统，也可以指定 English、简体中文、繁體中文或日本語。**网络列表**中可预览延迟的位置。要重新了解权限和运行方式，请打开**关于与更新 › 帮助**。在网络详情中选择**显示流量图**查看一段时间内的速率。

在 Windows、macOS 和 Linux 上创建系统虚拟网卡（TUN）需要管理员权限。EasyTier MyGo 绝不以管理员或 root 身份运行图形界面，而是在**设置 › 运行方式**（及首次启动引导）中提供三种运行方式：

| 运行方式 | 管理员授权 | 虚拟网卡（TUN） | 网络何时保持连接 | 适用场景 |
|---|---|---|---|---|
| **免授权** | 从不弹窗 | 无（用户态 / 本地代理） | 图形界面运行期间 | 无管理员权限的电脑、临时测试，或仅需让其他节点访问本机服务 |
| **随界面** | 仅安装特权助手时授权一次 | 支持 | 图形界面打开期间（含最小化到托盘） | 笔记本电脑与个人桌面，退出应用即自动断开所有虚拟网络 |
| **后台服务** | 安装助手后切换无需再次授权 | 支持 | 开机即在后台自动运行，无需登录桌面 | 家庭服务器、无人值守主机以及需要随时远程访问的工作站 |

你可以随时在**设置 › 运行方式**中切换。已保存的网络配置与 Tailscale 设备身份会在用户态守护进程与特权助手之间自动迁移。

### 独立模式与融合模式（Beta）

在桌面端**设置 › 运行方式 › 网络模式**中（Android 默认开启），可以选择多张运行中网络共享系统网络栈的方式：

- **独立模式**（桌面端默认）：每个开启虚拟网卡的 EasyTier 网络及一个整机 Tailscale 网络各自创建独立的虚拟网卡，适合各网络网段互不重叠的常规场景。
- **融合模式（Beta）**：将所有运行中的 EasyTier 与 Tailscale 网络汇聚到**同一张**虚拟网卡（`EasyTier MyGo` / `utun` / `etmygo0` / Android `tun0`）或**同一个**本地 SOCKS5 + HTTP CONNECT 代理端口（免授权方式下默认为 `127.0.0.1:10808`）。融合模式支持同时接入网段重叠的多个网络（例如两个同为 `10.126.126.0/24` 的 EasyTier 网络或多个 Tailscale tailnet）、按自定义网络优先级消解地址冲突、在 macOS 上安全使用 Tailscale 出口节点，以及启用**同一台电脑**多路径连接分摊。

在桌面特权助手模式下，可在**设置 › 运行方式 › 融合网卡**中保留默认原生网卡后端或切换至可选的 [sing-tun](https://github.com/SagerNet/sing-tun) 后端（桌面全平台支持 `gVisor`，Linux 与 macOS 另支持 `System` 与 `Mixed` 协议栈），并选择**自动**以保持地址稳定、遇到冲突时自动换址。选择**手动**时，请填写私有 IPv4 和以 `fd` 开头的 IPv6 地址，不带前缀长度。系统和混合协议栈分别需要 `/30` 和 `/126` 中的第一个主机地址，例如 `172.29.253.1` 和 `fd42:9ada:7b6c::1`。请在可以短暂中断连接时点击**保存并应用**。`fusion status` 可查看当前前缀和支持的协议栈。详见[融合网卡设置](run-modes.md#融合网卡设置)。

## 3. 添加与管理网络

点击侧边栏或顶部选项卡中的 **+**（Android 上点击**添加网络**）：

### EasyTier 网络
1. 在添加网络窗口中选择 **EasyTier**。
2. 填写用于界面区分的**显示名称**、与对端一致的**网络名称**和**网络密钥**、至少一个初始**节点**地址（如 `tcp://203.0.113.10:11010`），并选择是否启用**虚拟网卡**。
3. 也可以点击**导入文件…**直接导入现有的 EasyTier `.toml` 配置文件。
4. 点击**创建**，随后在网络面板中点击**连接**。

如需调整进阶参数，点击网络右上角的**编辑配置**（铅笔图标），可在结构化**表单**与带行号的 **TOML** 原文编辑器之间自由切换：
- **保存**：将草稿写入磁盘（即使尚未填写完整也可保存），并自动保留最近 10 份历史备份。
- **保存并应用**（或**立即应用**）：先校验配置合法性，再重启该网络的引擎；若新配置在 30 秒确认期内启动失败，会自动回退至上一版正常运行的配置。

### Tailscale 与 Headscale 网络
1. 在添加网络窗口中选择 **Tailscale**。
2. 填写**显示名称**、可选的**设备名**（在 tailnet 中显示的主机名），并选择**整机模式**（TUN，需特权助手或融合模式）或**仅代理**（用户态 SOCKS5 / HTTP 代理）。
3. 若连接自建的 **Headscale** 或其他自定义控制服务器，请在登录前打开**编辑配置 › 高级**，填入**控制服务器**地址（`https://...`）。
4. 点击**连接**后再点击**登录**：
   - **浏览器登录**：自动在默认浏览器打开认证页面，同时提供**复制链接**按钮以便在其他设备上完成授权。
   - **Auth Key 登录**：粘贴一次性或可复用的 `tskey-auth-...` 密钥（仅用于当次登录请求，绝不写入磁盘或日志）。

桌面端首次创建 Tailscale 网络时，若本机尚未安装 Tailscale 内核，应用会自动下载并校验最新稳定版。macOS 用户还可在**设置 › Tailscale**中选择签名的 **MyGo 构建**、从官方源码**在本机构建**，或直接导入已安装的 **Homebrew** 版本。

## 4. MyGo DNS 与出口节点

### 跨网络设备域名解析（`设置 › DNS`）
启用 **MyGo DNS** 后（随界面、后台服务及 Android 下默认开启），每个已连接网络中的设备都会自动获得清晰的本地域名：
- `<设备>.<网络>.mygo.internal`：适用于所有运行中的 EasyTier 与 Tailscale 节点，各网络命名空间彼此独立，且绝不会泄露到公网 DNS。
- `<设备>.et.net`（或自定义 `tld_dns_zone`）：适用于配置了 `accept_dns = true` 的 EasyTier 网络。
- `<设备>.<tailnet>.ts.net` 及分流 DNS 域名：适用于已登录的 Tailscale 网络。
- 支持自定义 `mygo.internal` 别名（如 `nas.mygo.internal` → `synology.home.mygo.internal`）以及按域名后缀指定转发规则。

在网络节点列表中右键点击任意节点（Android 上点按节点）即可一键复制其虚拟 IP 或 DNS 域名。
`.local` 通常由局域网多播发现。若 MyGo DNS 返回 `REFUSED`，请先尝试节点的完整 `mygo.internal` 名称。公司内网使用 `.local` 子域时，只为该子域配置明确的分流服务器。接管全部 DNS 也不会把未知本地地址反查交给公共上游。

### 自定义与安全上游 DNS（`接管全部 DNS`）
在**设置 › DNS**中开启**接管全部 DNS**后，非虚拟网络的常规域名查询也会经过 MyGo DNS 转发（内置路由前探测与环路检测，若与其他 VPN 或代理冲突会自动暂停全局接管以保证本机正常上网）：
- 默认首项为动态**系统默认 DNS**，切换 Wi-Fi、有线网或移动网络时自动跟随系统当前网卡 DNS；可自由添加 UDP、TCP、**DNS-over-TLS**（`tls://1.1.1.1`、`tls://dns.google`）和 **DNS-over-HTTPS**（`https://cloudflare-dns.com/dns-query`、`https://dns.google/dns-query`）上游服务器并调整顺序。
- 每条自定义 DNS 服务器均可独立选择**直连**（绕过全局出口节点直接走物理网卡）或经由指定**出口节点**转发。
- 提供四种查询策略：**顺序优先**（300 ms 超时回退）、**严格顺序**、**并发**与**自动择优**（按实时延迟自动优选）。

### 出口节点（`设置 › 出口节点`）
在**设置 › 出口节点（Beta）**中（或右键点击可用节点选择**用作出口节点**），即可将整台电脑或手机的互联网流量经由选定的 EasyTier 或 Tailscale 节点转发。需要恢复直连时，在设置页、网络提示栏或桌面托盘快捷面板中点击**关闭**即可。

### 与其他 MyGo 应用共享网络（`设置 › App 组网助手`）
默认开启的 **App 组网助手**允许同一台电脑或手机上其他支持该功能的 MyGo 应用直接复用已连接的 EasyTier 与 Tailscale 网络、统一 `4x4` **本机节点 ID** 以及 MyGo DNS 域名，无需各自重复建立点对点连接，且无法读取你的网络密钥（[app-assistant.md](app-assistant.md)）：
- 在**设置 › App 组网助手**中可一键复制本机的 `4x4` **节点 ID**（如 `e4a9 1c08 7b3d 2f10`），并查看当前已接入应用及保持唤醒状态。
- 在 Android 上可开启**无系统 VPN 协同模式**，不占用系统 VPN 槽位，与 Clash 等第三方 VPN 应用同时并存（当系统 VPN 被其他应用接管时也会自动切入该模式以保持其他 MyGo 应用不断联）。

如果路由器已经加入内网，请在**设置 › VPN › 受信任的 Wi-Fi** 中添加该 Wi-Fi，并确认手机可以通过路由器访问服务器。远端主动访问手机还需要回程路由和相应的防火墙规则。离开该 Wi-Fi 时仅恢复允许重连的网络。在其他连接环境下，可对空闲时无需接收入站连接的网络关闭**允许应用在后台被连**。深度休眠期间远端可能无法主动连入手机。

## 5. 本地 HTTPS 证书（`设置 › 证书`）

内网虚拟域名（如 `laptop.et.net`、`nas.home.mygo.internal`）无法从公共 CA 申请证书。桌面端内置自动证书管理器，支持**本机私有 CA** 以及**通过 Tailscale 申请 Let's Encrypt 公共证书**（`*.ts.net`）。

所有操作均可在**设置 › 证书**界面中完成，也可以通过终端配置：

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

输出目录会自动生成 `cert.pem`、`fullchain.pem`（终端证书 + CA 链）与 `key.pem`，并在到期前 30 天或网络名称、IP 变化时自动续期并执行重载命令。可直接用于 Caddy 或 Nginx：

```caddyfile
laptop.et.net, grafana.laptop.et.net {
	tls /srv/certs/web/fullchain.pem /srv/certs/web/key.pem
	reverse_proxy 127.0.0.1:3000
}
```

在特权助手模式（随界面或后台服务）下，自定义输出目录和重载 Hook 需要管理员一次性授权批准，以防非特权进程借助手写任意系统文件或执行命令；图形界面保存时会自动弹窗请求授权，命令行则会打印对应的 `helper approve-cert` 命令。JSON 任务配置、Let's Encrypt 证书与内联脚本详见 [certificates.md](certificates.md)。

## 6. 命令行工具速查（`easytier-mygo-ctl`）

桌面安装包附带 `easytier-mygo-ctl`，会自动连接已安装的特权助手套接字，未安装助手时连接当前用户的守护进程套接字（也可通过 `-socket PATH` 指定）：

| 常用操作 | 命令 |
|---|---|
| 查看网络列表与状态 | `easytier-mygo-ctl list` |
| 查看守护进程信息或事件日志 | `easytier-mygo-ctl info` / `easytier-mygo-ctl events` |
| 持续监听实时状态推送 | `easytier-mygo-ctl watch [ID...]` |
| 创建 / 删除 EasyTier 网络 | `easytier-mygo-ctl create NAME FILE.toml` / `easytier-mygo-ctl delete ID` |
| 连接 / 断开 / 应用新配置 | `easytier-mygo-ctl connect ID` / `disconnect ID` / `apply ID` |
| 查看或保存 TOML 原文配置 | `easytier-mygo-ctl config ID` / `easytier-mygo-ctl save ID FILE.toml` |
| 管理 Tailscale 网络与登录 | `easytier-mygo-ctl tailscale create|login|logout|accounts|hostname ...` |
| 开关后台服务开机自启 | `easytier-mygo-ctl background on|off` |
| 切换独立模式 / 融合模式 | `easytier-mygo-ctl fusion status` / `fusion mode independent|fusion` |
| 在设置 › 运行方式中配置融合网卡（桌面特权助手） | `fusion adapter native gvisor auto` 或 `fusion adapter sing-tun gvisor 172.29.253.1 fd42:9ada:7b6c::1` |
| 查看与切换全局出口节点 | `easytier-mygo-ctl exit list` / `exit use NETWORK NODE` / `exit off` |
| 查看或测试 MyGo DNS 解析 | `easytier-mygo-ctl dns status` / `dns query NAME` |
| 管理内核版本与自动更新 | `easytier-mygo-ctl cores` / `ts-cores` / `updates` / `auto-update ...` |
| 管理同一台电脑多路径分摊 | `easytier-mygo-ctl computers` / `computers balance on|off` |
| 查看或开关 App 组网助手 | `easytier-mygo-ctl assistant [status|on|off]` |
| 管理私有 CA 与 TLS 证书 | `easytier-mygo-ctl cert status|ca-generate|job-set|renew ...` |

## 7. 故障排查与导出诊断包

排查 Android 耗电时，可在空闲前后各打开一次**App 组网助手**，点**复制活动统计**。对比 `uid_traffic` 中所有链路收发的包数及字节数与本地隧道统计。Android 的统计包含引擎控制流量，负值表示设备不提供该项。设备重启、计数归零或 `process_start_ms` 变化后应重新测量。复制的内容不含包内容、网络名称、设备标识或对端地址。

- **图表暂停**时，打开目标网络并等待新的采样。隐藏窗口或离开图表会撤销相应订阅。托盘快捷面板打开时仍会请求已连接网络的速率。桌面 EasyTier 正常采样间隔至少为 2 秒。
- **看得到服务但连不上**时，确认对端正在监听、入站端口可达且选对了网络。桌面免授权模式可能仅支持出站。Android 待机时可先打开应用，检查后台入站策略和供电情况。
- **Windows 虚拟网卡创建失败**时，如果切换融合后端提示名称重复，请在**设置 › 运行方式**确认应用与特权助手均已更新，并保留服务程序同目录下随包提供的 `wintun.dll`。可运行 `easytier-mygo-ctl fusion status` 查看实际生效的后端。无需修改计算机名或工作组。若仍无法创建网卡，请导出诊断并记录失败时间，保留共享驱动及其他 VPN 网卡。
- **导出诊断信息**：打开**活动 › 导出诊断信息…**或**设置 › 关于与更新 › 导出诊断信息…**，可导出包含网络状态、近期健康事件与守护进程日志的压缩包（所有网络密钥、Auth Key 与登录链接均已自动脱敏）。
- **特权助手状态提示**：若窗口顶部出现黄色提示横幅提示特权助手未运行或版本较旧，直接点击横幅上的**更新助手**或**启动助手**（或前往**设置 › 运行方式**）即可修复。
- **卸载特权助手**：在**设置 › 运行方式**中切回**免授权**并点击**移除助手**，会先将所有网络配置和 Tailscale 设备身份迁回当前用户目录，再安全移除系统服务。如需通过终端彻底卸载助手并清空其状态目录，可以管理员身份运行 `easytier-mygo-svc helper uninstall --purge`。
