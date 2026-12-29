# User Guide

This guide walks through installing EasyTier MyGo, choosing a privilege and network mode, connecting EasyTier and Tailscale networks, configuring DNS and exit nodes, using Android power policies, issuing local HTTPS certificates, managing local data and updates, and controlling the daemon from the command line.

## 1. Installation

Download the release package for your platform from [GitHub Releases](https://github.com/YuanZhe-99/Easytier-MyGo/releases):

| Platform | Package | Installation |
|---|---|---|
| **Windows** (x64, ARM64) | `easytier-mygo-<version>-windows-<arch>-setup.exe` or `easytier-mygo-<version>-windows-<arch>-portable.zip` | Run the setup installer for a standard installation, or extract the portable `.zip` into any folder you control. |
| **macOS** (Apple silicon, Intel) | `easytier-mygo-<version>-darwin-<arch>-installer.dmg` | Open the `.dmg` and drag **EasyTier MyGo** into `/Applications`. |
| **Linux** (x64, ARM64) | `easytier-mygo_<version>_<arch>.deb` or `easytier-mygo-<version>-linux-<arch>.tar.gz` | Run `sudo apt install ./easytier-mygo_<version>_<arch>.deb`, or unpack the `.tar.gz` and run `./install.sh` (installs under `~/.local` without root). Install `libayatana-appindicator3-1` if your desktop uses StatusNotifier tray icons. |
| **Android (Beta)** (ARM64, Android 10+) | `easytier-mygo-<version>-android-arm64.apk` | Open the APK on your device and allow installation. |

### macOS Gatekeeper Note

macOS release builds are signed with an Apple Development certificate rather than notarized through Apple's App Store distribution pipeline. If macOS says the downloaded app cannot be verified on first open, clear its quarantine attribute once in Terminal:

```bash
xattr -dr com.apple.quarantine "/Applications/EasyTier MyGo.app"
```

## 2. First Run, Preferences & Run Modes (Desktop)

On first desktop launch, a six-step illustrated onboarding tour walks through virtual network adapters, privilege modes, startup behavior, and power settings (you can replay it anytime from **Settings › About & updates › Help**). Open **Settings** (`Ctrl+,`, or `⌘,` on macOS) and visit **General** to choose your interface language (System, English, 简体中文, 繁體中文, or 日本語), theme, **Sidebar | Top tabs** navigation, tray icon style, and latency badge placement (**Network list** includes a live preview). On any connected network pane, click **Show traffic chart** to expand historical 1-, 5-, and 15-minute throughput curves above the peer list.

Creating a system-wide virtual network adapter (TUN) requires administrator privileges on Windows, macOS, and Linux. Rather than running the graphical app as root or Administrator, EasyTier MyGo keeps the GUI unprivileged and offers three run modes in **Settings › Run mode**:

| Run Mode | Admin Prompt | Virtual Adapter (TUN) | When Networks Stay Connected | Best For |
|---|---|---|---|---|
| **No privileges** | Never | No (userspace / local proxy) | While the GUI is open | Locked-down computers, quick testing, or outbound proxy access without local admin rights |
| **Follow GUI** | Once (to install helper) | Yes | While the GUI is open (including minimized to the tray) | Laptops and personal desktops where VPNs should disconnect automatically when you quit the app |
| **Background service** | None after helper install | Yes | Always on from system boot, even before user sign-in | Home servers, headless machines, and always-reachable workstations |

You can switch between run modes at any time in **Settings › Run mode**. Saved network profiles and Tailscale device identities migrate automatically between the per-user daemon and the privileged helper.

### Independent Mode vs. Fusion Mode (Beta)

Under **Settings › Run mode › Network mode** on desktop (and active by default on Android), you can choose how multiple connected networks share the host's networking stack:

- **Independent mode** (desktop default): Each connected EasyTier network and at most one whole-computer Tailscale network creates its own virtual adapter. Simple and direct when your networks use non-overlapping IP subnets.
- **Fusion mode (Beta)**: Merges all running EasyTier and Tailscale networks behind **one** virtual adapter (`EasyTier MyGo` on Windows, `utun` on macOS, `etmygo0` on Linux, `tun0` on Android) or **one** local SOCKS5 + HTTP CONNECT proxy (`127.0.0.1:10808` in No privileges mode). Fusion mode lets you connect multiple networks with overlapping subnets (such as two `10.126.126.0/24` EasyTier networks or multiple Tailscale tailnets), reorder network priority when addresses collide, use Tailscale exit nodes safely on macOS, and enable **Same computer** multi-path connection spreading.

In **Settings › Run mode › Fusion adapter**, desktop helper users can keep the default `native` (`wireguard-go`) adapter or switch to the optional [sing-tun](https://github.com/SagerNet/sing-tun) backend (`gVisor` on all desktops, plus `System` and `Mixed` on Linux and macOS), and keep **Automatic** addressing so stable local prefixes relocate automatically on conflict. With **Manual**, enter a private IPv4 address and a ULA IPv6 address starting with `fd` (without prefix lengths); `System` and `Mixed` require the first host address in a `/30` and `/126` (for example `172.29.253.1` and `fd42:9ada:7b6c::1`). Apply changes when a brief adapter reconnect is acceptable, and inspect active prefixes and supported stacks via `easytier-mygo-ctl fusion status`. See [Fusion adapter settings](run-modes.md#fusion-adapter-settings).

## 3. Adding and Configuring Networks

Click **+** in the sidebar or top tab bar (or **Add network** on Android) to create or import a network profile. Drag network rows, rail icons, or top-tab pills to arrange your preferred display order.

### EasyTier and EasyTier mini Networks
1. Choose **EasyTier** in the Add network dialog.
2. Enter a display **Name**, the **Network name** and **Network secret** shared by your mesh peers, at least one initial **Peer** address (for example `tcp://203.0.113.10:11010`), and whether to enable the **Virtual device** (TUN); expand device and relay options if you want to customize hostname or relay settings up front.
3. Alternatively, click **Import file…** to import an existing EasyTier `.toml` configuration file.
4. Click **Create**, then click **Connect** in the network pane.

To edit advanced settings later, click **Edit configuration** (the pencil icon). Switch freely between the structured **Form** view and the line-numbered **TOML** editor:
- **Save** writes your draft to disk (even while incomplete) with SHA-256 conflict checking and up to ten rolling backups.
- **Save and apply** (or **Apply now**) validates the configuration, restarts that network's engine, and automatically rolls back to the previous working revision if the new revision fails health checks within 30 seconds.
- Under **Core** in the EasyTier form (desktop), click **Make a mini copy** to create a separate lightweight `<name> (mini)` profile stripped of unsupported options, leaving your original profile untouched.

### Tailscale and Headscale Networks
1. Choose **Tailscale** in the Add network dialog.
2. Enter a display **Name**, an optional **Device name** (hostname advertised to the tailnet), and choose **Whole computer** (TUN, requires the privileged helper or Fusion mode) or **Proxy only** (userspace loopback SOCKS5/HTTP proxies).
3. If you use **Headscale** or another custom coordination server, open **Edit configuration › Advanced** before signing in and set the **Control server** URL (`https://...`).
4. Click **Connect** and then **Sign in**:
   - **Browser**: Opens your tailnet's login page in your default browser (with **Copy link** if you prefer authenticating on another device).
   - **Auth key**: Paste a one-time or reusable `tskey-auth-...` key (sent directly to `tailscaled` in memory and never written to disk or logs).

On desktop, if no Tailscale engine is installed yet, EasyTier MyGo downloads and cryptographically verifies the latest stable release automatically when you create your first Tailscale network. On macOS, **Settings › Tailscale** supports installing signed **MyGo builds**, compiling from official tagged Go source locally (**Build here**), or importing an existing **Homebrew** installation.

## 4. DNS, Exit Nodes, Same Computer & App Sharing

### Naming Devices Across Networks (`Settings › DNS`)
When **MyGo DNS** is enabled (default in Follow GUI, Background service, and Android), devices on every connected network automatically receive predictable domain names:
- `<device>.<network>.mygo.internal` for every running EasyTier and Tailscale node (never collides across networks or leaks to public DNS).
- `<device>.et.net` (or your custom `tld_dns_zone`) for EasyTier networks configured with `accept_dns = true`.
- `<device>.<tailnet>.ts.net` and tailnet split-DNS domains for signed-in Tailscale networks.
- Custom `mygo.internal` aliases (such as `nas.mygo.internal` → `synology.home.mygo.internal`) and suffix forwarding rules.

Right-click any peer row on desktop (or tap it on Android) to copy its virtual IP, DNS name, or verified `4x4` **Node ID**. Standard `.local` names stay with OS multicast discovery (`mDNS`): MyGo DNS returns non-authoritative `REFUSED` for unmatched `.local` queries unless you configure an explicit split-DNS forwarding rule for a specific corporate `.local` subdomain, and keeps unknown local/private reverse lookups (`in-addr.arpa` / `ip6.arpa`) from leaking to public upstreams even when **Handle all DNS** is active.

### Custom & Secure Upstream DNS (`Handle all DNS`)
Turning on **Handle all DNS** in **Settings › DNS** routes unmatched public DNS queries through MyGo DNS as well (guarded by pre-route reachability and post-route loop probes that automatically pause catch-all routing if another VPN or proxy loops traffic):
- Keep **System default DNS** first so Wi-Fi, Ethernet, and cellular resolvers follow link transitions dynamically, or add custom UDP, TCP, **DNS-over-TLS** (`tls://1.1.1.1`, `tls://dns.google`), and **DNS-over-HTTPS** (`https://cloudflare-dns.com/dns-query`, `https://dns.google/dns-query`) entries with optional **Bootstrap IP** addresses.
- Route individual custom DNS servers **Direct** (bound to the physical gateway interface to bypass any global exit node) or through a dedicated **Exit node** (with automatic direct fallback if that exit peer goes offline).
- Pick a query strategy: **Ordered** (300 ms fallback), **Strict order**, **Parallel**, or **Fastest** (EWMA latency tracking).

### Routing Internet Traffic Through an Exit Node (`Settings › Exit node`)
Select **Settings › Exit node (Beta)** (or right-click an eligible peer and choose **Use as exit node**) to route your computer's or phone's internet traffic through a remote EasyTier or Tailscale peer (with optional **Allow LAN access** on Tailscale and one-click connectivity **Test** on EasyTier). Click **None** / **Turn off** in Settings, the network callout banner, or the desktop tray Quick panel to return to direct internet access.

### Same Computer & App Network Assistant
- **Same computer (`Settings › Same computer`)**: Every desktop and phone derives a deterministic `4x4` **Node ID** (such as `e4a9 1c08 7b3d 2f10`) and verifies peer ownership over TCP port `25880`. When two devices share two or more active networks in **Fusion mode**, you can turn on **Spread connections** to distribute new outgoing connections across healthy paths weighted by latency and direct connectivity ([same-computer.md](same-computer.md)).
- **App Network Assistant (`Settings › App Network Assistant`)**: Enabled by default, allowing other supported MyGo apps on the same desktop or phone to reuse your active EasyTier and Tailscale networks, `4x4` **Node ID**, MyGo DNS names, and authenticated service discovery without running duplicate P2P meshes or accessing your network secrets ([app-assistant.md](app-assistant.md)).

## 5. Android Setup & Power Policies (Beta)

The Android client runs all connected EasyTier and Tailscale networks inside a single process in Fusion mode ([android.md](android.md)):

- **System VPN vs. No-system-VPN coexistence**: By default, connected networks share one Android `VpnService` (`tun0`). If you run Clash, Sing-box, or a corporate VPN that occupies Android's single VPN slot, turn on **No-system-VPN coexistence mode** in **Settings › App Network Assistant** (EasyTier MyGo also switches automatically if another VPN revokes its slot while the assistant is enabled) so supported MyGo apps keep full userspace access to all active networks.
- **Trusted Wi-Fi (`Settings › VPN › Trusted Wi-Fi`)**: If a home or office router (such as OpenWrt) already connects to your EasyTier or Tailscale networks, add its Wi-Fi SSID (requires Android Location permission) to pause local tunnels automatically while on that Wi-Fi and resume eligible networks when leaving. Verify separately that the router forwards traffic to your servers and provides return routes/firewall rules if remote peers need to initiate connections to the phone.
- **Per-network Wi-Fi only & Keep available for apps**: Open any network's detail screen to toggle **Wi-Fi only** (pausing that network on mobile data) and **Keep available for apps** (controlling whether idle sibling-app service registrations keep that network online in the background; turning it off lets idle networks enter deep on-demand standby, during which remote peers cannot initiate new inbound connections until the phone wakes).
- **On-demand standby, per-app VPN & Quick Settings tile**: Configure idle standby timeouts vs. **Keep always awake** under **Settings › VPN › Power saving**, exclude or restrict specific apps under **Apps using the VPN**, use the Android **Quick Settings tile** to toggle your active network set in one tap, and optionally enable **Always-on VPN** in system settings (avoid **Block connections without VPN** lockdown mode if you use Trusted Wi-Fi pause).

## 6. Local HTTPS Certificates (`Settings › Certificates`)

Internal virtual network domains (`laptop.et.net`, `nas.home.mygo.internal`) cannot obtain certificates from public CAs. On desktop, EasyTier MyGo includes an automated certificate manager supporting both a **Private CA** and **Let's Encrypt via Tailscale** (`*.ts.net`).

Configure certificates graphically in **Settings › Certificates**, or from a terminal:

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

Each output folder receives `cert.pem`, `fullchain.pem` (leaf + CA), and `key.pem`, renewed atomically 30 days before expiry or whenever the bound network's hostnames or virtual IPs change. Point Caddy or Nginx directly at those files:

```caddyfile
laptop.et.net, grafana.laptop.et.net {
	tls /srv/certs/web/fullchain.pem /srv/certs/web/key.pem
	reverse_proxy 127.0.0.1:3000
}
```

In the privileged helper (Follow GUI or Background service), custom output directories and reload hooks require one-time administrator approval so unprivileged processes cannot write arbitrary system files or execute unapproved root commands; the GUI prompts automatically via **Approve & renew**, and the CLI prints the exact `easytier-mygo-svc helper approve-cert` command. See [certificates.md](certificates.md) for JSON job specs, Let's Encrypt jobs, and inline PowerShell/Shell hooks.

## 7. Command-Line Reference (`easytier-mygo-ctl`)

`easytier-mygo-ctl` connects automatically to the privileged helper socket when installed, or to the user daemon socket otherwise (`-socket PATH` overrides).

| Task | Command |
|---|---|
| List networks, health, IPs & overlaps | `easytier-mygo-ctl list` |
| Inspect daemon info, peer detail, or events | `easytier-mygo-ctl info` / `detail ID` / `events` |
| Stream live status, traffic & event updates | `easytier-mygo-ctl watch [ID...]` |
| Create, copy to mini, or delete EasyTier network | `easytier-mygo-ctl create NAME FILE.toml` / `mini-copy ID` / `delete ID` |
| Connect, disconnect, sleep, wake, apply, or retry | `easytier-mygo-ctl connect|disconnect|sleep|wake|apply|retry ID` |
| Print or conflict-checked save raw TOML config | `easytier-mygo-ctl config ID` / `easytier-mygo-ctl save ID FILE.toml` |
| Manage Tailscale profiles & authentication | `easytier-mygo-ctl tailscale create|login|logout|accounts|hostname ...` |
| Toggle Background service startup mode | `easytier-mygo-ctl background on|off` |
| Switch Independent / Fusion mode & priority | `easytier-mygo-ctl fusion status` / `fusion mode independent|fusion` / `fusion priority ID...` |
| Configure Fusion adapter or No-privileges proxy | `easytier-mygo-ctl fusion adapter native|sing-tun gvisor|system|mixed auto|<ipv4> <ipv6>` / `fusion proxy HOST:PORT` |
| Manage global exit nodes & connectivity test | `easytier-mygo-ctl exit list` / `exit use NETWORK NODE|list [--allow-lan]` / `exit off` / `exit-test ID` |
| Inspect, query, or configure MyGo DNS | `easytier-mygo-ctl dns status` / `dns query NAME` / `dns strategy|upstream-add|rule-add|alias|all|off ...` |
| Manage EasyTier & Tailscale cores & updates | `easytier-mygo-ctl cores` / `install-core TAG` / `use-core TAG` / `ts-cores` / `ts-install VER` / `updates` / `auto-update ...` |
| Manage Same computer multi-path spreading | `easytier-mygo-ctl computers` / `computers balance on|off` / `computers exclude|include KEY_ID` |
| Inspect or toggle App Network Assistant | `easytier-mygo-ctl assistant [status|on|off|android-userspace on|off]` |
| Manage private CA, OS trust & TLS jobs | `easytier-mygo-ctl cert status|ca-generate|ca-import|ca-export|trust|job-set|job-remove|renew ...` |

## 8. Local Data, Updates & Uninstallation

- **Where local state is stored**:
  - **User daemon (`No privileges`) & GUI preferences**: `%LocalAppData%\easytier-mygo` on Windows, `~/Library/Application Support/easytier-mygo` on macOS, `~/.local/state/easytier-mygo` (and `~/.config/easytier-mygo` for `gui.json`) on Linux, and the app's private `files/` sandbox on Android.
  - **Privileged helper (`Follow GUI` & `Background service`)**: `%ProgramData%\EasyTier MyGo\state` on Windows, `/Library/Application Support/EasyTier MyGo/state` on macOS, and `/var/lib/easytier-mygo` on Linux.
  - Inside `<state>/`: `profiles/` holds raw TOML files and backups (`0600`), `identities/<id>/` holds `tailscaled.state` and up to five rolling backups (`0700`/`0600`), `certs/` holds the private CA and certificate jobs, `dns/` holds DNS settings and legacy bindings, `computer.json` holds the daemon's Ed25519 key pair, and `cores/` holds downloaded engine binaries.
- **Updating the app and engines**:
  - **Desktop app**: Check for signed updates or enable automatic installation (**When idle** or **Daily**) in **Settings › About & updates**, or install a newer release package directly over your existing installation; the privileged helper verifies signatures and self-updates without losing profiles or identities.
  - **Engine cores (desktop)**: Download, switch, or configure optional per-engine unattended updates (with 2-minute health confirmation and automatic rollback) in **Settings › EasyTier** and **Settings › Tailscale**. On Android, engines update together with the signed APK.
- **Uninstalling cleanly**:
  - If the privileged helper is installed, open **Settings › Run mode**, switch to **No privileges**, and click **Remove helper** first to migrate networks and Tailscale identities back to your user account and tear down the system service, owned DNS rules, and exit routes.
  - To remove the helper and permanently purge all helper-owned profiles and Tailscale identities from an elevated terminal, run `easytier-mygo-svc helper uninstall --purge`.
  - Then uninstall the application normally (Windows Settings › Apps, dragging `EasyTier MyGo.app` to Trash on macOS, `sudo apt remove easytier-mygo` or `~/.local/share/easytier-mygo/uninstall.sh` on Linux, or uninstalling the app on Android).

## 9. Troubleshooting & Diagnostics

- **Paused traffic chart**: Open the target network pane and wait a moment for fresh samples. Hiding the window or navigating away releases the chart's 1-second subscription (while an open tray Quick panel still requests aggregate connected-network rates, and desktop EasyTier normally samples at least 2 seconds apart).
- **Service visible in discovery but unreachable**: Verify that the peer's service is listening (not bound solely to a physical LAN IP when using loopback forwarding), that any configured EasyTier `tcp_whitelist` allows both the service port and TCP `25880`, and that the intended network is connected. Desktop **No privileges** mode may provide outbound proxy access only unless engine loopback forwarding applies; on Android, check **Keep available for apps**, background inbound power policy, and charging/Wi-Fi state.
- **Windows virtual adapter setup failure**: If switching Fusion backends reports a duplicate adapter name, confirm both the GUI and privileged helper are up to date in **Settings › Run mode**, keep the bundled `wintun.dll` beside the helper binary, and inspect active backend status with `easytier-mygo-ctl fusion status`. Do not delete shared Wintun driver packages or rename your computer/workgroup; if setup still fails, export diagnostics and note the timestamp.
- **Privileged helper status banner**: If a yellow banner below the window header reports that the helper is stopped or outdated, click **Start helper** or **Update helper** directly in the banner (or open **Settings › Run mode**).
- **Investigating Android idle battery usage**: Open **Settings › App Network Assistant** and tap **Copy activity counters** before and after an idle window to compare device-wide `uid_traffic` packet/byte totals (which include engine control keepalives; `-1` means unsupported by the kernel) against local multiplexer counters. Discard comparisons across reboots, counter resets, or changes in `process_start_ms`; copied counters never include packet payloads, network names, device IDs, or peer addresses.
- **Exporting redacted diagnostics**: Open **Activity › Export diagnostics…** or **Settings › About & updates › Export diagnostics…** to save a sanitized archive containing network statuses, recent health events, and daemon/core log tails with all network secrets, private keys, auth keys, and sign-in URLs automatically scrubbed.
