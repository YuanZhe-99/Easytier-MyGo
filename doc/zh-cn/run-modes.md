# 运行方式

在 Windows、macOS 和 Linux 上创建虚拟网卡（TUN）均需要管理员权限。EasyTier MyGo 将图形界面与特权网络操作彻底分离：**管理员授权只在安装特权助手服务时发生一次**，此后每次启动图形界面均无需提权，GUI 进程本身也绝不以高权限运行。

## 三种运行方式

| 方式 | 前置条件 | 网络何时运行 | Windows | macOS | Linux |
|---|---|---|---|---|---|
| **免授权** | 无 | 图形界面打开期间；仅限用户态（`no_tun` / 本地代理）网络 | GUI 启动用户态守护进程作为子进程 | 相同 | 相同 |
| **随界面** | 一次性安装特权助手 | 有 GUI 会话连接期间；退出或意外关闭 GUI 后网络立即停止 | `EasyTierMyGoHelper` Windows 服务（仅在有会话连接时运行网络） | `com.yuanzhe.easytiermygo.helper` LaunchDaemon（仅在有会话连接时运行网络） | `systemd` 套接字激活服务（会话关闭即停网，空闲超时自动退出） |
| **后台服务** | 复用同一特权助手（切换无需再次授权） | 开机即在后台持续运行，不依赖用户登录或 GUI | 同一 Windows 服务，开启后台运行开关 | 同一 LaunchDaemon，开启后台运行开关 | 同一 `systemd` 单元，启用 `multi-user.target` 开机自启 |

## 网络模式（独立模式与融合模式）

在三种权限运行方式之外，守护进程还支持两种正交的**网络模式**（`Settings.NetworkMode`）：

| 模式 | 默认平台 | 引擎运行形态 | 流量入口与路由 | 同一台电脑 | 出口节点 |
|---|---|---|---|---|---|
| **独立模式**（`independent`） | 桌面端 | 每个 EasyTier 与 Tailscale 网络各自管理自己的虚拟网卡或用户态代理 | 按网络写入系统路由（特权助手）或按网络暴露代理（免授权）；整机最多运行一个 Tailscale TUN 网络 | 对端**节点 ID** 与服务识别开启；多路径连接分摊关闭（`needs-fusion`） | 按引擎独立配置；macOS 禁止在独立 TUN 模式下启用 Tailscale 出口（`macos-fusion-required`） |
| **融合模式（Beta）**（`fusion`） | Android（桌面端可选开启） | 所有 EasyTier 与 Tailscale 引擎统一运行于用户态（EasyTier 投影 `no_tun` + `use_smoltcp` + `socks5_proxy`，Tailscale 使用 `--tun=userspace-networking` + `--socks5-server`；磁盘上的原始配置文件保持不变） | 由 MyGo 统一接管单张虚拟网络（`internal/netmux`）：桌面特权助手使用单张 TUN（`EasyTier MyGo` / `utun` / `etmygo0`），Android 使用单张 `tun0`，免授权方式使用单一回环 SOCKS5（TCP+UDP）+ HTTP CONNECT 代理（默认 `127.0.0.1:10808`） | 在特权 TUN 与免授权代理下均可用（[same-computer.md](same-computer.md)） | 跨引擎统一出口：桌面特权 TUN 下管理双半段默认路由（`0.0.0.0/1` + `128.0.0.0/1`）、`/32` 底层绕行路由与 `ExitDNS`；免授权下作为融合代理默认出口；Android 下作为 `tun0` 默认出口 |

- **重叠网段融合与网络优先级**：在融合模式下，任意数量的 EasyTier 与 Tailscale 网络（即使多个网络都使用 `10.126.126.0/24` 或接入多个 `100.64.0.0/10` tailnet）均可通过一级远端节点 `/32`、`/128` 精确主机路由与二级最长前缀 CIDR 路由无缝共存，不会产生误报冲突。当两个网络分配了完全相同的节点 IP 或共享局域网网段时，按 `Settings.NetworkPriority` 顺序立即选出优胜网络，并在 `FusionStatus.Conflicts` 中列出被遮蔽的网络；在代理模式下访问 `<主机>.<网络>.mygo.internal` 域名时，还会自动附带所属网络提示以直达被遮蔽节点。
- **桌面融合路由范围与自环保护**：桌面特权融合 TUN 仅安装在线远端节点的精确 `/32` 与 `/128` 主机路由、同一台电脑已断开路径的故障转移主机路由，以及显式接受的共享子网（`peer.Subnets`，Tailscale 严格遵循 `accept_routes`，不下发笼统的 `100.64.0.0/10`、`fd7a:115c:a1e0::/48` 或本机 `/24` 虚拟网段）。同时，`netmux` 禁止未匹配的 CGNAT/ULA 网段及融合虚拟 TUN/DNS 自身地址落入三级出口兜底，对仅支持 TCP 的后端同步丢弃非 53 端口 UDP，并在 `TUNBridge` 中施加全局与按目标限流（UDP 并发流上限与 TCP 并发拨号上限），彻底防止用户态引擎回退到系统路由将流量打回融合 TUN 形成自环放大。
- **独立模式网卡命名**：独立模式下，除非网络显式配置了 `flags.dev_name`，否则新建 TUN 网卡均交由 EasyTier 自动命名；EasyTier MyGo 完整保留既有网卡名与显式配置，不会擅自重命名已有网卡。
- **融合模式下的 EasyTier mini**：EasyTier mini 不支持 `socks5_proxy`，因此在融合模式下 mini 副本保持仅接收状态，外发流量由完整版 EasyTier 与 Tailscale 网络承载。
- **命令行控制**：支持 `easytier-mygo-ctl fusion status`、`fusion mode independent|fusion`、`fusion adapter native|sing-tun gvisor|system|mixed auto|<ipv4> <ipv6>`、`fusion proxy <host:port>` 与 `fusion priority <id1> <id2> ...`。

### 融合网卡设置

桌面特权助手在融合模式下管理单张虚拟网卡。默认 `native` 后端使用 `wireguard-go`，可选的 [sing-tun](https://github.com/SagerNet/sing-tun) 后端使用相同的系统底层驱动并由 EasyTier MyGo 统一注入配置。Windows 上两个后端共用特权助手同目录下经校验的 `wintun.dll`，切换后端时保持 `EasyTier MyGo` 网卡名称不变。路由、DNS、网络优先级及故障转移仍统一由 EasyTier MyGo 管理；独立模式与免授权融合代理不使用该设置。

自动选址会优先沿用上次成功生效的地址对；一旦检测到与本机物理接口、对端节点地址或已接受共享子网冲突，网卡会自动换址重连（现有连接可能短暂中断）。手动指定地址则保持固定并在遇到冲突时明确提示。融合网卡地址仅作用于本机内部桥接，绝不改变各虚拟网络分配给节点的真实地址。

默认 `gVisor` 协议栈使用单个 `/32` 与 `/128` 主机地址。在 Linux 与 macOS 上，`sing-tun` 的 `System` 与 `Mixed` 协议栈会预留 IPv4 `/30` 与 IPv6 `/126` 小子网（需确保相邻主机位可用，且 `Mixed` 依赖服务程序的 `with_gvisor` 构建标签）。由于上游 `System` 与 `Mixed` 在 Windows 上会添加针对整个程序可执行文件的入站防火墙放行规则，Windows 仅提供 `gVisor` 桥接协议栈。

## 授权机制

- **一次性安装授权**：安装或卸载特权助手时，通过系统原生机制请求一次提权：Windows 使用 UAC，macOS 使用管理员密码弹窗，Linux 使用 `pkexec`。执行安装的账户会被记录为**操作者（operator）**。
- **基于内核凭据的调用方鉴权**：特权助手套接字仅接受操作者、`easytier-mygo` 用户组成员以及系统管理员（`root` / `SYSTEM` / 提权 Administrators）的写入请求：
  - **Windows**：通过 Win32 `SetNamedSecurityInfo` 将 `AF_UNIX` 套接字 DACL 严格限制为 `SYSTEM`、`Administrators` 与操作者 SID；通过 `SIO_AF_UNIX_GETPEERPID` 检验对端进程令牌，拒绝受限令牌、AppContainer 沙盒、低于中等完整性级别的令牌以及残缺令牌记录，管理员级操作还要求完整提权令牌。
  - **macOS**：通过内核 `LOCAL_PEERCRED` 校验调用方身份（若管理员创建了 `easytier-mygo` 组亦会一并认可）。
  - **Linux**：通过连接建立时内核捕获的 `SO_PEERCRED` 与 `SO_PEERGROUPS` 校验凭据，并与 `/proc/<pid>/status` 交叉核对以防 PID 复用伪造附属组。
- **默认拒绝的请求白名单**：所有未登记的请求类型在进入业务处理器前即被拦截（`localapi.IsKnownRequest`、`Access.Allows`）。停止特权助手（`shutdown`）仅限 `root`、`SYSTEM` 或提权管理员调用，实时会话推送严格绑定至所属账户。
- **物理隔离的 App 组网助手套接字（`bridge.sock`）**：同系列 MyGo 应用绝不连接管理端口 `ctl.sock`，而是由 `internal/appbridge` 提供独立的 `bridge.sock`（`mygo-netbridge/v1`，详见 [app-assistant.md](app-assistant.md)），通过 `MyGo-Helper/localipc` 在免授权与特权助手模式下对当前桌面用户/操作者鉴权，严格保证零密钥暴露且禁止任何配置或管理变更。
- **何时才会弹出管理员提示**：仅在安装或卸载特权助手、导入自定义内核二进制、从未经签名的开发版更新助手、批准或撤销证书任务的自定义目录及 Hook 命令，或强制续期带 Hook 的助手证书（[certificates.md](certificates.md)）时才会请求提权；启动 GUI 绝不弹窗。助手安装后，GUI 发起的提权子命令始终调用管理员所有的已安装副本（`helper.SvcPath()`），绝不直接提权运行用户可写目录中的副本。

## 会话绑定

在**随界面**方式下，GUI 与特权助手保持一条长连接会话（`session.attach`）。一旦最后一个 GUI 会话断开（无论是正常退出还是进程崩溃），助手会立即停止所有运行中的网络；当前接入的同系列 MyGo 应用与保活租约（`AppAssistantStatus`）会实时显示在**设置 › App 组网助手**与托盘快捷面板中，便于退出前确认是否有其他应用正在复用网络。Linux 下无会话且无运行中网络的助手会在空闲 60 秒后自动退出，下次套接字连接到达时由 `systemd` 按需唤醒；Windows 与 macOS 服务则保持零负载待命，直至新会话接入或切换为后台服务。

## 助手的安全规则

由于特权助手以 `root` 或 `LocalSystem` 身份运行网络引擎，系统实施了严格的隔离边界：

- **拦截高危配置项**：任何携带宿主机路径或特权命名空间的 EasyTier 参数（`credential_file`、`file_logger`、`netns`、Unix 域 `rpc_portal`、含路径穿越的 `dev_name` 及非法 `tld_dns_zone`）在解析失败时一律按拒绝处理（fail-closed），并在启动引擎前对冻结配置副本再次复核（`checkHelperSafety`）。
- **管理员独占目录与状态锁**：启动时校验程序目录与状态目录必须归管理员独占所有（`fsutil.VerifyAdminOnlyPath`），并获取跨平台排他状态锁（`lockState`）。Windows 下通过 Win32 Known Folders 解析目录（绝不信任环境变量），拒绝 NTFS 挂载点与重解析点，并在安装时递归写入受保护显式 DACL（`fsutil.LockDownAdminDir`）。
- **受信任系统工具路径**：助手调用的所有系统工具均从固定系统目录解析（`fsutil.SystemBin`），绝不读取继承的 `PATH`；查找 `easytier-core`、`easytier-cli` 与 `upx` 绝不回退到 `PATH`，Windows 下主动加固 DLL 搜索顺序（`SetDllDirectory("")`），源码构建 Tailscale 时强制启用 `-buildvcs=false` 并净化环境变量。
- **严格的 DNS 归属边界**：MyGo DNS 仅修改自己创建的系统 DNS 项（Linux 的 `etmdns` 虚拟网卡、Windows 带专属前缀的 NRPT 规则、macOS 带标识头的 `/etc/resolver` 文件），并在停止、崩溃后下次启动及卸载时彻底清理（[dns.md](dns.md)）。
- **官方内核独立校验**：官方 EasyTier 与 Tailscale 内核均由特权助手自行下载并校验哈希与签名，绝不从用户可写文件复制；解压过程严格拦截路径穿越、反斜杠、符号链接与超大文件。添加自定义内核或导入 macOS Homebrew Tailscale（`helper add-core`、`helper add-tailscale`）必须由管理员显式执行。
- **证书输出与 Hook 审批**：特权助手中的证书任务仅在管理员显式批准（`helper approve-cert`）覆盖完全一致的路径、权限与脚本 SHA-256 摘要时，才允许写入自定义目录或执行 Hook 命令（[certificates.md](certificates.md)）。特权助手绝不修改系统根证书信任库。
- **签名校验安装与无感自更新**：正式发布包内嵌 `bundlesig.RequireSigned()` 并附带 `bundle.json` 与 `bundle.sig`（使用 `internal/bundlesig/release.pub` 校验 Ed25519 签名，并支持通过 `release.pqpub` 启用后量子 ML-DSA-65 双重签名）。助手自更新串行执行，在 `os.OpenRoot` 内单次读取常规文件、核验可执行文件架构（`VerifyExecutablePlatform`）、强制要求更高的语义化版本号（`service.CheckVersion`，拦截降级与重放），全部校验通过后事务性替换并在失败时完整回滚。macOS 上通过 `/usr/bin/codesign --verify --strict` 校验新版本是否满足已安装副本的指定要求（designated requirement）。未签名开发构建必须显式传入 `--allow-unsigned` 并经管理员授权。移动 GUI 应用位置绝不会误删设备身份或停止助手。

## Tailscale 网络

每个 Tailscale 网络在当前所属守护进程下运行各自独立的 `tailscaled` 实例：

- **用户态模式**：用于免授权方式及融合模式（`--tun=userspace-networking`，Windows 下附加 `--windows-mode=dev`），不改动操作系统路由表或系统 DNS。
- **TUN 模式**：仅在特权助手的独立模式下可用（每台电脑最多同时运行一个 Tailscale TUN 网络）。若检测到系统本身安装的官方 Tailscale 客户端正在占用虚拟网卡（`tailscale0` / `Tailscale`），会主动拒绝启动以免重置其路由表。在 macOS 上，由于独立 `tailscaled` 的 BSD 路由器在切换出口节点时可能误删物理网卡默认路由，独立模式禁止在 macOS 上选择 Tailscale TUN 出口节点（`macos-fusion-required`）；切换到**融合模式**即可由 `internal/exitroute` 安全接管出口路由（[tailscale-upstream.md](tailscale-upstream.md)）。`internal/systs` 以只读方式检测系统官方 Tailscale 状态并在**设置 › Tailscale**中展示。
- **隔离的套接字与命名管道**：Unix 下使用 `0700` 目录内的 `<state>/run/<id>/tailscaled.sock`，Windows 下使用专属命名管道 `\\.\pipe\easytier-mygo-ts-<id>`（助手模式下位于 `ProtectedPrefix\Administrators\`），拒绝任何非本服务账户持有的管道；若旧 `tailscaled` 仍在响应套接字则拒绝重复启动，杜绝同一节点身份双开。
- **跨运行方式无缝迁移身份**：在免授权与特权助手之间切换时，源守护进程会先停止 `tailscaled`，经授权本地 API 将 `tailscaled.state` 移交目标守护进程落盘备份，随后删除源端副本。在 Windows 上，`tsstate.Identity.Adopt` 会在每次启动前先保存 `before-adopt` 备份，再将内部配置归属 SID 更新为当前守护进程运行账户（用户账户或 `LocalSystem`），确保切换运行方式后无需重新登录。
- **卸载保护与残留清理**：通过图形界面移除特权助手时会先将所有网络与身份迁回用户态守护进程。在终端执行 `easytier-mygo-svc helper uninstall --purge` 彻底清除状态前，会列出仍持有已登录设备的 Tailscale 网络并要求输入 `yes`（或传 `--yes`）确认。守护进程每次启动及卸载助手时，都会自动清理归属当前状态目录的残留 `easytier-core` / `tailscaled` 进程（`supervisor.CleanupOrphans`）、残留出口路由与 DNS 规则，并在 Unix 上显式提升文件描述符上限（`fsutil.RaiseFileLimit`）。

## 与系统其他安装的隔离

服务单元、套接字、命名管道及状态目录均以 `easytier-mygo` 独立命名。受管 EasyTier 内核始终从 `25888` 起显式分配 `--rpc-portal` 管理端口，绝不占用 EasyTier 默认的 `15888` 端口或 `easytier0` 网卡名；受管 Tailscale 实例使用独立状态目录、专用管道与专属网卡名（Windows 为 `MyGo Tailscale`，Linux 为 `tsmygo0`），与机器上单独安装的 EasyTier 或官方 Tailscale 客户端互不干扰。
