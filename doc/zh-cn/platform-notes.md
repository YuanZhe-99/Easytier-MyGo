# 平台说明

| 平台 | 状态 |
|---|---|
| Linux（systemd） | 主平台。新 daemon、运行方式与助手已实现并验证（见下）；GUI 外壳在 0.2.0 中重建（已在视图测试和截图中验证，尚未在真实桌面上验证）。 |
| macOS | 已实现；CI 冒烟测试（用户态 daemon 与助手，`no_tun`）在 GitHub runner 上通过；用户态 daemon、GUI 启动的 daemon 子进程与 LaunchDaemon 助手（用 `sudo` 安装，`no_tun` 与 TUN）已在真机验证（见下）；未经真机验证：经 `osascript` 的管理员授权、签名自更新。 |
| Android（arm64，Beta） | 已构建（[android.md](android.md)）；已在模拟器上运行（两个引擎同时共用一个 VPN、MyGo DNS、重启和更新后由“始终开启的 VPN”启动、快捷设置磁贴、按需待机），并已在维护者真机上验证（冷启动渲染、双引擎连通、待机耗电）。 |
| Windows（x64、ARM64） | 已实现；CI 冒烟测试（用户态 daemon 与助手，`no_tun`）在 GitHub runner 上通过；用户态 daemon 与服务助手（经 UAC 安装，AF_UNIX 上按 SID 授权，`no_tun`）已在 ARM64 真机验证（见下）；未经真机验证：GUI、TUN（WinTun）、内核的作业对象、签名自更新。 |

## 2026-12-19 的 0.7.0 界面与接口验证

- Windows ARM64 和 Debian ARM64 均复现 `.local` 标题未排版、Tailscale 发行版测试标识、首次安装偏向旧版本和更新历史中的旧标识。修复后两端均通过两轮，Debian 启用竞态检测。模拟旧 daemon 的用例选中了可下载的最新稳定版，跳过预发布版和未提供下载的 Mac 构建。EasyTier 的 `tested=false` 明确保留。
- MyGo 离屏渲染中，**Mac mini**、**MacBook Pro** 和 **Razer Blade 14** 分组独立。四种语言的 Tailscale 页面均统一说明 LocalAPI v0 和参考实现。Android 关于页在浅色和深色主题下均显示内置引擎与接口参考。设备与账户均为模拟数据。
- 在仅启用回环的独立 Linux 网络命名空间内，`TestLiveCore`、`TestLiveLocalAPI` 和 `TestLiveTailscaleEngine` 使用 EasyTier 2.6.4 及未登录的 Tailscale 1.106.6 各通过两轮。用户态 daemon 和 CLI 在内核列表和更新记录中报告接口依据。两种发布列表命令也验证了模拟服务返回旧标识的情况。未使用生产身份。
- 直接查询一次性实例的 `/localapi/v0/`，未登录时 `status` 和 `prefs` 返回 HTTP 200，`dns-config` 返回 503。`Tailscale-Cap` 为 152，表示能力编号。接口路径仍使用 `v0`。
- 将桌面融合夹具与共用模式测试分开后，使用 NDK 30 完成 Android ARM64 相关包的 vet 及 daemon 测试程序编译。生成的 Android 测试程序包含设备分组和 LocalAPI 契约用例，未在设备上执行。

## 2026-12-19 隔离联调记录

本次验证使用基于 0.6.8 的未发布工作区。下方历史记录各自对应当时的构建和环境。需要显式开启的测试见[开发说明](development.md)。

首轮 macOS CI 的用户态守护进程和特权助手冒烟测试均通过，两个界面测试夹具失败。停止进程用例使用了 106 字节的
套接字路径，超过 103 字节上限，现改用短路径私有目录。标题栏用例按系统实际负责绘制按钮的一方验证两种边距布局。
零边距时 macOS 仍由 AppKit 提供窗口按钮，Windows 和 Linux 由应用绘制一个关闭按钮。
[后续 CI](https://github.com/YuanZhe-99/Easytier-MyGo/actions/runs/50558052378) 的八项作业全部通过，
包括 macOS 构建与测试、用户态守护进程和特权助手的独立冒烟步骤。这些检查均在临时工作机上执行，宿主原有服务保持不变。

| 范围 | 观察结果 | 验证边界 |
|---|---|---|
| WSL Debian ARM64 真实对端 | 用户态 daemon 无任何 Linux 能力，同时运行 `no_tun` 模式的 EasyTier 2.6.4 和用户态 Tailscale 1.106.6。两个网络命名空间通过 veth 互连，无默认路由。`TestLiveCore` 通过，`TestLiveLocalAPI` 在 `NeedsLogin` 和 `Running` 均通过。融合代理通过 HTTP CONNECT 取回两个对端各自的 HTTP 正文。 | 使用本地 Tailscale `testcontrol`、DERP、STUN 和一次性身份。未使用生产账户、系统 TUN 或公网出口。 |
| DNS 与断网 | EasyTier A/PTR、私有名称 NXDOMAIN、Tailscale A/AAAA 及 `mesh.test` MagicDNS 均符合预期。每次完成实验，受控上游只收到一次 `outside.example`。关闭对端链路后两路 HTTP 均不可达，EasyTier 撤回对端名称，Tailscale 仍能解析其对端。链路恢复后原进程恢复两路响应。 | 仅凭名称可解析无法确认连通性。DNS 经 daemon API 和受控上游核验。 |
| 恢复与模式切换 | 结束两个托管子进程后，名称撤回，替代进程恢复服务。崩溃恢复、融合 → 独立 → 融合和重连会话后，Tailscale 节点 ID 均未改变。每次切换后两个名称均恢复，独立模式关闭融合代理。重新接入会话时，手动停止的 EasyTier 保持停止，Tailscale 恢复。 | 隔离环境的 IPv4 路由表未变。仅覆盖同机用户态场景。 |
| 出口路由与 DNS 归属 | Linux 竞态检测下，`TestRouteRecovery` 的 19 个场景和 `TestPrivateNetlinkRecovery` 均通过两轮。内核保留不同 metric 的并存路由、已有的单条非托管 `/1` 和更换 TUN 后新增的路由。`TestLinuxDNSOwnership` 使用真实 dummy 网卡及 `resolvectl` 替身。 | 路由变更发生在独立路由表中。未更改系统 DNS，未承载实际出口流量。 |
| 普通用户 | Linux 对两种引擎的 TUN 和后台运行均返回 `needs-helper`，对 Android 专用操作返回 `forbidden`，对导出使用中的身份和删除运行中的版本返回 `busy`。Windows ARM64 追加两轮 `TestLiveOperator`，经 AF_UNIX 连接独立非提升助手。关闭助手及三项 Android 专用请求被拒绝，已停止的意愿不变，随后仍可正常管理。 | Windows 观察到已分配地址的 `connecting` 和 `stopped`。未测试 Windows 对端、提权服务或 WinTun。Windows ARM64 的 Go 工具链不支持竞态检测。 |
| 宿主上的 Android 行为验证 | `TestSettledLinkPolicy` 经真实控制套接字连接模拟端点，覆盖失联、仅 Wi-Fi 网络转移动数据后暂停、切回恢复、待机、手停及撤权。`TestStandbyDNSPrivacy` 与 `TestStandbyDNSTimeout` 用回环 DNS 服务器和模拟时钟检查本地 `SERVFAIL`、普通查询回退、唤醒及超时。 | 在 Android 之外运行，链路测试直接注入稳定后的事件。 |
| 既有 API 36 ARM64 模拟器记录 | VPN 仅覆盖系统设置，开机、覆盖安装和进程恢复后均有已连接的 VPN 及带断开操作的最简通知。默认网络经历 `100 → none → 121`，VPN 120、`tun0` 和前台服务一直存在。 | 仅证明服务状态。本次构建仍需验证真机 Wi-Fi 与移动数据切换、Android 数据恢复、默认应用范围及长期始终开启恢复。 |
| macOS | `TestDarwinResolverOwnership` 与 `TestDarwinRouteOwnership` 通过文件系统和路由命令夹具复现归属问题，修复后通过。 | 本次修复仍需在 macOS 原生环境中验证。 |

## Linux

- 开发机：Debian 13，X11 上的 XFCE，有 StatusNotifier 托盘宿主，有 pkexec。
- 托盘使用 `libayatana-appindicator3`（回退到 `libappindicator3`）；没有它时应用在无托盘状态下运行。
- MyGo 的登录项会写入 XDG 自启动条目。

已在开发机上验证（2026-10-16，EasyTier v2.6.4，隔离端口）：

| 检查 | 结果 |
|---|---|
| 用户态 daemon，两个 `no_tun` 网络 | 会话连接时启动、会话结束时停止；意图保留 |
| Lifeline | 管道 EOF 时停止内核与 daemon |
| 崩溃恢复 | `kill -9` 内核后由有限恢复重启 |
| 应用回滚 | 内核退出的 revision 会回到之前运行的 revision |
| 安装助手（pkexec） | 二进制、组、operator、单元；socket 活动，服务按需启动 |
| 助手运行 TUN | 两个 TUN 网络（`etm0`、`etm1`）以 root 运行、互连、可 ping |
| 随界面 | 会话结束时停止内核并移除设备；空闲 60 s 退出；socket 重新激活 |
| 后台方式 | 服务设为开机启动；无会话时网络运行；关闭后回到随界面（未测试重启） |
| 内核管理（用户态 daemon） | 下载 v2.7.0（校验 SHA-256），把运行中的网络切换过去再切回，删除 |
| 内核管理（助手） | 助手自行下载 v2.7.0；TUN 网络在其上运行并切回内置内核 |
| GUI（真实桌面，XFCE） | 实时数据、图表、节点、托盘已注册；kill -9 或 SIGTERM 结束 GUI 时其 daemon 与内核随之停止 |
| CPU，两个 `no_tun` 网络，120 s | 仪表盘可见：GUI 3.5 %、daemon 1.3 %、内核 0.9 %（合计单核 5.7 %）。隐藏到托盘：GUI 0.4 %、daemon 0.4 %、内核 0.6 %（1.4 %）。GUI 常驻内存 140–160 MB，daemon 18 MB |
| GUI 运行方式切换 | 免授权 → 随界面无需弹窗；网络复制到助手并连接；退出 GUI 后网络停止 |
| GUI 后台服务 | 免授权 → 后台：网络迁移到助手，服务设为开机启动；退出 GUI 后网络继续运行；后台 → 免授权：助手中的网络停止、取消开机启动，并在用户态 daemon 中连接；切换过程中没有端口冲突 |
| 登录时打开 | 开关会写入 `~/.config/autostart/EasyTier-MyGo.desktop`；登录启动时隐藏在托盘中并连接网络 |
| 安装包 | 用 `install.sh` 把 tar.gz 安装到测试用的 home 后，可用内置内核运行网络；`.deb` 只依赖 GTK 3 与托盘库 |
| 冒烟脚本 | `scripts/smoke.sh user` 与 `helper` 在本机通过 |
| 助手自更新 | 签名的构建包无需弹窗即被接受（替换二进制并重启助手）；未签名或被篡改的构建包被拒绝；`release.yml` 用 GitHub secret 签名的构建包同样被接受 |
| GUI 助手按钮 | 经真实 polkit 对话框（pkexec）卸载与安装，operator 被记录 |
| EasyTier 2.7.0 与 mini（WSL Debian 13 aarch64，2026-10-28） | 实测适配器测试在 v2.7.0 内核和 mini（由 v2.7.0 CLI 查询）上通过；用户 daemon 从 GitHub 下载 mini v2.7.0 及其 CLI（SHA-256 已校验），生成不含 QUIC 监听地址与 MagicDNS 的 “Default Network (mini)”（原网络不变），与 v2.7.0 上的完整网络一起运行——两者都已连接并经 TCP 互连——并拒绝第二个 mini 网络 |
| MyGo DNS（Intel NUC，Debian 13 x86_64，systemd 257 与 systemd-resolved，旁边运行 Tailscale 1.104.7，2026-11-30） | 开发版助手运行真实 TUN 网络（EasyTier v2.7.1，九个节点，`accept_dns = true`）：`etmdns` 获得 `169.254.53.53` 与 `~mygo.internal ~et.net` 以及该网络的 32 个反向区域；`getent` 把 `<host>.default-network.mygo.internal` 与 `<host>.et.net` 解析为虚拟地址，`ping` 能按名称连通节点，`resolvectl query` 虚拟地址返回其 MyGo 名称，`www.et.net`、`example.com` 与 Tailscale 的 MagicDNS 名称照常解析；内核以 `accept_dns = false` 运行，文档仍为 `true`；`kill -9` 助手后 `etmdns` 被移除（`ExecStopPost`），重启的助手重新设置路由；断开网络后它被移除，`et.net` 名称回到公网 DNS；接管全部 DNS 设置 `~.` 和默认路由，其他名称照常解析；修改标签后名称随之改变；关闭 MyGo DNS 会移除路由并让内核以自带 MagicDNS 重启，再开启时以关闭状态重启。测试后已重新安装 0.3.4 助手 |
| Tailscale 网络（WSL Debian 13 aarch64，2026-12-02） | 用户 daemon 安装 tailscaled 1.104.7（签名与 SHA-256 已校验），同时运行两个用户态网络，各有自己的状态、socket 和端口；首选项已强制执行，并用 Tailscale 的 CLI 读回；带新主机名和路由的 revision 已应用；`kill -9` → 被重启；身份损坏且无备份时阻止启动，有备份时恢复。经登录 URL 登录到维护者的 tailnet：报告了账户、对端和身份备份；改名后节点不变；强制登录和登出正常（[tailscale-upstream.md](tailscale-upstream.md)）。重新构建并在同一身份上重启后无需重新登录；出口节点列表把 tailnet 的三个出口节点列为仅代理，选择其中一个被拒绝，清除选择后写入空的 `exit.json`；经出口节点的路由（TUN，助手）尚未运行。界面中的 Tailscale 视图仅由界面测试渲染，尚未对这个 daemon 运行。无人值守内核更新（2026-12-02，临时用户 daemon）：Tailscale 选稳定渠道时，1.104.7 上一个未登录的用户态网络自行迁到 1.106.3（下载、校验、重启并确认）；EasyTier 选预发布渠道时安装并选中 v2.7.1，标为未测试。真实回退（2026-12-02，在临时 daemon 上结束新版本的进程）：Tailscale 回到 1.104.7，身份从升级前的备份恢复，1.106.3 被删除；EasyTier 回到附带的内核；每个失败的版本都被记录且不再尝试，两个网络都立即重新运行（此处修复：此前它们一直处于失败状态，直到恢复重启）。同时使用两个 tailnet（M2.10，2026-12-02）：`mygo-test` 与 `mygo-test-b` 登录两个不同的 tailnet，旁边有两个经接口地址互连的 EasyTier `no_tun` 网络，全部已连接；每个 tailscaled 有自己的状态、socket 和端口；每个 tailnet 的名称在 `mygo.internal` 与 `ts.net` 下都能应答，另一个 tailnet 的名称被拒绝；对两个 tailscaled 执行 `kill -9`（约 20 秒后恢复）和重启 daemon 后，两个账户都无需重新登录；`ip route` 不变。未运行：助手中的 TUN 模式、真实的断网 |
| 助手中的 Tailscale 与 EasyTier TUN（WSL Debian 13 aarch64，2026-12-03） | 以 root 安装开发版助手（operator uid 1000，跟随 GUI 并连接会话）。它自行下载并校验 Tailscale 1.106.3。`mygo-test-b` 像切换运行方式那样从用户 daemon 迁入助手：停止、交出身份（助手的迁入备份与用户 daemon 的文件逐字节相同）、删除源端的副本；它以 TUN 模式运行（`tsmygo0` 带节点地址，Tailscale 自己的 52 号路由表与规则，main 表不变），仍是同一个已登录节点，`tailscale ping` 经它到达 Windows 上的 `mygo-win-b`。`mygo-test` 也迁入；在另一个网络占用 TUN 时把它切换到 TUN 会被拒绝并给出明确的提示，它继续以之前的修订运行。由 `mygo-test` 占用 TUN 时，经 tailnet A 的一个出口节点路由会改变公网地址，`example.com` 经出口节点的 DNS-over-HTTPS 代理解析，清除后恢复直连。一个 EasyTier TUN 网络（`tun0`，未设 `dev_name`）加入用户 daemon 的 `no_tun` 网络对并能 ping 通；助手的无人值守 EasyTier 更新在它上面安装、选中并确认 v2.7.1，切回并删除也正常。两个节点都迁回用户 daemon，保持登录；`helper uninstall --purge` 没有留下文件、单元、组、设备、规则或路由。未运行：系统 DNS 路由（WSL 没有 systemd-resolved）、`tailnet_upstream`（两个测试 tailnet 都没有全局 DNS 服务器）、助手中 Tailscale 的无人值守更新、EasyTier 出口节点 |
| 路由重叠（WSL Debian 13 aarch64，2026-12-03） | 以 root 身份在独立目录中运行的临时 daemon（未安装任何东西），用虚拟网卡 `192.168.77.1/24` 代表本地网络。两个 EasyTier TUN 网络分别为 `192.168.77.10/24` 和 `192.168.77.130/25`，第三个 TUN 网络的 `no_tun` 节点共享 `192.168.77.0/24`：`easytier-mygo-ctl list` 报告了全部九处重叠（各自与本地网络以及与另外两个网络），不包括 `no_tun` 网络，也没有把网络自己的网卡当作本地网络；停止其中一个网络后，它的重叠随之消失。已拆除，无残留。未运行：开启 `accept_routes` 的 Tailscale TUN 网络、Windows、macOS |
| 助手 `--purge` 卸载（WSL Debian 13 aarch64，2026-12-03） | 以 root 安装的开发版助手，其中的 Tailscale 网络启动过，随后换上一个编造的身份（节点从未登录，因此不存在 tailnet 设备）。输入来自 `/dev/null` 且不带 `--yes` 时：列出该网络，提示“Run again with --yes”，没有删除任何东西；在终端中回答 `no` 时没有删除任何东西；回答 `yes` 时删除了单元、程序、状态和用户组。从未登录的节点（状态为 `{}`）无需回答。本次运行中修复：`/dev/null` 被当作终端（清除时会询问而不是拒绝），以及会留下空的 `/run/easytier-mygo`。未运行：Windows、macOS、已登录的节点 |
| 保留的“在本机构建”工具（WSL Debian 13 aarch64，2026-12-03） | 开启“保留构建工具”的临时用户 daemon：在本机构建 1.106.2 用时 110 秒，并保留了 Go 1.27.4 工具链、模块和构建缓存（约 2 GB）；开启“在这台 Mac 上构建新版本”和自动安装后，daemon 立即检查，并用保留的工具在约 11 秒内构建了 1.106.3（`tailscale version` 为 1.106.3，带 Tailscale 的提交号和 `-mygo`）。关闭该选项后工具被删除。daemon 目录之外没有写入任何东西（对比了前后的主目录和 `/tmp`）。Linux 与 macOS 的构建方式相同；尚未在 Mac 上运行 |
| 同一台电脑（WSL Debian 13 aarch64，2026-12-03） | 两个以助手身份运行的 daemon，在非特权网络命名空间中运行（`unshare -rn`，未安装任何东西），通过虚拟局域网相连，共享两个 EasyTier TUN 网络（[same-computer.md](same-computer.md)）。双方在 14 秒内在两个网络上都识别出对方，并以两条路径列出一次；询问方把对方的两个地址都路由到 `mygobal0`（路由表 5280）。向对方电脑上的服务发起 20 个连接，两个地址各一半，经由两个网络到达（每个地址 7 个和 3 个）；`ping` 有应答；节点列表把该节点标为同一台电脑。对方电脑停止一个网络后，该路径在 12 秒内变为无响应，发往其地址的新连接（10 个中 10 个）经由另一个网络到达；重新启动后 16 秒路径恢复，新连接再次使用两个网络；每次变化都是一个 `path-changed` 事件。对方电脑发起的连接的回复没有被截获。停止后没有遗留规则、路由或网卡。未运行：以 tailnet 作为第二个网络、Windows、崩溃的助手的遗留物 |
| 证书（WSL Debian 13 aarch64，2026-11-27） | `internal/certmanager` 测试（CA、SAN、续期判断、原子写入、TLS 握手、超时结束进程组的 Hook）与 daemon 测试（任务跟随运行中网络的名称；助手拒绝 Hook 和输出目录）通过；未运行安装到信任库（需要 root） |

## macOS 与 Windows

此前在 Windows ARM64 下，`TestLiveOperator` 使用非提升客户端、独立非提升助手进程和 2.6.4 内核及 CLI 连续五轮通过。操作员能新建、改名和删除网络，接入与离开会话，切换跟随界面和后台运行，手动断开后重新连接。每次启动都核对内核返回的虚拟地址。实验网络未使用其他节点或 TUN，未覆盖以 LocalSystem 安装的服务和节点间连通性。复测时将 `MYGO_TEST_CORE_DIR` 指向配套内核与 CLI 目录。

- **macOS：** 助手是 LaunchDaemon `com.yuanzhe.easytiermygo.helper`（`/Library/LaunchDaemons`，二进制在 `/Library/Application Support/EasyTier MyGo/bin`），始终加载（`RunAtLoad`/`KeepAlive`）：launchd 的 socket 激活需要 C API，因此“随界面”由 daemon 保证（除非开启后台方式，否则只有会话连接时才运行网络）。Socket 为 `/var/run/easytier-mygo/ctl.sock`；用 `LOCAL_PEERCRED` 识别调用者。由于 `osascript` 不带 `SUDO_UID`，operator 通过 `--operator` 传入。
- **Windows：** 助手是自动启动的服务 `EasyTierMyGoHelper`（二进制在 `%ProgramFiles%\EasyTier MyGo\helper`，状态在 `%ProgramData%\EasyTier MyGo\state`，用 `icacls` 限制权限，服务日志在 `state\helper.log`），失败时重启。管理员提权直接调用绑定到 GUI 窗口的 Win32 `ShellExecuteExW`（`runas`）而非 PowerShell，且安装会等待助手 socket 响应。本地 API 为 AF_UNIX socket；通过 `SIO_AF_UNIX_GETPEERPID` 与其令牌（用户 SID、Administrators 成员身份）识别调用者。用户态 daemon 监视 GUI 进程（`--parent-pid`），因为管道无法传给子进程，切换运行方式时通过 `RequestShutdown` 停止；内核运行在关闭即终止的作业对象中。自更新会先把运行中的可执行文件改名移开，然后退出，由服务管理器重启。
- **融合模式（免授权，Windows 11 ARM64，2026-12-08）：** 在隔离的 `easytier-mygo-svc` 用户态 daemon 中开启融合模式（`127.0.0.1:29808`），对接四个共享完全相同子网 `10.126.126.0/24` 的真实 `easytier-core.exe` v2.6.4 远端节点（`Alpha` 含 `10.126.126.2` 与 `10.126.126.5`；`Beta` 含 `10.126.126.3` 与碰撞的 `10.126.126.5`）完成实测：SOCKS5 访问 `10.126.126.2:29201` 到达 `Alpha`（返回 `ALPHA-2`，同时证实 `easytier-core --no-tun --use-smoltcp` 原生将入站虚拟 TCP 转发到 `127.0.0.1:<port>`）；同一端口 HTTP CONNECT 访问 `10.126.126.3:29203` 到达 `Beta`（返回 `BETA-3`），共享 `10.126.126.0/24` 子网零误报冲突；优先级 `[Alpha, Beta]` 时碰撞 IP `10.126.126.5` 走 Alpha（`+74624 B` 对 `0 B`），翻转为 `[Beta, Alpha]` 后立即切至 Beta（`0 B` 对 `+74624 B`），且通过 `alpha-collide.alpha.mygo.internal` 的 DNS 网络提示仍可直达被覆盖的 Alpha（`+74712 B` 对 `0 B`）；保存的 TOML 原文档保持 `no_tun = false` 未被改动；实测 `coreadapter` 测试也针对 `127.0.0.1:29501` 通过。`netmux` 无锁 `RouteTable` 分发基准测试测得 `50.56 ns/op, 0 B/op, 0 allocs/op`。桌面特权融合 TUN（`etmygo0` / `utun` / `EasyTier MyGo`）与 macOS 融合出口路由已完成单元测试及 linux/darwin/windows/android 交叉编译，尚未在真机 Mac、Linux、Windows 特权助手或 Android 真机上提权实测。
- **Tailscale 网络：** 已在 Windows 11 arm64 上验证（2026-12-02，用户 daemon，旁边有一个正在运行的 Tailscale 服务，未被触动）：无需管理员权限解包 1.104.7 的 MSI，用户态网络的 tailscaled 以 dev 模式运行在自己的管道上，首选项已强制执行（只有开启无人值守模式才会保留，[tailscale-upstream.md](tailscale-upstream.md)），被结束的 tailscaled 会被重启。同时使用两个 tailnet（M2.10，2026-12-03，1.106.3）：`mygo-win-a` 与 `mygo-win-b` 通过浏览器登录两个不同的 tailnet，旁边有两个经接口地址互连的 EasyTier `no_tun` 网络，全部已连接；每个 tailscaled 有自己的管道和状态；各 tailnet 的名称互不混用；结束两个 tailscaled（约 20 秒后恢复）并重启 daemon 后，两个账户都无需重新登录；IPv4 路由表不变。WSL 容器中的 Headscale 0.29.8（`wslc`，2026-12-03，发布在 Windows 回环地址上）：两个用户态网络登录成功，一个用 auth key（由此发现并修复了只给 key 时新节点永远不会登录的问题），一个经登录 URL；两者都已连接并能看到对方，账户显示控制服务器，Let's Encrypt 证书任务被拒绝。界面（在维护者已安装的应用旁运行的开发版本，连接测试 daemon）新建了第三个网络，在其设置中填写控制服务器，经浏览器登录，“登出”后又用 auth key 登录；由此发现并修复了登录对话框标题为空、已登录提示缺少账户，以及对不会过期的密钥给出关闭过期的建议。未运行：助手中的 TUN 模式（这台电脑运行着维护者自己的 0.3.7 助手和带网络设备的 Tailscale 应用，测试版会替换前者，后者会拒绝第二个 TUN）。macOS 还没有 tailscaled（PLAN.md D1）。
- **窗口外框与导航（2026-12-10，仅视图测试）：** 在 Windows 11 ARM64 上，视图测试按 macOS 26 和 27 为隐藏内缩标题栏窗口报告的标题栏（`Height` 67、`Left` 80、`Bottom` 33）渲染窗口：侧边栏顶部一行、图标栏、顶部选项卡栏和小窗标题栏都位于红绿灯按钮的中心线上，上方没有空白，图标栏从红绿灯按钮下方开始，全屏时不为它们留位置；已检查每种布局在浅色和深色下的截图。同一批测试覆盖了拖动窗口的区域、双击、拖动网络调整顺序并保存，以及在侧边栏和顶部选项卡之间切换。未在 Mac 上实测：AppKit 实际绘制红绿灯按钮的位置，以及真实窗口报告的 `Bottom`，尚未确认。也未在 Windows 或 Linux 上以原生窗口打开：维护者已安装的应用持有单实例锁，开发版界面无法同时启动；Linux 自绘的窗口按钮尚未在真实桌面上验证。
- **“接管全部 DNS”的检查（issue #6，Windows 11 ARM64，2026-12-10，签名的本地构建覆盖安装在 0.6.0 上）：** 助手从签名的组件包自行更新，其中运行着一个 EasyTier 网络和一个 Tailscale 网络。使用本机自己的服务器时，开启“接管全部 DNS”会添加 `.` NRPT 规则，公共名称经 DNS 客户端仍在 11–154 毫秒内解析（开启前为 1–59 毫秒）。把应答其他名称的服务器设为 TEST-NET 地址后，接管被暂停（`dns status`：“paused: the servers for other names do not answer”）：`.` 规则被移除，公共名称在 2–62 毫秒内解析，网络自己的名称仍通过 MyGo DNS 解析，“设置 › DNS”显示了暂停行；直接询问解析器时，它在 2 秒后回答 SERVFAIL——修复之前，电脑上的每个名称都会得到这个结果。把服务器改回后，`.` 规则重新添加。此前在无管理员权限下，适配器的 `Probe`（`DnsQuery`）到达了助手的解析器（每个探测名称都出现在其最近查询中），对于规则未指向的测试解析器，检查暂停为 `unreachable`。未运行：链路本地 IPv6 DNS 服务器（这台电脑没有；由 `TestDNSServerAddr` 覆盖），以及报告者另有 VPN 占用 DNS 的环境。
- **有序自定义 DNS、安全 DNS、独立出口路由与查询策略（Windows 11 ARM64，2026-12-10，签名的本地构建，特权助手融合 TUN 模式）：** 在同时连接一个 EasyTier 网络和一个 Tailscale 网络且全局出口保持 `none` 的真实环境下实测通过：`selectWindowsUpstreams` 按 metric 优先选择物理默认网关网卡（`Ethernet 2` metric 25，其次 `Wi-Fi` metric 45）并排除 `EasyTier MyGo` 与虚拟/WSL 的 `fec0:...` 服务器；`dns all off`/`on` 干净移除并恢复 NRPT `.` 规则；普通 UDP/TCP、域名型 DoT（`tls://one.one.one.one`、`tls://dns.google`、`tls://dns.quad9.net`）与复用 HTTP/2 的 DoH（`https://cloudflare-dns.com/dns-query`、`https://dns.google/dns-query`、`https://dns.quad9.net/dns-query`）经无环自举正常应答且零 `PauseNoAnswer`；独立 DNS 出口在全局出口保持 `none` 的情况下成功经 Tailscale 出口节点与 EasyTier 出口节点（UDP 自动升级为 RFC 1035 TCP，`o-o.myaddr.l.google.com TXT` 实证经出口节点的公网子网而非本机本地子网发出）承载 UDP、DoT 与复用 HTTP/2 的 DoH；不可用出口自动直连兜底（`no-global-exit`、`network-missing`）；同网双出口冲突与 EasyTier IPv6 字面量 DNS 均被拒绝；四种策略（`fallback`、`strict`、`parallel`、`fastest`）均符合预期（`fastest` 惩罚不可达主服务器后从 ~325 ms 降至 27–51 ms）；并通过实机截图复验了“设置 › DNS”及“添加 DNS 服务器”对话框。未在 Linux、macOS 或 Android 真机上实测（已完成交叉编译与单元测试）。

在真机验证之前，这些只是可编译并通过 vet 的设计，而不是结果。
目前已在 Windows 11 ARM64（Go 1.27.2 / 1.27.3，无 C 编译器）上验证：本地检查全部通过；`scripts/smoke.sh user` 通过用户态 daemon 在附带的内核（v2.6.4，以及 2026-11-21 在 v2.7.1 上含两个互连的 `no_tun` 内核与 live adapter 测试）上运行 `no_tun` 网络，并通过 API 关闭。通过 UAC 安装和移除的特权助手，在会话连接时（`ctl watch`）为非管理员 operator 运行同一网络；卸载会移除服务、二进制、状态以及 `%ProgramFiles%` 与 `%ProgramData%` 下的 `EasyTier MyGo` 文件夹。

已在 macOS 27.0.1、Apple M1 上验证（2026-10-16，Homebrew 安装的 Go 1.27.2，EasyTier v2.6.4）：

| 检查 | 结果 |
|---|---|
| 本地检查 | 通过，包括 `CGO_ENABLED=0` |
| 冒烟脚本 | `scripts/smoke.sh user` 通过 |
| 用户态 daemon，两个 `no_tun` 网络 | 经网卡地址互为对等节点并连接；live adapter 测试在两个内核上通过 |
| 崩溃恢复 | `kill -9` 内核 → 由有界恢复重启，回到健康 |
| 生命线 | 管道 EOF 停止内核与 daemon；socket 被移除 |
| 软件包 | `scripts/build.sh` 构建出 `.app` 与 `.dmg` |
| GUI 的 daemon 子进程 | 无特权方式下，`.app` 从其资源目录启动 daemon（socket 权限 0600，位于临时目录下）；`kill -9` GUI 会停止 daemon 及其内核 |
| 助手安装（`sudo … --operator`） | LaunchDaemon 已加载，二进制归 root 所有，operator 以非 root 用户获得写权限 |
| 助手，随界面 | 已连接的网络在没有会话时保持停止，有会话时以 root 运行；会话全部结束后所有内核停止 |
| 助手与 TUN | 两个 TUN 网络获得带地址的 `utun` 设备并互为对等节点；停止后设备消失 |
| 助手卸载 `--purge` | 移除 LaunchDaemon、二进制、状态、`EasyTier MyGo` 文件夹与 socket 目录 |
| Daemon 测试 | `internal/daemon` 测试也在 macOS 上运行（以前仅限 Linux） |
| 重新安装助手，0.1.5 → 0.1.6（2026-10-17） | 0.1.5 的重新安装使助手已安装但未加载：把应用更新到 0.1.6 并经一次管理员批准后，0.1.6 的安装重新加载了它（launchd `state = running`，版本 0.1.6，`ctl.sock` 恢复），网络重新连上 |
| 按代码签名自更新助手（2026-10-17） | 用 ad hoc 签名副本的单元测试：满足已安装副本指定要求的二进制被安装；其他签名或更旧的版本被拒绝，已安装文件保持不变，不留下暂存副本 |
| 代码签名（2026-10-17） | 设置 `MYGO_SIGN` 构建：应用、其可执行文件与 `.dmg` 都带 `TeamIdentifier=982C6JDNCS` 和 hardened runtime，并通过严格校验；签名后的 daemon 能运行签名后的内核（`no_tun` 网络启动）；重新构建后指定要求保持不变 |
| 同一台电脑（macOS 27.2.1 arm64，2026-12-06） | `TestDarwinLiveBalancer`（经 `utun7`、`utun8` 模拟对端节点，分摊网卡在 `utun9`）：20 个出站 TCP 连接在 `n1`/`n2` 上分摊为 `7` / `13`；入站 TCP 回包经 `SOCK_RAW` + `IP_HDRINCL` + `IP_BOUND_IF` 保持对端地址 `10.199.1.1`；出站 ICMP `ping` 正常应答；故障切换向 `n1`/`n2` 发出 `0`/`10`；关闭后 `netstat` 中无残留路由 |

macOS 上未验证：GUI 安装按钮触发的 `osascript` 授权、助手自更新、登录时在托盘中启动（0.2.3 修复）、应用自动更新、通过本应用运行 EasyTier mini、GUI 外观（未截图），以及三种 macOS 来源（MyGo 构建、在本机构建、Homebrew；[tailscale-upstream.md](tailscale-upstream.md)）的 Tailscale 内核。

## Android

应用（[android.md](android.md)）于 2026-12-04 在 Android 16 模拟器（Play 商店镜像，arm64，Windows 11 arm64 上的 WHPX）上运行，安装的是 `mygo build` 的产物（发布版 APK 51.1 MB；bundle 21.6 MB）；尚未在真机上运行。以应用自己的用户通过本地 API 操作，也通过应用的开关、快捷设置和 Android 的设置操作：

- **经 VPN 的 EasyTier。** 一个网络加入了主机上的测试节点：20 个 ping 全部收到回复，1.4 ms。该节点的 MyGo DNS 名称经 Android 自己的解析器在 `100.100.100.53` 解析成功，互联网名称也被转发。
- **两个引擎同时运行。** 一个 Tailscale 网络使用测试节点已有的身份（从可行性测试应用移入；无需重新登录），进入 Running，有 10 个节点。同时向 tailnet 中一台服务器 ping 20 次（28.9 ms）和向 EasyTier 节点 ping 20 次（1.4 ms），全部收到回复；一个 tailnet 名称经 MyGo DNS 解析成功。
- **始终开启的 VPN。** 重启后以及应用更新后，Android 在没有窗口的情况下启动了应用，两个网络都恢复了。
- **磁贴和通知。** 从磁贴断开后两个网络都停止；在始终开启的 VPN 下，接口保留，只剩 MyGo DNS 的地址。再点按磁贴，两个网络都恢复。快捷设置打开时磁贴会随之更新；通知列出各网络。
- **应用的开关**把一个网络的地址从 VPN 中移除，另一个网络继续运行，再打开时地址被加回。连接第二个 EasyTier 网络会断开第一个。
- **点按每个界面**（调试 APK，从截图读取屏幕）：添加网络 › 加入（用键盘输入）创建的网络连上了主机上的测试节点（其“设备”页：直连，0.7 ms）；导入 › 导入文件经 Android 的文件选择器读取了一个 `.toml` 并创建了网络；槽位的“更换”选择了另一个已保存的网络；编辑配置（表单和 TOML）、网络的出口节点、设置 › DNS、出口节点、受信任的 Wi-Fi、使用 VPN 的应用、外观、导航、语言（界面切换为简体中文）和关于都能打开；返回键逐一关闭它们；登录 Tailscale 显示了登录链接并在 Chrome 中打开（login.tailscale.com）。
- **运行中修复的问题：** 没有窗口时启动的 VPN（daemon、磁贴、始终开启）在应用重新准备之前会被拒绝；没有网络带 IPv6 路由时 IPv6 被阻断；在同一进程中重启的 Tailscale 网络仍读取已停止的节点；始终开启下的“断开”会立刻恢复；打开着的磁贴保持旧状态。手机界面上：添加网络的各行、登录以及大多数设置行点按后没有反应；面板把打开状态存在一帧内的 bool 中，因此从不显示，窗口也不停重绘（即卡死）；登录去找 tailscaled 的 socket，而运行在应用内的节点没有这个 socket。
- **在维护者的手机上**（发布版 APK，2026-12-04）：新建的 Tailscale 网络始终不显示登录；它以 `route ip+net: netlinkrib: permission denied` 失败（手机不允许应用使用 netlink，模拟器允许），随后应用闪退。已修复：引擎不经 netlink 列出网卡；启动失败时不再把节点的数据包套接字关闭两次（第二次关闭会关掉届时占用该编号的文件，很可能就是闪退的原因）。已在模拟器上用引擎的测试验证（netlink 被 seccomp 过滤器禁止）；尚未在手机上验证。
- **省电与按需待机**（模拟器调试 APK，2026-12-05）：
  - **空载后台零唤醒：** 无活动网络在后台时，10 秒各线程总 CPU 从 45 ticks 降至 0 ticks（隐藏后停止窗口重绘与 daemon 会话推送，且停止/待机 worker 不再排定时器）。
  - **按需待机：** 息屏 30 秒后空闲的 `m52ts` 自动进入 `standby`（`phone: putting idle network ... into standby`）。`m52` 与 `m52ts` 同时处于 `standby` 时（`tun0` 保留地址、排序路由与 MyGo DNS 后缀），10 秒后台总 CPU 为 0 ticks，且进入待机触发 0 次 VPN 接口重建。
  - **回落 DNS 与定向唤醒：** 两网同时处于 `standby` 时，`example.com` 经底层 DNS 转发在 43 ms 内解析且两网保持 `standby`；查询 `scratch-host.m52.mygo.internal` 仅唤醒 `m52` 并在 225 ms 内返回 `10.144.9.10`；`ping -I tun0 10.144.9.10` 仅唤醒 `m52` 且 0 % 丢包（首个排队 ICMP 211 ms 收到应答，后续 1.26–1.57 ms）；`ping -I tun0 100.64.0.1` 仅唤醒 `m52ts`（10 个节点）而 `m52` 保持 `standby`，全程 0 次 `tun0` 重建。
  - **手机界面截图：** 已截图并检查主界面待机卡片、设置 › 省电、受信任的 Wi-Fi（始终开启提示与后台定位警告卡片）、DNS 及出口节点（“这台手机”文案）。
- **双引擎并发连通、EasyTier 默认不转发开关与真机验证**（模拟器调试 APK + 宿主机 `easytier-core` `100.126.9.20/24` 及真机签名 APK `0.4.2`，2026-12-05 / 2026-12-06）：
  - **双引擎同在单个 VPN 下并发：** 在 `tun0` 上使用主机前缀（IPv4 `/32`、IPv6 `/128`）消除了 `table main` 中的 `/10` 路由污染；按网络源地址 NAT（`100.70.119.75 -> 100.126.9.20`）修复了 Android 默认选源问题，在 Tailscale `m52ts` 保持在线的同时，向 EasyTier 节点 `100.126.9.10` 的默认和指定源地址 ping 均 0 % 丢包；`100.100.100.53` 上的并发 MyGo DNS 可同时解析 EasyTier（`etpeer126.et.net.`、`etpeer126.scratchdual.mygo.internal.`）与 Tailscale 域名。
  - **默认不转发与按流统计待机：** 宿主机 `easytier-cli route` 确认 Android 默认生效 `avoid_relay_data = true`，并通过网络页醒目的转发开关切换（经 `libeasytier_ffi` `parse_config` 校验保存并应用，不再报错 `exec: no command`）；过滤未请求的入站探测包与控制包后，`m52ts` 与 `scratchdual` 在息屏约 38 秒后进入待机，并在 ping 时唤醒恢复（5/5 应答，0 % 丢包）。
  - **维护者真机（Beta）：** 签名版 `0.4.2` APK 已在真机确认冷启动正常显示、双引擎连通及待机耗电符合预期，可作为 v0.5.0 Beta 发布。
- **EasyTier v2.7.1 FFI 与 VPN 状态通知开关/清除恢复**（Android 16 模拟器，`0.6.6` APK，2026-12-14）：
  - 从 EasyTier `v2.7.1` 编译 `libeasytier_ffi.so`（strip 后 17.4 MB，16 KB 页对齐）；“设置 › 关于”显示 `EasyTier MyGo 0.6.6` / `Bundled EasyTier v2.7.1`；新建 `Test271` 约 0.5 秒完成启动、获取 DHCP IP `10.126.126.99` 并建立 `tun0`（`100.100.100.2/32`，DNS `100.100.100.53`）。
  - 在 Android 16 上划掉常驻状态通知触发 `ACTION_RESTORE_NOTIFICATION` 并自动恢复新通知（`0x08896c5c` → `0x08a8df6e`）；点击“全部清除”后 VPN 状态通知保持/恢复；关闭“设置 › 应用 › VPN 状态通知”写入 `"hide_status_notification": true` 并立即移除通知同时保持 `tun0` 在线，重新开启后立即恢复通知（`0x0dd82043`）。
  - 始终开启 VPN + 受信任 Wi-Fi 休眠保壳策略（`Policy.DecideFor`、`Slept`、`DormantVPN`）已通过单元测试；真实 Wi-Fi AP SSID 切换因模拟器无真实 SSID 尚未在真机运行。
- **尚未运行：** 被其他 VPN 撤销；真实 AP 上的受信任的 Wi-Fi 与仅限 Wi-Fi（即使授予 `ACCESS_BACKGROUND_LOCATION`，模拟器的合成 Wi-Fi 仍不带 `WifiInfo` SSID 且无移动数据；策略与 `TrustedStayOff` 规则已有单元测试）；完成浏览器登录（登录页面已打开；登录需要维护者的账号）。

在应用之前，先用一个调试测试 APK 检查了可行性（两个引擎都在一个 Go 库中，VPN 服务用 Java 编写，不经 Gradle 构建）：

- **两个引擎共用一个 VPN。** EasyTier 经 `libeasytier_ffi`（[easytier-upstream.md](easytier-upstream.md)）运行，Tailscale 经 tsnet（[tailscale-upstream.md](tailscale-upstream.md)）运行，各自使用一个 socketpair。分发器持有 VPN 的 fd，按目标地址分发每个数据包。两个网络各 20 个 ping 全部收到回复，单独与同时都是如此：EasyTier 到主机上的节点 1.1 ms，Tailscale 到 tailnet 中的服务器 40–49 ms。
- **源地址。** VPN 网卡同时带有两个网络的地址。每个地址都按其网络的前缀长度添加（Tailscale 为 `/10` 与 `/48`，EasyTier 用自己的前缀），这样内核会为每个网络的路由选对源地址。若用 `/32`，内核会用最先添加的地址，Tailscale 会丢弃这些数据包。
- **重建。** 引擎的地址变化时重建 VPN：先建立新的，再关闭旧 fd。`establish()` 返回的 fd 是非阻塞的。要经 Go 的 poller（`os.NewFile`）读取；否则阻塞中的读取会在旧 fd 关闭后仍让旧网卡存活。
- **始终开启的 VPN。** 重启后，Android 在 `LOCKED_BOOT_COMPLETED` 之后 1.5 秒启动了服务（模拟器没有锁屏），无需任何操作；两个引擎和 VPN 都已启动。
- **前台服务。** 类型 `systemExempted` 加 `FOREGROUND_SERVICE_SYSTEM_EXEMPTED`：应用自己启动 VPN 时和“始终开启的 VPN”启动时都被接受。
- **底层网络。** 应用把自己排除在自己的 VPN 之外（`addDisallowedApplication`），因此引擎的套接字无需 `protect()` 即走底层网络。
- **空闲一小时**（息屏、未充电、两个引擎都已连接；模拟器不会进入真正的 Doze）：一小时内 CPU 时间 14.6 秒（单核的 0.4%），应用没有持有唤醒锁或闹钟，网络上 1.6 MB、约 13,000 个数据包（引擎的保活）。
- **大小。** 调试 APK 为 16.8 MB；原生库解压后 41 MB（`libeasytier_ffi.so` 21.5 MB，含 tsnet 的 Go 库 19.5 MB）。

模拟器的怪癖，而非 Android 本身的行为：

- **任何 VPN 都收不到流量。** 模拟器把默认路由放在内核的 `local` 表中，该表在 Android 的按网络规则之前查询。测试时在该表中把各网络的地址段指向 VPN 网卡，并使用 Android 自己的 VPN 路由表所选的源地址。
- **系统重启。** 覆盖系统 UID 的 VPN 会在一秒内使框架重启（显示服务最先退出）。测试时把 VPN 限定为 `com.android.shell`（`addAllowedApplication`；在应用中为 `phone.json` 里的 `inside`）。
- **adb 在 VPN 之外。** `adb shell` 以 root 运行，因此不在限定为 shell 应用的 VPN 之内。
- **登录请求被断开。** Tailscale 向控制服务器发出的登录请求空闲约 15 分钟后被静默断开。

## 已知限制

- EasyTier 内核自带的 RPC portal（回环 TCP，端口从 25888 起）对本机所有用户可达，本机用户可以通过 `easytier-cli` 查询或修改运行中的内核。本应用的本地 API 受保护，内核的 portal 不受保护。目标场景是单用户桌面。
- 特权助手以 root/SYSTEM 运行内核；其 API 仅限 operator 与 `easytier-mygo` 组，并拒绝路径类配置项。
- 同一台电脑（[same-computer.md](same-computer.md)）：Beta 阶段默认关闭（`Settings.NoBalance` 默认为 `true`），现仅在**融合模式**下通过 `internal/netmux` 运行（已退役独立的 `internal/balancer` `mygobal0` 旁路 TUN）。加权多路径选择、故障切换与经 `netmux.DialBackend` 拨号发现已通过单元测试；EasyTier `no_tun` + `use_smoltcp` 将入站 TCP 转发到 `127.0.0.1` 已于 2026-12-08 在 Windows 11 ARM64 上实测确认（v2.6.4）；Tailscale 用户态是否将节点连接转给 `127.0.0.1:25880` 及双机融合分摊实测尚未运行。
- Windows 只验证过 `no_tun` 网络；WinTun 未测试。macOS 的 TUN（utun）已通过助手验证。
- EasyTier mini 同一时间只运行一个网络（其管理端口固定为 15888，可能被其他程序占用），且没有 `--check-config`：文档无法加载的 mini 副本会在启动时失败，并回到之前的 revision。在 Windows 上，mini 曾在 ARM64 上单独运行（x64 版本，经仿真），但尚未通过本应用运行。
- 标为未测试的内核可能改变 CLI 输出或配置格式；应用会降级为“无法读取状态”而不重启任何东西，也可以重新选回之前的内核。
- 未认证的 GitHub API 请求每小时限 60 次；发布列表按 ETag 缓存，只在请求时、每日检查时或无人值守更新时获取。
- `.deb` 不依赖 WebKitGTK（`mygo.json` 中的 `linux.webview: false`）。
- Windows 11 ARM64 上的证书（2026-11-27）：用户态 daemon 生成了 CA，为含通配符和 IP 的任务签发证书并运行其 `cmd` Hook，跳过了无变化的任务，导出了 CA；未提权时 `cert trust install` 打印了 `certutil` 命令；界面的证书请求（新建 CA、保存带命令的证书、立即续期）也在同类 daemon 上运行过。助手批准：未提权时 `helper approve-cert` 拒绝运行；助手方式的 daemon 拒绝了带命令的任务（`needs-admin`），接受了不带命令的任务；`cert job-set` 打印了指向已安装助手副本的管理员命令；在 Linux（WSL）上，daemon 测试完成了批准、保存和运行命令，并拒绝了修改过的命令和被重定向的文件夹。尚未在任何平台运行：通过真实管理员授权（pkexec、macOS 密码、UAC）进行批准、提权安装到信任库（Windows、macOS、Linux）、原生窗口中的证书界面（只在视图测试中渲染过）、真实的 Caddy 重载。
- Windows 11 ARM64 上的 MyGo DNS（2026-11-30）：提权运行的 NRPT 适配器测试在 `127.0.0.153:53` 上提供服务，并在 Tailscale 和 EasyTier 自己的规则旁写入一条包含 `.mygo.internal`、`.et.net` 和一个反向区域的规则；`Resolve-DnsName` 从它得到 MyGo 名称、旧名称和 PTR 名称的应答，`www.et.net` 经本机服务器解析（第一台服务器无响应，现在由错开询问的转发器跳过），未知的 MyGo 名称应答“名称不存在”，其他名称照旧；清除时只删除了它自己的规则。尚未运行：Windows 上完整的助手、macOS（`/etc/resolver`、`scutil`）、没有 systemd-resolved 的 NetworkManager（显示为不支持）。
- macOS 应用已签名但未经公证：Gatekeeper 会拦截下载的副本。复制到“应用程序”后移除一次隔离属性（`xattr -dr com.apple.quarantine "/Applications/EasyTier MyGo.app"`），或在“系统设置 → 隐私与安全性”中允许它。从使用 Apple Development 证书之前（ad hoc）签名的版本更新可以正常进行，但 macOS 会再请求一次隐私权限；之后的更新会保留这些权限。
- 在 macOS 上，0.1.5 及更早的助手无法按代码签名自更新（0.1.5 校验构建包清单；更早的构建是 ad hoc 签名），因此更新它需要一次管理员批准（[packaging.md](packaging.md)）。
- 出口节点操作系统路由管理（`internal/exitroute`）：`Evaluate`、`NeedsBypass`、`Manager`（双半段默认路由 `0.0.0.0/1` + `128.0.0.0/1`、离线 fail-open 宽限与残留路由清理）、macOS `netstat` 解析、Windows `GetIpForwardTable2` 路由读取以及 Linux/macOS `CGO_ENABLED=0` 编译均已通过单元测试；真机特权助手写路由及连接真实 TUN 出口节点的端到端转发尚未在真机运行验证。
