# 包与函数索引

每个代码包对应一行：说明该包的核心职责以及阅读代码时应首先查看的关键类型与函数。源码中每个导出声明与重要内部声明均附有函数说明层（Function Explanation Layer）Go 文档注释（首句概括用途，复杂函数依次注明 `Inputs:`、`Returns:`、`Side effects:` 与 `Notes:`）。

| 包路径 | 职责 | 建议首先阅读 |
|---|---|---|
| `cmd/easytier-mygo` | 桌面端与 Android 图形界面入口 | `main`, `startupWindowState` |
| `cmd/easytier-mygo-svc` | 守护进程主入口与特权助手管理子命令 | `run`, `helperCmd`, `approveCert`, `revokeCert`, `renewCert`, `writeErrPipe`, `confirmPurge` |
| `cmd/easytier-mygo-ctl` | 可脚本化的本地 API 命令行客户端 | `main`, `runCmd`, `runTailscale`, `runTailscaleLogin`, `printAccounts`, `runExit`, `runComputers`, `runFusion`, `tailscaleAPIText`, `overlapLine` |
| `internal/version` | 唯一产品版本号与语义化版本比较 | `Version`, `Valid`, `Older`, `Newer` |
| `internal/localapi` | 版本化 JSON IPC 协议、流式会话与对端凭据鉴权 | `ProtocolVersion`, `Request`, `Response`, `IsKnownRequest`, `Client.Attach`, `Client.AttachWith`, `Authorizer`, `Peer.IsAdmin`, `PeerFromContext`, `NetworkMode`, `FusionStatus`, `RouteConflict`, `ExitChoice`, `CoreUpdatePolicy`, `TailscaleContract`, `HostAndroid` |
| `internal/profiles` | 网络配置持久化存储与元数据管理 | `Store`, `Profile`, `Engine`, `Profile.EngineKind`, `Store.CreateFor`, `Store.CreateEngine`, `Store.SetTailscaleCore`, `Store.SetExitAutoRoute`, `Store.SetDNSLabel` |
| `internal/configdoc` | 无损 EasyTier 原文 TOML 文档、修订、备份与区间改写表单投影 | `Store`, `Extract`, `Changes`, `ApplyValues`, `NewUUID`, `MagicDNSZone`, `ParseExitNodes`, `StripForMini`, `VersionConflicts`, `SetVpnPortal` |
| `internal/tsdoc` | Tailscale 网络 TOML 配置解析与受管首选项生成 | `Parse`, `Settings`, `Prefs`, `Holds`, `Template`, `SameControl`, `ControlHost`, `SetHostname` |
| `internal/tsstate` | Tailscale 设备身份（`tailscaled.state`）备份、校验、迁移与 Windows SID 归属过户 | `Identity`, `Identity.Check`, `Identity.Backup`, `Identity.BackupForUpgrade`, `Identity.Restore`, `Identity.Export`, `Identity.Import`, `Identity.ClearBackups`, `Identity.Adopt`, `Valid`, `Held` |
| `internal/systs` | 本机单独安装的官方 Tailscale 客户端只读检测 | `Info`, `Detect`, `TUNUp`, `Homebrew`, `cellarVersion`, `appExtension` |
| `internal/tsbuild` | 在隔离环境中从官方标签源码编译 `tailscaled` 与 `tailscale` | `Build`, `Env`, `LDFlags`, `FetchGo`, `pickGo`, `Remove` |
| `internal/health` | 无副作用的健康状态判定与有限恢复预算引擎 | `Engine.Observe`, `Engine.BeginRecovery`, `Policy`, `DefaultPolicy` |
| `internal/telemetry` | 字节计数器速率差分与带序号的环形流量曲线缓冲 | `Tracker.Observe`, `Ring` |
| `internal/coreadapter` | 类型化的 `easytier-cli` JSON 输出封装与错误分类 | `CLI`, `KindOf`, `ErrorKind`, `Uint64`, `NatType`, `SecureAuthLevel`, `FeatureFlags` |
| `internal/tailscaleadapter` | `tailscaled` LocalAPI v0 HTTP 客户端、登录流与敏感信息脱敏 | `LocalAPIVersion`, `ReferenceVersion`, `Client`, `Client.Status`, `Client.Prefs`, `Client.EditPrefs`, `Client.Start`, `Client.SignIn`, `Client.WatchIPNBus`, `Client.DNSConfig`, `Client.DERPMap`, `Client.CertPair`, `KindOf`, `Redact`, `dialPipe`, `pipeExclusiveToMe` |
| `internal/cores` | EasyTier、EasyTier mini 与 Tailscale 内核版本安装与校验管理 | `Manager.ReleasesOf`, `Manager.Install`, `Manager.NewestMini`, `Core.Binaries`, `validCoreTag`, `Manager.TailscaleLatest`, `Manager.TailscaleReleaseOf`, `Manager.InstallTailscale`, `VerifyTailscalePackage`, `Manager.TailscaleCores`, `Manager.TailscaleNewest`, `Manager.BuildTailscale`, `Manager.AddHomebrewTailscale` |
| `internal/supervisor` | 单网络工作线程生命周期、健康探针、30 秒应用确认回滚及桌面/Android 引擎驱动 | `Worker`, `Config`, `Engine`, `Worker.Binary`, `Worker.SetBinaries`, `Worker.RollBackBinaries`, `Worker.SetIdle`, `Worker.Sleep`, `Worker.Wake`, `Worker.Underlay`, `Worker.SetExitNode`, `RaiseFileLimit`, `CleanupOrphans`, `Preflight`, `LibPreflight`, `NewTailscale`, `NewEasyTierLib` |
| `internal/daemon` | 宿主协调器：权限与网络模式、内核自动更新、DNS/证书/出口/同机联动及 API 处理 | `Run`, `Options`, `Daemon.reconcile`, `Daemon.stopWorkers`, `Daemon.isFusion`, `Daemon.ensureFusionMux`, `Daemon.syncFusionExit`, `Daemon.setExit`, `Daemon.underlayFor`, `Daemon.runCoreUpdates`, `rollout`, `upVerdict`, `Daemon.handleDNS`, `Daemon.handleCert`, `Daemon.runSame`, `Daemon.setSameView`, `peerLabel` |
| `internal/netmux` | 融合多网络三层数据包分发器、无状态 NAT、桌面 TUN/代理桥接、Android 待机唤醒与同机连接分摊 | `Mux`, `RouteTable`, `RouteTarget`, `RouteTable.ResolveCandidates`, `RouteConflict`, `PacketLink`, `FDLink`, `SOCKS5Dialer`, `Proxy`, `TUNBridge`, `StartTUNBridge`, `Mux.AttachLink`, `Mux.AttachDialer`, `Mux.fromIngress`, `Mux.fromBackend`, `Mux.answerDNS`, `Mux.SetPriority`, `Mux.SetComputers`, `Mux.Sleep`, `Mux.Ready`, `natTable`, `flowTracker` |
| `internal/exitroute` | 带恢复日志的双半段默认路由（`0.0.0.0/1`、`128.0.0.0/1`）、物理网关 `/32` 绕行路由与出口连通性探测 | `Manager`, `Manager.Sync`, `Manager.Clear`, `Manager.persist`, `Manager.reconcileBypasses`, `BypassRoute.matches`, `LoadAll`, `CleanupStates`, `CleanupAll`, `Evaluate`, `NeedsBypass`, `ProbeInternet`, `DefaultBackend` |
| `internal/routemap` | 运行中 TUN 网络与本机物理局域网之间的 CIDR 路由重叠只读检测 | `Find`, `LocalNetworks`, `Network`, `Overlap` |
| `internal/dnsmanager` | MyGo DNS 名称注册表、UDP/TCP/DoT/DoH 转发器、查询策略、直连/出口分流与系统 DNS 接入 | `Manager`, `Manager.Run`, `Manager.stopAs`, `Manager.ResolveHost`, `Manager.checkAllPre`, `Manager.checkAllPost`, `Registry`, `Resolver.Resolve`, `Forwarder`, `Forwarder.ExchangeGroups`, `UpstreamEntry`, `UpstreamStrategy`, `BindDirectDial`, `DefaultSystem`, `DefaultUpstreams`, `Cleanup` |
| `internal/certmanager` | 内置私有 CA、Tailscale Let's Encrypt 证书获取、原子续期、信任库安装与受审批 Hook | `Manager`, `Manager.Check`, `Manager.checkAs`, `GenerateCA`, `ParseCA`, `Issue`, `Decide`, `WriteOutputsVerified`, `Hook.Validate`, `RunHookWithOptions`, `Approve`, `RevokeApproval`, `NeedsApproval`, `Trust`, `InstallTrust` |
| `internal/samehost` | Ed25519 电脑身份及 TCP 25880 端口地址所有权证明与延迟探测协议 | `Identity`, `LoadIdentity`, `Server`, `Server.Listen`, `Ask`, `Probe`, `EasyTierKey`, `TailscaleKey`, `AllowInbound` |
| `internal/helper` | 系统级特权助手安装、检查、卸载与签名校验自更新 | `Install`, `Uninstall`, `Inspect`, `SelfUpdate`, `SvcPath`, `helperSpec`, `installBundle`, `replaceSigned` |
| `internal/bundlesig` | Ed25519 与可选 ML-DSA-65 构建包/安装包签名校验及可执行架构核验 | `Verifier`, `Sign`, `Read`, `Bundle`, `AllowedFile`, `RequireSigned`, `VerifyExecutablePlatform`, `SignPackage`, `VerifyPackage` |
| `internal/sdnotify` | Linux `systemd` 就绪状态通知与套接字激活描述符读取 | `FromEnv`, `Listeners` |
| `internal/phonehost` | Android 进程内守护进程控制器、VPN 生命周期协调与手机链路/省电策略 | `Start`, `BeginManual`, `StopAll`, `host.applyLoop`, `host.idleLoop`, `host.wakeLoop`, `host.handleEvent`, `host.recordStop`, `Policy`, `Policy.DecideFor`, `Policy.ShouldSleep`, `SetPolicy`, `Unpause`, `Consent` |
| `internal/androidvpn` | 基于 Kotlin 的 Android `VpnService`、通知、快捷设置磁贴与开机/会话恢复模块 | `VPN`, `VPN.Prepared`, `VPN.StartService`, `VPN.SetAutoStart`, `VPN.SetStatusNotification`, `VpnBootstrapReceiver`, `VpnSessionService`, `VpnHub.desired`, `VpnHub.restore`, `Config`, `Event` |
| `internal/etffi` | Android 端 `libeasytier_ffi.so` 原生动态库 `dlopen` 封装 | `Open`, `Lib.Run`, `Lib.SetTunFD`, `Lib.Collect`, `Lib.Retain`, `ParseConfig` |
| `internal/tsengine` | Android 进程内 Tailscale `tsnet` 引擎与零系统调用 `MemTun` 数据桥 | `Host`, `Host.StartLink`, `Host.Stop`, `Host.NetworkChanged`, `MemTun` |
| `MyGo-Helper/fsutil` | 基于 `os.Root` 的原子写入、防符号链接有界读取、受信任系统二进制解析与管理员 ACL 校验 | `WriteFileAtomic`, `WriteFileAtomicInRoot`, `ReadRegularFileLimited`, `ReadRegularFileInRoot`, `WriteJSON`, `ResolveRealPath`, `IsReparseOrSymlink`, `SystemBin`, `TrustedPATH`, `VerifyAdminOnlyPath`, `LockDownAdminDir`, `LockDownSocketFile` |
| `internal/gui` | 响应式桌面与 Android 界面、窗口外壳、配置表单、设置面板、首次引导与托盘快捷面板 | `App`, `appSignals`, `trayPanelSignals`, `App.initSignals`, `App.syncSignals`, `App.view`, `App.sidebar`, `App.topTabsView`, `App.pane`, `App.settingsSheet`, `App.fusionSettingsSection`, `App.tourView`, `App.peerList`, `peerPathChip`, `App.certsPage`, `App.dnsPage`, `App.tailscalePage`, `App.exitPage`, `App.computersPage`, `computerTitles`, `App.trayPanelView`, `App.phoneView`, `App.phoneHome`, `App.phoneSettings`, `App.savePhonePolicies` |
| `third_party` | 内嵌的 EasyTier 与 Tailscale 版本清单 | `EasyTier`, `Manifest.BundledFor`, `Manifest.SourceFor`, `Manifest.IsTested`, `Tailscale`, `TailscaleArch` |
| `tools/deps` | 上游版本检查、锁定清单更新与内置内核下载工具 | `check`, `tailscaleCheck`, `tailscaleUpdate`, `update`, `fetch`, `newerTag` |
| `tools/sign` | CI 发布构建包与安装包清单密钥生成及签名命令行工具 | `main`, `keygen`, `sign` |
| `tools/tsbuild` | CI 专用的 macOS 独立 Tailscale 编译与打包发布工具 | `versions`, `build`, `pack` |
| `tools/checkdocs` | `doc/en-us` 与 `doc/zh-cn` 双语文档镜像结构一致性检查工具 | `main`, `read` |
