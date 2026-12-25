# 同一台电脑

EasyTier MyGo 为每台设备分配统一的 `4x4` **节点 ID**（如 `e4a9 1c08 7b3d 2f10`），无需手动配对或绑定账号，即可跨单张或多张共同的 EasyTier 与 Tailscale 网络自动识别同样运行 EasyTier MyGo 的对端设备。每个通过加密核验的对端都会在节点行与**设置 › 同一台电脑**中展示其**节点 ID** 及已注册的 MyGo 应用服务徽标；当另一台设备与本机同时共享**两张及以上**活动网络时，其不同虚拟 IP 会自动归并到同一条目下，并在开启**融合模式**时将本机新发起的外出连接按实时延迟与直连权重自动分摊到所有可用路径上。

## 显示名称

**设置 › 同一台电脑**会为识别出的每台对端设备生成清晰易读的分组标题：
- 优先采用用户已配置的自定义别名、Tailscale 管理后台设置的机器名以及保留自定义大小写的设备名。
- 对 `MacBook-Pro.local`、`Mac-mini.local` 这类本地主机名，自动排版为 **MacBook Pro** 与 **Mac mini**；普通多级域名保持原样不变。
- 若两台不同电脑的标题重名，自动附加路径地址加以区分。

这一格式化仅作用于界面分组标题：统一的**节点 ID**、Ed25519 加密所有权签名、电脑密钥 ID、原始主机名、MyGo DNS 域名、路由表以及单机排除开关所使用的 ID 均保持不变，识别协议也不会向远端操作系统索取任何额外信息。

## 电脑 ID

EasyTier MyGo 将确定性设备寻址与多路径加密所有权校验严格分离为两套标识：

- **统一 `4x4` 节点 ID（`MyGo-Network/nodeid`）**：基于操作系统安装指纹（Windows 为 `MachineGuid` + 系统启动盘卷序列号，Linux 为 `/etc/machine-id`，macOS 为 `IOPlatformUUID` + APFS 数据卷 UUID）通过 `HMAC-SHA256("mygo/node-id/v1", ...)` 取前 8 字节（16 位小写十六进制，标准展示为 `e4a9 1c08 7b3d 2f10`）；Android 端则通过 `MyGoIdentityProvider` 在官方同系列 MyGo APK 之间执行绑定 `ANDROID_ID` 的**最早时间戳胜出**共识（[app-assistant.md](app-assistant.md)）。由于派生仅取决于系统安装指纹而非单个守护进程目录，桌面**免授权**（`HostUser`）、**特权助手**（`HostHelper`）、**Android**（`HostAndroid`）以及同机其他 MyGo 应用计算出的**本机节点 ID** 100% 一致，彻底消除了切换运行方式时的身份分裂。
- **Ed25519 加密身份密钥（`<state>/computer.json`）**：每个守护进程首次启动时会在 `<state>/computer.json`（`samehost.LoadIdentity`，权限 `0600`）中通过真随机数（CSPRNG）生成一对 Ed25519 密钥。公钥 SHA-256 前 8 字节（`KeyID`，16 位十六进制）作为融合模式多路径合并与连接分摊的密码学凭据。私钥绝不离开该文件，绝不由 `NodeID` 或硬件序列号派生，也绝不会出现在 API 快照、事件、日志或诊断包中——即便他人获知你的 `MachineGuid` 或 `NodeID`，也绝不可能伪造挑战签名或劫持多路径流量。
- **克隆镜像与备份恢复防护**：`computer.json` 同时校验操作系统机器标识哈希，整盘克隆或虚拟机复制后会自动重新生成新的 Ed25519 密钥对；Windows 与 macOS 叠加系统卷/数据卷标识、Android 将本地 `mygo_node_id.json` 绑定至当前手机 `self_android_id`，同样确保克隆系统或跨手机云备份恢复不会引发 `Node ID` 撞号。

## 自动识别协议

每个运行中的桌面与 Android 守护进程都会在各活动网络的虚拟 IP（以及桌面无虚拟网卡用户态网络转发至回环的 `127.0.0.1`、Android 的 `netmux.UserspaceStack`）上监听 TCP `25880` 端口（`samehost.Port`）。识别采用 3 秒超时、向后兼容的单轮按行 JSON 挑战-应答协议（`mygo-same/1` 及带成员鉴权的 `mygo-same-ext/2` 扩展签名）：

| 询问内容 | 应答内容 |
|---|---|
| 32 字节随机挑战值（nonce）+ 拨号目标虚拟 IP + 可选 `NetKey` 成员 HMAC（`auth`） | 应答方为自己当前拥有该目标虚拟 IP 的每张运行中网络返回：对 `(nonce, 目标 IP, 公钥)` 的 Ed25519 签名、网络成员 HMAC 标签、公钥及主机名；且仅当 `auth` 证明询问方确属同一网络成员时，额外返回以 `ExtSig` 签名的 `4x4` `NodeID` 与本机已注册的兄弟应用 `Services[]` |
| 轻量存活探测包 | 空应答（用于测量该路径的实时往返延迟 RTT） |

- **防转发冒充**：守护进程仅对本机当前运行中网络实际持有的虚拟地址签名。由于签名原文绑定了拨号所到达的确切目标地址，任何中间节点都无法将询问转发给第三台电脑再冒充为自己的身份。
- **双向网络成员校验**：应答证明标签与询问方 `auth` 均使用 `MyGo-Network/netkey` 派生的 HMAC 密钥（EasyTier 网络由冻结运行配置中的 `(network_name, network_secret)` 派生，Tailscale 网络由 tailnet 名称派生）。即使互不相关的网络使用了重叠的虚拟 IP，跨网签名也无法通过校验；未能证明同网成员身份的探测方也无法套取本机的 `NodeID` 或本地 `Services[]` 服务列表。
- **全模式按需探测节奏**：节点身份与本地服务识别在**独立模式**与**融合模式**、**单张网络**与**多张网络**、桌面端与 Android 端均自动工作（最多 8 路并发：新节点上线立即探测，未认证节点按 `5 s → 15 s → 45 s` 渐进退避重试 3 次后停止周期询问，直至节点重连、切换直连或由 `bridge.Resolve` 触发有界 `1.2 s` 按需探测；已认证节点每 60 秒复核一次）。EasyTier 启动副本会自动确保入站 `25880` 端口及已注册的动态 TCP 业务端口可达（Android `SetTunFD` 强制投影 `flags.no_tun = false` 与 `flags.use_smoltcp = false`，桌面独立 `no_tun` 模式投影 `flags.use_smoltcp = true`，并在显式配置了非空 `tcp_whitelist` 时自动合并相关端口）。内部 `25880` 端口通信绝不触发 Android `netmux` 的 `TrackActivity` 活跃计数或唤醒休眠网络。未运行 EasyTier MyGo 的普通节点不会响应 25880 端口，保持原有行为不受影响；返回本机自身公钥的回环连接会被自动忽略。当无已连接网络，或 Android 处于 `StateStandby` 休眠及后台二级 `PassiveInbound` 被动监听时，所有外出 25880 定时器彻底解除，而 `samehost.Server` 依然被动响应远端入站查询。
- **Windows 防火墙规则**：Windows 特权助手在启动时自动添加仅限自身程序路径的入站防火墙规则 `EasyTier MyGo - same computer`（TCP 25880），并在卸载助手时自动清除。

## 多网络路径

每个通过加密校验的 `(电脑, 网络, 虚拟 IP)` 三元组即构成一条**路径**：
- **单网络与多网络设备识别**：只要在至少一条路径上通过验签，节点即填充 `PeerInfo.Computer`（在网络节点行、**设置 › 同一台电脑**底部的**已识别的 MyGo 设备**分区，以及 [App 组网助手](app-assistant.md) 的 `peers` / `resolve` 接口中展示其 `4x4` **节点 ID** 与同系列 MyGo 服务徽标）。
- **多路径同机归并（`>= 2` 条路径）**：由**完全相同的 Ed25519 公钥**证明、在两条及以上路径可达的电脑会进入多路径列表 `Computers.List` 与 `easytier-mygo-ctl computers`，每 10 秒通过 TCP 25880 探测一次（连续两次未响应标记为断开，一次响应即恢复并更新 RTT）。
- **断网平滑保持与权重计算**：某条路径断开后立即标记为不可用并保留 5 分钟，以便访问该虚拟 IP 的连接无缝切换至该电脑其余可用路径，重新上线后须再次通过签名校验才恢复承载流量。可用路径按 `1000 / (RTT毫秒 + 10)` 计算权重（首次采样前按 50 ms 估算，中继路径权重减半），不可用路径权重为 `0`；路径状态变化记录为 `computer`（`path-changed`：`up`、`down`、`gone`）活动事件，绝不触发引擎重启。

## 连接分摊

在**融合模式**下，`internal/netmux` 会将本机新发起的外出连接按权重自动分摊到同一台多网络电脑的所有可用路径上（`Mux.SetComputers`，严格要求 `>= 2` 条路径通过同一把 Ed25519 公钥验签）。在**独立模式**下，对端**节点 ID** 与服务发现照常生效，连接分摊状态则报告 `needs-fusion`。不同网络之间绝不转发任何第三方流量，对端网络原有的访问控制（ACL）依然由目标主机严格执行。

- **统一的融合数据面**：连接分摊直接内建于 `internal/netmux`，在**特权助手单 TUN**（`EasyTier MyGo` / `utun` / `etmygo0`）与**免授权单端口融合代理**（`127.0.0.1:10808`）下体验完全一致；本机应用程序照常访问任一虚拟 IP 或域名即可。
- **按连接选路与无缝故障转移**：每条新建外出 TCP 连接都会解析有序候选路径列表（`RouteTable.ResolveCandidates`，首选由 `ComputerPaths.Pick()` 按权重选出），主路径拨号失败时自动依次故障转移至其余可用路径；连接一旦建立，其整个生命周期固定在同一路径上，绝不拆包乱序。某条路径断开期间，只要同机仍有其他可用路径，融合 TUN 会继续保留该断开地址的 `/32` 或 `/128` 主机路由，应用照常访问原地址即可透明切换。外出 UDP 路由遵循协议安全策略：直接发往在线非 UDP 后端（如 EasyTier）的 UDP 绝不被劫持改道至其他引擎，分摊 UDP 时自动排除仅支持 TCP 的路径，仅在多个支持 UDP 的路径之间按权重分摊与故障转移。远端节点主动向本机发起的入站连接保持在原网络上应答。
- **开关控制**：Beta 阶段连接分摊默认关闭（`Settings.NoBalance` 默认为 `true`）。可在**设置 › 同一台电脑**中全局开启/关闭或单独排除某台电脑，也可使用命令行 `easytier-mygo-ctl computers balance on|off` 与 `easytier-mygo-ctl computers exclude|include <computer-id>`。

## 本地 API

| 请求或字段 | 作用说明 |
|---|---|
| `Info.NodeID`, `Computers.Self`, `Computers.KeyID` | 返回本机跨 `HostUser`、`HostHelper` 与 `HostAndroid` 统一的 16 位十六进制 `NodeID`（`localapi.FormatNodeID` 格式化为 `4x4` 分组）及当前守护进程的 Ed25519 `KeyID` |
| `computers` → `Response.Computers` | 返回 `Self`、`KeyID`、分摊状态（`on`、`off`、`needs-fusion`、`needs-helper`、`unsupported` 或 `error`）、分摊连接数、多路径电脑列表 `List` 以及所有已识别 MyGo 设备 `Peers`（含 `NodeID` 与 `Services[]`） |
| `PeerInfo.Computer` | 附加在所有通过核验的单网络或多网络 MyGo 节点行上（携带 Ed25519 `ID`、统一 `NodeID`、多网络节点共同所在的 `Others` 网络名、`Balanced` 及已注册 `Services[]`） |
| `Settings.NoBalance`, `Settings.NoBalanceComputers` | 全局关闭开关（Beta 期间默认 `true`）及单独排除的 Ed25519 电脑密钥 ID 列表 |
