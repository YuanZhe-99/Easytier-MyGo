# 各平台实现说明

EasyTier MyGo 原生支持 **Windows**、**macOS**、**Linux** 与 **Android（Beta）**。本文档汇总各操作系统的后台服务接入、本地 IPC 鉴权、虚拟网卡管理、系统 DNS 路由机制、发布包形态、测试验证覆盖范围以及当前已知的平台限制。

## 平台支持总览

| 平台 | 支持架构 | 后台服务 / 特权助手 | 虚拟网卡（TUN） | 系统 DNS 接入方式 | 发布包格式 |
|---|---|---|---|---|---|
| **Windows** | x64（`amd64`）、ARM64（`arm64`） | `EasyTierMyGoHelper` Windows 系统服务（`LocalSystem`） | WinTun（融合模式经 `native` 或 `sing-tun` 使用 `EasyTier MyGo`；独立模式为按网络独立 WinTun） | 注册表 NRPT 规则（`127.0.0.153:53`）+ `RefreshPolicyEx` | NSIS 安装程序（`-setup.exe`）与便携版（`-portable.zip`） |
| **macOS** | Apple silicon（`arm64`）、Intel（`amd64`） | `com.yuanzhe.easytiermygo.helper` LaunchDaemon（`root`） | 内核 `utun`（融合模式支持 `native` 或 `sing-tun`；独立模式为按网络 `utun`） | 带标识头的 `/etc/resolver/<zone>` 文件 + `scutil` 动态存储（`127.0.0.1:53`） | 签名 `.app` 应用包与 `-installer.dmg` 磁盘镜像 |
| **Linux** | x64（`amd64`）、ARM64（`arm64`） | `easytier-mygo.service` + `.socket`（`systemd`，`root`） | 内核 TUN（融合模式经 `native` 或 `sing-tun` 使用 `etmygo0`；独立模式为 `tunN` / `tsmygo0`） | 专属 dummy 网卡 `etmdns` 上的 `systemd-resolved` 链路路由（`169.254.53.53:53`） | `.deb` 安装包与免 root `.tar.gz`（`install.sh`） |
| **Android（Beta）** | ARM64（`arm64-v8a`，Android 10+） | 单进程应用（`VpnService` + `VpnSessionService` + `BridgeService`） | Android `VpnService` `tun0`（模式 A）或无系统 VPN gVisor `UserspaceStack`（模式 B 与 Clash 并存） | VPN DNS（默认 `100.100.100.53`）由 `netmux` 转发，并通过组网助手通告实际地址 | 签名 ARM64 `.apk` / `.aab` |

## Windows

- **特权助手与提权安装**：由主窗口调用 Win32 `ShellExecuteExW`（`runas` UAC 提权）一次性注册自动启动服务 `EasyTierMyGoHelper`（程序位于 `%ProgramFiles%\EasyTier MyGo\helper`，状态位于 `%ProgramData%\EasyTier MyGo\state`，日志位于 `state\helper.log`）。所有系统路径均通过 Win32 Known Folders API 获取（绝不依赖环境变量），严格拒绝 NTFS 挂载点与重解析点，并在安装时递归接管所有权与写入受保护显式 DACL（`fsutil.LockDownAdminDir`）。
- **本地 IPC 鉴权、优雅停止与 Wintun 诊断**：控制通道采用 `AF_UNIX` 套接字，通过 `SetNamedSecurityInfo` 将套接字 DACL 锁定为仅允许 `SYSTEM`、`Administrators` 与安装操作者 SID 访问，并通过 `SIO_AF_UNIX_GETPEERPID` 校验调用方进程令牌（拒绝低完整性、受限令牌及 AppContainer 沙盒进程）。内核子进程以 `CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP` 启动并纳入关闭即终止（kill-on-close）的 Win32 作业对象，停止时先通过 `CTRL_BREAK_EVENT`（Windows Session 0 服务自动配合 `AttachConsole` 兜底）通知 `easytier-core` 与 `tailscaled` 优雅卸载 Wintun 虚拟网卡，超时后才升级为 `TerminateProcess`。特权助手自更新（`helper.SelfUpdate`）会完整校验 Ed25519 签名清单（涵盖 `wintun.dll`、`Packet.dll` 与 `WinDivert64.sys`），在退出（`os.Exit(3)`）前先将所有受管工作线程与桌面融合进程内 `"EasyTier MyGo"` Wintun 网卡一并排空关闭，再将运行中可执行文件事务性重命名退让，交由 Windows 服务控制管理器平滑拉起新版本。`supervisor.HealBrokenWintun` 仅用于只读诊断，启动或重试时绝不擅自删除已有网卡或共享驱动包。导出的诊断文件（`RequestCoreLogs`）同步附带经脱敏与截断（每网络最多 30 行 / 4 KiB）的 `core.log` 尾部日志。
- **Tailscale、融合 TUN 与 DNS 平台细节**：桌面 Tailscale 内核通过 `msiexec /a` 无提权解包官方 `.msi` 安装包，以 `--windows-mode=dev` 运行在仅限守护进程账户访问的命名管道上，强制开启 `ForceDaemon` 无人值守持久化，并在用户态守护进程与 `LocalSystem` 助手之间切换运行方式时自动迁移内部配置归属 SID（`tsstate.Identity.Adopt`）。桌面特权融合 TUN 支持默认 `native`（`wireguard-go`）后端与可选的 [sing-tun](https://github.com/SagerNet/sing-tun)（`gVisor` 协议栈，共用特权助手同目录下经校验的 `wintun.dll` 以保留 `"EasyTier MyGo"` 网卡名称），为 IPv4 与 IPv6 同时设置 MTU 1280 和跃点数 1，并直接通过 Win32 `iphlpapi.dll`（`CreateIpForwardEntry2` / `DeleteIpForwardEntry2`）增删直连路由，无需按路由派生 `netsh.exe` 或解析本地化输出文本。系统上游 DNS 检测（`selectWindowsUpstreams`）按网关跃点数优先选取带物理默认网关的网卡并自动剔除虚拟网卡与 WSL 地址，保留链路本地 IPv6 作用域索引，且在启用全局 `.` NRPT 规则前双向验证系统 DNS Client 可达性与无环路转发。
- **内置 EasyTier 版本说明**：Windows 桌面端默认内置稳定版 EasyTier `v2.7.2`（`third_party/easytier.json`；早期预发布版 `v2.7.1` 仍通过 `tested_by_os` 在 Windows 上标为未测试）。

## macOS

- **特权助手与代码签名**：注册为系统 LaunchDaemon `com.yuanzhe.easytiermygo.helper`（位于 `/Library/LaunchDaemons`，程序位于 `/Library/Application Support/EasyTier MyGo/bin`，套接字 `/var/run/easytier-mygo/ctl.sock`），通过 `LOCAL_PEERCRED` 核验 `--operator`（及可选 `easytier-mygo` 组）身份。由于 `launchd` 以常驻方式加载服务（`RunAtLoad` / `KeepAlive`），“随界面”方式的会话启停控制由守护进程自身执行。服务 plist 与 `fsutil.RaiseFileLimit`（`MyGo-Helper/fsutil`）共同提升文件描述符上限以避免触发 `launchd` 默认 256 FD 限制，启动时 `supervisor.CleanupOrphans` 自动清扫异常崩溃遗留的子进程。
- **Gatekeeper 与签名自更新**：正式发布包中的 `.app` 与 `.dmg` 统一使用 Apple Development 证书（`TeamIdentifier=982C6JDNCS`）启用强化运行时（Hardened Runtime）签名，跨版本更新可完整保留系统隐私权限，特权助手也直接通过 `/usr/bin/codesign --verify --strict` 校验指定要求（designated requirement）完成无感自更新。由于未经过 Apple 公证流程，首次从浏览器下载拖入应用程序目录后需执行一次 `xattr -dr com.apple.quarantine "/Applications/EasyTier MyGo.app"` 移除隔离属性。
- **Tailscale 内核来源、融合路由与出口保护**：鉴于官方 macOS 版 Tailscale 仅提供封装在系统扩展中的应用包、无法多开独立实例，**设置 › Tailscale** 提供三种独立 `tailscaled` 来源：由 `tailscale-macos.yml` 每日构建签名的 **MyGo 构建**、从经过校验的官方标签源码**在本机构建**，以及导入本机 **Homebrew** 安装的 `tailscaled`（[tailscale-upstream.md](tailscale-upstream.md#macos)）。桌面特权融合 TUN 支持默认 `native`（`wireguard-go`）后端与可选的 `sing-tun`（`gVisor`、`System` 与 `Mixed` 协议栈），并在 `utun` 上对 `/32` 与 `/128` 节点主机路由使用 `/sbin/route -host`（共享子网使用 `-net`）。此外，由于独立 `tailscaled` 的 `userspaceBSDRouter` 在切换出口节点时可能误删物理网卡 `en0` 的默认路由，macOS 上使用 Tailscale 出口节点需开启**融合模式**，由 `internal/exitroute` 安全维护带恢复日志的双半段默认路由与 `/32` 底层绕行路由。

## Linux

- **特权助手与桌面集成**：通过 `pkexec`（或 `sudo`）一次性注册套接字激活单元 `easytier-mygo.socket` 与 `easytier-mygo.service`，创建 `easytier-mygo` 系统用户组并记录 `PKEXEC_UID` / `SUDO_UID` 为操作者；连接鉴权同时核验内核 `SO_PEERCRED`、`SO_PEERGROUPS` 与 `/proc/<pid>/status`。随界面方式下关闭所有 GUI 会话即停网，空闲 60 秒后助手进程自动退出，下次连接套接字时由 `systemd` 唤醒；切换为后台服务时自动启用 `multi-user.target` 开机自启。
- **托盘、开机自启与轻量依赖**：`mygo.json` 显式配置 `linux.webview: false`，`.deb` 与 `.tar.gz` 安装包仅依赖 GTK 3 与系统托盘库 `libayatana-appindicator3-1`（自动回退兼容 `libappindicator3`，两者均未安装时仍可无托盘正常运行），无需安装体积庞大的 WebKitGTK。“登录时打开”自动维护 `~/.config/autostart/EasyTier-MyGo.desktop`。
- **DNS 与多路径路由清理**：桌面特权融合 TUN 在 `etmygo0` 上支持默认 `native`（`wireguard-go`）后端与可选的 `sing-tun`（`gVisor`、`System` 与 `Mixed` 协议栈）。MyGo DNS 在核验归属的 `etmdns` 虚拟网卡上配置 `systemd-resolved` 链路路由域，并在 `systemd` 单元的 `ExecStopPost` 中配置 `easytier-mygo-svc dns-cleanup`，即使助手遭遇 `SIGKILL` 强制结束也能彻底清理 DNS 路由；卸载出口路由时精确匹配原路由 `metric`，完好保留同目标的其他并存路由。

## Android

- **单进程多网络融合 VPN 与双数据面 App 组网助手**：支持 Android 10+（API 29+）ARM64 设备，在单一应用进程内融合 M3 界面、守护进程、`libeasytier_ffi.so`（`v2.7.2`，16 KB 页对齐）与内嵌 `tsnet`（零系统调用 `MemTun`），支持双数据面运行（[android.md](android.md)、[app-assistant.md](app-assistant.md)）：**模式 A（`android_vpn`）**使用系统 `VpnService` `tun0`（自动选择主机和 DNS 地址、无状态 NAT，以及供 TCP 25880 节点发现使用的本地 `UserspaceStack` 旁路）；**模式 B（`android_userspace`）**在 Clash 等第三方 VPN 抢占系统 VPN 槽位（`onRevoke`）或开启**无系统 VPN 协同模式**时，将纯 Go gVisor `UserspaceStack` + `netmux.Proxy` 直接挂载至 `netmux.Mux`。同时导出 `BridgeService`（通过官方 MyGo 多证书 SHA-256 白名单鉴权与 Binder `Os.socketpair` 传递描述符，零 `127.0.0.1` 端口暴露）与 `MyGoIdentityProvider`（绑定 `ANDROID_ID` 的跨 APK 最早时间戳胜出 `4x4` `NodeID` 共识），并链接 `tailscale.com/feature/androidbin` 兼容禁用 `NETLINK_ROUTE` 的真机系统。
- **低功耗待机与系统级恢复**：界面隐藏后自动释放图表与节点详情订阅，符合条件的空闲网络进入[按需待机](android.md#生命周期)，在命中数据包、DNS 查询或策略允许的应用需求时单独按需唤醒；暂停周期轮询的健康工作线程仍保留底层控制面连接。手动断开或处于受信任的 Wi-Fi 暂停期间，始终开启的 VPN 保留零路由空接口，快捷设置磁贴、前台通知、开机与更新广播及 `VpnSessionService` 协同负责状态恢复。
- **Android 模拟器调试注意事项**：官方 Android 模拟器镜像会将默认路由置于优先级高于 VPN 策略表的内核 `local` 表中，且若测试 VPN 拦截了系统底层 UID 会导致模拟器桌面框架重启（在模拟器上自动化测试 VPN 时可通过 `phone.json` 的 `inside` 仅限定测试应用包），同时 `adb shell` 以 `root` 身份运行在分应用 VPN 之外，模拟器的虚拟 Wi-Fi 也不返回真实 SSID。

## 自动化测试与实测覆盖

持续集成工作流（`ci.yml`，[ci-cd.md](ci-cd.md)）在 Linux、macOS 与 Windows（`amd64` 与 `arm64`，含单特权助手进程内 `native → sing-tun → native` 融合网卡在线切换验证）原生运行器上执行代码格式检查、`go vet`、单元与竞态检测测试、`CGO_ENABLED=0` 纯静态测试、`mygo vet`、多语言词条完整性检查、`checkdocs` 文档镜像检查，以及完整的用户态守护进程与系统特权助手安装/运行/卸载冒烟测试（`scripts/smoke.sh user` 与 `helper`）。辅助工作流 `macos-under-linux.yml` 另在 Linux 上通过最新稳定版 `owngoal` 验证器对免 SDK 的 `CGO_ENABLED=0` Darwin（`arm64` 与 `amd64`）Mach-O 链接产物做快速交叉核验（不替代原生 macOS SDK 编译、实机测试与代码签名）。此外，按需开启的实测集成测试套件（[development.md](development.md)）覆盖：
- 真实 EasyTier（`v2.6.4` – `v2.7.2`，含回环 RPC 观测器与 EasyTier mini）及 Tailscale（`1.106.6` LocalAPI v0）适配器与引擎生命周期测试；
- 跨 Windows、macOS、Linux、Android 模拟器及 ARM64 Android 真机的重叠网段融合路由、`native` 与 `sing-tun` 双栈网卡切换（`TestPrivateFusionAdapters`）、网络优先级实时切换、融合代理域名消歧、同一台电脑多路径连接分摊、安全加密上游 DNS（DoT/DoH）独立出口分流以及崩溃安全的路由与 DNS 归属清理恢复测试。

## 已知限制

- **EasyTier 本机回环 RPC 端口**：上游 `easytier-core` 的 `--rpc-portal` 监听在无认证的本机回环 TCP 端口（`127.0.0.1:25888+`），在多用户共享同一台主机的环境下，其他本地登录用户可能直接通过 `easytier-cli` 访问运行中的内核端口。EasyTier MyGo 自身的控制套接字与特权助手严格执行对端凭据鉴权，产品目标场景为单用户个人电脑与手机。
- **EasyTier IPv6 出口转发与 SOCKS5 UDP 限制**：上游 EasyTier 内置的出口节点 NAT 与 SOCKS5 服务目前仅转发 IPv4 数据包与 TCP `CONNECT` 连接（[easytier-upstream.md](easytier-upstream.md)）。因此选用 EasyTier 全局出口时仅下发 IPv4 双半段默认路由并在宿主机存在 IPv6 默认路由时提示 `IPv6Bypassed`，经由 EasyTier 出口转发的自定义 UDP DNS 查询则由 `netmux` 自动升级为 RFC 1035 TCP DNS。
- **EasyTier mini 上游限制**：上游 `easytier-mini` 固定写死管理端口 `15888`（每台电脑同一时间最多运行一个 mini 网络），不支持 `--check-config` 静态配置预检，且不含 `socks5_proxy`（在融合模式下仅接收不承载外发流量）。
- **Linux 系统 DNS 自动路由前置条件**：Linux 下自动挂载系统分流 DNS 依赖 `systemd-resolved`；未启用 `systemd-resolved` 的纯 `/etc/resolv.conf` 发行版仍可使用本地 MyGo DNS 监听端口及融合代理内置解析，但设置页会提示当前系统不支持自动修改系统 DNS。
- **macOS 公证说明**：macOS 发布包使用 Apple Development 证书签名而未经过 Apple 公证，通过浏览器下载后首次启动需执行一次 `xattr -dr com.apple.quarantine`（或在“系统设置 › 隐私与安全性”中手动放行）。
