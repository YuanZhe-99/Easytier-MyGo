# App 组网助手与外部应用接入

**App 组网助手**（`internal/appbridge`，协议标识 `mygo-netbridge/v1`）让其他支持该功能的 MyGo 应用能够直接复用 EasyTier MyGo 当前已连接的 EasyTier 与 Tailscale 网络、统一 `4x4` **节点 ID**、MyGo DNS 域名及跨网服务发现——无需在业务应用内重复建立 P2P 组网，无需业务应用申请管理员权限，且在 Android 上能够与 Clash 等第三方系统 VPN 应用 100% 并存。

## 功能概述

当设备上未安装 EasyTier MyGo 时，各同系列 MyGo 应用均可独立完整工作；而当桌面或手机上运行了开启 **App 组网助手**（默认开启，`Settings.AppBridge`）的 EasyTier MyGo 时：

- **自动去重免重复建网**：对等（P2P）MyGo 应用通过 `MyGo-Network/arbitrator` 将自身配置的 EasyTier 网络与 `bridge.NetworkStatus.PublicNetID` 比对，命中后自动挂起应用内置的 `no_tun` EasyTier 引擎以节省内存、电量与 NAT 端口，同时立即获得所有已连接 Tailscale tailnet 与 `<主机>.<网络>.mygo.internal` 域名的访问能力。每个已连接的 `bridge.NetworkStatus` 均同步通告本机真实虚拟 IP（`SelfIPv4`/`SelfIPv6`）与完整可连主机 FQDN（`MagicDNSDomain` 如 `<主机>.<tailnet>.ts.net` 或 `<主机>.et.net` 以兼容独立 Tailscale/EasyTier 对端，`ScopedDomain` 为 `<主机>.<网络>.mygo.internal` 供 MyGo DNS 对端解析，绝不输出裸域后缀）。
- **纯客户端应用零引擎直通**：纯客户端型 MyGo 应用平时通过 IP / HTTPS URL 直连，检测到 EasyTier MyGo 在线后即可直接经虚拟网卡或用户态通道访问内网 EasyTier 与 Tailscale 服务，自身无需内置任何 P2P 组网引擎。
- **服务发现**通过 `service.register` 登记动态端口。同一应用和服务以最新登记为准。`samehost` 在 TCP 25880 上向通过同网校验的节点通告服务。主机名和平台只供显示，不能据此设置 `SameHostVerified`。

## 统一 4x4 节点 ID

EasyTier MyGo 与所有集成 `github.com/YuanZhe-99/MyGo-Network` 的应用统一计算完全一致的 64 位（16 位小写十六进制）**节点 ID**，标准排版为四组 4 位字符（如 `e4a9 1c08 7b3d 2f10`）：

- **桌面端跨运行方式 100% 一致**：通过 `HMAC-SHA256("mygo/node-id/v1", ...)` 基于操作系统安装指纹派生（Windows 组合 `MachineGuid` 与系统启动盘卷序列号，Linux 读取 `/etc/machine-id`，macOS 组合 `IOPlatformUUID` 与 APFS 数据卷 UUID）。在**免授权**（`HostUser`）、**随界面**与**后台服务**（`HostHelper`）之间切换时，**本机节点 ID** 始终保持不变。
- **Android 端无需更换 APK 签名证书的跨应用双向共识**：每款官方 MyGo Android 应用均导出 `MyGoIdentityProvider`（`${applicationId}.mygo.netid`），通过 `PackageManager.GET_SIGNING_CERTIFICATES` 核验预置的官方多证书活跃 `apkContentsSigners` SHA-256 白名单。同系列应用同时结合 `ACTION_IDENTITY_PROVIDER` 意图检索与已安装包 `*.mygo.netid` Provider 扫描实现双通道发现（兼容不索引 Provider `intent-filter` 的定制 Android ROM），并携带 `(caller_node_id, caller_created_at_ms)` 与 `+5 min` 时钟偏移保护执行**最早时间戳胜出**双向同步，每款应用持久化 `<filesDir>/mygo_node_id.json`（排除出云备份）时始终绑定自身 `ANDROID_ID`。每当 `BridgeService` 鉴权通过或 `MyGoIdentityProvider` 收敛至更早的节点 ID 时，EasyTier MyGo 会即时热更新守护进程、`BridgeService` `Status.NodeID` / `watch`、`samehost` 与 Android 界面中的 `4x4` 节点 ID，无需重启应用。
- **寻址与认证私钥严格分离**：**节点 ID** 仅用于设备寻址与界面展示；融合模式多路径连接分摊所用的 `<state>/computer.json` `Ed25519` 密钥以及各业务应用自身的会话认证密钥（`TLS 1.3`、`Ed25519 + ML-DSA-65`、ECDSA）均始终采用独立的真随机（CSPRNG）私钥。

## 安全与隔离边界

`internal/appbridge` 与 EasyTier MyGo 的管理控制套接字（`ctl.sock`）实施严格的物理与权限隔离：

- **独立 IPC 通信端点**：
  - **桌面端**：监听独立的 `bridge.sock`（特权助手模式下为 `bridge.SystemSocketPath()`，免授权模式下为 `bridge.UserSocketPath()`），通过 `MyGo-Helper/localipc` 校验调用方凭据。在特权助手模式下，`bridge.sock` 允许本机非沙盒桌面用户进程（Windows 中等及以上完整性级别、macOS/Linux 本地有效 UID）安全借用共享网络，而管理端口 `ctl.sock` 依然严格限制为安装操作者与管理员独占。
  - **Android 端**：导出 `com.yuanzhe.easytiermygo.BridgeService`，通过 `Binder.getCallingUid()` + `PackageManager.GET_SIGNING_CERTIFICATES` 对照官方 MyGo 多证书 SHA-256 白名单鉴权（Debug 构建额外支持同签名校验），并完全通过 Binder 传递的 `Os.socketpair(AF_UNIX, SOCK_STREAM)` 文件描述符传输控制与数据流——在 Android 上**绝不开启任何 `127.0.0.1` 本地 TCP 监听端口**。
- **零密钥暴露原则**：`network_secret`、原文 TOML 配置（`NodeInfo.Config`）、`tailscaled.state`、`computer.json` 私钥、Auth Key、登录链接以及原始 `NetKey` HMAC 密钥材料绝不跨越 `mygo-netbridge/v1`；每个网络仅对外公布不可逆的 32 位十六进制公开标识 `netkey.NetKey.PublicID()`（`"mygo-netkey-pub\x00"` 域 SHA-256 摘要）。
- **最小权限操作集**：接入应用仅可执行只读查询（`status`、`peers`、`resolve`、`watch`）、登记与当前连接生命周期绑定的本机服务（`service.register` / `service.unregister`）、申请待机唤醒租约（`lease.acquire` / `lease.release`）以及建立业务数据转发流（`proxy.socks5`、`listen.accept`、`forward`）。任何桥接请求均无法新建、修改或删除网络，也无法改动路由、DNS、出口节点或证书任务。

`watch` 首帧和后续拓扑更新均为 `Full=true` 的完整替换，空节点集合清除旧列表。每次通知共享公共投影，按调用方补充路由信息，复制路径与服务元数据后交付。按 500 毫秒合并变化，忽略单纯 RTT 抖动和本地应用诊断变化。发送失败即结束订阅。若通告了 `watch.capabilities`，只需路由状态的客户端可订阅该操作，不读取节点、不清空节点缓存，也不增加主动轮询需求。已连接应用及租约统计由本地管理接口提供。

`peers` 可按已验证电脑归组。`PeerRecord.Paths` 保留每条路径的网络、地址、域名和该路径验证过的服务。`resolve` 逐路径匹配，不能把一条路径的服务与另一条的地址拼接。节点 ID 或服务未命中时可共享隐式扫描。显式 `Refresh` 按规范化目标合并，完成后冷却 10 秒，最多保留 128 个键。守护进程为一轮分配 1.2 秒，遵守[同机识别](same-computer.md)的重试限制。

## 共享数据面与 Android 无系统 VPN 协同

可选字段 `loopback_tcp_ports` 用逗号列出该网络允许通过原生 IPv4 回环转交的已注册 TCP 端口。只有当前注册的监听器确实能在同一端口接受 IPv4 回环连接时，宿主才能使用这项证据。仅绑定局域网地址的套接字无法接收此类流量。监听器更换或网络策略变化后要重新判断。该字段不授予系统路由或虚拟 `listen.accept` 能力。

注册服务不会向显式配置的 `tcp_whitelist` 添加端口。对于受限网络，请检查现有规则是否允许目标服务端口及同机识别所需的 TCP 25880。桌面标准版 EasyTier 在 `no_tun` 模式下可将虚拟 IPv4 入站流量转交给本机同端口的回环服务，实际交付受核心保护机制及访问规则约束。仅凭注册成功和出站代理可用，无法确认对端能访问该服务。即使连接来自回环地址，也须保留业务认证。

`AppAssistantStatus.Dataplane`（`bridge.Status.Dataplane`）向接入应用指明当前运行方式下访问虚拟网络的数据通道：

| 数据面标识（`AppDataplane`） | 生效场景 | 兄弟应用外出流量路径 | 远端入站虚拟连接投递 |
|---|---|---|---|
| `tun` | 桌面端随界面或后台服务且存在活动虚拟网卡（独立或融合模式） | 直接走操作系统内核虚拟网卡路由（或可选走 `proxy.socks5`） | 经系统虚拟网卡直接送达应用本机监听端口 |
| `userspace_socks5` | 桌面免授权或仅用户态网络 | `proxy.socks5` 的可用协议取决于后端 | 需要引擎转发或其他已确认的入站路径 |
| `android_vpn` | Android 模式 A（`MyGoVpnService` `tun0` 启用；官方 `com.yuanzhe.*` 应用默认纳入 VPN 路由） | `CallerRouted` 为 `true` 时直接走系统 `tun0` 路由；被分应用 VPN 排除时自动走 `proxy.socks5` | 经 `tun0` 直接送达（另挂载本地 `UserspaceStack` 旁路响应 25880 端口） |
| `android_userspace` | Android 模式 B，其他应用可占用系统 VPN | 经 Binder `Os.socketpair` 将 `proxy.socks5` 接入 `UserspaceStack`，支持 TCP 和流内封装的 UDP | `listen.accept` 或登记端口的本地 TCP 转发 |
| `standby` | Android 按需待机 | 匹配的流量或活动租约可按策略请求唤醒 | 休眠期间无法保证入站，详见 [Android](android.md) |
| `off` | App 组网助手已关闭或当前无已连接网络 | 兄弟应用自动使用自身内置 `no_tun` 组网或局域网/公网直连地址 | 由兄弟应用自身直接处理 |

`Dataplane` 和能力列表描述整个中枢。独立模式下有虚拟网卡时，其他网络仍可能需要代理。仅当配置了 `UserspaceStack` 才通告 `listen.accept` 和 `forward`。登记成功不能证明入站可达。每个端口由一个工作线程按代串行绑定和解绑，等待者只接收一次连接或错误。取消、断连和绑定失败会清理相应等待者。 `listen.accept` 仅支持 TCP，保留端口 25880 不接受应用绑定。

融合代理的 UDP 域名缓存仅在单个关联内有效，路由表替换时清空，容量为 64 项，成功缓存 5 秒，失败缓存 1 秒。解析保留网络提示，指定网络没有候选时丢弃报文。TCP 依次尝试候选，非末项最多等待 1.5 秒。普通公网目标可以直连，未解析的 `.mygo.internal` 和 `.local` 子域不走系统兜底。

在 Android 端，**模式 B（`android_userspace`）**彻底解决了 Android 系统仅允许单一 `VpnService` 的限制：手机开启 Clash、Sing-box 或企业 VPN 占用系统 VPN 槽位的同时，其他支持该功能的 MyGo 应用依然能在纯用户态下完整复用 EasyTier MyGo 中的所有 EasyTier 与 Tailscale 网络。

## 按需待机唤醒租约与跨网服务发现

- **无界面后台拉起、防冻结豁免与电池优化引导**：当同系列 Android 应用对 `BridgeService` 调用 `bindService(..., BIND_AUTO_CREATE)` 时，系统会在后台无界面静默启动 EasyTier MyGo Go 核心（`HostImpl.startHeadless`），仅在服务创建时于 10 分钟冷却缓存下触发一次 `MyGoIdentityConsensus.resolve` 节点 ID 对齐（不再于每次 Binder 事务重复执行），且在绑定存续期间自动豁免 Android 12+ 后台应用冻结器（Cached-App Freezer）。Android 端 **App 组网助手** 页面内置电池优化状态卡片，自动检测 `isIgnoringBatteryOptimizations` 并提供带定制 ROM 回退的一键设为无限制按钮，同时提示 HyperOS/MIUI、ColorOS、OriginOS、MagicOS 等定制系统开启**允许自启动**与**允许关联启动**，确保其他 MyGo 应用可稳定从后台唤醒组网助手。
- `watch` 不持有唤醒租约，但完整监视会影响后台健康轮询。仅需被动监听时使用 `watch.capabilities` 和服务登记，传输期间再申请 `lease.acquire`，结束后及时释放。断开会话会清理登记与租约。详见 [Android 电源策略](android.md)。
- **鉴权跨网服务通告**：通过 `service.register` 登记的本机服务仅在 TCP `25880`（`samehost`）询问方提交了合法的同网 `NetKey` HMAC 证明时才予签名返回，并在对端节点行徽标及 `bridge.Resolve` 查询结果中展示。

## 界面与命令行控制

可在桌面端与 Android 端的**设置 › App 组网助手**中集中管理助手开关与查看已接入应用（桌面侧边栏底栏、折叠图标栏、顶部选项卡、有应用接入时的托盘快捷面板以及 Android 首页横幅均提供实时状态指示），也可通过桌面命令行 `easytier-mygo-ctl` 查看和控制：

```bash
easytier-mygo-ctl assistant status                  # Show Node ID, assistant state, dataplane, socket, and connected apps
easytier-mygo-ctl assistant on                      # Enable App Network Assistant (default)
easytier-mygo-ctl assistant off                     # Disable App Network Assistant and close bridge.sock
easytier-mygo-ctl assistant android-userspace on    # Enable Android no-system-VPN coexistence policy
```

## 其他 MyGo 应用开发接入指南

同系列及第三方 MyGo 应用只需引入 MIT 许可的 `github.com/YuanZhe-99/MyGo-Network` 模块即可完成标准接入（无需也不应引入 `Easytier-MyGo` 内部包）：

1. 使用 `nodeid.LocalNodeID()` 读取本机节点 ID，用 `nodeid.ParseTarget(input)` 区分 `4x4` 节点 ID、旧版数字 ID 和直连地址。
2. **连接组网助手与防重复建网（`bridge`、`arbitrator`、`etcores`）**：通过 `bridge.NewDefaultClient()` 查询 `Status`、`Resolve` 与订阅 `Watch`，按需注册本地服务（`RegisterServiceSession`）或保活租约（`AcquireLease`）；对等应用使用 `arbitrator.Arbitrator` 在返回 `DelegatedToHub` 时自动停用自带 `no_tun` EasyTier（仅在 `RunStandalone` 时才通过 `etcores` 按需下载校验共享的官方 `v2.7.2` 内核），纯客户端应用则无需引入独立 EasyTier。
3. **代理网卡净化与三层智能拨号（`netaddr`、`endpoints`、`dialer`）**：自动剔除代理 TUN、虚拟交换机、`198.18.0.0/15` Fake-IP、裸 DNS 域后缀与融合哨兵地址（`100.100.100.1`、`100.100.100.2`、`100.100.100.53`、`fd4d:7947:6f00::/48`、`169.254.53.53`、`127.0.0.153`），按 Tier 1 > Tier 2 > Tier 3 并行竞速，并跨系统 TUN 或 `client.OpenSOCKS5` 透明拨号 TCP 与 UDP：

```go
package appnet

import (
	"context"
	"net"

	"github.com/YuanZhe-99/MyGo-Network/bridge"
	"github.com/YuanZhe-99/MyGo-Network/dialer"
	"github.com/YuanZhe-99/MyGo-Network/nodeid"
)

func DialPeerService(ctx context.Context, targetNodeID string, service string) (net.Conn, error) {
	id, err := nodeid.Parse(targetNodeID)
	if err != nil {
		return nil, err
	}
	client := bridge.NewDefaultClient()
	st, err := client.Status(ctx)
	if err != nil {
		return nil, err
	}
	peers, err := client.Resolve(ctx, bridge.ResolveQuery{
		NodeID:  id,
		Service: service,
	})
	if err != nil || len(peers) == 0 {
		return nil, bridge.ErrUnavailable
	}

	var opener dialer.ProxyConnOpener
	if st.Dataplane == bridge.DataplaneUserspaceSOCKS5 ||
		st.Dataplane == bridge.DataplaneAndroidUserspace ||
		(st.Dataplane == bridge.DataplaneAndroidVPN && !st.CallerRouted) {
		opener = client.OpenSOCKS5
	}
	d := dialer.New(dialer.Config{
		Bridge:        client,
		OpenProxyConn: opener,
		HubDNSAddr:    st.DNSAddr,
	})
	host := peers[0].ScopedDomain
	if host == "" && len(peers[0].IPv4s) > 0 {
		host = peers[0].IPv4s[0]
	}
	return d.DialContext(ctx, "tcp", net.JoinHostPort(host, "443"))
}
```

有关分层拨号与 Android 身份提供程序配置，请参阅 `MyGo-Network` 的 `doc/zh-cn/app-assistant.md`。
