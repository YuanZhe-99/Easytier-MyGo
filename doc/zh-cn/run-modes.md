# 运行方式

在所有平台上创建 TUN 设备都需要管理员权限。EasyTier MyGo 采用 Tailscale 的做法：管理员授权只在安装特权助手时进行**一次**，之后启动 GUI 不再要求授权。GUI 本身永不提权。

## 三种方式

| 方式 | 要求 | 网络何时运行 | Linux | macOS | Windows |
|---|---|---|---|---|---|
| 免授权 | 无 | GUI 运行期间；仅限 `no_tun` 网络 | GUI 以子进程启动用户态 daemon | 同左 | 同左 |
| 随界面 | 安装一次特权助手 | GUI 会话存在期间。GUI 退出或崩溃时网络停止，空闲的助手随后退出。开机不运行任何东西。 | systemd socket 激活的系统单元（不设开机启动） | 始终加载的 LaunchDaemon；daemon 只在有会话时运行网络 | 自动启动的服务；daemon 只在有会话时运行网络 |
| 后台服务 | 同一个助手；从随界面切换无需再次授权 | 开机即运行，与 GUI 无关 | 同一单元启用到 `multi-user.target` | 同一个 daemon；该设置允许无会话时运行网络 | 同一个服务；同样的设置 |

## 授权

- 安装或卸载助手时询问一次：pkexec（Linux）、管理员密码（macOS）、UAC（Windows）。执行安装的用户成为 **operator**。
- 助手的 socket 接受 operator 及 `easytier-mygo` 组成员的写入。Linux 使用内核在连接时记录的 `SO_PEERCRED` 和 `SO_PEERGROUPS`，无法核实附属组时不给附属组权限。Windows 通过 Win32 `SetNamedSecurityInfo` 设置 DACL，仅授予 `SYSTEM`、`Administrators` 与 operator SID。拒绝受限令牌、AppContainer 沙箱、低于 Medium 完整性级别及信息不全的令牌。普通 operator 凭用户 SID 工作，管理员操作另需提权。对端进程创建时间不得晚于接受连接的时间。只有 Linux 安装程序会创建该组，macOS 上管理员自行创建后才生效。
- 本地 API 采用默认拒绝的操作白名单（`localapi.IsKnownRequest`、`Access.Allows`）：未知或未登记的请求类型绝不进入处理逻辑。停止特权助手（`shutdown`）要求 root、`SYSTEM` 或已提权管理员；会话监听更新绑定到创建该会话的账户。
- 只有以下情况会弹出授权：安装或卸载助手、安装自定义内核二进制、用未签名构建更新助手、批准或撤销证书自选的文件夹或命令，以及对带命令的证书执行强制续期（[certificates.md](certificates.md)）。启动 GUI 时绝不弹出。特权助手已安装时，GUI 提权优先运行已安装的管理员所有副本（`helper.SvcPath()`），而非用户可写的应用包副本。

## 会话绑定

GUI 与助手保持一条长连接会话。会话关闭且当前为随界面方式时，助手停止网络；没有会话也没有运行中的网络时，助手空闲一段时间后退出，下次连接时由 systemd/launchd 重新拉起。

## 助手的安全规则

助手以 root/SYSTEM 运行内核，因此：

- 路径类及宿主特权配置项（`credential_file`、`file_logger`、`netns`、Unix `rpc_portal`、路径穿越 `dev_name` 与非法 `tld_dns_zone`）在解析失败时按失败关闭原则一律拒绝，并在启动前对冻结修订版再次复检（`checkHelperSafety`）；
- 助手二进制与状态目录锁定为管理员所有，并在启动时校验（`fsutil.VerifyAdminOnlyPath`）：Windows 上通过 Win32 Known Folders 解析 `BinDir` 与 `StateDir`（绝不依赖 `os.Getenv`），拒绝 NTFS Junction/重解析点，`Install` 原生夺取所有权并递归设置受保护显式 DACL（`fsutil.LockDownAdminDir`），防止预先在 `%ProgramData%` 创建的目录保留攻击者所有权或权限；状态目录排他锁（`lockState`）覆盖 Linux、macOS 与 Windows；
- 特权助手子进程严格从固定系统目录解析系统工具（`fsutil.SystemBin`），绝不依赖继承的 `PATH`；助手绝不通过 `PATH` 查找 `easytier-core`、`easytier-cli` 或 `upx`，在 Windows 上加固 DLL 搜索顺序（`SetDllDirectory("")`），并使用 `-buildvcs=false` 与受限 `PATH` 编译 Tailscale；
- MyGo DNS 只修改它自己创建的系统 DNS 设置（自己的虚拟接口、NRPT 规则或 resolver 文件），并在停止时、崩溃后的下一次启动时以及卸载时将其移除；这不需要授权（[dns.md](dns.md)）；
- 官方内核由助手自行下载并校验 SHA-256，绝不从用户可写的文件复制；压缩包解包拒绝路径穿越、Windows 反斜杠穿越、符号链接与超大条目；
- macOS 上的 Tailscale 内核是用发布密钥校验的 MyGo 构建，或由助手自己用经 sum.golang.org 校验的 Tailscale 源码构建（[tailscale-upstream.md](tailscale-upstream.md)）；Homebrew 的 tailscaled 只能由管理员运行 `easytier-mygo-svc helper add-tailscale` 复制进来；
- 自定义内核二进制每次都需要管理员授权；
- 证书只有在管理员的批准恰好涵盖其设置，且所引用脚本/可执行文件的固定 SHA-256 摘要保持未篡改且仅管理员可写时，才会写入自选文件夹或（以 root/SYSTEM 身份）运行命令；批准只能通过 `easytier-mygo-svc helper approve-cert` 给出，绝不经由 API；非特权调用对带命令证书的强制续期会被拒绝，且 Hook 执行受冷却间隔限速；助手从不修改系统信任库（[certificates.md](certificates.md)）；
- 助手二进制位于 root 或管理员拥有的位置，首次 `helper install` 与自更新均校验发布完整性。发布构建写出 `bundle.json`（涵盖 `easytier-mygo-svc`、内核、CLI、`upx` 以及 Windows 驱动和 DLL 配套文件的 SHA-256）和 `bundle.sig`（Ed25519，`internal/bundlesig`），并链接 `bundlesig.RequireSigned()`，使剥离签名无法将发布构建降级为未签名安装。未签名开发构建需显式传入 `--allow-unsigned`。自更新时串行处理，通过 `os.OpenRoot` 对每个普通文件只读一次，用内嵌公钥（`internal/bundlesig/release.pub`）校验签名，按文件名白名单校验每个哈希，匹配本机平台架构（`bundlesig.VerifyExecutablePlatform`），并要求严格更新的 SemVer 版本（`service.CheckVersion`，阻止降级与同版本重放）。助手暂存全部已校验字节，失败时倒序回滚，成功后重启。macOS 上，带签名的 `Install` 与 `SelfUpdate` 都会先暂存到 root 所有的 `BinDir` 中，再用 `/usr/bin/codesign --verify --strict` 对照指定要求校验。未签名开发构建回退为一次管理员授权。
- `MyGo-Helper` 提供文件、套接字、令牌和安装校验。仅在连接明确被拒且原套接字未被替换时清理残留。新安装将 `app_dir` 写入 `helper.json`，旧安装或临时挂载才可另指定本地目录进行签名更新。移动应用不会删除身份或停用助手。Windows 通过 SCM 探测服务状态，不启动控制台程序。
- 两把信任公钥均归本应用独立管理。`release.pqpub` 默认为空，配置后同一清单还必须通过 ML-DSA-65 验签。`tools/sign` 排他创建密钥文件，可通过 `-pq-out` 创建可选种子，签名时由 `EASYTIER_MYGO_SIGNING_PQ_KEY` 提供。私钥均存放在仓库外。

## Tailscale 网络

每个 Tailscale 网络都在持有它的 daemon 中运行一个自己的 tailscaled：

- **用户态模式**在任何运行方式下都无需权限（`--tun=userspace-networking`，Windows 上还加 `--windows-mode=dev`）；它的 tailscaled 不配置系统 DNS 或路由。
- **TUN 模式**只在特权助手中运行，独立模式下每台电脑只有一个网络能用；Tailscale 自己的应用带着网络设备（`tailscale0`、`Tailscale`）运行时会被拒绝，因为第二个 TUN 实例启动时会重置它的路由状态。macOS 上不做此检查：它的 `utun` 设备看不出属于谁。在 macOS 上，独立模式阻止选择 Tailscale TUN 出口节点（`macos-fusion-required`），因为独立 `tailscaled` 的 `userspaceBSDRouter` 在变更配置时会删掉物理网卡的全局默认路由和局域网路由；融合模式通过让 `tailscaled` 保持在用户态并由 `internal/exitroute` 管理双半段默认路由来避免该问题（[tailscale-upstream.md](tailscale-upstream.md)）。`internal/systs` 以只读方式检测 Tailscale 自己的安装（Linux 的软件包与 socket、Windows 服务、macOS 的应用、其网络扩展和 Homebrew 的 tailscaled），供 Tailscale 设置页使用。
- socket 为 0700 目录中的 `<state>/run/<id>/tailscaled.sock`；Windows 上是命名管道 `\\.\pipe\easytier-mygo-ts-<id>`（助手的位于 `ProtectedPrefix\Administrators\` 之下），dev 模式使其只属于 daemon 的账户；属于其他账户或其他账户也能提供服务的管道会被 daemon 拒绝。
- 网络之前的 tailscaled 仍在其 socket 上应答时拒绝启动，因此同一身份绝不会同时运行两份。
- 切换运行方式时，每个 Tailscale 网络连同身份一起迁移：源端停止它并交出身份，目标端写入并备份，然后源端删除自己的副本。即使目标端已有自己的网络（此时那里的 EasyTier 网络保持不变），也是如此，因此 Tailscale 网络绝不会留在被移除的助手中。
- 在 Windows 上，tailscaled 按账户保存已登录的配置文件，并隐藏属于其他账户的配置文件。因此引擎每次启动前都把网络已登录的配置文件交给 daemon 运行所用的账户（`tsstate.Identity.Adopt`；助手是 LocalSystem），设为该账户的当前配置文件和 tailscaled 无人值守启动时使用的配置文件，并先备份状态（`before-adopt`）。这样在任一运行方式下回来的都是同一个节点；旧版本在错误账户下启动过的网络，会在下次启动时恢复。
- 在应用中移除助手时，会先把它的网络连同身份迁移到用户 daemon。`easytier-mygo-svc helper uninstall --purge` 会删除助手的状态及其中的身份：它先列出身份仍对应某个设备的网络（`tsstate.Held`），只有输入 `yes` 或带 `--yes` 时才继续（没有终端时，不带 `--yes` 一律拒绝）。
- daemon 启动时（拿到状态锁之后）与 `helper uninstall` 都会清理隶属于该状态目录的孤儿 `easytier-core` / `tailscaled` 子进程（校验 `core.pid` 与命令行参数，`supervisor.CleanupOrphans`），并一并清理残留出口路由（`exitroute.CleanupAll`）与 MyGo DNS 规则，防止在没有 `Pdeathsig` 的平台（如 macOS）发生异常崩溃后留下占用端口或 `tailscaled.sock` 的 root 进程。在 Unix 上，daemon 启动还会显式提升 `RLIMIT_NOFILE`（`supervisor.RaiseFileLimit`，并配合 macOS LaunchDaemon plist 的 `SoftResourceLimits` 与 Linux systemd 单元的 `LimitNOFILE=65536`），避免子内核继承 macOS launchd 默认的 256 文件描述符上限。

## 网络模式（独立模式与融合模式）

与权限层级（免授权 / 随界面 / 后台服务）正交，daemon 以两种清晰分离的**网络模式**之一运行网络（`Settings.NetworkMode`）：

| 模式 | 默认用于 | 引擎网络形态 | 入口与路由 | 同一台电脑 | 出口节点 |
|---|---|---|---|---|---|
| **独立模式**（`independent`） | 桌面端 | 每个 EasyTier 与 Tailscale 网络各自维护自己的 TUN 设备或用户态代理。 | 按网络分别配置系统路由（特权助手）或各自代理（免授权）；最多一个 Tailscale TUN。 | 关闭（`needs-fusion`）。 | 按引擎独立选择；macOS 阻止选择 Tailscale TUN 出口（`macos-fusion-required`）。 |
| **融合模式（Beta）**（`fusion`） | Android（桌面端可选） | 所有 EasyTier 与 Tailscale 引擎均强制以用户态运行（EasyTier 投影 `no_tun` + `use_smoltcp` + `socks5_proxy`；Tailscale 投影 `--tun=userspace-networking` + `--socks5-server`；保存的原文档保持不变）。 | 一个由 EasyTier MyGo 统一管理的虚拟网络（`internal/netmux`）：特权助手为单个 TUN（`etmygo0` / `utun` / `EasyTier MyGo`，Android 为 `tun0`），免授权为单个回环自动识别 SOCKS5（TCP+UDP）+ HTTP CONNECT 代理（`Settings.FusionProxy`，默认 `127.0.0.1:10808`）。 | 在特权 TUN 与免授权代理下均可用（[same-computer.md](same-computer.md)）。 | 跨 EasyTier 与 Tailscale 统一选择：桌面助手 TUN 使用双半段默认路由（`0.0.0.0/1` + `128.0.0.0/1`）+ `/32` 底层绕行 + `ExitDNS`；免授权走融合代理默认出口；Android 走 `tun0` 默认路由。 |

- **同网段合并与优先级：** 在融合模式下，任意数量的 EasyTier 和 Tailscale 网络（包括完全相同的子网，例如两个 `10.126.126.0/24` EasyTier 网络或多个 `100.64.0.0/10` tailnet）通过一级 O(1) 精确远端节点 `/32`+`/128` 主机路由与二级最长前缀 CIDR 路由无缝合并，不会产生误报冲突。当两个网络分配了完全相同的节点 IP 或共享局域网网段时，`Settings.NetworkPriority` 立即决定优胜网络，并由 `FusionStatus.Conflicts` 报告被覆盖的网络；在代理模式下，直接拨号 MyGo DNS 名称（如 `<host>.<network>.mygo.internal`）还会携带网络提示，从而同样可达被覆盖网络上的节点。
- **融合模式下的 EasyTier mini：** EasyTier mini 不支持 `socks5_proxy`，因此在融合模式下保持仅接收模式，由完整版 EasyTier 与 Tailscale 网络承载出站流量。
- **命令行控制：** `easytier-mygo-ctl fusion status`、`fusion mode independent|fusion`、`fusion proxy <host:port>` 与 `fusion priority <id1> <id2> ...`。

## 与其他 EasyTier 安装隔离

单元、socket 与状态名都使用 `easytier-mygo`；EasyTier 网络的 TUN 设备名由其文档（`dev_name`）决定，否则由 EasyTier 决定（Linux 上为 `tun0`、`tun1`……）；daemon 始终显式传入 `--rpc-portal`。绝不假定 EasyTier 默认值（RPC 15888、监听 11010、设备 `easytier0`）。从不使用或改动 Tailscale 自己的安装：受管实例有自己的状态、socket 和管道，TUN 设备为 `tsmygo0`（Linux）或 `MyGo Tailscale`（Windows），从不使用默认 socket 或 `tailscale0`。

## 当前实现

Linux：用户态 daemon（`easytier-mygo-svc run --host user --lifeline-fd N`）、助手（`run --host helper`，socket 激活）以及 `easytier-mygo-svc helper install|uninstall|status` 已实现；GUI 流程随新界面提供。`helper install` 必须以 root 运行（GUI 使用 pkexec），并把 `PKEXEC_UID`/`SUDO_UID` 对应的用户记为 operator。按签名自更新助手以及 macOS/Windows 后端也已实现；验证情况记录在 [platform-notes.md](platform-notes.md)。
