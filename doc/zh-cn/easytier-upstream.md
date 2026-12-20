# EasyTier 上游

本应用依赖的 EasyTier 事实。每条都针对所注明的版本验证过；内置版本变化时要重新核对。

## 发布

- 固定在 `third_party/easytier.json`（桌面端 `bundled`、Android 端 `android_bundled`、全平台 `tested`、按系统区分的 `tested_by_os`、各平台 URL 与 SHA-256）。`go run ./tools/deps check` 将 `bundled` 与最新稳定版比较。
- 资产名：`easytier-<os>-<arch>-<tag>.zip`，os 为 `linux|macos|windows`，arch 为 `x86_64`，以及 Linux/macOS 用 `aarch64`、Windows 用 `arm64`。每个压缩包有一个顶层目录，内含 `easytier-core`、`easytier-cli` 和 Web 控制台二进制（本应用不用）。Windows 包另含 `wintun.dll`、`Packet.dll` 与 `WinDivert64.sys`。
- 校验和：v2.6.4 没有发布校验文件；GitHub API 的 `assets[].digest` 提供 SHA-256。v2.7.0 起有 `SHA256SUMS` 资产。
- **发布的可执行文件经过 UPX 压缩。** 每次启动都要解压，导致每次 `easytier-cli` 调用约耗 250 ms CPU（v2.6.4，Linux x86_64，2026-10-16 实测）；解压后同样的调用约 3 ms，对运行中内核的真实查询（`node`、`-v peer`、`peer`、`route`）约 4 ms。`tools/deps fetch` 会用 `upx -d` 解压。
- `easytier-core` 与 `easytier-cli` 必须来自同一 release；两者的 RPC 客户端在 v2.7.0 发生了变化。
- 许可证：LGPL-3.0。

## CLI 契约（v2.6.4 – v2.7.1）

- `-o json node` 返回节点信息。其 `config` 字段是包含 `network_secret` 的完整 TOML。
- `-o json peer` 返回展示用的行（字节数和延迟是字符串）；`-v -o json peer` 返回带原始计数器的路由/连接对，流量速率依赖它。
- 单实例时 JSON 就是值本身；多实例时是 `[{instance_id, instance_name, result}]`。
- 没有运行实例：`peer` 以 `no running instances found` 失败（退出码 1）。
- RPC 不可达：第一行是 `Error: failed to get manage client`，正文包含 `Connection refused` 或 `failed to connect to server`。
- `service status` 忽略 `-o json`，输出 `Service is running`、`Service is stopped` 或 `Service is not installed`（Windows 上需要管理员权限）。
- `easytier-core --check-config -c FILE` 只解析配置、不启动网络；不检查端口、TUN 或权限。

## v2.7.0 / v2.7.1 中的变化

2026-10-16 用 `v2.7.0-8b7f1f01` 验证，2026-11-21 用 `v2.7.1-0d9c52b1` 验证（上游在 GitHub 上仍将 v2.7.x 标为预发布；因 `v2.7.1` 在 Windows 上出现 WinTun 创建超时回归，桌面端内置内核保持稳定版 `v2.6.4`，同时通过 `tested_by_os` 将 macOS 与 Linux 的 `v2.7.1` 标为已测试，并通过 `android_bundled` 在 Android 内置 `v2.7.1`）：64 位计数器（`rx_bytes`、`latency_us` 等）是带引号的字符串，NAT 类型（`"Symmetric"`）与 `secure_auth_level`（`"NetworkSecretConfirmed"`）是枚举名称，默认值字段会被省略。适配器两种形式都接受（`coreadapter.Uint64`、`NatType.UnmarshalJSON`、`SecureAuthLevel.UnmarshalJSON`）；v2.6.4（桌面内置）、v2.7.0 与 v2.7.1 的夹具都在 `internal/coreadapter/testdata`。

配置方面，依据 v2.7.0 / v2.7.1 源码（`easytier-core/src/config/toml.rs`），并于 2026-10-28 与 2026-11-21 实测核对（实测适配器测试通过；`--check-config` 接受这些文档）：

- `[vpn_portal_config]` 拒绝未知键。`client_cidr`（v2.6）已移除；入口由 `wireguard_listen`、可选的 `wireguard_private_key` 与 `enabled`，以及 `[[vpn_portal_config.clients]]` 中的具名客户端（`name`、带前缀的 `virtual_ip`、`groups`）组成。反过来 v2.6.4 要求 `client_cidr`，因此没有一份入口配置能同时用于两个版本。
- 新增键：`tcp_stun_servers`（顶层）、`[flags] socket_mark`（Linux，需 CAP_NET_ADMIN）、`[flags] prefer_peer_relay` 和 `[[managed_credentials]]`。v2.6.4 会忽略未知的顶层键。
- `--config-server` 必须是完整 URL（`udp://host:22020/TOKEN`）；本应用不传这个参数。
- `configdoc.VersionConflicts` 列出网络所用内核版本会拒绝或忽略的设置；编辑器会显示。应用时用该网络自己的内核运行 `--check-config`。

## EasyTier mini（v2.7.0）

由同一份源码构建的精简客户端，单独发布在 `EasyTier/easytier-mini`（LGPL-3.0）。依据 `easytier-contrib/easytier-mini` 与精简运行时（`compact_runtime_core_host_config`），于 2026-10-28 实测验证：

- 资产：`easytier-mini-<os>-<arch>-<tag>.zip`，平台名相同；文件位于压缩包根目录：只有 `easytier-mini`（Windows 另含 `wintun.dll`），约 2.4 MB，未经 UPX 压缩。GitHub API 提供每个资产的 SHA-256，也有 `SHA256SUMS`。
- 没有自己的 CLI。它的只读管理 RPC 可由同 tag 完整版的 `easytier-cli` 查询 `node`、`peer`、`-v peer`、`route` 与 `connector`；`node` 不含 `config` 字段。内核管理会连同该 CLI 一起安装 mini（`mini-<tag>`）。
- 参数：`-c/--config`、`-w/--config-server`、`--machine-id`、`--hostname`、`--secure-mode`；其他参数一律拒绝。没有 `--check-config`；无法加载的文档会使进程退出。
- 管理端口固定为 `127.0.0.1:15888`（不读取 `--rpc-portal` 与 `rpc_portal`），因此一台电脑只运行一个 mini 进程。
- 支持 `tcp://` 与 `udp://` 的监听地址、映射监听地址和对等节点，TUN 或 `no_tun`（smoltcp）、DHCP、STUN、UDP 打洞与 AES-GCM。它会静默忽略其他 URL 协议、子网代理（`proxy_network`）、出口节点（使用或充当）、SOCKS5、端口转发、WireGuard 入口、公网 IPv6 地址、MagicDNS、KCP 与 QUIC 代理、UDP 广播中继、UPnP、TCP 打洞和压缩；ChaCha20 会回退为 AES-GCM。`configdoc.StripForMini` 正好从副本中移除这些。
- v2.7.0 内核与 mini 节点可通过 TCP 直接互连。

## 已验证的怪癖

- 两个本地内核无法经回环握手：连接器会把源地址绑定到网卡，因此应拨本机网卡地址（`tcp://<iface-ip>:<port>`）。
- 未设置时 `--rpc-portal` 默认 15888；请始终显式指定端口。
- 没有 `--daemon` 式守护时，内核可能活着却没有运行实例；健康检查覆盖了这种情况。
- MagicDNS（v2.6.4 源码，`instance/dns_server`）：设置 `[flags] accept_dns = true` 时，节点会为每条带主机名的路由发布 A 记录 `<hostname>.<zone>`。zone 取 `[flags] tld_dns_zone`，默认 `et.net.`（`DEFAULT_ET_DNS_ZONE`）；主机名按原样使用，因此含空格或点的名称无法构成单个标签。
  - 它只在 TUN 网络有 IPv4 时启动：在网卡流水线中拦截发往虚拟地址 `100.100.100.101` UDP 53 的报文（并加一条 `/32` 路由），每台电脑由最先绑定 `tcp://127.0.0.1:49813` 的内核担任服务器；记录 TTL 为 1 秒，包含本机节点，不发布 AAAA 或 PTR；重名主机的记录会合并到同一名称下；其他名称转发到系统解析器（读取失败时为 `223.5.5.5`、`180.184.1.1`）。v2.6.4 在 Windows 上写入 TUN 适配器的 `NameServer`，在 macOS 上写入 `/etc/resolver/<zone>`，在 Linux 上不改系统 DNS；v2.7.1 在 Linux 上通过 D-Bus 设置 systemd-resolved，在 Windows 上写入 NRPT 规则（v2.6.4、v2.7.1 源码，2026-11-30 核对）。
  - `accept_dns = false` 只是不启动它：主机名和地址仍随路由传播，`node`、`-v peer` 与 `route` 给出相同的数据（MyGo DNS 依赖这一点，[dns.md](dns.md)）。路由的虚拟 IPv6 在 `-v peer` 的 `route.ipv6_addr` 中（v2.6.4 为 `null`，v2.7 没有时省略该字段）。EasyTier mini 未编译 MagicDNS。
- 出口节点（v2.6.4 源码，`peers/peer_manager.rs`、`instance/proxy_cidrs_monitor.rs`、`common/ifcfg/{windows,darwin,netlink}.rs`、`proto/common.proto`）：
  - `exit_nodes` 只在数据包已经进入 TUN 设备（或 VPN 入口 / SOCKS5）后转发非本地流量；EasyTier 本身从不为 `exit_nodes` 安装操作系统默认路由。
  - 仅靠设置 `routes = ["0.0.0.0/0"]` 在桌面系统上仍会失效，因为 EasyTier 在 Windows 上硬编码 metric `9000`、在 Linux 上硬编码优先级 `65535`、在 macOS 上会与现有 `default` 路由冲突，并且还会禁用对端广播的 `proxy_cidrs`。在特权 TUN 模式下，本应用改为托管双半段默认路由（`0.0.0.0/1` 与 `128.0.0.0/1`）并搭配底层对端 `/32` 物理网关绕行路由（`internal/exitroute`）。
  - `PeerFeatureFlag` 协议不会广播 `[flags] enable_exit_node`，因此 CLI 节点查询只能判断出口节点是否在线可达，而端到端转发需要用户主动触发探测（`network.exit-test`）。
  - **EasyTier 内置出口 NAT 不支持 IPv6 出口转发（v2.6.4 源码与实测，2026-12-08；上游 issue #2464）：** 尽管 `peers/peer_manager.rs` 中存在 IPv6 `exit_nodes` 查找路径，但 EasyTier 内置的 `gateway/{tcp,udp,icmp}_proxy.rs` 与 `gateway/socks5.rs` 均仅处理 IPv4（`TcpSocket::new_v4()` / `ipv4.get_version() != 4`），直接丢弃非 IPv4 报文。因此 `internal/exitroute` 仅安装 IPv4 双半段默认路由（`0.0.0.0/1` 与 `128.0.0.0/1`），并在本机存在 IPv6 默认路由时报告 `IPv6Bypassed`。

- 融合模式用户态投影（2026-12-08 在 Windows 11 ARM64 上以 `easytier-core.exe` v2.6.4 实测验证）：
  - 在运行时投影的 TOML 中写入 `flags.no_tun = true`、`flags.use_smoltcp = true`、`flags.accept_dns = false` 以及 `socks5_proxy = "socks5://127.0.0.1:<port>"` 可通过 `--check-config`，使 `netmux` 通过 EasyTier 内置 SOCKS5 服务器经 TCP 访问任意虚拟节点与 `exit_nodes` 互联网目标（保存的原文档保持不变）。需注意 EasyTier 内置 SOCKS5 服务器上游仅支持 TCP CONNECT（不支持 UDP ASSOCIATE；对仅支持 TCP 的出口后端，`netmux.TUNBridge` 会将 UDP 53 端口 DNS 查询透明回退到 RFC 1035 TCP 53 端口转发），且 EasyTier mini 不支持 `socks5_proxy`（在融合模式下保持仅接收）。
  - 在 `--no-tun` + `--use-smoltcp` 下，`easytier-core` v2.6.4 无需任何 `port_forward` 规则即可将到达其虚拟 IP 的入站 TCP 连接自动转发到 `127.0.0.1:<port>`（实测 `10.126.126.2:29201` → `127.0.0.1:29201`），因此监听在 `127.0.0.1:25880` 上的 `samehost.Server` 对 `no_tun` EasyTier 节点上的对端可直接访问。
  - **SOCKS5 半关闭文件描述符泄漏（上游 issue #2930）：** EasyTier 内置 SOCKS5 服务器使用没有半关闭或空闲超时的 `tokio::io::copy_bidirectional`，远端未回发 `FIN` 时套接字可能长期滞留在 `CLOSE-WAIT`/`FIN-WAIT-2`，最终耗尽 `RLIMIT_NOFILE`（`EMFILE`，导致 RPC 端口无响应——在 macOS launchd 默认 256 文件描述符上限下尤为迅速）。为此，daemon 启动时调用 `supervisor.RaiseFileLimit` 提高子进程继承的 `RLIMIT_NOFILE` 上限，且 `netmux`（`relayTCP`）在单侧 `FIN` 后将空闲排空限制在 5 秒内再彻底关闭回环 SOCKS5 连接。此时限也覆盖客户端停止读取导致的反向写入阻塞。只要继续传输数据，就会刷新该连接的期限。

## Android 库（v2.7.1）

从 `android_bundled`（`v2.7.1`）为 `aarch64-linux-android` 构建的 `easytier-contrib/easytier-ffi` 是 Android 上的引擎。已在 arm64 Android 16 模拟器上验证（2026-12-04 首次以 `v2.6.4` 验证；`v2.7.1` 保持相同的 C ABI 符号和 JSON 字段，其带引号的 64 位计数器与枚举名均由 `coreadapter` 兼容解码）：

- C 函数：`run_network_instance`（一份 TOML 文档）、`set_tun_fd`、`collect_network_infos`、`retain_network_instance`、`get_error_msg` 与 `free_string`。release 构建约 21.5 MB。
- `AF_UNIX` socketpair 的一端可作为 TUN，`SOCK_DGRAM` 与 `SOCK_SEQPACKET` 均可。每个数据报一个 IP 包，没有包信息头。EasyTier 会把 fd 设为非阻塞，且从不关闭它。调用方在 `retain_network_instance` 确认移除后才关闭 fd。若停止失败，保留登记和描述符以便重试。
- 随包分发的 Android ARM64 库标识为 `2.7.1-0d9c52b1`。`collect_network_infos` 仅返回已写入的数量，容量不足时会静默截断。缓冲区填满后先释放全部原生字符串再扩容重读。超过收集上限时报告采集错误，避免把快照中遗漏的实例误判为退出。
- **只在实例启动完成后再交出 fd。** fd 一到就会被设置好，但 `Instance::run` 在监听地址与节点管理器启动后会把网卡上下文替换为一个丢弃数据包的占位；在此之前交出的 fd 会被静默丢弃：仍会报告 `TunDeviceReady`，却什么都不读。实例的 `my_node_info` 只有在 `run` 返回后才会出现在 `collect_network_infos` 中，因此以它为信号。`set_tun_fd` 可以再次调用；每次调用都会替换网卡上下文。
- 启动完成后交出：两种 socket 类型下 1,400 字节的 ICMP 回显 50 个全部收到回复，往返约 0.9 ms；在 `run_network_instance` 之后立即交出：一个也没有。
- 该库从不初始化 EasyTier 的日志，并丢弃设置 fd 的结果；失败只会以 `TunDeviceError` 事件出现。`dev_name` 保持为空；就绪事件把设备命名为 `tunfd_<fd>`。
- `collect_network_infos` 为每个实例返回 JSON，含 `running`、`error_msg`、`dev_name`、`my_node_info`、`events`（最新在前，均为 JSON 字符串）、`routes`、`peers`、`peer_route_pairs` 与 `foreign_network_summary`；IPv4 地址是 32 位整数（`{"addr": 177211649}` 即 `10.144.9.1`）。

## 权限

- TUN 需要 CAP_NET_ADMIN（Linux）、root（macOS，`utun`）或管理员权限加 `wintun.dll`（Windows）。`no_tun = true` 不需要任何权限：节点可经虚拟 IP 访问、可做子网代理，但不能主动连接其他节点。
- 官方 EasyTier GUI 会整体提权（pkexec、AuthorizationExecuteWithPrivileges、UAC）并在进程内运行内核。本应用保持 GUI 无特权（[run-modes.md](run-modes.md)）。
