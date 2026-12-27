# Android 客户端

Android 客户端（当前为 **Beta**，支持 ARM64 架构、Android 10 及以上系统）采用**单进程架构**：Material Design 3 图形界面、MyGo 守护进程、EasyTier 原生引擎（`libeasytier_ffi.so`）、Tailscale 引擎（`tsnet`）与 **App 组网助手**（`internal/appbridge`）运行在同一个应用进程内，在默认开启的**融合模式**下既可共用单张 Android `VpnService` 虚拟网卡（`tun0`），也可以**无系统 VPN 协同模式**与 Clash 等第三方 VPN 应用同时并存（[app-assistant.md](app-assistant.md)）。你可以**同时连接任意数量的 EasyTier 与 Tailscale 网络**（包括网段相同的多张 EasyTier 网络或多个 tailnet），并在地址重叠时按自定义网络优先级裁决路由。

## 组件结构

| 层次 | 代码包 | 职责说明 |
|---|---|---|
| **移动端宿主** | `internal/phonehost` | 在应用进程内启动一次守护进程，通过 `netmux` 将其绑定到系统 `VpnService`，并执行手机专属策略（受信任的 Wi-Fi、仅限 Wi-Fi、分应用 VPN、按需待机）。 |
| **守护进程** | `internal/daemon`（`HostAndroid`） | 复用桌面端守护进程的配置存储、无损表单投影、健康引擎、有限恢复、MyGo DNS 与本地 API（`files/run/ctl.sock`，`0700` 目录内 `0600` 权限，仅应用自身 UID 可访问）；无特权助手与子进程。 |
| **EasyTier 引擎** | `internal/etffi`、`supervisor.NewEasyTierLib` | 通过 `dlopen` 加载 `libeasytier_ffi.so`（LGPL-3.0），每个已连接 EasyTier 网络运行一个名为 `mygo-<id>` 的实例。 |
| **Tailscale 引擎** | `internal/tsengine` | 将 Tailscale Go 引擎（`tsnet`，BSD-3-Clause）直接编译进 Android 应用，通过零系统调用内存隧道 `MemTun` 桥接至 `netmux`。 |
| **Android VPN 与 IPC 模块** | `internal/androidvpn` | 基于 Kotlin 编写的 MyGo 原生模块，负责 `VpnService`、`BridgeService`（Binder `Os.socketpair` + 预置官方多证书 SHA-256 白名单鉴权 + 异步 `NodeID` 共识对齐）、`MyGoIdentityProvider`（双通道发现与双向 `4x4` `NodeID` 实时热更新共识）、电池优化豁免引导、前台状态通知、快捷设置磁贴、VPN 授权、开机/更新广播接收及系统网络监听。 |
| **App 组网助手** | `internal/appbridge` | 基于 Binder `Os.socketpair` 描述符向支持该功能的 MyGo 应用提供 `mygo-netbridge/v1` 服务，管理本地服务注册、待机唤醒租约、SOCKS5 TCP/UDP 数据流与入站虚拟端口转发。 |
| **融合分发器** | `internal/netmux` | 持有 Android `tun0`（模式 A）或挂载纯内存 gVisor `UserspaceStack` + `Proxy`（模式 B 无系统 VPN 协同），基于无锁路由表与无状态 RFC 1624 NAT 分发数据包，管理按需待机与唤醒，并将选定的 VPN DNS 地址上的请求转发至 MyGo DNS。 |

采用单进程设计既能避免 Android 12+ 系统后台清理机制误杀子进程，又能最大限度减少跨进程通信带来的 CPU 唤醒与耗电。

## 双引擎运行机制

两个引擎同样实现 `supervisor.Engine` 接口并由工作线程的进程内 `runner` 驱动，健康检查、30 秒配置应用确认、自动回滚及有限恢复逻辑与桌面端完全一致。由于双引擎直接随 APK 内置发布，桌面端的内核下载列表在此不适用；**设置 › 关于**页面会清晰展示内置的 EasyTier 版本、内嵌 `tsnet` 版本及其遵循的 [LocalAPI v0](tailscale-upstream.md#localapi-契约) 参考实现（`1.106.6`）。

- **EasyTier（`libeasytier_ffi.so`）**：连接或应用配置前同时执行 MyGo 校验与 EasyTier 原生 `parse_config` 预检（`supervisor.LibPreflight`），随后调用 `run_network_instance` 启动实例（在启动副本中自动投影 `flags.no_tun = false` 与 `flags.use_smoltcp = false`，除非原文显式设置 `disable_relay_data = false` 否则默认投影 `flags.disable_relay_data = true` 与 `flags.relay_network_whitelist = ""`，并保留原有的 `tcp_whitelist` 设置）。节点与流量快照由 `collect_network_infos` 采集。待实例上报 `my_node_info` 后，通过 `set_tun_fd` 挂载非阻塞 `AF_UNIX` 数据报套接字对（[easytier-upstream.md](easytier-upstream.md)），注入该网络虚拟网段、跨网段对端 `/32` 主机路由与 `proxy_cidrs`。断开单个网络时调用 `retain_network_instance`，不影响其他并行运行的 EasyTier 实例。
- **Tailscale（`tsnet` + `MemTun`）**：每个运行中的 Tailscale 网络启动独立的 `tsnet.Server`，设备身份同样保存在 `<state>/identities/<id>/tailscaled.state`；守护进程在进程内直接通过 `LocalClient()` 调用 LocalAPI，浏览器登录、Auth Key 登录、MyGo DNS、身份滚动备份与出口节点均与桌面端一致。数据包通过零系统调用内存桥 `tsengine.MemTun` 直接收发。由于绝大多数 Android 真机禁止普通应用访问 `NETLINK_ROUTE` 套接字（会报错 `netlinkrib: permission denied`），Android 构建专门链接了 `tailscale.com/feature/androidbin` 以无 netlink 方式安全枚举物理网卡。日志上传默认彻底关闭（`TS_NO_LOGS_NO_SUPPORT=true`），默认节点名取自系统“关于本机”中的手机名称。

## VPN 接口构建

`internal/netmux` 在 Android 上支持两种数据面——基于纯三层 `tun0` 接口的系统级**模式 A（`android_vpn`）**，以及不占用 `VpnService`、可与第三方 VPN 并存的**模式 B（`android_userspace`）**：

- **稳定的虚拟主机地址**优先使用 `100.100.100.2/32` 与 `fd4d:7947:6f00::1/128`。融合模式沿用已保存的地址，遇到底层网络、其他节点或已接受子网冲突时重新选择。在 VPN 描述符边界转换地址，换址时保留内部 gVisor 套接字的绑定。`netmux` 使用 RFC 1624 NAT，并以非阻塞 `MSG_DONTWAIT` 写入 EasyTier 的 `FDLink` 套接字。本地 `UserspaceStack` 旁路处理 TCP `25880` 端口上的设备与服务识别。
- **多网络分级路由**：一级精确远端节点 `/32`、`/128` 主机路由使相同网段的多张网络无冲突并存；二级最长前缀 CIDR 路由覆盖 Tailscale 网段（`100.64.0.0/10`、`fd7a:115c:a1e0::/48` 及已接受的共享子网）、EasyTier 网段及对端 `proxy_cidrs`，出口节点在线时自动纳入默认路由，并按 `Settings.NetworkPriority` 裁决重叠路由。
- **DNS 与 MTU** 使用独立的虚拟解析器地址（优先采用 `100.100.100.53`）和各网络搜索域。只将 UDP/53 请求送往解析器。MTU 为 `1280`。
- **应用排除与双栈放行**：自动将本应用自身排除在 VPN 之外（`addDisallowedApplication`），使双引擎底层加密套接字无需逐个 `protect()` 即可直走物理 Wi-Fi 或移动数据；默认保持官方同系列 MyGo 应用包（`com.yuanzhe.*`）走 VPN 路由（除非用户显式将其排除，并在 `mygo-netbridge/v1` 中如实上报 `CallerRouted`），应用用户的分应用代理名单，并对 IPv4 和 IPv6 均调用 `allowFamily`，确保未配置 IPv6 虚拟路由时手机原有的 IPv6 网络仍可正常直连上网。

路由变更时先建立新 `tun0` 描述符再关闭旧描述符，并在 `host.applyLoop` 中以 150 ms 防抖窗口合并连续变动；若仅有状态文字变化则只刷新通知（`VPN.UpdateStatus`），同时连接多张网络时绝不反复重建 VPN。

### 无系统 VPN 协同模式（模式 B）

Android 每个系统用户同一时间仅允许一个应用持有 `VpnService`。当 Clash、Sing-box 等第三方 VPN 应用接管系统 VPN 槽位触发 `MyGoVpnService.onRevoke()`（且 **App 组网助手**处于开启状态），或当你在**设置 › App 组网助手**中主动开启**无系统 VPN 协同模式**（`Settings.AndroidUserspaceHub`）时，EasyTier MyGo 不会断开 `libeasytier_ffi.so` 与 `tsnet`，而是无缝切入纯用户态 `android_userspace` 模式：

- `internal/netmux` 在 `100.100.100.2` / `fd4d:7947:6f00::1` 上将纯内存 gVisor IPv4/IPv6 TCP/UDP 协议栈（`netmux.UserspaceStack`）与 `netmux.Proxy` 直接挂载为 `netmux.Mux` 入口。
- 支持该功能的 MyGo 应用绑定 `com.yuanzhe.easytiermygo.BridgeService`（经 `Binder.getCallingUid()` + `PackageManager.GET_SIGNING_CERTIFICATES` 官方多证书 SHA-256 白名单鉴权），获取专用 `Os.socketpair(AF_UNIX, SOCK_STREAM)` 文件描述符，在手机上**零 `127.0.0.1` 本地端口暴露**的前提下直通外出 TCP（`CONNECT`）与 UDP（`UDP ASSOCIATE` 流内长度前缀 RFC 1928 帧），并通过显式 `listen.accept` 流或针对已注册动态 TCP 服务端口的 `UserspaceStack` 自动本地转发接收入站虚拟连接（详见 [app-assistant.md](app-assistant.md)）。

## DNS

MyGo DNS（[dns.md](dns.md)）在应用内部回环端口运行，由 `netmux` 将发往选定解析器地址的 UDP 查询转发给它。当所有已连接网络均进入按需待机且本地 MyGo DNS 监听暂停时：
- `netmux.Mux` 在 `tun0` 上继续保留所有休眠网络的域名后缀；
- 命中 `mygo.internal` 或休眠网络后缀的标准查询会自动按需唤醒目标网络，并在短暂网格收敛窗口内等待节点路由就绪后返回结果；
- 监听未就绪时，`netmux` 也会阻止 `.local` 和[受保护的反向区域](dns.md)查询进入物理网络 DNS。显式委托的私有区域由本地解析器恢复后继续处理。
- 若唤醒或切换期间本地解析器仍无法就绪，`netmux` 对 `mygo.internal` 及任何匹配内网后缀的查询直接在本地返回 `SERVFAIL`，绝不向运营商 DNS 泄露私有内网主机名。

## 生命周期

在 OpenWrt 等路由器已接入 EasyTier 和 Tailscale 的**受信任的 Wi-Fi** 上，Android 可沿用路由器提供的路由。手机自动启动、数据包、DNS 和应用唤醒均遵守暂停策略，包括后台冷启动和切换无系统 VPN 协同模式。切换网络会使排队中的唤醒失效。始终开启的 VPN 保留空接口，系统的 VPN 锁定限制仍然生效。暂停仅代表本机策略，请分别确认转发、回程路由或 NAT、私有 DNS 和入站防火墙规则。路由器无法代替手机的节点身份。

各网络的**允许应用在后台被连**开关决定空闲的服务注册能否让该网络保持在线。关闭后仍保留活跃租约、数据包唤醒和出口路由。完整订阅仍可要求采集状态。指定网络的服务或租约不会唤醒其他网络。旧客户端未指定网络时，仍按原有范围和手机策略处理。即使由其他应用在后台启动，助手也会读取当前屏幕和 Doze 状态。断网时暂停自动唤醒，等连接稳定后再探测。

Android 上未显式配置的 EasyTier 客户端在启动副本中采用 `lazy_p2p = true`，按需建立对等连接。首次连接可能稍慢。需要提前建立连接时可设置 `lazy_p2p = false`。仅允许 P2P、禁用 P2P、明确允许中继或提供出口服务的网络不套用该默认值。原始 TOML 和打洞设置保持不变。

- **后台订阅**随界面隐藏而撤销流量和详情需求。Android 没有可见会话、完整 `watch` 或活动租约时，稳定健康的工作线程可暂停周期轮询。`watch.capabilities` 只接收状态变化。停止与待机的工作线程暂停周期检查。
- **三级流量感知省电机制（`Active`、`PassiveInbound`、`StateStandby`）**：手机通常作为主动发起访问的客户端而非全天候中继节点，因此 Android 上 EasyTier 默认关闭数据中继（`disable_relay_data = true`，可在网络详情页随时开关）。`host.idleLoop` 通过流追踪器（`flowTracker`）仅统计手机主动发起的真实业务流量（外出 TCP SYN、非广播杂音的 UDP 载荷、ICMP Echo 请求及对应回包——自动忽略底层打洞、TCP 挥手纯 ACK、未请求入站探测及内部 TCP `25880` `samehost` 探测流量），并结合实时 Wi-Fi 与充电状态（`BatteryManager.isCharging` + `ACTION_POWER_CONNECTED` / `ACTION_POWER_DISCONNECTED`，零轮询）。**设置 › App 组网助手**实时展示当前生效层级，并提供**后台被连电源策略**（`Policy.InboundPower`，亦在**设置 › VPN › 省电策略**中提供快捷入口）：
  - **一级活跃模式（`Active`）**：界面在前台打开、兄弟应用在活动会话期间持有 `bridge.lease.acquire` 活动租约、存在活跃出口节点或开启**始终保持唤醒**时，网络全速运行并按 `5 s → 15 s → 45 s → 停止` 渐进识别对端。
  - **二级被动入站（`PassiveInbound`）**在后台无活动租约、有服务登记且策略允许时保留组网套接字，暂停主动同机识别，继续响应入站询问。默认仅限 Wi-Fi 或充电时，也可选择始终允许或空闲即休眠。
  - **三级待机（`StateStandby`）**在策略允许休眠、无活动租约且不再需要被动入站时停止引擎，保留可唤醒的路由。默认空闲 5 分钟，关屏可缩至 30 秒，Doze 下可立即休眠。活跃出口、始终保持唤醒、无路由或正在唤醒的网络不会在此轮休眠。租约或重新获准的入站服务可唤醒待机网络，可信 Wi-Fi 主动暂停的网络除外。
- **空闲检查**读取网络列表、请求休眠或唤醒失败后，从 1 秒开始指数退避，最多 1 分钟，较早的策略期限优先。成功后重置。尚未连接或正在唤醒的网络可能在 15 秒后重新评估。
- **VPN 授权**：首次连接（或被其他 VPN 应用抢占授权后）会请求系统 VPN 授权；无界面启动场景（快捷设置磁贴、开机自启、始终开启的 VPN）复用既有授权，若授权已失效则记录 `await_consent` 并提示打开应用重新授权。
- **前台通知管理**：以 `systemExempted` 前台服务运行并提供**断开**快捷操作。可在**设置 › 应用 › VPN 状态通知**中隐藏常驻状态通知（`hide_status_notification`）；保持开启时若在 Android 14+ 上滑掉通知会自动通过 `ACTION_RESTORE_NOTIFICATION` 恢复；关闭**显示网络名称**可在通知与快捷磁贴中隐藏具体网络名。
- **快捷设置磁贴与始终开启的 VPN**：点击下拉快捷磁贴可一键断开所有活动网络，再次点击即可恢复上次磁贴断开的那组网络。当系统开启了**始终开启的 VPN** 时，手动断开会让 `tun0` 仅保留解析器的 `/32` 地址，不设置路由或 DNS 服务器，避免系统违背用户意愿强行重启连接。
- **开机、应用更新与进程被杀恢复**：非导出广播接收器处理解锁后的 `BOOT_COMPLETED` 与 `MY_PACKAGE_REPLACED`，配合同进程粘性服务 `VpnSessionService` 兜底 Android 16 服务解绑竞态——仅在持久化用户连接意图、当前网络策略与 VPN 授权全部满足时自动恢复连接，绝不覆盖未完成的手动停止。
- **电池优化与关联启动**。回到前台或打开组网助手时，应用检查 `PowerManager.isIgnoringBatteryOptimizations`。建议保留系统电池优化以节省电量。若后台唤醒或入站连接失败，可选择通过 `ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS` 申请豁免，必要时回退到 `ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS` 或 `ACTION_APPLICATION_DETAILS_SETTINGS`。部分系统还需允许**自启动**或**关联启动**。
- **网络切换与手机专属策略（`<state>/phone.json`）**。等待链路稳定 750 毫秒后，宿主先应用最新策略，再通知运行中的 Tailscale 节点并刷新网络状态。断网或在受信任的 Wi-Fi 上暂停期间，跳过多余刷新。
  - **受信任的 Wi-Fi**：连入用户指定的受信任 Wi-Fi（如家庭或办公室局域网）时，若未开启“始终开启的 VPN”则自动断开网络并关闭 VPN 接口；若开启了**始终开启的 VPN**，则将活动网络转入待机并将 `tun0` 收缩为零路由、零 DNS 的休眠空壳，实现零流量拦截与零保活耗电；离开该 Wi-Fi 后自动重连或唤醒此前暂停的网络（除非关闭了**离开时重新连接**）。读取 Wi-Fi SSID 需要授予位置权限（Android 10+ 后台检测需授予“始终允许”后台定位）；系统“阻断未使用 VPN 的连接”（锁定模式）与受信任 Wi-Fi 暂停互斥，界面会给出明确提示。
  - **仅限 Wi-Fi**：按网络独立开关，切到移动数据时自动暂停该网络，回到 Wi-Fi 后自动恢复。
  - **分应用 VPN**：支持排除指定应用（不走 VPN）或仅允许指定应用使用 VPN，自动解析可见应用包 UID 并始终排除 EasyTier MyGo 自身。

## Android 不包含的桌面特性

桌面端三种权限运行方式与特权助手、在线下载切换多版本内核（Android 引擎随 APK 内置更新）、EasyTier mini、本地私有 CA / Let's Encrypt 证书任务、同一台电脑多路径连接分摊（统一 `4x4` **节点 ID** 与 TCP 25880 节点及服务识别在 Android 上已完整支持）、桌面系统托盘以及应用内自更新器。

## 构建说明

```bash
go tool mygo build -platform android/arm64 .   # produces build/android/*.apk and *.aab
```

- **编译 EasyTier 原生动态库**：根据 `third_party/easytier.json` 锁定的 EasyTier 版本（`v2.7.2`，源码目录 `easytier-contrib/easytier-ffi`）执行 `cargo build -p easytier-ffi --release --target aarch64-linux-android`，strip 符号后放入 `internal/androidvpn/kotlin/src/main/jniLibs/arm64-v8a/libeasytier_ffi.so`（构建输入，不提交至仓库）。
- **工具链要求**：Go 1.27.5+、JDK 17、Android SDK 与 Android NDK。若在 Windows 上升级 MyGo 后遇到常驻 Gradle 守护进程缓存了旧清单路径，可设置 `GRADLE_OPTS="-Dorg.gradle.daemon=false -Dorg.gradle.configuration-cache=false"`。
- **设备端引擎测试**：使用 `GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK-clang> go test -c ./internal/tsengine` 交叉编译测试二进制，推送至模拟器或真机并设置可写 `TMPDIR` 运行；`TestStartWithoutNetlink` 会加载拦截 netlink 的 seccomp 过滤器，需单独指定 `-test.run TestStartWithoutNetlink` 执行。
- **正式版签名**：通过 `mygo.json`（`android.keystore`、`keyAlias`）及环境变量 `MYGO_ANDROID_KEYSTORE_PASSWORD`、`MYGO_ANDROID_KEY_PASSWORD` 配置（CI 中对应 `EASYTIER_MYGO_ANDROID_*` GitHub Secrets；签名密钥库严禁提交至代码仓库，且切勿重新生成以免已安装 APK 无法覆盖升级）。
