# EasyTier MyGo

A native client for [EasyTier](https://github.com/EasyTier/EasyTier), EasyTier mini, and
[Tailscale](https://tailscale.com) on desktop and Android (Beta), built in Go with
[MyGo](https://github.com/egoist/mygo). A daemon runs the network engines, watches their health,
and recovers local faults without ever overriding what you asked for.

> **0.7.0** · [English documentation](doc/en-us/README.md) · [中文文档](doc/zh-cn/README.md) · [Changes](doc/en-us/version-history.md)
>
> Linux is the primary desktop platform. Windows (x64, ARM64) and macOS have CI smoke tests and
> partial hardware coverage. [Android](doc/en-us/android.md) supports arm64 devices on Android 10
> or later. Android, Fusion mode, Exit node and Same computer retain their Beta labels.
> See the [platform notes](doc/en-us/platform-notes.md) for verification details.

### Tailscale compatibility

EasyTier MyGo uses [LocalAPI v0](doc/en-us/tailscale-upstream.md#localapi-contract), based on
the interface in **Tailscale 1.106.6**. Other versions can work when the required calls, fields
and behavior remain compatible. The path alone gives no guarantee for future releases. Settings
and the CLI show this reference separately from the installed version. Desktop first install
chooses the newest downloadable stable release. Android includes `tsnet`. Package verification,
identity backups and rollback remain in place. EasyTier and EasyTier mini keep their own version checks.

在 **0.7.0** 中，Tailscale 使用 [LocalAPI v0](doc/zh-cn/tailscale-upstream.md#localapi-契约)，接口参考实现为 Tailscale 1.106.6。其他版本只要保留所需调用、字段及行为也可以使用，不能仅凭路径保证未来版本兼容。设置和命令行分别显示接口依据与内核版本。“同一台电脑”优先使用已有别名或设备名，重名时附加路径地址。详见[更新记录](doc/zh-cn/version-history.md)。

## Highlights

- Multiple EasyTier networks, optional EasyTier mini, and **Tailscale** networks (multiple
  tailnets and custom control servers such as Headscale) side by side, each with live traffic, nodes
  and shared subnets.
- **Fusion mode (Beta)**: alongside desktop **Independent mode**, merge any number of EasyTier and
  Tailscale networks (including overlapping subnets) under one unified virtual network — a single
  TUN in privileged desktop modes and on Android, or a single loopback SOCKS5 + HTTP CONNECT proxy in
  No privileges mode — with per-peer host routing, user-ordered network priority, conflict notices
  and DNS disambiguation.
- **MyGo DNS**: one local resolver across all running networks (`<host>.<network>.mygo.internal`,
  EasyTier `*.et.net`, Tailscale `*.ts.net`, split DNS, aliases, forwarding rules, and clean OS DNS
  routing via `systemd-resolved`, Windows NRPT, macOS `/etc/resolver`, or the Android VPN). Optional
  **Handle all DNS** includes pre-route and post-route reachability and loop detection (safely
  stepping back beside other VPNs or TUN proxies), an ordered upstream list keeping dynamic
  **System default DNS** alongside custom plain UDP/TCP, **DoT** (`tls://`) and **DoH** (`https://`)
  servers with loop-free bootstrap, per-server **Direct** vs. independent **Exit node** routing
  (with automatic direct fallback), and four query strategies (**Ordered**, **Strict order**,
  **Parallel**, **Fastest**).
- **Exit nodes (Beta)**: cross-engine exit node selection for the whole computer or phone, with OS
  split-default routing, underlay bypass, and independent per-DNS-server exit routing.
- **Same computer (Beta)**: automatic peer recognition across networks without pairing and weighted
  connection spreading over working paths (in Fusion mode). Settings prefers a peer's existing
  alias or readable device name, formats `MacBook-Pro.local` as **MacBook Pro** and distinguishes
  computers with the same name by their path addresses. Network names and routing stay unchanged.
- **Android (Beta)**: single-process arm64 APK for Android 10+, running any number of EasyTier and
  Tailscale networks under one Android VPN (Fusion mode with `MemTun`), Material Design 3 phone and
  tablet UI, MyGo DNS (`100.100.100.53`), Always-on VPN, Quick Settings tile, Trusted Wi-Fi,
  per-network Wi-Fi only, per-app VPN routing, EasyTier default no-relay toggle, and on-demand
  standby for low battery use.
- **Desktop navigation & appearance**: choose between **Sidebar** and **Top tabs** navigation,
  drag to reorder networks (shared across sidebar, rail and tabs), native macOS title-bar alignment,
  and colored, monochrome, white or custom tray / menu-bar icons.
- A peer list that reads like a device list: friendly names (`macbook-pro` → MacBook Pro), vendor
  logos matched from the hostname, and one-click copy of a peer's IP address or MagicDNS name.
- Three desktop run modes: **No privileges** (`no_tun` networks and userspace Tailscale), **Follow
  GUI** (networks run while the app runs) and **Background service** (networks run from boot).
  Administrator authorization happens once, when the privileged helper is installed — never when
  the app starts.
- A first-run tour that shows what each run mode means for this computer — the virtual device,
  startup and sign-in, staying awake — with animated illustrations; it can be skipped and watched
  again from Settings.
- **Core management**: bundled stable EasyTier core, optional EasyTier mini, Tailscale cores
  (including macOS MyGo builds, Build here, or Homebrew), custom builds, and optional per-engine
  unattended updates with verification and rollback.
- Lossless configuration editing (form or raw TOML) with conflict checks, backups and rollback.
- Health monitoring that tells local faults from outages, with bounded recovery.
- **HTTPS certificates**: private CA for MagicDNS names (renewed in a folder of your choice with
  reload hooks) and Let's Encrypt certificates via Tailscale (`*.ts.net`).
- Signed self-update from GitHub releases on desktop, checked daily (can be turned off) and
  installed only when asked or configured.
- Lives in the tray on desktop; on macOS closing the window also hides the Dock icon.
- English, Simplified Chinese, Traditional Chinese and Japanese.

## Build

Requirements: Go 1.27.5; on Linux a graphical desktop and `libayatana-appindicator3-1` for the tray.

```bash
scripts/build.sh               # this platform: core, daemon, control CLI, then `mygo build`
scripts/build.sh linux/amd64 windows/amd64
go tool mygo build -platform android/arm64 .   # Android APK (Beta; needs libeasytier_ffi.so + NDK)
```

Artifacts land in `build/<goos>-<goarch>/`: on Linux a `.tar.gz` (install with `install.sh`, no
root) and a `.deb`; on Windows an `.exe` and an installer; on macOS an `.app` and a `.dmg`; and on
Android `build/android/easytier-mygo-<version>.apk` (published as
`easytier-mygo-<version>-android-arm64.apk`; building `libeasytier_ffi.so` and release signing are
documented in [doc/en-us/android.md](doc/en-us/android.md)).

Development commands and the dev loop are in [doc/en-us/development.md](doc/en-us/development.md).

## Local HTTPS certificates

EasyTier's MagicDNS names (`laptop.et.net`) have no certificates of their own. The daemon can run a
private certificate authority and keep server certificates current for them; details are in
[doc/en-us/certificates.md](doc/en-us/certificates.md). In the app it is all in Settings ›
Certificates; the same from a terminal:

```bash
# 1. Create the CA (ECDSA P-256, 10 years), or import yours: cert ca-import CA.pem CA-KEY.pem
easytier-mygo-ctl cert ca-generate -cn "Home CA"

# 2. Trust it on this computer; without sudo this prints the exact command to run instead
sudo easytier-mygo-ctl cert trust install -file ~/.local/state/easytier-mygo/certs/ca.crt
#    and export it for phones and other computers
easytier-mygo-ctl cert ca-export home-ca.crt

# 3. A certificate for a network's names plus extra ones, renewed automatically
easytier-mygo-ctl list                       # the network ID
easytier-mygo-ctl cert job-set -id web -network NETWORK-ID \
  -dns '*.laptop.et.net' -ip 192.168.1.20 \
  -out /srv/certs/web -hook 'caddy reload --config /etc/caddy/Caddyfile'
easytier-mygo-ctl cert status
```

The same job as JSON (`easytier-mygo-ctl cert job-set -file web.json`):

```json
{
  "id": "web",
  "network": "NETWORK-ID",
  "dns_names": ["*.laptop.et.net"],
  "ips": ["192.168.1.20"],
  "out_dir": "/srv/certs/web",
  "validity_days": 90,
  "renew_before_days": 30,
  "key_mode": "0640",
  "hook": {
    "enabled": true,
    "command": "caddy reload --config /etc/caddy/Caddyfile",
    "timeout_seconds": 30
  }
}
```

The folder then holds `cert.pem` (the certificate), `fullchain.pem` (certificate + CA) and
`key.pem`. Certificates are valid for 90 days and renewed 30 days before they expire, when the
network's name or address changes, or when the CA changes; the hook runs only after a new
certificate was written. Use them in Caddy with:

```caddyfile
laptop.et.net, grafana.laptop.et.net {
	tls /srv/certs/web/fullchain.pem /srv/certs/web/key.pem
	reverse_proxy 127.0.0.1:3000
}
```

Nginx takes the same files (`ssl_certificate .../fullchain.pem; ssl_certificate_key .../key.pem;`);
for a container, mount the folder read-only and reload with a hook such as `docker restart caddy`.
The hook runs with the daemon's rights. In the privileged helper (Follow GUI and Background service
modes) it runs as administrator, so a folder of your choice and a hook need an administrator's
approval once: the app asks when you save; `cert job-set` prints the command to run.

## Network access

The app itself contacts GitHub (`api.github.com` and `github.com`) when checking for or downloading
EasyTier cores and signed app updates, `pkgs.tailscale.com` when downloading Tailscale cores (plus
`go.dev` / `proxy.golang.org` when building Tailscale from source on macOS), and Let's Encrypt
when issuing certificates. The daily update checks can be turned off in Settings. Vendor logos are
bundled, never fetched. Networks you configure connect wherever their EasyTier or Tailscale
(or custom control server) configuration says, and MyGo DNS forwards other names only to this
computer's own DNS servers or the custom upstream servers (plain, DoT, or DoH) you configure.

## Documentation

- [English documentation](doc/en-us/README.md) · [中文文档](doc/zh-cn/README.md)
- [Architecture](doc/en-us/architecture.md) · [Run modes](doc/en-us/run-modes.md) ·
  [MyGo DNS](doc/en-us/dns.md) · [Android (Beta)](doc/en-us/android.md) ·
  [Platform notes](doc/en-us/platform-notes.md) · [Version history](doc/en-us/version-history.md)

## Acknowledgements

- **[EasyTier](https://github.com/EasyTier/EasyTier)** provides the networking core, CLI, and Android FFI library.
- **[Tailscale](https://tailscale.com)** provides the Tailscale engine and packages (`tsnet` on Android, `tailscaled` on desktop; BSD-3-Clause). EasyTier MyGo is not affiliated with Tailscale Inc.
- **[MyGo](https://github.com/egoist/mygo)** provides the native Go UI framework and tooling.
- **[EasyTier-iOS](https://github.com/EasyTier/EasyTier-iOS)** inspired the interface design; the app
  icon uses its artwork (see [resources/NOTICE](resources/NOTICE)).
- **[Arion](https://github.com/AstraFoundry/Arion)** inspired the first-run tour: its onboarding's
  layout of an illustration beside each step. No code is taken from it.
- **[Lucide](https://lucide.dev)** provides the interface icons (ISC).
- **Vendor logos** come mostly from [Simple Icons](https://simpleicons.org/) (CC0) and Wikimedia
  Commons; each is a trademark of its owner, used only to identify a device's maker (see
  [SOURCES.md](internal/gui/assets/logos/SOURCES.md)).

## License

EasyTier MyGo is licensed under [GPL-3.0](LICENSE). The bundled EasyTier binaries (and `libeasytier_ffi.so`
in the Android APK) are LGPL-3.0, and the Tailscale engine (`tsnet`) embedded in the Android APK is
BSD-3-Clause; distributions include their license text and source location.
