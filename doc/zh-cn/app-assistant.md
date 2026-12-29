# App 组网助手与外部应用接入

**App 组网助手**（`internal/appbridge`，协议标识 `mygo-netbridge/v1`）让其他支持该功能的 MyGo 应用能够直接复用 EasyTier MyGo 当前已连接的 EasyTier 与 Tailscale 网络、统一 `4x4` **节点 ID**、MyGo DNS 域名及跨网服务发现——无需在业务应用内重复建立 P2P 组网，无需业务应用申请管理员权限，且在 Android 上能够与 Clash 等第三方系统 VPN 应用 100% 并存。

## 功能概述

当设备上未安装 EasyTier MyGo 时，各同系列 MyGo 应用均可独立完整工作；而当桌面或手机上运行了开启 **App 组网助手**（默认开启，`Settings.AppBridge`）的 EasyTier MyGo 时：

- **自动去重免重复建网**：对等（P2P）MyGo 应用通过 `MyGo-Network/arbitrator` 将自身配置的 EasyTier 网络与 `bridge.NetworkStatus.PublicNetID` 比对，命中后自动挂起应用内置的 `no_tun` EasyTier 引擎以节省内存、电量与 NAT 端口，同时立即获得所有已连接 Tailscale tailnet 与 `<主机>.<网络>.mygo.internal` 域名的访问能力。每个已连接的 `bridge.NetworkStatus` 均同步通告本机真实虚拟 IP（`SelfIPv4`/`SelfIPv6`）与完整可连主机 FQDN（`MagicDNSDomain` 如 `<主机>.<tailnet>.ts.net` 或 `<主机>.et.net` 以兼容独立 Tailscale/EasyTier 对端，`ScopedDomain` 为 `<主机>.<网络>.mygo.internal` 供 MyGo DNS 对端解析，绝不输出裸域后缀）。
- **纯客户端应用零引擎直通**：纯客户端型 MyGo 应用平时通过 IP / HTTPS URL 直连，检测到 EasyTier MyGo 在线后即可直接经虚拟网卡或用户态通道访问内网 EasyTier 与 Tailscale 服务，自身无需内置任何 P2P 组网引擎。
- **鉴权跨网服务发现**：接入应用通过 `service.register` 登记动态监听端口（同一应用与服务以最新登记为准），由 `samehost` 在 TCP `25880` 端口上仅向通过同网成员校验的节点通告；单纯的主机名或平台展示信息绝不会标记为 `SameHostVerified`。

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
- **最小权限操作集**：接入应用仅可执行只读查询（`status`、`peers`、`resolve`、`watch`）、登记与当前连接生命周期绑定的本机服务（`service.register` / `service.unregister`）、申请待机唤醒租约（`lease.acquire` / `lease.release`）以及建立业务数据转发流（`proxy.socks5`、`listen.accept`、`forward`）。任何桥接请求均无法新建、修改或删除网络，也无法改动路由、DNS、出口节点或证书任务；已连接应用明细与租约诊断统计仅在管理接口 `ctl.sock` 上提供。
- **拓扑与能力订阅流（`watch` 与 `watch.capabilities`）**：`watch` 首帧与后续更新均为完整替换快照（`Full=true`，空节点集将清除旧列表）。每次推送共享公共快照投影，按调用方补充路由标记并深拷贝路径与服务元数据，按 500 ms 合并变动并忽略单纯 RTT 抖动与本地应用诊断变化；写入失败即刻终止订阅。仅需感知路由通道状态的客户端可订阅 `watch.capabilities`（当服务端通告该能力时），不拉取节点列表、不清空客户端节点缓存，也不增加后台主动轮询负担。
- **按路径节点解析与刷新预算（`peers` 与 `resolve`）**：`peers` 按已验签电脑归并记录，并在 `PeerRecord.Paths` 中保留各条路径所属网络、虚拟地址、域名及在该路径上验签的服务；`resolve` 严格逐路径匹配，绝不将一条路径的服务与另一条路径的地址交叉拼接。查询 `NodeID` 或服务未命中时可共享一次隐式扫描；显式 `Refresh` 请求按规范化目标合并并发工作（完成后冷却 10 秒，最多跟踪 128 个键，单轮守护进程预算 1.2 秒并遵守[同机识别](same-computer.md)重试上限）。

## 共享数据面与 Android 无系统 VPN 协同

`AppAssistantStatus.Dataplane`（`bridge.Status.Dataplane`）向接入应用指明当前运行方式下访问虚拟网络的数据通道：

| 数据面标识（`AppDataplane`） | 生效场景 | 兄弟应用外出流量路径 | 远端入站虚拟连接投递 |
|---|---|---|---|
| `tun` | 桌面端随界面或后台服务且存在活动虚拟网卡（独立或融合模式） | 直接走操作系统内核虚拟网卡路由（或可选走 `proxy.socks5`） | 经系统虚拟网卡直接送达应用本机监听端口 |
| `userspace_socks5` | 桌面免授权或仅用户态网络 | `proxy.socks5` 的可用协议取决于后端 | 需要引擎转发或其他已确认的入站路径 |
| `android_vpn` | Android 模式 A（`MyGoVpnService` `tun0` 启用；官方 `com.yuanzhe.*` 应用默认纳入 VPN 路由） | `CallerRouted` 为 `true` 时直接走系统 `tun0` 路由；被分应用 VPN 排除时自动走 `proxy.socks5` | 经 `tun0` 直接送达（另挂载本地 `UserspaceStack` 旁路响应 25880 端口） |
| `android_userspace` | Android 模式 B，其他应用可占用系统 VPN | 经 Binder `Os.socketpair` 将 `proxy.socks5` 接入 `UserspaceStack`，支持 TCP 和流内封装的 UDP | `listen.accept` 或登记端口的本地 TCP 转发 |
| `standby` | Android 按需待机 | 匹配的流量或活动租约可按策略请求唤醒 | 休眠期间无法保证入站，详见 [Android](android.md) |
| `off` | App 组网助手已关闭或当前无已连接网络 | 兄弟应用自动使用自身内置 `no_tun` 组网或局域网/公网直连地址 | 由兄弟应用自身直接处理 |

- **全局数据面摘要与虚拟入站流（`listen.accept`）**：`Dataplane` 与顶层能力列表描述整个中枢（桌面独立模式下，某张用户态网络仍可能需要与另一张 TUN 网络并行使用代理）。仅挂载了 `UserspaceStack` 的宿主会通告 `listen.accept` 与 `forward`（`listen.accept` 仅支持 TCP，保留 `25880` 端口供同机识别使用，每个端口由独立工作协程按代次串行绑定与解绑，并在取消、断连或绑定失败时干净回收等待者）。
- **原生回环转交（`loopback_tcp_ports`）与 `tcp_whitelist` 规则**：桌面标准版 EasyTier 在 `no_tun` 模式下可将发往虚拟 IPv4 的入站 TCP 流量转交给本机同端口回环监听器（可选字段 `loopback_tcp_ports` 用逗号列出该网络满足条件的已注册 TCP 端口，仅当业务监听器确实接受 IPv4 回环连接而非仅绑定局域网地址时有效；更换监听器或网络策略后需重新判定，且该字段不代表拥有系统路由或虚拟 `listen.accept` 能力）。服务注册绝不会自动改写显式配置的 `tcp_whitelist`，受限网络需自行放行服务端口及 TCP `25880`。注册成功与出站代理可用本身不代表对端入站一定可达；即使连接来自本机回环地址，业务层也必须保持完整的端到端认证。
- **融合代理域名缓存与拨号时限**：融合代理在单个 UDP 关联内最多缓存 64 条域名解析结果（成功缓存 5 秒、失败缓存 1 秒，路由表替换时立即清空），完整保留网络提示并在指定网络无候选路径时直接丢弃报文。出站 TCP 依次尝试候选路径（非末项超时上限 1.5 秒）；普通公网目标允许直连，而未解析成功的 `.mygo.internal` 与 `.local` 子域绝不回退走系统公共解析。
- **Android 与第三方系统 VPN 无缝并存**：**模式 B（`android_userspace`）**彻底解除了 Android 同一用户仅允许单一 `VpnService` 的限制——手机开启 Clash、Sing-box 或企业 VPN 占用系统 VPN 槽位的同时，所有支持该功能的 MyGo 应用依然能在纯用户态下完整复用 EasyTier MyGo 中的 EasyTier 与 Tailscale 网络。

## 按需待机唤醒租约与跨网服务发现

- **无界面按需拉起与电池优化建议**：通过 `BIND_AUTO_CREATE` 绑定 `BridgeService` 可在不打开界面的情况下拉起组网助手，启动时按 10 分钟冷却间隔调用 `MyGoIdentityConsensus.resolve` 对齐节点 ID 并保持服务进程对客户端可用。建议默认保留系统电池优化以节省电量，仅在后台唤醒或入站投递受阻时再按需申请豁免（[android.md](android.md#生命周期)）。
- **被动监听与按网络唤醒租约（`wake.scoped`）**：`watch` 本身不持有唤醒租约（但完整 `watch` 会维持后台健康轮询）；仅需被动等待连接的应用应组合使用 `watch.capabilities` 与服务注册，在实际业务传输期间再申请 `lease.acquire` 并在结束后立即释放（连接断开会自动清理全部登记与租约）。通告了 `wake.scoped` 的助手支持携带当前状态中 `wake_network_id` 的 `service.register.scoped` 与 `lease.acquire.scoped`，将唤醒范围严格限定在指定网络；指定网络的请求被拒时，客户端绝不得自动升级重试为全局无范围请求。
- **受信任 Wi-Fi 暂停信号（`android.trusted_wifi`）**：Android 上的 `android.trusted_wifi` 能力表示用户选择在当前受信任 Wi-Fi 下暂停手机本地隧道。EasyTier `PublicNetID` 匹配的客户端可同步挂起自带组网引擎并沿用系统路由，但该信号仅传达本机策略状态，不授予访问权限也不承诺远端可达（未收到该能力或网络不匹配时仍按常规仲裁逻辑处理）。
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

有关分层拨号与 Android 身份提供程序配置，请参阅 `MyGo-Network` 的 `doc/zh-cn/app-integration.md`。
