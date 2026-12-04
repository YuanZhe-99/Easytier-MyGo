# Function index

One row per package: its role and the declarations to read first. Declarations carry the Function
Explanation Layer in their Go doc comments (first sentence: purpose; then inputs, returns, side
effects and notes where non-trivial).

| Package | Role | Start with |
|---|---|---|
| `cmd/easytier-mygo` | GUI entry point | `main` |
| `internal/gui` | GUI state, views, tray | `App`, `App.view`, `App.connectLoop`, `App.pane`, `App.sidebar`, `App.settingsSheet`, `App.tourView`, `App.tourSheet`, `computerModel`, `App.peerList`, `App.exitNotes`, `exitFormWarning`, `TitleBarOptions`, `rows`, `settingsHits`, `autoInstallDue`, `App.coreNotes`, `App.miniCopy`, `App.miniReleases`, `friendlyName`, `vendorLogo`, `magicDNSName`, `peerDNSName`, `App.certsPage`, `jobFromDialog`, `App.dnsPage`, `App.dnsDialogView`, `copyNetworks`, `takeIdentity`, `App.tsNotes`, `App.signInView`, `App.tailscalePage`, `App.exitPage`, `App.tsFormView`, `tsForm`, `App.createTailscale`, `tsSummary`, `tsPeerBadges`, `networkIcon`, `App.coreUpdateRows`, `updateStatusText`, `App.checkTailscale`, `routeNotes`, `helperCerts`, `orderPeers`, `formDialogBase`, `coresHold`, `App.coreUpdatesHold`, `App.loadSystemTS`, `systemTSAbout`, `tsSourceAbout`, `App.useHomebrewTS`, `App.computersPage`, `pathAbout`, `App.phoneView`, `App.phoneIsland`, `App.phoneRail`, `App.phoneBack`, `App.phoneHome`, `App.phoneSlot`, `App.phoneConnect`, `App.phoneNetworkScreen`, `App.phoneDevices`, `App.phoneSettings`, `App.phoneAdd`, `App.phoneEdit`, `m3Scheme`, `m3Theme`, `m3Morph` |
| `cmd/easytier-mygo-svc` | Daemon entry point and helper subcommands | `run`, `helperCmd`, `approveCert`, `confirmPurge`, `add-tailscale` in `helperCmd` |
| `cmd/easytier-mygo-ctl` | Local API command-line client | `main`, `runTailscale`, `runTailscaleLogin`, `printAccounts`, `runExit` (`updates`, `auto-update`, `ts-*` in `main`), `overlapLine`, `runComputers` |
| `internal/health` | Health engine | `Engine.Observe`, `Policy`, `DefaultPolicy` |
| `internal/configdoc` | Raw config documents | `Store`, `Extract`, `Changes`, `ApplyValues`, `NewUUID`, `MagicDNSZone`, `ParseExitNodes`, `StripForMini`, `VersionConflicts`, `SetVpnPortal` |
| `internal/coreadapter` | `easytier-cli` wrapper | `CLI`, `KindOf`, `ErrorKind` |
| `internal/tailscaleadapter` | tailscaled LocalAPI client | `Client`, `Client.Status`, `Client.CertPair`, `Client.EditPrefs`, `Client.Start`, `Client.WatchIPNBus`, `Client.DNSConfig`, `KindOf`, `Redact`, `dialPipe`, `pipeExclusiveToMe`, `defaultOwner`, `Client.SignIn`, `SignInOptions` |
| `internal/tsdoc` | Tailscale network documents | `Parse`, `Settings`, `Prefs`, `Holds`, `Template`, `SameControl`, `ControlHost`, `SetHostname` |
| `internal/tsstate` | Tailscale device identity | `Identity`, `Identity.Check`, `Identity.Backup`, `Identity.Export`, `Identity.Import`, `Identity.ClearBackups`, `Identity.Restore`, `Valid`, `Held`, `Identity.Adopt` |
| `internal/systs` | Tailscale's own installation, read only | `Info`, `Detect`, `TUNUp`, `Homebrew`, `cellarVersion`, `appExtension` |
| `internal/tsbuild` | Tailscale built from its tagged source | `Build`, `Env`, `LDFlags`, `FetchGo`, `pickGo`, `Remove` |
| `internal/telemetry` | Rates from counters, curve ring | `Tracker.Observe`, `Ring` |
| `internal/localapi` | Local API protocol and server | `ProtocolVersion`, `Request`, `ExitNodeStatus`, `ExitChoice`, `ExitPage`, `CoreUpdatePolicy`, `CoreUpdateStatus`, `Client.Attach`, `Authorizer`, `DNSRequest`, `Computers`, `PeerComputer` |
| `internal/profiles` | Network store | `Store`, `Profile`, `Engine`, `Profile.EngineKind`, `Store.CreateFor`, `Store.CreateEngine`, `Store.SetTailscaleCore`, `Store.SetExitAutoRoute`, `Store.SetDNSLabel` |
| `internal/exitroute` | OS exit-node route inspection and management | `Manager`, `Manager.Sync`, `Manager.Clear`, `CleanupAll`, `Evaluate`, `NeedsBypass`, `ProbeInternet`, `DefaultBackend` |
| `internal/routemap` | Route overlaps between running networks and local networks | `Find`, `LocalNetworks`, `Network`, `Overlap` |
| `internal/dnsmanager` | MyGo DNS: names, resolver, forwarder, system DNS routing | `Registry`, `Registry.Set`, `Resolver.Resolve`, `Forwarder`, `Server`, `Manager`, `Manager.Run`, `System`, `DefaultSystem`, `Label`, `ReverseZones`, `Cleanup`, `Tailnet`, `Table.tsRouteFor`, `Resolver.forwardTailnet`, `Forwarder.ExchangeDoH`, `splitServers`, `Resolver.upstream` |
| `internal/supervisor` | Per-network worker | `Worker`, `Config`, `Engine`, `Round`, `Worker.check`, `easyTier`, `easyTier.Args`, `easyTier.evaluateExitNode`, `Preflight`, `Worker.runPath`, `Worker.Restart`, `coreLog`, `NewTailscale`, `tailscale.Prepare`, `tailscale.Args`, `tailscale.enforce`, `tailscale.account`, `tailscale.readDNS`, `tailnetDNS`, `observeTSInstance`, `observeTSError`, `probeFlags`, `Worker.SetExitNode`, `tailscale.exitStatus`, `Worker.RollBackBinaries`, `tailscale.RollBack`, `Config.Underlay`, `identityOwner` |
| `internal/daemon` | Host, run-mode decisions, API | `Run`, `Options`, `Daemon.reconcile`, `Daemon.stopWorkers`, `Daemon.miniCopy`, `Daemon.checkMini`, `Daemon.binariesFor`, `Daemon.certNames`, `Daemon.handleCert`, `Daemon.dnsFeed`, `Daemon.projectDNS`, `Daemon.handleDNS`, `Daemon.tailscaleEngine`, `Daemon.checkTailscale`, `Daemon.createNetwork`, `Daemon.handleTailscaleCores`, `Daemon.pinTailscale`, `Daemon.exportIdentity`, `Daemon.tailscaleLogin`, `Daemon.tailscaleLogout`, `Daemon.tailnetSource`, `Daemon.tsResolver`, `hostKey`, `Daemon.loadExit`, `Daemon.migrateExit`, `Daemon.project`, `Daemon.projectExit`, `Daemon.exitPage`, `Daemon.setExit`, `Daemon.applyExit`, `Daemon.runCoreUpdates`, `Daemon.updateEasyTier`, `Daemon.updateTailscale`, `Daemon.confirmUp`, `rollout`, `pickUpdate`, `upVerdict`, `Daemon.decorateOverlaps`, `Daemon.routeNetwork`, `Daemon.localNetworks`, `Daemon.underlayFor`, `updateDue`, `nextUpdate`, `Daemon.runSame`, `Daemon.sameRound`, `Daemon.setSameView`, `Daemon.keepBalancer`, `weight` |
| `internal/helper` | Privileged helper installation and self-update | `Install`, `Uninstall`, `Inspect`, `SelfUpdate`, `installBundle`, `replaceSigned` (macOS) |
| `internal/bundlesig` | Signed app bundles for helper self-update | `Sign`, `Read`, `Bundle`, `SignPackage`, `VerifyPackage` |
| `internal/cores` | EasyTier and Tailscale core manager | `Manager.ReleasesOf`, `Manager.Install`, `Manager.NewestMini`, `Core.Binaries`, `Binaries`, `Manager.TailscaleLatest`, `Manager.TailscaleReleaseOf`, `Manager.InstallTailscale`, `VerifyTailscalePackage`, `Manager.TailscaleCores`, `TailscaleCore`, `Manager.BuildTailscale`, `Manager.BuildToolsSize`, `Manager.RemoveBuildTools`, `Manager.AddHomebrewTailscale`, `Manager.TailscaleNewest`, `MyGoBuildAsset`, `MyGoBuildTag`, `ErrNotBuilt`, `TailscaleCore.Origin` |
| `internal/certmanager` | Private CA, Let's Encrypt through Tailscale, TLS certificates | `Manager`, `Manager.Check`, `GenerateCA`, `ParseCA`, `Issue`, `Decide`, `WriteOutputs`, `RunHook`, `Trust`, `InstallTrust`, `Job`, `Issuer`, `FetchFunc`, `Approve`, `NeedsApproval`, `Options.Active` |
| `internal/samehost` | This computer's ID, the answer that proves an address, asking and probing peers | `Identity`, `LoadIdentity`, `Server`, `Server.Listen`, `Ask`, `Probe`, `EasyTierKey`, `TailscaleKey`, `AllowInbound` |
| `internal/balancer` | The helper's adapter that spreads new connections over a computer's paths | `Start`, `Balancer.Set`, `Routable`, `Balancer.choose`, `Balancer.dialPaths`, `BoundDialer`, `FindInterface`, `Cleanup` |
| `internal/fsutil` | Atomic writes | `WriteFileAtomic`, `WriteJSON` |
| `internal/sdnotify` | systemd notifications, socket activation | `FromEnv`, `Listeners` |
| `internal/version` | Product version | `Version` |
| `third_party` | Embedded EasyTier and Tailscale manifests | `EasyTier`, `EasyTierPlatformName`, `Tailscale`, `TailscaleArch` |
| `tools/deps` | Upstream pins and core download | `check`, `tailscaleCheck`, `update`, `fetch` |
| `tools/tsbuild` | MyGo's macOS builds of Tailscale for release CI | `versions`, `build`, `pack` |
| `tools/checkdocs` | Documentation mirror check | `main` |
