# 函数索引

每个包一行：职责与应先阅读的声明。声明的 Go doc 注释承载 Function Explanation Layer（首句说明用途；不简单的再写输入、返回、副作用和备注）。

| 包 | 职责 | 先看 |
|---|---|---|
| `cmd/easytier-mygo` | GUI 入口 | `main` |
| `internal/gui` | GUI 状态、视图、托盘 | `App`, `App.view`, `App.connectLoop`, `App.pane`, `App.sidebar`, `App.settingsSheet`, `App.tourView`, `App.tourSheet`, `computerModel`, `App.peerList`, `App.exitNotes`, `exitFormWarning`, `TitleBarOptions`, `rows`, `settingsHits`, `autoInstallDue`, `App.coreNotes`, `App.miniCopy`, `App.miniReleases`, `friendlyName`, `vendorLogo`, `magicDNSName`, `peerDNSName`, `App.certsPage`, `jobFromDialog`, `App.dnsPage`, `App.dnsDialogView`, `copyNetworks`, `takeIdentity`, `App.tsNotes`, `App.signInView`, `App.tailscalePage`, `App.exitPage`, `App.tsFormView`, `tsForm`, `App.createTailscale`, `tsSummary`, `tsPeerBadges`, `networkIcon`, `App.coreUpdateRows`, `updateStatusText`, `App.checkTailscale`, `routeNotes`, `helperCerts`, `orderPeers`, `formDialogBase`, `coresHold`, `App.coreUpdatesHold`, `App.loadSystemTS`, `systemTSAbout`, `tsSourceAbout`, `App.useHomebrewTS`, `App.computersPage`, `pathAbout`, `App.phoneView`, `App.phoneIsland`, `App.phoneRail`, `App.phoneBack`, `App.phoneHome`, `App.phoneSlot`, `App.phoneConnect`, `App.phoneNetworkScreen`, `App.phoneDevices`, `App.phoneSettings`, `App.phoneAdd`, `App.phoneEdit`, `m3Scheme`, `m3Theme`, `m3Morph`, `App.loadPhoneVPN`, `App.phoneVPNRows`, `App.phoneVPNSheets`, `App.addTrustedWiFi`, `App.phoneWiFiOnlyRow`, `phoneSheets`, `App.phoneSheetsView`, `App.phonePage`, `App.phoneJoin`, `App.phoneImport`, `App.phoneAddTailscale`, `App.phoneSignIn`, `App.phoneAbout`, `App.connectNetwork`, `signInStage` |
| `cmd/easytier-mygo-svc` | Daemon 入口与助手子命令 | `run`, `helperCmd`, `approveCert`, `confirmPurge`, `add-tailscale` in `helperCmd` |
| `cmd/easytier-mygo-ctl` | 本地 API 命令行客户端 | `main`, `runTailscale`, `runTailscaleLogin`, `printAccounts`, `runExit` (`updates`, `auto-update`, `ts-*` in `main`), `overlapLine`, `runComputers` |
| `internal/health` | 健康引擎 | `Engine.Observe`, `Policy`, `DefaultPolicy` |
| `internal/configdoc` | 原文配置文档 | `Store`, `Extract`, `Changes`, `ApplyValues`, `NewUUID`, `MagicDNSZone`, `ParseExitNodes`, `StripForMini`, `VersionConflicts`, `SetVpnPortal` |
| `internal/coreadapter` | `easytier-cli` 封装 | `CLI`, `KindOf`, `ErrorKind` |
| `internal/tailscaleadapter` | tailscaled LocalAPI 客户端 | `Client`, `Client.Status`, `Client.CertPair`, `Client.EditPrefs`, `Client.Start`, `Client.WatchIPNBus`, `Client.DNSConfig`, `KindOf`, `Redact`, `dialPipe`, `pipeExclusiveToMe`, `defaultOwner`, `Client.SignIn`, `SignInOptions` |
| `internal/tsdoc` | Tailscale 网络文档 | `Parse`, `Settings`, `Prefs`, `Holds`, `Template`, `SameControl`, `ControlHost`, `SetHostname` |
| `internal/tsstate` | Tailscale 设备身份 | `Identity`, `Identity.Check`, `Identity.Backup`, `Identity.Export`, `Identity.Import`, `Identity.ClearBackups`, `Identity.Restore`, `Valid`, `Held`, `Identity.Adopt` |
| `internal/systs` | Tailscale 自己的安装（只读） | `Info`, `Detect`, `TUNUp`, `Homebrew`, `cellarVersion`, `appExtension` |
| `internal/tsbuild` | 用打了标签的源码构建 Tailscale | `Build`, `Env`, `LDFlags`, `FetchGo`, `pickGo`, `Remove` |
| `internal/telemetry` | 由计数器计算速率、曲线环形缓冲 | `Tracker.Observe`, `Ring` |
| `internal/localapi` | 本地 API 协议与服务端 | `ProtocolVersion`, `Request`, `ExitNodeStatus`, `ExitChoice`, `ExitPage`, `CoreUpdatePolicy`, `CoreUpdateStatus`, `Client.Attach`, `Authorizer`, `DNSRequest`, `Computers`, `PeerComputer`, `HostAndroid` |
| `internal/profiles` | 网络存储 | `Store`, `Profile`, `Engine`, `Profile.EngineKind`, `Store.CreateFor`, `Store.CreateEngine`, `Store.SetTailscaleCore`, `Store.SetExitAutoRoute`, `Store.SetDNSLabel` |
| `internal/exitroute` | 操作系统出口节点路由巡检与管理 | `Manager`, `Manager.Sync`, `Manager.Clear`, `CleanupAll`, `Evaluate`, `NeedsBypass`, `ProbeInternet`, `DefaultBackend` |
| `internal/routemap` | 运行中网络之间及与本地网络之间的路由重叠 | `Find`, `LocalNetworks`, `Network`, `Overlap` |
| `internal/dnsmanager` | MyGo DNS：名称、解析器、转发器、系统 DNS 路由 | `Registry`, `Registry.Set`, `Resolver.Resolve`, `Forwarder`, `Server`, `Manager`, `Manager.Run`, `System`, `DefaultSystem`, `Label`, `ReverseZones`, `Cleanup`, `Tailnet`, `Table.tsRouteFor`, `Resolver.forwardTailnet`, `Forwarder.ExchangeDoH`, `splitServers`, `Resolver.upstream` |
| `internal/supervisor` | 每网络 worker | `Worker`, `Config`, `Engine`, `Round`, `Worker.check`, `easyTier`, `easyTier.Args`, `easyTier.evaluateExitNode`, `Preflight`, `Worker.runPath`, `Worker.Restart`, `coreLog`, `NewTailscale`, `TailscaleClient`, `tailscale.Prepare`, `tailscale.Args`, `tailscale.enforce`, `tailscale.account`, `tailscale.readDNS`, `tailnetDNS`, `observeTSInstance`, `observeTSError`, `probeFlags`, `Worker.SetExitNode`, `tailscale.exitStatus`, `Worker.RollBackBinaries`, `tailscale.RollBack`, `Config.Underlay`, `identityOwner`, `runner`, `NewEasyTierLib`, `EasyTierLib`, `TunHost`, `easyTierLib.read`, `routesOf`, `libRunner`, `libRunner.attach`, `TailscaleHost`, `tsRanges`, `tsRunner` |
| `internal/daemon` | 宿主、运行方式判断、API | `Run`, `Options`, `Daemon.tsClient`, `Daemon.reconcile`, `Daemon.stopWorkers`, `Daemon.miniCopy`, `Daemon.checkMini`, `Daemon.binariesFor`, `Daemon.certNames`, `Daemon.handleCert`, `Daemon.dnsFeed`, `Daemon.projectDNS`, `Daemon.handleDNS`, `Daemon.tailscaleEngine`, `Daemon.checkTailscale`, `Daemon.createNetwork`, `Daemon.handleTailscaleCores`, `Daemon.pinTailscale`, `Daemon.exportIdentity`, `Daemon.tailscaleLogin`, `Daemon.tailscaleLogout`, `Daemon.tailnetSource`, `Daemon.tsResolver`, `hostKey`, `Daemon.loadExit`, `Daemon.migrateExit`, `Daemon.project`, `Daemon.projectExit`, `Daemon.exitPage`, `Daemon.setExit`, `Daemon.applyExit`, `Daemon.runCoreUpdates`, `Daemon.updateEasyTier`, `Daemon.updateTailscale`, `Daemon.confirmUp`, `rollout`, `pickUpdate`, `upVerdict`, `Daemon.decorateOverlaps`, `Daemon.routeNetwork`, `Daemon.localNetworks`, `Daemon.underlayFor`, `updateDue`, `nextUpdate`, `Daemon.runSame`, `Daemon.sameRound`, `Daemon.setSameView`, `Daemon.keepBalancer`, `weight`, `Daemon.disconnectSameEngine` |
| `internal/helper` | 特权助手安装与自更新 | `Install`, `Uninstall`, `Inspect`, `SelfUpdate`, `installBundle`, `replaceSigned`（macOS） |
| `internal/bundlesig` | 用于助手自更新的签名应用包 | `Sign`, `Read`, `Bundle`, `SignPackage`, `VerifyPackage` |
| `internal/cores` | EasyTier 与 Tailscale 内核管理 | `Manager.ReleasesOf`, `Manager.Install`, `Manager.NewestMini`, `Core.Binaries`, `Binaries`, `Manager.TailscaleLatest`, `Manager.TailscaleReleaseOf`, `Manager.InstallTailscale`, `VerifyTailscalePackage`, `Manager.TailscaleCores`, `TailscaleCore`, `Manager.BuildTailscale`, `Manager.BuildToolsSize`, `Manager.RemoveBuildTools`, `Manager.AddHomebrewTailscale`, `Manager.TailscaleNewest`, `MyGoBuildAsset`, `MyGoBuildTag`, `ErrNotBuilt`, `TailscaleCore.Origin` |
| `internal/certmanager` | 私有 CA、通过 Tailscale 获取 Let's Encrypt 证书、TLS 证书 | `Manager`, `Manager.Check`, `GenerateCA`, `ParseCA`, `Issue`, `Decide`, `WriteOutputs`, `RunHook`, `Trust`, `InstallTrust`, `Job`, `Issuer`, `FetchFunc`, `Approve`, `NeedsApproval`, `Options.Active` |
| `internal/samehost` | 电脑 ID、证明地址归属的应答、询问与探测节点 | `Identity`, `LoadIdentity`, `Server`, `Server.Listen`, `Ask`, `Probe`, `EasyTierKey`, `TailscaleKey`, `AllowInbound` |
| `internal/balancer` | 特权助手把新连接分摊到一台电脑各条路径上的网卡 | `Start`, `Balancer.Set`, `Routable`, `Balancer.choose`, `Balancer.dialPaths`, `BoundDialer`, `FindInterface`, `Cleanup` |
| `internal/phonehost` | Android：应用进程中的 daemon、VPN、手机自己的设置 | `Start`, `host.applyLoop`, `host.event`, `host.evaluate`, `host.resume`, `Policy`, `Policy.Decide`, `Consent`, `SetPolicy`, `Unpause` |
| `internal/androidvpn` | Android 的 VPN 服务、通知与磁贴（原生模块） | `VPN`, `Config`, `Event`, `Underlying`, `AlwaysOn` |
| `internal/vpnmux` | Android VPN 分发器与 MyGo DNS 地址 | `Mux`, `Mux.Attach`, `Mux.SetRanges`, `Mux.Config`, `Mux.SetVPN`, `Mux.dispatch`, `Mux.answer`, `DNS`, `DNSAddr` |
| `internal/etffi` | Android 上的 EasyTier C 库 | `Open`, `Lib.Run`, `Lib.SetTunFD`, `Lib.Collect`, `Lib.Retain` |
| `internal/tsengine` | Android 上进程内的 Tailscale 引擎 | `Host`, `Host.Start`（经 `feature/androidbin` 不用 netlink 列出网卡）, `Host.Stop`, `pairTun` |
| `internal/fsutil` | 原子写入 | `WriteFileAtomic`, `WriteJSON` |
| `internal/sdnotify` | systemd 通知、socket 激活 | `FromEnv`, `Listeners` |
| `internal/version` | 产品版本 | `Version` |
| `third_party` | 内嵌的 EasyTier 与 Tailscale 清单 | `EasyTier`, `EasyTierPlatformName`, `Tailscale`, `TailscaleArch` |
| `tools/deps` | 上游固定版本与内核下载 | `check`, `tailscaleCheck`, `update`, `fetch` |
| `tools/tsbuild` | 供发布 CI 使用的 Tailscale macOS MyGo 构建 | `versions`, `build`, `pack` |
| `tools/checkdocs` | 文档镜像检查 | `main` |
