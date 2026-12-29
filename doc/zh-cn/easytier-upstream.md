# EasyTier 上游契约

本文档记录 EasyTier MyGo 所依赖的上游 [EasyTier](https://github.com/EasyTier/EasyTier) 发布包规范、回环 RPC 与 CLI JSON 协议、跨版本配置规则及 Android FFI 原生接口契约。每次升级内置 EasyTier 版本时均需对照复核。

## 发布包与校验

- **版本清单锁定**：记录在 `third_party/easytier.json`（桌面端与 Android 统一使用 `bundled`，仅在 Android 版本独立时可选配置 `android_bundled` 覆盖、跨平台 `tested`、分系统 `tested_by_os`，以及各平台压缩包下载链接与 SHA-256 摘要）。`go run ./tools/deps check` 自动对比 `bundled` 与上游最新稳定版 GitHub Release。
- **压缩包命名与目录结构**：格式为 `easytier-<os>-<arch>-<tag>.zip`（平台为 `linux|macos|windows`，架构为 `x86_64`，ARM64 在 Linux/macOS 下名为 `aarch64`，在 Windows 下名为 `arm64`）。压缩包内含单层顶层目录，存放 `easytier-core`、`easytier-cli` 及本应用不使用的 Web 控制台程序；Windows 压缩包额外附带 `wintun.dll`、`Packet.dll` 与 `WinDivert64.sys`。
- **哈希校验**：`v2.6.4` 通过 GitHub API 的 `assets[].digest` 字段公布各资产的 SHA-256；`v2.7.x` 发布包同时附带独立的 `SHA256SUMS` 校验文件。
- **UPX 预解压优化**：上游发布的 Linux 与 Windows 可执行文件默认经过 UPX 压缩，每次调用 `easytier-cli` 现解压会额外消耗约 250 ms CPU 时间，而预先解压后同一次查询仅需约 3–4 ms。因此 `tools/deps fetch`（构建期）与 `internal/cores`（运行期下载）均使用内置 `upx -d` 自动完成预解压（macOS 发布包未经 UPX 压缩）。
- **版本配套与许可证**：`easytier-core` 与 `easytier-cli` 必须严格成对取自同一发布版本（`v2.6.x` 与 `v2.7.x` 内部管理 RPC 线格式不同）。上游二进制采用 **LGPL-3.0** 许可证。

## 管理 RPC 与 CLI 输出契约

- **只读回环 RPC 观测器（`internal/coreadapter`）**：对已识别的官方 `v2.7.2` 核心（完整版与 mini），每个运行进程配备一个持久观测器，直接在既有回环管理端口上调用 `ShowNodeInfo`、`ListPeer` 与 `ListRoute`，无需每轮轮询派生 CLI 子进程。观测器主动跳过节点原始配置文本，拒绝格式异常或事务号不匹配的响应帧（将格式错误归类为采集器故障），连接失效时仅在下一轮观测开始时重连，运行期版本不匹配时自动切回 `easytier-cli` 采集，并在工作线程停止或替换二进制时关闭连接。
- `easytier-cli -o json node`：返回本机节点信息，其中 `config` 字段包含含 `network_secret` 在内的完整 TOML 文本（守护进程在进入任何缓存或日志前会立即将其抹除）。
- `easytier-cli -o json peer` 与 `-v -o json peer`：普通 `peer` 将字节数和延迟格式化为展示字符串；`-v -o json peer` 返回包含原始数值计数器的路由/连接明细，用于计算实时流量速率。
- **单实例与多实例 JSON 结构**：单实例运行时直接返回目标 JSON 对象；同一 RPC 端口存在多个实例时返回数组 `[{instance_id, instance_name, result}]`（适配器检测到后明确报 `ErrMultiInstance`）。
- **典型错误输出特征**：
  - 守护进程存活但内部实例已退出：`peer` 以退出码 `1` 失败并输出 `no running instances found`。
  - 管理 RPC 端口不可达：首行输出 `Error: failed to get manage client`，正文包含 `Connection refused` 或 `failed to connect to server`。
- `easytier-core --check-config -c FILE`：仅静态解析校验配置文件语法与字段，不绑定监听端口、不创建虚拟网卡，也无需管理员权限。

## v2.6 与 v2.7 跨版本兼容性

桌面端与 Android 统一内置稳定版 `v2.7.2`（`third_party/easytier.json`；`v2.7.1` 通过 `tested_by_os` 在 macOS、Linux 与 Android 上标为已测试）：

- **`v2.6.x` 与 `v2.7.x` JSON 编码兼容**：`v2.7.x` 中 64 位计数器（`rx_bytes`、`latency_us` 等）改用带引号十进制字符串序列化，NAT 类型（`"Symmetric"`）与安全认证等级（`"NetworkSecretConfirmed"`）改用枚举名称字符串而非整数，等于默认值的字段可能直接省略，且 `feature_flag` 为无地址 DERP 叠加路由节点包含非布尔字段 `overlay_owner_peer_id`（`uint32`）。`internal/coreadapter` 同时透明兼容两代编码格式（`coreadapter.Uint64`、`NatType.UnmarshalJSON`、`SecureAuthLevel.UnmarshalJSON`、`FeatureFlags`），并在 `internal/coreadapter/testdata` 中保留 `v2.6.4`、`v2.7.0`、`v2.7.1` 与 `v2.7.2` 的实测夹具。`internal/supervisor` 会将无地址叠加节点（`FeatureFlags.IsOverlay`）排除出设备计数与节点列表，同时保留其环形隧道计数供流量图统计。
- **TOML 配置结构差异**：
  - `[vpn_portal_config]` 拒绝未知键名：`v2.6.x` 使用 `client_cidr`，而 `v2.7.x` 使用 `wireguard_listen`、可选 `wireguard_private_key`、`enabled` 以及具名客户端数组 `[[vpn_portal_config.clients]]`（`name`、`virtual_ip`、`groups`）。
  - `v2.7.x` 支持顶层 `tcp_stun_servers`、`[flags] socket_mark`、`[flags] prefer_peer_relay`、`[[managed_credentials]]`、`derp://` 节点 URI（要求开启安全模式且组网密码不少于 16 字节并包含至少两类字符）以及 `[[port_forward]]` 可选备注字段 `comment`（`configdoc.PortForward.Comment`）。
  - `configdoc.VersionConflicts` 会对照网络所选内核版本提前在配置编辑器顶部提示被拒绝或忽略的字段；点击应用时调用该网络实际所用内核的 `--check-config` 复核。

## EasyTier mini

`EasyTier/easytier-mini`（LGPL-3.0）是同源编译的精简运行时（未压缩体积约 2.4 MB）：

- **发布包与 CLI 配对**：压缩包（`easytier-mini-<os>-<arch>-<tag>.zip`）根目录仅含 `easytier-mini` 本体（Windows 另含 `wintun.dll`），不带专属 CLI。`internal/cores` 会自动下载同标签完整版的 `easytier-cli` 与之配对存放于 `<state>/cores/mini-<tag>/`，支持查询只读管理接口 `node`（无 `config` 字段）、`peer`、`-v peer`、`route` 与 `connector`。
- **命令行参数与固定管理端口**：仅接受 `-c/--config`、`-w/--config-server`、`--machine-id`、`--hostname` 与 `--secure-mode`（不支持 `--check-config` 和 `--rpc-portal`）。管理 RPC 端口硬编码为 `127.0.0.1:15888`，因此每台电脑同一时间只能运行一个 mini 网络。
- **功能子集**：支持 `tcp://` 与 `udp://` 节点/监听、TUN 与 `no_tun`（`smoltcp`）、DHCP、STUN、UDP 打洞与 AES-GCM（ChaCha20 会自动回退为 AES-GCM）；静默忽略其他传输协议、子网代理（`proxy_network`）、出口节点、SOCKS5、端口转发、WireGuard 入口、MagicDNS、UPnP、TCP 打洞与压缩——创建 mini 副本时 `configdoc.StripForMini` 会精准剥离这些不支持项。

## 已验证的引擎特性与运行时投影

- **同机连接需走网卡地址**：同一台主机上的两个 `easytier-core` 实例无法通过回环地址 `127.0.0.1` 完成握手（连接器会将源地址绑定到物理网卡接口），本机多实例联调或测试必须拨号宿主机网卡 IP（`tcp://<网卡IP>:<端口>`）。
- **显式指定管理端口**：未传 `--rpc-portal` 时默认占用 `15888`；supervisor 始终从 `25888` 起显式分配独立管理端口。
- **内置 MagicDNS（`accept_dns`）**：上游内置 MagicDNS 仅在拥有 IPv4 地址的 TUN 网络上启动，拦截虚拟地址 `100.100.100.101:53`、抢占 `127.0.0.1:49813` 并直接改写系统 DNS（Windows 改网卡 `NameServer` 或 NRPT，macOS 写 `/etc/resolver`，Linux 经 D-Bus 设置 `systemd-resolved` 或改写单一上游的普通 `/etc/resolv.conf`），仅返回 TTL 为 1 秒的 `A` 记录。MyGo DNS 启用期间通过运行时投影将 `accept_dns` 设为 `false`，即可禁止其启动内置 DNS 与改动系统设置，而路由表中的节点主机名与 IPv4/IPv6 地址仍照常上报供 MyGo DNS 使用（[dns.md](dns.md)）。
- **出口节点路由与仅限 IPv4 的内置 NAT**：配置 `exit_nodes` 仅让已进入 EasyTier TUN 或 SOCKS5 的非本地流量转发至出口节点，EasyTier 自身不会配置操作系统默认路由（且手写 `routes = ["0.0.0.0/0"]` 在 Windows/Linux 上跃点数极低、在 macOS 上与默认路由冲突，还会导致对端 `proxy_cidrs` 失效）。因此特权模式下由 `internal/exitroute` 统一管理双半段默认路由（`0.0.0.0/1` 与 `128.0.0.0/1`）及 `/32` 物理网关绕行路由。此外，由于上游 EasyTier 内置 NAT 代理（`gateway/{tcp,udp,icmp}_proxy.rs` 与 `gateway/socks5.rs`，上游 issue #2464）会丢弃所有非 IPv4 数据包，EasyTier 全局出口仅下发 IPv4 默认路由，并在本机存在 IPv6 默认路由时提示 `IPv6Bypassed`。
- **融合模式用户态投影与 SOCKS5 半关闭回收**：
  - 在运行时临时配置中投影 `flags.no_tun = true`、`flags.use_smoltcp = true`、`flags.accept_dns = false` 与 `socks5_proxy = "socks5://127.0.0.1:<端口>"`，即可在不改动用户原始 TOML 文档的前提下供 `internal/netmux` 拨号任意虚拟节点与出口目标；同时在 `--no-tun` + `--use-smoltcp` 下，发往本机虚拟 IP 的入站 TCP 连接会原生转发至 `127.0.0.1:<端口>`，使 `samehost.Server`（`127.0.0.1:25880`）保持可达。
  - 上游 EasyTier 的内置 SOCKS5 仅实现了 TCP `CONNECT`（未实现 `UDP ASSOCIATE`，`netmux.TUNBridge` 会将经由 TCP 出口的 UDP 53 端口 DNS 查询透明桥接为 RFC 1035 TCP 53 端口查询）。配合上游停滞半关闭 SOCKS5 连接超时机制，`fsutil.RaiseFileLimit`（`MyGo-Helper/fsutil`）会在守护进程启动时调高文件描述符上限，`netmux`（`relayTCP`）也将收到 `FIN` 后的空闲排空窗口限制在 5 秒内，跨已安装各版本内核提供纵深防护。

## Android 原生动态库（`libeasytier_ffi.so`）

Android 端由 `internal/etffi` 加载基于 `v2.7.2`（16 KB 页对齐）编译的 `easytier-contrib/easytier-ffi`（`aarch64-linux-android`）：

- **导出的 C ABI 函数**：`parse_config`、`run_network_instance`、`set_tun_fd`、`collect_network_infos`、`retain_network_instance`、`get_error_msg` 与 `free_string`。
- **套接字对数据通道**：支持将 `AF_UNIX` `SOCK_DGRAM` 或 `SOCK_SEQPACKET` 套接字一端作为 TUN 描述符传入（每个数据报承载一个完整原始 IP 包，无额外包信息头）。EasyTier 会将其设为非阻塞模式但绝不自行 `close`，文件描述符所有权由 `internal/etffi` 保留至 `retain_network_instance` 确认移除为止。
- **动态缓冲区扩容**：`collect_network_infos` 在达到传入容量上限时会静默截断；`etffi` 每次调用都会释放全部原生字符串，写满容量时自动扩容重试，并将超大异常结果归类为采集错误以免 supervisor 误判为实例退出。
- **挂载 TUN 描述符的时序不变量**：**必须**等待 `collect_network_infos` 首次上报该实例的 `my_node_info` 之后，才能调用 `set_tun_fd`。若在 `run_network_instance` 返回后立即调用 `set_tun_fd`，`Instance::run` 在初始化完监听器后会用空数据汇覆盖早期网卡上下文，导致虽然发出了 `TunDeviceReady` 事件却静默丢弃所有数据包。
- **JSON 字段格式**：`collect_network_infos` 按实例返回 `running`、`error_msg`、`dev_name`、`my_node_info`、`events`、`routes`、`peers` 与 `peer_route_pairs`，其中 IPv4 地址编码为 32 位大端无符号整数（例如 `{"addr": 177211649}` 对应 `10.144.9.1`）。

## 权限模型对比

创建内核 TUN 虚拟网卡在 Windows 上需要管理员权限配合 `wintun.dll`，在 macOS 上需要 `root`（`utun`），在 Linux 上需要 `CAP_NET_ADMIN`；`no_tun = true` 则无需任何特权。与整体提权运行图形界面的上游官方 EasyTier GUI 不同，EasyTier MyGo 始终保持 GUI 非特权运行，将特权网络操作严格收敛在后台服务 `easytier-mygo-svc` 中（[run-modes.md](run-modes.md)）。
