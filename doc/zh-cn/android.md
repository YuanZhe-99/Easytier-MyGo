# Android

Android 应用只有一个进程：界面、守护进程、EasyTier 和 Tailscale 都在其中运行，共用一个 Android
VPN。同一时间最多运行**一个 EasyTier 网络和一个 Tailscale 网络**；可以保存更多网络，连接同一引擎的
第二个网络时会断开第一个。各项在哪里运行过，见 [platform-notes.md](platform-notes.md)。

## 结构

| 部分 | 包 | 作用 |
|---|---|---|
| 宿主 | `internal/phonehost` | 在应用进程中启动一次守护进程，把它和 VPN 连起来，执行手机自己的设置（见下文）。 |
| 守护进程 | `internal/daemon`（宿主类型 `android`） | 与桌面相同的守护进程：文档、健康状态、有限恢复、带回退的应用、MyGo DNS，本地 API 的套接字位于应用的文件目录，只对应用自己的用户开放。没有运行方式、没有特权助手、没有子进程。 |
| EasyTier | `internal/etffi`、`supervisor.NewEasyTierLib` | 用 `dlopen` 打开的 `libeasytier_ffi.so`（EasyTier 的 `easytier-ffi`，LGPL-3.0）；一个实例，名为 `mygo-<网络 ID>`。 |
| Tailscale | `internal/tsengine` | 链接进应用 Go 程序的 Tailscale 引擎（tsnet，BSD-3-Clause），仅 Android 版本；桌面仍使用独立的 `tailscaled`。 |
| VPN | `internal/androidvpn` | 一个 MyGo 原生模块：`VpnService`、它的通知、快捷设置磁贴、VPN 授权、手机的网络连接和始终开启的 VPN 状态（Kotlin）。 |
| 分发器 | `internal/vpnmux` | 持有 VPN 的描述符，把每个数据包发给目标地址所在范围的网络。 |

为什么只有一个进程：Android 12 及以上会限制并杀死应用的子进程，而且一个进程唤醒 CPU 最少。

## 引擎

两个引擎都保留各自的 `supervisor.Engine`，在工作者的 `runner` 后面运行：桌面上是子进程，Android 上
是进程内的库。工作者、健康引擎、修订、确认、回退和恢复都不变。

- **EasyTier。** 修订的文档除了 MyGo 自己的检查外，还用 EasyTier 自己的解析器（`parse_config`）检查，
  然后用 `run_network_instance` 启动。状态、节点和路由来自 `collect_network_infos`，映射成与
  `easytier-cli` 输出相同的快照，所以节点行、流量和健康结论与桌面一致。实例报告自己的节点后，才用
  `set_tun_fd` 接上 socketpair 的 VPN 一端（更早接上会被丢弃；
  [easytier-upstream.md](easytier-upstream.md)）。停止时保留其他实例（`retain_network_instance`）。
  没有这个库时，网络以此为原因失败。
- **Tailscale。** 每个运行中的网络一个 tsnet 服务器，身份与桌面一样保存在网络状态目录的
  `tailscaled.state` 中。它的 LocalAPI 在进程内访问：daemon 使用引擎自己的客户端（没有 socket），所以轻量客户端、
  浏览器登录、退出登录、MyGo DNS、身份备份和出口节点照常工作。引擎的设备是 socketpair 的一端（[tailscale-upstream.md](tailscale-upstream.md)）。日志从不
  上传。节点名称默认为手机的名称（设置 › 关于手机）。
  大多数手机不允许应用使用 netlink，因此 Go 的 `net.Interfaces` 会失败（`route ip+net: netlinkrib:
  permission denied`）；引擎链接了 Tailscale 的 `feature/androidbin`，此时它报告一个网卡，带有内核为
  外发套接字选择的地址。启动失败时，通过节点服务器和设备自己的 `Close` 关闭它们，从不按编号关闭描述符。

## VPN

分发器根据运行中的网络构建接口：

- 地址：每个网络自己的地址，带它的前缀（Tailscale 为 `/10` 和 `/48`，EasyTier 为其网络的前缀），
  这样 Android 会为每个网络的路由选对源地址；
- 路由：Tailscale 的 `100.64.0.0/10` 和 `fd7a:115c:a1e0::/48`、接受时的 tailnet 子网路由、出口节点
  在线时的默认路由；EasyTier 的网络和其节点代理的范围；最长前缀优先；
- DNS：MyGo DNS 的地址 `100.100.100.53`（位于 Tailscale 保留的服务地址段），以及各网络的搜索域；
- MTU 1280；
- 应用：除本应用外的所有应用（这样引擎自己的套接字不用 `protect()` 就走手机的网络连接），以及用户
  设为不经过 VPN 的应用；
- 两个地址族都放行：没有网络路由的地址族（只运行 EasyTier 时的 IPv6）走手机自己的网络连接，否则
  Android 会阻断它。

变化时先建立新接口，再关闭旧接口。没有网络运行时 VPN 停止；在始终开启的 VPN 下（它会重新启动
VPN），改为保留一个只有 MyGo DNS 地址、没有路由的接口。

## DNS

MyGo DNS（[dns.md](dns.md)）与桌面一样在回环端口上运行；它的系统 DNS 就是 VPN（`vpnmux.DNS`）。
分发器把发往 `100.100.100.53` 的 UDP 查询转给它。其他名称发给手机自身网络连接的 DNS 服务器。

## 生命周期

- **VPN 授权。** 连接时，如果 Android 需要（第一次，或其他 VPN 接管之后），会请求 VPN 授权。被拒绝时
  应用会说明，什么也不运行。没有窗口时启动的 VPN（daemon 启动时、磁贴、始终开启）使用已给出的授权
  接管 VPN，否则报告需要打开应用。
- **通知。** VPN 运行时，通知列出已连接的网络（或说明没有连接的网络）并提供“断开”。服务是
  `systemExempted` 类型的前台服务。
- **快捷设置磁贴。** 显示是否有网络在运行及其名称；点按它会全部断开，或者恢复上次“断开”关闭的网络。
  在始终开启的 VPN 下，“断开”保留一个没有路由的接口，而不是停止 VPN（Android 会重新启动它）。
- **始终开启的 VPN。** Android 可能在没有窗口的情况下启动应用（重启后，或用户打开始终开启的 VPN
  时）；守护进程随后启动用户保持连接的网络。这项设置在 Android 的 VPN 设置中更改，应用可以打开它。
- **撤销。** 其他 VPN 接管或用户撤回授权时，所有网络都会关闭。
- **手机自己的设置**，保存在 `<state>/phone.json`：
  - **受信任的 Wi-Fi：** 在用户列出的 Wi-Fi 下（当前 Wi-Fi，或手动输入的名称），网络自动关闭；离开后，
    手机自动关闭的网络会重新打开，除非关闭了“离开后重新连接”（`trusted_stay_off`）。用户手动打开或关闭的
    网络不会被恢复。读取 Wi-Fi 名称需要位置权限，只在添加当前 Wi-Fi 时请求。在始终开启的 VPN 下，网络
    会关闭，但 VPN 保留一个没有路由的接口（否则 Android 会重新启动它），所以钥匙图标和通知仍在；设置中
    会说明这一点。始终开启的 VPN 的锁定模式会在 VPN 不传输流量时屏蔽所有流量，所以设置中会说明两者不能
    同时使用。
  - 每个网络的**仅限 Wi-Fi**：使用移动数据时关闭，回到 Wi-Fi 时打开。
  - **不经过 VPN 的应用**；或者手动写入文件（`inside`）的、唯一使用 VPN 的应用。

  手机网络连接的每次变化都会按这些设置检查（`phonehost.Policy.Decide`）。

## Android 上没有的功能

运行方式和特权助手；内核下载和更新（内核随 APK 发布、随 APK 更新）；EasyTier mini；证书；同一台
电脑；托盘；应用自更新。

## 构建

```bash
go tool mygo build -platform android/arm64 .   # build/android/*.apk and *.aab
```

- `libeasytier_ffi.so` 从固定的 EasyTier 标签构建（`easytier-contrib/easytier-ffi`，
  `cargo ndk -t arm64-v8a build --release`），去除符号后放入
  `internal/androidvpn/kotlin/src/main/jniLibs/arm64-v8a/`（不提交）。模块的 Gradle 脚本只打包正在
  构建的 ABI。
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
- 使用 MyGo v0.11.1 时，如果第一次构建的 Gradle 守护进程仍在运行，第二次构建会失败：它保留了上次
  构建的临时清单路径，Gradle 报告 `mainManifest` 指向不存在的文件。每次构建前运行
  `.mygo/android/gradlew --stop`。
