# 打包与分发

`scripts/build.sh [goos/goarch …]` 串联执行桌面端完整发布构建流水线：

1. 运行 `go run ./tools/deps fetch -platform <goos>-<goarch>` 下载、校验 SHA-256 并解压锁定的 EasyTier 内核与 CLI（Windows 和 Linux 下连同 `upx`）至 `resources/<goos>-<goarch>/bin/`。
2. 以 `CGO_ENABLED=0 -trimpath`（Linux 与 macOS 上的 `easytier-mygo-svc` 额外启用 `-tags with_gvisor`）交叉编译 `easytier-mygo-svc` 与 `easytier-mygo-ctl` 到 `resources/<goos>-<goarch>/bin/`。
3. 当设置了 `EASYTIER_MYGO_SIGNING_KEY` 时，向 `easytier-mygo-svc` 注入 `bundlesig.RequireSigned()` 并生成签名的 `bundle.json` + `bundle.sig`（`tools/sign`），供已安装的特权助手无弹窗校验安装与自更新。
4. 调用 `go tool mygo build` 在 `build/<goos>-<goarch>/` 下生成各平台原生构建产物（GitHub Release 发布阶段由 `.github/scripts/packages.py` 按 `.github/distribution.json` 整理为统一的公开下载文件名；见 [ci-cd.md](ci-cd.md)）：

| 目标平台（`goos/goarch`） | 本地 `build/` 原始产物 | 公开 Release 下载资产名（`.github/distribution.json`） |
|---|---|---|
| **Windows**（`windows/amd64`、`windows/arm64`） | 独立 `.exe` 程序、NSIS 安装器（`easytier-mygo-setup-<version>-<arch>.exe`）、便携版 `.zip` | `easytier-mygo-<version>-windows-<arch>-setup.exe`、`easytier-mygo-<version>-windows-<arch>-portable.zip` |
| **macOS**（`darwin/arm64`、`darwin/amd64`，需在 macOS 主机打包） | 签名的 `EasyTier MyGo.app` 应用包与 `.dmg` 磁盘镜像 | `easytier-mygo-<version>-darwin-<arch>-installer.dmg` |
| **Linux**（`linux/amd64`、`linux/arm64`） | `.deb` 安装包与免 root 的 `.tar.gz` 压缩包 + `install.sh`（`mygo.json` 设置 `linux.webview: false`，仅依赖 GTK 3 与系统托盘库 `libayatana-appindicator3-1`，不依赖 WebKitGTK） | `easytier-mygo_<version>_<arch>.deb`、`easytier-mygo-<version>-linux-<arch>.tar.gz`、`install.sh` |
| **Android（Beta）**（`android/arm64`，通过 `go tool mygo build -platform android/arm64 .` 构建） | `build/android/` 下的签名 `.apk` 与 `.aab`（[android.md](android.md#构建说明)） | `easytier-mygo-<version>-android-arm64.apk` |

当设置了 `MYGO_UPDATER_PRIVATE_KEY` 时，`mygo build` 还会自动从 `doc/en-us/version-history.md` 提取对应版本的更新说明，生成签名的应用内自动更新归档（`easytier-mygo-<version>-<os>-<arch>.tar.gz`）、增量差分包（`easytier-mygo-<old>-to-<version>-<os>-<arch>.delta`）以及文件名跨版本保持稳定的 `update-<os>-<arch>.json` 清单（[ci-cd.md](ci-cd.md)）。

## macOS 代码签名

macOS 发布包使用 Apple Development 证书（`TeamIdentifier=982C6JDNCS`）统一签名。将证书 SHA-1 通过 `MYGO_SIGN` 传给 `scripts/build.sh`，脚本会向 `mygo build -sign` 透传签名参数，对 `.app` 本体、`Contents/Resources` 下的所有二进制及 `.dmg` 镜像启用强化运行时（Hardened Runtime）与可信时间戳签名：

```bash
MYGO_SIGN=<certificate SHA-1> scripts/build.sh darwin/arm64
codesign -dvv "build/darwin-arm64/EasyTier MyGo.app"   # TeamIdentifier=982C6JDNCS
```

使用固定 Team ID 签名后，每次发布都具有一致的指定要求（designated requirement），macOS 在应用升级后会自动保留已授予的系统隐私权限；同时因为 `codesign` 会在打包阶段改写二进制文件，macOS 特权助手不依赖打包前计算的 `bundle.sig`，而是直接通过 `/usr/bin/codesign --verify --strict` 严格校验新二进制是否满足已安装副本的指定要求来完成自更新。未设置 `MYGO_SIGN` 的本地临时（ad-hoc）构建签名仅绑定单次二进制哈希，因此更新助手时会请求一次管理员授权。由于应用未提交 Apple 公证，首次打开浏览器下载的副本前需执行一次 `xattr -dr com.apple.quarantine "/Applications/EasyTier MyGo.app"` 移除隔离属性。

## 内置二进制资源

暂存在 `resources/<goos>-<goarch>/` 下的二进制文件会随应用一起打包，并在运行期通过 `mygo.App.Path(mygo.PathResources)` 定位。该目录（以及 Android 的 `libeasytier_ffi.so`）均属于构建期生成的临时输入，严禁提交到 Git 仓库。

## 开源许可证合规

- **EasyTier MyGo 本体**：采用 **GPL-3.0** 许可证（`LICENSE`）。
- **共用 MyGo 基础模块**：链接 **MIT** 许可的 `MyGo-UI`、`MyGo-Helper` 与 `MyGo-Network`；Android 安装包另包含用于折叠屏姿态检测的 AndroidX Window 1.4.0（**Apache-2.0**）。
- **EasyTier**：随桌面端附带的可执行文件与 Android APK 内置的 `libeasytier_ffi.so` 均遵循 **LGPL-3.0**，所有发行包均附带其许可证全文及 `third_party/easytier.json` 记录的源码地址。
- **Tailscale**：`internal/tailscaleadapter` 中复制的少量协议结构（`LICENSE.tailscale`）以及 Android APK 内嵌的 `tsnet` 引擎均遵循 **BSD-3-Clause**。EasyTier MyGo 与 Tailscale Inc. 无关联关系。
- **[sing-tun](https://github.com/SagerNet/sing-tun)**（及 [sing](https://github.com/SagerNet/sing)）：桌面端可选融合 TUN 网卡后端，遵循 **GPL-3.0-or-later** 许可证（其依赖的 SagerNet `gvisor`、`netlink` 与 `nftables` 分支遵循 **Apache-2.0**）。在 Windows 上，默认 `wireguard-go` 后端与 `sing-tun` 共用特权助手同目录下未经修改的 `wintun.dll`（Wintun 0.14.1，受安装包 `bundle.sig` 签名保护，并由 `sing-tun` 核对对应架构的 SHA-256 摘要），避免加载两份模块导致同一进程内私有命名空间冲突。`scripts/build.sh` 为 Linux 与 macOS 服务程序启用 `with_gvisor` 构建标签以提供可选的混合（`Mixed`）协议栈。
- **Protocol Buffers for Go**（`google.golang.org/protobuf` v1.36.12）：提供 EasyTier RPC 协议解码功能，遵循 **BSD-3-Clause** 许可证（`resources/NOTICE`）。
- **内置 `upx`**（仅 Windows 与 Linux）：遵循带 UPX 例外条款的 **GPL-2.0-or-later**（`upx-COPYING`）。
- **图标与美术资源**：应用主图标源自 [EasyTier-iOS](https://github.com/EasyTier/EasyTier-iOS)（**GPL-3.0-or-later**）；界面线性图标来自 [Lucide](https://lucide.dev)（**ISC**）。所有第三方版权声明汇总于 `resources/NOTICE`。

## 厂商标志

节点列表中展示的设备厂商与系统标志（[gui.md](gui.md#节点行)）均为存放在 `internal/gui/assets/logos/` 下的单色 SVG 矢量文件，在编译期直接嵌入程序（运行期绝不联网拉取）。每个文件的品牌、出处链接、许可证（主要来自 [Simple Icons](https://simpleicons.org/) CC0 1.0 及维基共享资源公有领域简单几何图形）和商标持有人均登记在 `internal/gui/assets/logos/SOURCES.md`，并在 `resources/NOTICE` 中汇总说明。

新增或更新厂商标志的步骤：

1. 从锁定版本的 `simple-icons` 发布包或公有领域来源获取 `24 × 24` 画布、仅含纯几何路径的单色 SVG（`ui.ParseSVG` 禁止 `<text>`、内嵌位图或滤镜元素，颜色由节点行动态着色）。
2. 保存为 `internal/gui/assets/logos/<slug>.svg`（全小写字母数字文件名，不含分隔符）。
3. 在 `internal/gui/assets/logos/SOURCES.md` 中补充文件名、品牌名、来源链接、许可证与商标持有人。
4. 在 `internal/gui/vendorlogo.go` 的 `vendorKeywords` 中登记完整主机名词元映射，并在 `TestVendorLogoName` 中补充用例（`TestVendorLogosParse` 会自动校验所有 SVG 可解析性及词元映射完整性）。

所有商标仅用于指代识别设备制造商；若商标权利人提出移除要求，将立即予以移除。
