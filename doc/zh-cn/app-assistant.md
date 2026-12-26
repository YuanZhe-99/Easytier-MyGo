# App 组网助手与外部应用接入

**App 组网助手**（`internal/appbridge`，协议标识 `mygo-netbridge/v1`）让其他支持该功能的 MyGo 应用能够直接复用 EasyTier MyGo 当前已连接的 EasyTier 与 Tailscale 网络、统一 `4x4` **节点 ID**、MyGo DNS 域名及跨网服务发现——无需在业务应用内重复建立 P2P 组网，无需业务应用申请管理员权限，且在 Android 上能够与 Clash 等第三方系统 VPN 应用 100% 并存。

## 功能概述

当设备上未安装 EasyTier MyGo 时，各同系列 MyGo 应用均可独立完整工作；而当桌面或手机上运行了开启 **App 组网助手**（默认开启，`Settings.AppBridge`）的 EasyTier MyGo 时：

- **自动去重免重复建网**：对等（P2P）MyGo 应用通过 `MyGo-Network/arbitrator` 将自身配置的 EasyTier 网络与 `bridge.NetworkStatus.PublicNetID` 比对，命中后自动挂起应用内置的 `no_tun` EasyTier 引擎以节省内存、电量与 NAT 端口，同时立即获得所有已连接 Tailscale tailnet 与 `<主机>.<网络>.mygo.internal` 域名的访问能力。每个已连接的 `bridge.NetworkStatus` 均同步通告本机真实虚拟 IP（`SelfIPv4`/`SelfIPv6`）与完整可连主机 FQDN（`MagicDNSDomain` 如 `<主机>.<tailnet>.ts.net` 或 `<主机>.et.net` 以兼容独立 Tailscale/EasyTier 对端，`ScopedDomain` 为 `<主机>.<网络>.mygo.internal` 供 MyGo DNS 对端解析，绝不输出裸域后缀）。
- **纯客户端应用零引擎直通**：纯客户端型 MyGo 应用平时通过 IP / HTTPS URL 直连，检测到 EasyTier MyGo 在线后即可直接经虚拟网卡或用户态通道访问内网 EasyTier 与 Tailscale 服务，自身无需内置任何 P2P 组网引擎。
- **跨网认证服务发现**：接入应用绑定操作系统动态分配的空闲端口并通过 `service.register` 登记（同一 `(AppID, Service)` 的新会话会自动取代旧端口），由 EasyTier MyGo 通过双向鉴权的 TCP `25880` 端口（`samehost`）仅向同一网络的合法成员通告服务信息（[same-computer.md](same-computer.md)）。`bridge.PeerRecord` 同时透传对端原始叠加网主机名（`Hostname`）与归一化平台标识（`Platform`）且绝不伪造 `SameHostVerified`，`bridge.Resolve` 支持通过 `ResolveQuery.Refresh` 对未核验在线对端触发有界 `1.2 s` 按需主动探测。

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

## 共享数据面与 Android 无系统 VPN 协同

`AppAssistantStatus.Dataplane`（`bridge.Status.Dataplane`）向接入应用指明当前运行方式下访问虚拟网络的数据通道：

| 数据面标识（`AppDataplane`） | 生效场景 | 兄弟应用外出流量路径 | 远端入站虚拟连接投递 |
|---|---|---|---|
| `tun` | 桌面端随界面或后台服务且存在活动虚拟网卡（独立或融合模式） | 直接走操作系统内核虚拟网卡路由（或可选走 `proxy.socks5`） | 经系统虚拟网卡直接送达应用本机监听端口 |
| `userspace_socks5` | 桌面端免授权方式（或未启用虚拟网卡的纯用户态网络） | 经 `bridge.sock` 上的 `proxy.socks5` 流转发（对接 `netmux.Proxy` 或单网络拨号器，支持 SOCKS5 TCP `CONNECT` 与 UDP `UDP ASSOCIATE`） | 由引擎用户态端口转发或 `listen.accept` 流送达 |
| `android_vpn` | Android 模式 A（`MyGoVpnService` `tun0` 启用；官方 `com.yuanzhe.*` 应用默认纳入 VPN 路由） | `CallerRouted` 为 `true` 时直接走系统 `tun0` 路由；被分应用 VPN 排除时自动走 `proxy.socks5` | 经 `tun0` 直接送达（另挂载本地 `UserspaceStack` 旁路响应 25880 端口） |
| `android_userspace` | Android 模式 B（开启**无系统 VPN 协同模式**，或被 Clash 等第三方 VPN 抢占 `VpnService` 后自动切换） | 经 Binder `Os.socketpair` 上的 `proxy.socks5` 进入纯内存 gVisor `UserspaceStack` + `netmux.Proxy`（支持 TCP `CONNECT` 与流内长度前缀 `UDP ASSOCIATE`） | `UserspaceStack` 在已注册端口通过显式 `listen.accept` 描述符或针对已注册动态 TCP 服务端口的自动本地转发接收入站连接 |
| `standby` | Android 按需待机（`StateStandby`）且当前无唤醒保活租约 | 首个 `proxy.socks5` 拨号、`tun0` 数据包或 `lease.acquire` 请求自动毫秒级唤醒目标网络 | 应用持有 `lease.acquire` 期间保持实时在线接收入站连接 |
| `off` | App 组网助手已关闭或当前无已连接网络 | 兄弟应用自动使用自身内置 `no_tun` 组网或局域网/公网直连地址 | 由兄弟应用自身直接处理 |

在 Android 端，**模式 B（`android_userspace`）**彻底解决了 Android 系统仅允许单一 `VpnService` 的限制：手机开启 Clash、Sing-box 或企业 VPN 占用系统 VPN 槽位的同时，其他支持该功能的 MyGo 应用依然能在纯用户态下完整复用 EasyTier MyGo 中的所有 EasyTier 与 Tailscale 网络。

## 按需待机唤醒租约与跨网服务发现

- **无界面后台拉起、防冻结豁免与电池优化引导**：当同系列 Android 应用对 `BridgeService` 调用 `bindService(..., BIND_AUTO_CREATE)` 时，系统会在后台无界面静默启动 EasyTier MyGo Go 核心（`HostImpl.startHeadless`），仅在服务创建时于 10 分钟冷却缓存下触发一次 `MyGoIdentityConsensus.resolve` 节点 ID 对齐（不再于每次 Binder 事务重复执行），且在绑定存续期间自动豁免 Android 12+ 后台应用冻结器（Cached-App Freezer）。Android 端 **App 组网助手** 页面内置电池优化状态卡片，自动检测 `isIgnoringBatteryOptimizations` 并提供带定制 ROM 回退的一键设为无限制按钮，同时提示 HyperOS/MIUI、ColorOS、OriginOS、MagicOS 等定制系统开启**允许自启动**与**允许关联启动**，确保其他 MyGo 应用可稳定从后台唤醒组网助手。
- **三级省电生命周期（`Active`、`PassiveInbound`、`StateStandby`）**：单纯绑定 `BridgeService` 或监听 `watch` **不会**阻止 Android 按需待机（`StateStandby`）。需要被动等待电脑端入站连接的服务端型应用在空闲时仅保留 `service.register` 而无需持有 `lease.acquire`，在满足**设置 › App 组网助手 › 后台被连电源策略**（`Policy.InboundPower`：默认**仅 Wi-Fi 或充电时允许后台被连**、**始终允许后台被连**或**空闲一律深度休眠**）时进入零定时器的**二级 `PassiveInbound` 模式**（保持底层组网套接字在线以接收 TCP SYN，同时彻底解除外出 `samehost` 与 supervisor `Collect()` 轮询定时器）。默认策略下处于移动数据且未充电时，空闲网络自动进入**三级 `StateStandby` 深度休眠**，回到 Wi-Fi 或插电时自动恢复二级 `PassiveInbound`；**设置 › App 组网助手**实时展示当前所处层级与原因说明。仅在发生实际传输或交互会话期间才申请 `lease.acquire` 并在结束后立即释放，所有登记与租约均会在套接字 `EOF` 或 Binder `linkToDeath` 时自动清理。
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

1. **统一节点身份与输入解析（`nodeid`、`androidbridge`）**：调用 `nodeid.LocalNodeID()` 获取本机 `4x4` `NodeID`，使用 `nodeid.ParseTarget(input)` 自动区分 `4x4` `NodeID`、旧版 9 位主机兼容 ID（`KindLegacyKyokaiID`）与直连 IP/域名/URL。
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

完整的三层组网架构、Android `MyGoIdentityProvider` 清单配置、旧版 9 位主机 ID 控制端原地自动升级以及三层并行 RTT 探测代码示例，请参阅 `github.com/YuanZhe-99/MyGo-Network` 仓库中的 `doc/zh-cn/app-integration.md`。
