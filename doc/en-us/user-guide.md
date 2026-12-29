# User Guide

This guide walks through installing EasyTier MyGo, choosing a run mode, connecting EasyTier and Tailscale networks, setting up DNS and exit nodes, issuing local HTTPS certificates, and controlling the daemon from the command line.

## 1. Installation

Download the release package for your platform from [GitHub Releases](https://github.com/YuanZhe-99/Easytier-MyGo/releases):

| Platform | Package | Installation |
|---|---|---|
| **Windows** (x64, ARM64) | `easytier-mygo-<version>-windows-<arch>-setup.exe` or `.zip` | Run the installer for a standard installation, or extract the portable `.zip` into a folder you control. |
| **macOS** (Apple silicon, Intel) | `easytier-mygo-<version>-darwin-<arch>-installer.dmg` | Open the `.dmg` and drag **EasyTier MyGo** into `/Applications`. |
| **Linux** (x64, ARM64) | `.deb` or `.tar.gz` | Run `sudo apt install ./easytier-mygo_<version>_<arch>.deb`, or unpack the `.tar.gz` and run `./install.sh` (installs under `~/.local` without root). Install `libayatana-appindicator3-1` if your desktop uses StatusNotifier tray icons. |
| **Android (Beta)** (ARM64, Android 10+) | `easytier-mygo-<version>-android-arm64.apk` | Open the APK on your device and allow installation. |

### macOS Gatekeeper Note

macOS release builds are signed with an Apple Development certificate rather than notarized through Apple's App Store distribution pipeline. If macOS says the downloaded app cannot be verified on first open, clear its quarantine attribute in Terminal:

```bash
xattr -dr com.apple.quarantine "/Applications/EasyTier MyGo.app"
```

## 2. First Run and Choosing a Run Mode (Desktop)

Open **General** in Settings to choose your language and appearance. Follow the system or select English, 简体中文, 繁體中文 or 日本語. Preview latency placement under **Network list**. Review permissions and run modes in **About & updates › Help**. On a network page, choose **Show traffic chart** to see recent rates.

Creating a system-wide virtual network adapter (TUN) requires administrator privileges on Windows, macOS, and Linux. Unlike tools that run the entire graphical app as root or Administrator, EasyTier MyGo keeps the GUI unprivileged and offers three run modes in **Settings › Run mode** (also presented in the first-run onboarding tour):

| Run Mode | Admin Prompt | Virtual Adapter (TUN) | When Networks Stay Connected | Best For |
|---|---|---|---|---|
| **No privileges** | Never | No (userspace / local proxy) | While the GUI is open | Locked-down computers, testing, or exposing local services to peers without local admin rights |
| **Follow GUI** | Once (to install helper) | Yes | While the GUI is open (including minimized to the tray) | Laptops and personal desktops where VPNs should disconnect when you quit the app |
| **Background service** | None after helper install | Yes | Always on from system boot, even before user sign-in | Home servers, headless machines, and always-reachable workstations |

You can switch between modes at any time in **Settings › Run mode**. Networks and Tailscale device identities migrate automatically between the per-user daemon and the privileged helper.

### Independent Mode vs. Fusion Mode (Beta)

Under **Settings › Run mode › Network mode** on desktop (and enabled by default on Android), you can choose how multiple running networks share the system's networking stack:

- **Independent mode** (desktop default): Each connected EasyTier network and one whole-computer Tailscale network creates its own virtual adapter. Simple and direct when your networks use non-overlapping IP subnets.
- **Fusion mode (Beta)**: Merges all running EasyTier and Tailscale networks behind **one** virtual adapter (`EasyTier MyGo` / `utun` / `etmygo0` / Android `tun0`) or **one** local SOCKS5 + HTTP CONNECT proxy (`127.0.0.1:10808` in No privileges mode). Fusion mode lets you connect multiple networks that use overlapping subnets (such as two `10.126.126.0/24` EasyTier networks or multiple Tailscale tailnets), reorder network priority when addresses collide, use Tailscale exit nodes safely on macOS, and enable **Same computer** multi-path spreading.

In **Settings › Run mode › Fusion adapter**, desktop helper users can keep the default native adapter or switch to the optional [sing-tun](https://github.com/SagerNet/sing-tun) backend (`gVisor` on all desktops, plus `System` and `Mixed` on Linux and macOS), and keep **Automatic** for stable addresses that move on conflict. With **Manual**, enter a private IPv4 and an IPv6 address beginning with `fd`, without prefix lengths. System and Mixed require the first host in a `/30` and `/126`, for example `172.29.253.1` and `fd42:9ada:7b6c::1`. Choose **Save and apply** when a short interruption is acceptable. `fusion status` shows the active prefixes and supported stacks. See [Fusion adapter settings](run-modes.md#fusion-adapter-settings).

## 3. Adding and Managing Networks

Click **+** in the sidebar or top tab bar (or **Add network** on Android):

### EasyTier Networks
1. Choose **EasyTier** in the Add network dialog.
2. Enter a display **Name**, the **Network name** and **Network secret** shared by your mesh peers, at least one initial **Peer** address (for example `tcp://203.0.113.10:11010`), and whether to enable the **Virtual device** (TUN).
3. Alternatively, click **Import file…** to import an existing EasyTier `.toml` configuration file.
4. Click **Create**, then click **Connect** in the network pane.

To edit advanced settings later, click **Edit configuration** (the pencil icon). You can switch freely between the structured **Form** view and the raw **TOML** editor:
- **Save** stores your draft (even while incomplete) and keeps up to ten automatic backups.
- **Save and apply** (or **Apply now**) validates the configuration, restarts that network's engine, and automatically rolls back to the previous working revision if the new configuration fails within 30 seconds.

### Tailscale & Headscale Networks
1. Choose **Tailscale** in the Add network dialog.
2. Enter a display **Name**, an optional **Device name** (hostname on the tailnet), and choose **Whole computer** (TUN, requires the privileged helper or Fusion mode) or **Proxy only** (userspace SOCKS5/HTTP proxies).
3. If you use **Headscale** or another custom control server, open **Edit configuration › Advanced** before signing in and set the **Control server** URL (`https://...`).
4. Click **Connect** and then **Sign in**:
   - **Browser**: Opens your tailnet's login page in your default browser (and offers a **Copy link** button if you prefer signing in on another device).
   - **Auth key**: Paste a one-time or reusable `tskey-auth-...` key (sent directly to `tailscaled` and never saved to disk or logs).

On desktop, if no Tailscale engine is installed yet, EasyTier MyGo downloads and cryptographically verifies the latest stable release automatically when you create your first Tailscale network. On macOS, **Settings › Tailscale** supports installing signed MyGo builds, compiling from official tagged source locally (**Build here**), or importing an existing Homebrew installation.

## 4. MyGo DNS and Exit Nodes

### Naming Devices Across Networks (`Settings › DNS`)
When **MyGo DNS** is enabled (default in Follow GUI, Background service, and Android), devices on every connected network automatically receive clean domain names:
- `<device>.<network>.mygo.internal` for every EasyTier and Tailscale node (never collides across networks or leaks to public DNS).
- `<device>.et.net` (or your custom `tld_dns_zone`) for EasyTier networks with `accept_dns = true`.
- `<device>.<tailnet>.ts.net` and split-DNS domains for signed-in Tailscale networks.
- Custom aliases (such as `nas.mygo.internal` → `synology.home.mygo.internal`) and domain forwarding rules.

Right-click any peer row in the network view (or tap it on Android) to copy its IP address or DNS name.
Local multicast discovery normally handles `.local`. If MyGo DNS returns `REFUSED`, try the peer's full `mygo.internal` name. If your organization uses a child of `.local`, specify a split DNS server for that child only. Even with **Handle all DNS**, the resolver keeps unknown local reverse lookups away from public upstreams.

### Custom & Secure Upstream DNS (`Handle all DNS`)
Turning on **Handle all DNS** in **Settings › DNS** routes non-network DNS queries through MyGo DNS as well (with automatic pre-route and loop detection that safely pauses catch-all routing if another VPN or proxy conflicts):
- Keep **System default DNS** first so local Wi-Fi and Ethernet DNS servers follow network switches dynamically, or add custom UDP, TCP, **DNS-over-TLS** (`tls://1.1.1.1`, `tls://dns.google`), and **DNS-over-HTTPS** (`https://cloudflare-dns.com/dns-query`, `https://dns.google/dns-query`) servers.
- Route individual custom DNS servers **Direct** (bypassing any active global exit node) or through a specific **Exit node**.
- Pick a query strategy: **Ordered** (300 ms fallback), **Strict order**, **Parallel**, or **Fastest** (automatic latency tracking).

### Routing Internet Traffic Through an Exit Node (`Settings › Exit node`)
Select **Settings › Exit node (Beta)** (or right-click an eligible peer and choose **Use as exit node**) to route your device's internet traffic through a remote EasyTier or Tailscale peer. Click **Turn off** in Settings, the network callout, or the desktop tray Quick panel to return to direct internet access.

### Sharing Networks with Supported MyGo Apps (`Settings › App Network Assistant`)
**App Network Assistant** (enabled by default) lets other supported MyGo apps on the same computer or phone share your active EasyTier and Tailscale networks, unified `4x4` **Node ID**, and MyGo DNS names without creating duplicate peer-to-peer connections or accessing your network secrets ([app-assistant.md](app-assistant.md)):
- Copy this device's `4x4` **Node ID** (`e4a9 1c08 7b3d 2f10`) or inspect attached apps and active keep-awake leases in **Settings › App Network Assistant**.
- On Android, enable **No-system-VPN coexistence mode** whenever you want EasyTier MyGo to serve connected MyGo apps in pure userspace alongside Clash or another third-party system VPN (EasyTier MyGo also falls back to this mode automatically if another VPN takes over Android's VPN slot).

If your router already connects to the private networks, add the Wi-Fi under **Settings › VPN › Trusted Wi-Fi**. Check that the phone can reach your server through the router. Remote access to the phone also needs a return path and appropriate firewall rules. Leaving that Wi-Fi restores only networks eligible for reconnection. On other links, turn off **Keep available for apps** on networks that do not need incoming connections while idle. Deep standby can make an idle phone unreachable from a remote device.

## 5. Local HTTPS Certificates (`Settings › Certificates`)

Internal virtual network domains (`laptop.et.net`, `nas.home.mygo.internal`) cannot obtain public certificates from public CAs. On desktop, EasyTier MyGo includes an automated certificate manager supporting both a **Private CA** and **Let's Encrypt via Tailscale** (`*.ts.net`).

You can configure everything graphically in **Settings › Certificates**, or from a terminal:

```bash
# 1. Generate a 10-year ECDSA P-256 private CA (or import an existing one with `cert ca-import`)
easytier-mygo-ctl cert ca-generate -cn "Home Mesh CA"

# 2. Trust the CA on this computer (prints the exact elevated command if run without admin rights)
sudo easytier-mygo-ctl cert trust install -file ~/.local/state/easytier-mygo/certs/ca.crt

# 3. Export the CA certificate (`home-ca.crt`) to install on phones or other computers
easytier-mygo-ctl cert ca-export home-ca.crt

# 4. Create an auto-renewing certificate job for a network with a web-server reload hook
easytier-mygo-ctl list
easytier-mygo-ctl cert job-set -id web -network NETWORK-ID \
  -dns '*.laptop.et.net' -ip 192.168.1.20 \
  -out /srv/certs/web -hook 'caddy reload --config /etc/caddy/Caddyfile'
easytier-mygo-ctl cert status
```

Each output folder receives `cert.pem`, `fullchain.pem` (leaf + CA), and `key.pem`, renewed automatically 30 days before expiry or whenever the network's hostnames/IPs change. Point Caddy or Nginx directly at those files:

```caddyfile
laptop.et.net, grafana.laptop.et.net {
	tls /srv/certs/web/fullchain.pem /srv/certs/web/key.pem
	reverse_proxy 127.0.0.1:3000
}
```

When running in the privileged helper (Follow GUI or Background service), custom output directories and reload hooks require one-time administrator approval so unprivileged processes cannot write arbitrary root files or commands; the GUI prompts automatically when you save, and the CLI prints the exact `helper approve-cert` command. See [certificates.md](certificates.md) for JSON job specs, Let's Encrypt jobs, and inline PowerShell/Shell hooks.

## 6. Command-Line Reference (`easytier-mygo-ctl`)

`easytier-mygo-ctl` connects automatically to the privileged helper socket when installed, or to the user daemon socket otherwise (`-socket PATH` overrides).

| Task | Command |
|---|---|
| List networks & status | `easytier-mygo-ctl list` |
| Inspect daemon state or events | `easytier-mygo-ctl info` / `easytier-mygo-ctl events` |
| Stream live status updates | `easytier-mygo-ctl watch [ID...]` |
| Create / delete EasyTier network | `easytier-mygo-ctl create NAME FILE.toml` / `easytier-mygo-ctl delete ID` |
| Connect / disconnect / apply | `easytier-mygo-ctl connect ID` / `disconnect ID` / `apply ID` |
| Print or update raw TOML config | `easytier-mygo-ctl config ID` / `easytier-mygo-ctl save ID FILE.toml` |
| Manage Tailscale networks | `easytier-mygo-ctl tailscale create|login|logout|accounts|hostname ...` |
| Toggle Background service mode | `easytier-mygo-ctl background on|off` |
| Switch Independent / Fusion mode | `easytier-mygo-ctl fusion status` / `fusion mode independent|fusion` |
| Configure the Fusion adapter in Settings › Run mode (desktop helper) | `fusion adapter native gvisor auto` or `fusion adapter sing-tun gvisor 172.29.253.1 fd42:9ada:7b6c::1` |
| Manage exit nodes | `easytier-mygo-ctl exit list` / `exit use NETWORK NODE` / `exit off` |
| Inspect or query MyGo DNS | `easytier-mygo-ctl dns status` / `dns query NAME` |
| Manage engine versions & updates | `easytier-mygo-ctl cores` / `ts-cores` / `updates` / `auto-update ...` |
| Manage Same computer balancing | `easytier-mygo-ctl computers` / `computers balance on|off` |
| Inspect or toggle App Network Assistant | `easytier-mygo-ctl assistant [status|on|off]` |
| Manage CA & TLS certificates | `easytier-mygo-ctl cert status|ca-generate|job-set|renew ...` |

## 7. Troubleshooting & Diagnostics

To investigate Android battery use, open **App Network Assistant** and choose **Copy activity counters** before and after an idle interval. Compare `uid_traffic` packets and bytes across all links with local tunnel counters. Android totals include engine control traffic. A negative value means the device does not provide that counter. Discard comparisons across reboots, counter resets or changes in `process_start_ms`. The copy contains no packet contents, network names, device identifiers or peer addresses.

- **Paused chart** — Open the network and wait for fresh samples. Hiding the window or leaving a chart releases its subscription. An open tray panel still requests connected-network rates. Desktop EasyTier normally samples at least two seconds apart.
- **Service visible but unreachable** — Check that the peer is listening, the inbound port is reachable and the selected network is correct. Desktop No privileges mode may provide outbound access only. On Android, open the app and check background inbound policy and charging state.
- **Windows adapter setup failure** — If switching Fusion backends reports a duplicate name, check that the app and privileged helper are both up to date under **Settings › Run mode**. Keep the bundled `wintun.dll` beside the service. You can check the active backend with `easytier-mygo-ctl fusion status`. Changing the computer name or workgroup is unnecessary. If setup still fails, export diagnostics and note when it failed. Leave shared drivers and other VPN adapters installed.
- **Exporting diagnostics**: Open **Activity › Export diagnostics…** or **Settings › About & updates › Export diagnostics…** to save a sanitized bundle of network statuses, recent health events, and daemon logs (all network secrets, auth keys, and sign-in URLs are automatically redacted).
- **Helper updates or permissions**: If a yellow notice bar appears at the top of the window saying the privileged helper is stopped or outdated, click **Update helper** or **Start helper** in the banner (or visit **Settings › Run mode**).
- **Complete helper removal**: Switching back to **No privileges** and clicking **Remove helper** in **Settings › Run mode** migrates your networks and Tailscale identities back to your user account before removing the system service. To remove the helper and permanently purge its stored state from a terminal, run `easytier-mygo-svc helper uninstall --purge` as an administrator.
