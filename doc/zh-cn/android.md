# Android

Android 应用（目前为 **Beta**，arm64，Android 10 及以上）只有一个进程：界面、守护进程、EasyTier 和
Tailscale 都在其中运行，默认以**融合模式**共用一个 Android VPN。应用支持**任意数量的 EasyTier 与
Tailscale 网络同时运行**（包括多个同网段 EasyTier 网络或多个 Tailscale tailnet），通过统一的虚拟网卡
（`internal/netmux`）合并路由，并在 IP 地址冲突时按用户设定的网络优先级匹配。各项在哪里运行过，见
[platform-notes.md](platform-notes.md)。

## 结构

| 部分 | 包 | 作用 |
|---|---|---|
| 宿主 | `internal/phonehost` | 在应用进程中启动一次守护进程，通过 `netmux` 把它和 VPN 连起来，执行手机自己的设置（见下文）。 |
| 守护进程 | `internal/daemon`（宿主类型 `android`） | 与桌面相同的守护进程（默认融合模式）：文档、健康状态、有限恢复、带回退的应用、MyGo DNS、网络优先级，本地 API 的套接字位于应用的文件目录，只对应用自己的用户开放。没有运行方式、没有特权助手、没有子进程。 |
| EasyTier | `internal/etffi`、`supervisor.NewEasyTierLib` | 用 `dlopen` 打开的 `libeasytier_ffi.so`（EasyTier 的 `easytier-ffi`，LGPL-3.0）；每个已连接的 EasyTier 网络一个实例，名为 `mygo-<网络 ID>`。 |
| Tailscale | `internal/tsengine` | 链接进应用 Go 程序的 Tailscale 引擎（tsnet，BSD-3-Clause），仅 Android 版本，经零系统调用 `MemTun` 桥接到 `netmux`；桌面仍使用独立的 `tailscaled`。 |
| VPN | `internal/androidvpn` | 一个 MyGo 原生模块：`VpnService`、它的通知、快捷设置磁贴、VPN 授权、手机的网络连接和始终开启的 VPN 状态（Kotlin）。 |
| 融合分发器 | `internal/netmux` | 持有 VPN 描述符，通过基于 `atomic.Pointer` 的无锁 `RouteTable`（一级对端主机路由 + 二级按优先级排序的 CIDR 路由 + 无状态 `FusionIPv4`/`FusionIPv6` NAT）合并任意并发网络，处理 N 网络按需待机与唤醒，并转发 MyGo DNS 地址的查询。 |

为什么只有一个进程：Android 12 及以上会限制并杀死应用的子进程，而且一个进程唤醒 CPU 最少。

## 引擎

关于页显示内置 `tsnet` 引擎使用的 [LocalAPI v0](tailscale-upstream.md#localapi-契约)，接口参考实现为 Tailscale 1.106.6。Android 将 Go 模块链接进应用，随应用更新。桌面的独立内核安装和版本选择不适用于 Android。

两个引擎都保留各自的 `supervisor.Engine`，在工作者的 `runner` 后面运行：桌面上是子进程，Android 上
是进程内的库。工作者、健康引擎、修订、确认、回退和恢复都不变。

- **EasyTier。** 修订的文档在连接和应用配置时，除了 MyGo 自己的检查外，还用 EasyTier 自己的解析器
  （通过 `supervisor.LibPreflight` 调用 `parse_config`）检查，然后用 `run_network_instance` 启动（除非文档显式设置 `disable_relay_data = false`，否则启动时投影写入 `flags.disable_relay_data = true` 和 `flags.relay_network_whitelist = ""`）。
  状态、节点和路由来自 `collect_network_infos`，映射成与 `easytier-cli` 输出相同的快照，所以节点行、流量和
  健康结论与桌面一致。实例报告自己的节点后，才用 `set_tun_fd` 接上 socketpair 的 VPN 一端（更早接上会被丢弃；
  [easytier-upstream.md](easytier-upstream.md)），路由自身子网、跨网段对端 IPv4 `/32` 与对端 `ProxyCIDRs`（并在 Android DNS 中忽略未路由的 EasyTier IPv6 地址）。停止时保留其他实例（`retain_network_instance`）。
  没有这个库时，网络以此为原因失败。
- **Tailscale。** 每个运行中的网络一个 tsnet 服务器（可任意多个 tailnet 并发），身份与桌面一样保存在网络状态目录的
  `tailscaled.state` 中。它的 LocalAPI 在进程内访问：daemon 使用引擎自己的客户端（没有 socket），所以轻量客户端、
  浏览器登录、退出登录、MyGo DNS、身份备份和出口节点照常工作。引擎的设备是 `tsengine.MemTun`——同时实现
  Tailscale `wireguard-go/tun.Device` 与 `netmux.PacketLink` 的零系统调用内存桥（`StartLink`，取代先前的内核
  `AF_UNIX` `pairTun` 以消除系统调用与额外拷贝开销；[tailscale-upstream.md](tailscale-upstream.md)）。日志从不
  上传。节点名称默认为手机的名称（设置 › 关于手机）。
  大多数手机不允许应用使用 netlink，因此 Go 的 `net.Interfaces` 会失败（`route ip+net: netlinkrib:
  permission denied`）；引擎链接了 Tailscale 的 `feature/androidbin`，此时它报告一个网卡，带有内核为
  外发套接字选择的地址。启动失败时，通过节点服务器和设备自己的 `Close` 关闭它们，从不按编号关闭描述符。

## VPN

`internal/netmux` 根据运行中的网络构建接口（纯三层包分发，零 gVisor）：

- 地址：固定单一虚拟主机地址（`FusionIPv4` = `100.100.100.2/32`，`FusionIPv6` = `fd4d:7947:6f00::1/128`），因此网络连入、断开或更换 IP 时无需重建 `tun0`，且 Android 不会在 `table main` 中安装重叠的 `/10` 直连路由；`netmux` 在固定融合地址与各后端自有虚拟 IP 之间执行无锁无状态 RFC 1624 NAT（对外来 OS 源 IP 保留有状态回退），并对 EasyTier `FDLink` 套接字使用非阻塞数据报写入（`MSG_DONTWAIT`），防止单个拥塞引擎拖慢其他网络或 DNS；
- 路由：一级精确远端节点 `/32`+`/128` 主机路由无误报地合并同网段网络；二级最长前缀 CIDR 路由覆盖 Tailscale 的 `100.64.0.0/10` 和 `fd7a:115c:a1e0::/48`、接受的 tailnet 子网路由、EasyTier 的自身子网与对端 `proxy_cidrs`，以及出口节点在线时的默认路由，在节点 IP 或共享局域网网段碰撞时按 `Settings.NetworkPriority` 排序；
- DNS：MyGo DNS 的地址 `100.100.100.53`（位于 Tailscale 保留的服务地址段；发往该地址的非 UDP/53 数据包直接丢弃，不泄漏给 Tailscale），以及各网络的搜索域；
- MTU 1280；
- 应用：除本应用外的所有应用（这样引擎自己的套接字不用 `protect()` 就走手机的网络连接），以及用户
  设为不经过 VPN 的应用；
- 两个地址族都放行：没有网络路由的地址族（只运行 EasyTier 时的 IPv6）走手机自己的网络连接，否则
  Android 会阻断它。

变化时先建立新接口，再关闭旧接口。没有网络运行或待机时 VPN 停止；在始终开启的 VPN 下（它会重新启动
VPN），改为保留一个只有 MyGo DNS 地址、没有路由的接口。引擎上报的范围按规范顺序排序，且 `host.applyLoop` 以 150 ms 防抖窗口合并突发更新；仅通知文字变化时只调用 `VPN.UpdateStatus`，避免并发连接 N 个网络时反复重建 VPN 接口。

## DNS

MyGo DNS（[dns.md](dns.md)）与桌面一样在回环端口上运行；它的系统 DNS 就是 VPN（`netmux.DNS`）。
融合分发器把发往 `100.100.100.53` 的 UDP 查询转给它。当所有网络都进入按需待机且 MyGo DNS 停止监听时，`netmux.Mux` 在接口搜索域中保留待机网络的 DNS 域后缀，收到匹配查询时唤醒对应网络，无关域名的查询可直接转发给手机当前网络的 DNS 服务器。
尝试唤醒后若仍无本地监听器，分发器对 `mygo.internal`、其子域及查询到达时命中的网络区域返回 `SERVFAIL`。即使唤醒期间网络断开，也不会把这次查询发往手机的 DNS。只有包含一个问题的标准查询可使用此回退路径。

## 生命周期

进程内守护服务以 `0700` 权限创建 `files/run`，并以 `0600` 权限绑定 `ctl.sock`。外层应用沙箱仍由 Android 管理。已有设置、配置和网络身份继续保存在 `files/state`。

- **后台零空转。** 主窗口创建时始终保持显示，使 `SurfaceWindow` 在 `MyGoActivity` 绘制前挂入
  `HostImpl.root`（避免冷启动白屏/黑屏），同时 Android 启动时调用 `App.SetVisible(false)`，确保无界面的始终开启 VPN 与磁贴启动保持零空转。`Activity.onResume` 触发 `App.OnDidBecomeActive` 与 `Power.OnResume` 时设 `App.SetVisible(true)`（手机端可见时同时监听所有运行中的活动网络，使双引擎视图及时刷新），切到后台或息屏时 `Activity.onStop` 触发 `Power.OnSuspend` 设 `App.SetVisible(false)`，暂停 `w.Update` 重绘与详情轮询，并通知守护进程会话（`Request.Hidden`）停止每 500 ms 的周期推送。已停止或待机的 `supervisor.Worker` 停止定时器（`nextWake == 0`）；后台已连接网络在 `StartupWindow` 内保持短暂的组网收敛巡检间隔，随后降至 60 s（核心启动期为 200 ms）；`AndroidVPN` 对网络连接回调（`FLAG_INCLUDE_LOCATION_INFO`）去重，且 `tsnet.log` 上限为 256 KB。
- **按需待机。** 手机通常主动发起访问而非长期作为服务端或中继节点，EasyTier 默认不为其他节点转发流量（未设置时启动投影自动写入 `disable_relay_data = true` 与 `relay_network_whitelist = ""`，并在界面提供显眼开关）；`host.idleLoop` 结合各网络流量活动（`Mux.LastActivity`，不早于 `StartedAt` 并在 `Mux.Waking` 期间跳过）、息屏状态和 Android Doze 事件（亮屏时同步清除 Doze 状态）判断空闲。活动判定（`flowTracker` / `classifyOutbound` / `classifyInbound`）仅计入手机主动发起的真实流（新 TCP SYN、非发现端口 UDP 载荷、ICMP Echo 请求）及其匹配的入站载荷/应答——忽略 `tun0` 之外的 EasyTier 底层 P2P 建链保活、未经请求的主动入站探测（如桌面端 `samehost`）、TCP FIN/RST/纯 ACK 及发现杂音。达到阈值（`Policy.IdleMinutes`，默认 5 分钟；息屏后缩短为 30 秒，Doze 时立即休眠；正在使用或担任出口节点、或开启 `Policy.KeepAwake` 时不休眠）后，网络进入待机（`RequestSleep` / `StateStandby`）：EasyTier（`Retain`）与 Tailscale（`tsnet.Server.Close`）引擎停止，蜂窝/Wi-Fi 保活包降至 0，同时 `netmux` 保留全部 N 个待机网络的对端主机、排好序的路由与 DNS 域。收到真实出站包（`shouldWakePacket`）或匹配待机域（或 `mygo.internal` 别名）的 DNS 查询时，数据包会排队并按网络并发唤醒（`RequestWake`）。唤醒期间 `Mux.SetRanges` 保留已保存路由（与新到达的对端 `ProxyCIDRs` 取并集），EasyTier 会等待至少一个非中继的真实网格对端出现后再触发 `Mux.Ready` 与 `Mux.NotifyDNSReady`，且 `Mux.answerDNS` 在唤醒后短暂收敛窗口内对暂时的 `NXDOMAIN`/`SERVFAIL` 自动重试，直到延迟完成 OSPF 同步的对端写入 DNS。
- **VPN 授权。** 连接时，如果 Android 需要（第一次，或其他 VPN 接管之后），会请求 VPN 授权。被拒绝时应用会说明，什么也不运行。没有窗口时启动的 VPN（daemon 启动时、磁贴、始终开启）使用已给出的授权接管 VPN，否则报告需要打开应用。
- **通知。** `systemExempted` 前台服务在握手及运行期间保留“断开”按钮。关闭“设置 › 应用”中的**显示网络名称**会同时隐藏通知和磁贴中的网络名。Android 仍可限制通知显示。前台晋升失败时服务结束。启动期间暂时没有路由不会取消连接意愿。
- **快捷设置磁贴。** 显示是否有网络在运行或待机及其名称；点按它会全部断开，或者恢复上次“断开”关闭的网络。在始终开启的 VPN 下，“断开”保留一个没有路由的接口，而不是停止 VPN（Android 会重新启动它）。
- **始终开启的 VPN。** Android 可能在没有窗口的情况下启动应用（重启后，或用户打开始终开启的 VPN 时）；守护进程随后按 `HostAndroid` 并行启动用户保持连接的网络。这项设置在 Android 的 VPN 设置中更改，应用可以打开它。
- **开机和更新。** 未导出的广播接收器在解锁后处理 `BOOT_COMPLETED` 和 `MY_PACKAGE_REPLACED`，检查已保存的网络、策略暂挂和现有 VPN 授权，兼容旧版本升级。强行停止或系统后台限制可能阻止广播送达。Go 在建窗前启动，保留系统 VPN 绑定机制。
- **进程意外退出。** Android 16 解绑已退出的 VPN 服务时，可能在安排粘性重启之前分离服务记录。VPN 运行期间，同进程内私有、无绑定的 `VpnSessionService` 保留另一条粘性服务记录，无定时器、网络监听或独立通知。系统重建时，仅当原会话仍有连接意愿、授权有效且 VPN 服务未运行时才请求前台启动。关闭时一并移除记录。策略不可读或手动断开尚未完成时，恢复服务和广播接收器均不会启动 VPN。强行停止和系统后台限制仍生效。
- **撤销。** 宿主停止工作线程并记录 `await_consent`，重新授权后按当前网络策略恢复。`resume` 只由用户点按磁贴启动时恢复，旧版本来源不明确的记录沿用此规则。手动操作会移除对应网络的待恢复记录。恢复中断时保留未成功的条目。断开或撤权立即关闭授权门，即使较早的启动还在检查授权。断开会在读取网络列表前写入 `stop_pending`。下次启动先完成中断的断开，再允许网络运行。策略不可读或守护进程无应答时暂停启动，复查成功后再继续。宿主对每次请求设定时限，包括 `vpn.access` 与 `network.restore`。
  Android 建立接口期间若授权状态改变，宿主会立即关闭返回的描述符。
  重新授权后若恢复失败，保留链路监听。下次链路或策略变化时只重试尚未恢复且已获授权的网络。待处理的停止操作优先。
- **切网。** 物理网络身份或地址变化会通知 Tailscale。连续 750 毫秒没有新变化后，宿主复查授权并应用当前链路策略。仅当底层网络已连接时，才通过 `network.changed` 复查活动网络。复查不会唤醒待机或手动停止的网络。`network.restore` 和守护进程启动保留滑动恢复预算，只有手动启动和重试可重新授权。原生实例的登记与保留使用同一把锁。
- **手机自己的设置**，保存在 `<state>/phone.json`：
  - 界面按操作顺序在最新存储值上保存修改。较早发起的读取不会覆盖新改动。保存失败时重新显示已存值并提示。拒绝授权会保留原有连接意愿。关闭总开关与通知中的断开操作共用停止记录，涵盖策略暂停和等待授权的网络。
  - 手动连接和唤醒前会检查策略可读、已成功移除对应暂停记录且请求仍有效。授权对话框打开期间发生的停止操作优先。移除暂停记录失败时仍尝试断开，并提示保存失败。
  - **受信任的 Wi-Fi：** 在用户列出的 Wi-Fi 下（当前 Wi-Fi，或手动输入的名称），行为按是否开启始终开启的 VPN 区分（`phonehost.Policy.DecideFor`）：
    - **未开启始终开启的 VPN：** 网络自动断开（`RequestDisconnect`），系统 VPN 接口关闭。存在等待恢复的网络时，前台服务保留链路监听。离开后自动恢复由手机关闭的网络，除非关闭了“离开后重新连接”（`trusted_stay_off`）。
    - **已开启始终开启的 VPN：** 系统表面的 VPN 保持开启，而活跃网络改为进入休眠/待机（`RequestSleep` / `StateStandby`，除非开启 `trusted_stay_off` 否则记录在 `Slept` 中），`applyLoop` 将 `tun0` 切换为无路由、无 DNS 的休眠空壳（仅 `100.100.100.53/32`），不拦截任何流量或 DNS，所有引擎、MyGo DNS 与定时器保持休眠，几乎不产生额外开销；离开受信任的 Wi-Fi 后唤醒 `Slept` 中的网络（`RequestWake`）并恢复路由与 DNS（进入移动数据时 `WiFiOnly` 网络转入 `Paused`）。
      在受信任的 Wi-Fi 上冷启动时，工作线程直接进入待机，无需先启动引擎。
    用户手动打开、唤醒或关闭的网络（`Unpause`）不会被覆盖。读取 Wi-Fi 名称需要位置权限（Android 10+ 在后台或始终开启的 VPN 下还需要 `ACCESS_BACKGROUND_LOCATION` 后台定位权限）。始终开启的 VPN 的锁定模式会在 VPN 不传输流量时屏蔽所有流量，所以设置中会说明两者不能同时使用。
  - 每个网络的**仅限 Wi-Fi**：使用移动数据时关闭，回到 Wi-Fi 时打开。
  - **不经过 VPN 的应用**，也可以手动写入仅允许指定应用使用 VPN 的列表（`inside`）。Android 可能接受未知包名。宿主逐个查询可见应用的 UID，排除与 VPN 自身相同的 UID。若无有效目标，暂不建立接口，等待列表可用。
    应用范围保存成功后立即撤销旧接口，作废尚未返回的描述符。通知详情等其他偏好变更不影响已有接口。
  - **省电策略：** `keep_awake` 与 `idle_minutes` 控制按需待机超时。
  - **显示网络名称**通过 `hide_status_notification` 隐藏详情（默认为 false）。

  手机网络连接的每次变化都会按这些设置检查（`phonehost.Policy.DecideFor`），同时调用 `tsengine.Host.NetworkChanged` 让 Tailscale 立即感知切换，而无需等待其 10 分钟的 Android 轮询兜底。

## Android 上没有的功能

运行方式和特权助手；内核下载和更新（内核随 APK 发布、随 APK 更新）；EasyTier mini；证书；同一台
电脑；托盘；应用自更新。

## 构建

```bash
go tool mygo build -platform android/arm64 .   # build/android/*.apk and *.aab
```

- `libeasytier_ffi.so` 从 `third_party/easytier.json` → `android_bundled`（`v2.7.1`，`easytier-contrib/easytier-ffi`，`cargo build -p easytier-ffi --release --target aarch64-linux-android`）构建，去除符号后放入 `internal/androidvpn/kotlin/src/main/jniLibs/arm64-v8a/`（不提交）。模块的 Gradle 脚本只打包正在构建的 ABI。
- Go 部分需要 `go 1.27.4`（tsnet 的要求）。
- `internal/tsengine` 的测试在设备或模拟器上运行：用
  `GOOS=android GOARCH=arm64 CGO_ENABLED=1 CC=<NDK clang> go test -c ./internal/tsengine` 构建，推送
  该程序，并在 `TMPDIR` 指向可写目录的情况下运行。`TestStartWithoutNetlink` 会禁止进程使用 netlink
  （seccomp 过滤器），因此要单独运行（`-test.run`）；设置 `MYGO_LIVE_TS=1` 时它还会向 Tailscale 请求登录链接。
- 发布签名：`mygo.json` › `android.keystore` 和 `keyAlias`，密码放在
  `MYGO_ANDROID_KEYSTORE_PASSWORD` 和 `MYGO_ANDROID_KEY_PASSWORD`。密钥库与维护者的其他签名材料放在
  一起，从不放进本仓库，也从不重新生成：用其他密钥签名的 APK 无法更新已安装的应用。CI 从 GitHub 机密
  `EASYTIER_MYGO_ANDROID_KEYSTORE`（base64 编码的密钥库）、`EASYTIER_MYGO_ANDROID_KEYSTORE_PASSWORD`、
  `EASYTIER_MYGO_ANDROID_KEY_ALIAS` 和 `EASYTIER_MYGO_ANDROID_KEY_PASSWORD` 中读取它们。
- 复用 Gradle 守护进程时，MyGo 再次构建可能引用已删除的 `mainManifest` 临时路径，Windows 上使用 v1.0.0-beta.14 已复现。可对本次构建进程设置
  `GRADLE_OPTS=-Dorg.gradle.daemon=false -Dorg.gradle.configuration-cache=false`。
