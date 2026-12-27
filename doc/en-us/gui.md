# GUI

The graphical client (`internal/gui`) is designed as an everyday VPN application rather than an engineering console. Views mount once against reactive MyGo signals (`ui.Show`, `ui.For`, `ui.Dynamic`, `ui.DynamicOn`) using shared window shell, tray, onboarding, and mobile primitives from `MyGo-UI`. Automated offscreen view tests in `internal/gui/gui_test.go` render every desktop and mobile screen across themes and languages (writing PNGs when `SCREENSHOT_DIR` is set).

## Window

- **Frameless shell & materials**: The desktop window omits the default OS title bar (`TitleBarOptions`) and places navigation — either a collapsible **Sidebar** or a horizontal **Top tabs** bar — directly onto the native window backdrop (Mica on Windows 11, sidebar vibrancy on macOS, or `windowBase` on Linux). Beside or beneath navigation sits one floating content pane (`App.pane`) inset 8 pt from window edges with a 44 pt header (`paneHeader`) holding the page icon, title, subtitle, status pill, primary actions, and (on Windows and Linux in Sidebar mode) custom window caption buttons.
- **Native window controls**:
  - **Windows & Linux**: System caption buttons are hidden (`HideWindowButtons`) so native frames or GTK header bars never overlap pane controls; custom Windows 11-style Minimize, Maximize/Restore (supporting Windows 11 Snap Layouts), and Close glyphs render at the trailing end of the pane header or top tab bar and remain accessible above dimmed modal overlays. The current window’s maximize button regains the Windows Snap region when Settings closes.
  - **macOS**: Uses `TitleBarHiddenInset` so AppKit positions standard traffic-light controls and window corner rounding natively. Navigation controls sharing the traffic lights' row (`sidebar` top buttons and **Top tabs**) align vertically with the traffic lights' center line (`Bottom - 7` from `ui.Context.TitleBar`, rather than `Height`, avoiding extra toolbar padding on macOS 26/27), while the floating content pane (`App.pane`) keeps symmetric 8 pt top, right, and bottom margins and centers `paneHeader` controls inside its 44 pt header, reserving zero traffic-light inset in full-screen mode (`App.titleRoom`).
- **Corner radii**: On Windows and Linux, content panes touching the outer window frame use a tight 4 pt radius (`paneCorner`, `paneTightRadius`) so inner corners never bulge past Windows 11's 8 pt outer curve; macOS uses 14 pt to match larger native window corners. Floating modal sheets and dialogs over the dimmed backdrop always use 14 pt corners.
- **Global notices & toasts**: Actionable daemon warnings (outdated or stopped privileged helper, disconnected background service, stale telemetry) appear as a warning banner directly below the pane header (`noticesView`). Transient feedback messages ("Copied…", action errors) render in independent centered bottom overlays (`App.toastView`, up to 520 pt wide) that float above open Settings sheets or dialogs while letting pointer clicks pass through surrounding space.

## Sidebar

- **Top & network list**: Starts with **Hide sidebar** and **+** (**Add network**), followed by a **Networks** section header with total count and an identity-keyed row per network (`sidebarNetwork`): engine icon (`networkIcon`, waypoints glyph for Tailscale) with a live status dot, network display name, and virtual IPv4 when connected (plus an **Exit** badge when routing global internet traffic) or plain-language status otherwise.
- **Footer**: Houses **Activity**, the theme switcher (System / Light / Dark), **Settings**, the live **App Network Assistant** readiness badge (`App.sidebarAssistantChip`, showing `Ready`, `# app(s) connected`, or `Off` and opening **Settings › App Network Assistant**), and the live **Run mode** indicator (`runChip`, fixed-width text slot so the status dot never shifts, clicking straight into **Settings › Run mode**).
- **Collapsed icon rail**: Collapsing the sidebar folds it into a compact icon rail (`sidebar_rail` in `gui.json`) showing expand, **+**, network tiles with live status tooltips, and footer actions including the **App Network Assistant** icon button with a live status dot (`App.topAssistantButton`, widened slightly on macOS via `railMacWidth` to align cleanly beneath traffic lights).
- **Layout switching**: **Settings › General › Navigation** switches live between **Sidebar** (default) and **Top tabs** while preserving the sidebar's collapsed/expanded preference.

## Top tabs

- Selecting **Top tabs** replaces the sidebar with a unified horizontal bar across the top of the window (`App.topTabsView`) acting as the draggable title bar, while the content pane expands across the full width below.
- Contains **+** (**Add network**), a horizontally scrollable strip of network pills (`topTabPill` with engine icon, status dot, bold active highlight, and status tooltip), followed by **Activity**, theme toggle, **App Network Assistant** (`App.topAssistantButton`), **Settings**, **Run mode**, and Windows/Linux window buttons.
- **Reactive row identity & window drag**: Sidebar rows, rail tiles, and top tab pills mount once per network identity (`navItem`) and update dots, subtitles, and open tooltips reactively without remounting. Empty title-bar space (at least 24 pt reserved after pills) drags the window and maximizes/zooms on double-click without interfering with pill clicks or drag reordering.

## Network order

- Sidebar rows, rail tiles, and top tab pills share one user-defined display order (`Prefs.NetworkOrder` in `gui.json`, `orderNetworks`), falling back to creation order for newly added networks. UI display order is independent of the daemon's **Fusion Network priority** (**Settings › Run mode**).
- Dragging any row, tile, or pill displays a 2 pt accent insertion bar on the target edge and saves the new order on drop (`App.moveNetwork`) without switching the active network or detaching windows.

## Network pane

- **Header**: Displays the network's title, mesh name or tailnet, engine version, **No virtual device** / **Proxy only** indicator when running in userspace, a fixed-width status pill, **Edit configuration** (pencil), and **Connect** / **Disconnect**.
- **Connected view**: Surfaces actionable callouts first — degraded-state explanations (**Try again** when automatic recovery exhausted its budget), unapplied saved drafts (**Apply now**), Tailscale login/key-expiry notices, exit-node status (**Test** / **Edit** / IPv6-bypass notices), and CIDR route-overlap warnings (`routeNotes`). Below sit the live download/upload **Traffic** card, four summary tiles (Virtual IPv4, NAT type or Tailnet, Online nodes, Uptime), and the **Nodes | Activity** tabs with right-click copy hints and peer **Sort** controls.
- **Disconnected view** (`stoppedView`): Shows a secret-free summary of the saved configuration (network name, peers, virtual IP, virtual adapter mode, listeners, and exit nodes for EasyTier; connection mode, device name, proxies, and shared subnets for Tailscale) alongside **Edit configuration**.
- **Stale data protection** (`shownStatus`) uses session pushes or subscription acknowledgments as evidence of liveness. A visible session checks in after four quiet seconds with a two-second timeout. A lost session or expired evidence switches the display to **Unknown** and disables **Edit** and **Disconnect**. Charts can remain quiet between samples. See [sessions and sampling](architecture.md).
- **Empty state**: Offers **Add network** and **Import file…** when no profiles exist.

## Editing

- Form dialogs (**Add network**, certificates, CA, DNS rules, Tailscale sign-in) close only via `×`, **Cancel**, or `Escape` — never on stray backdrop clicks — so typed input is never lost accidentally (`formDialogBase`).
- Expand device and relay options when adding a network. Certificates and files containing the private key have separate export rows. Including the private key still requires explicit confirmation.
- **Edit configuration** opens inside the network pane with **Form | TOML** mode tabs (preserving unsaved edits across switches), **Cancel**, **Save**, and **Save and apply**.
- **EasyTier form** (`formView`): Organized into **Network** (display name, network name, masked secret with Show, device name, instance ID with Generate new), **Address** (DHCP toggle, virtual IPv4), **Connections** (peer URLs, listener URLs, virtual device toggle), **Routing** (shared subnets, exit-node IPs with inline validation, automatic internet routing), collapsible **Advanced** flags/MTU, **Core** (**Make a mini copy**), and **Delete network**. Version-incompatibility warnings and ignored EasyTier mini fields appear as callouts above the form (`coreNotes`).
- **Add network** (`createDialogView`): Modal dialog switching between **EasyTier** (display name, network name, secret, initial peer, virtual device toggle, **Import file…**) and **Tailscale** (display name, device name, **Whole computer** toggle; automatically downloads and verifies the latest stable Tailscale release on first creation if none is installed, then opens **Sign in**).
- **Activity** (`logsView`): Displays the 100 most recent daemon events grouped by day (**Today**, **Yesterday**, or date) with **Export diagnostics…** in the header.

## Tailscale

- **Status callouts** (`tsNotes`): Prompts for **Sign in** when unauthenticated or key-expired, displays custom control-server security notices (and **Sign in again** if `control_url` changed), and warns 30 days before node key expiry with guidance on disabling key expiry for unattended machines.
- **Sign in** (`signInView`) & **Sign out**: Edits and applies the device name before authentication, offers **Browser** (opening the login URL automatically plus **Copy link** / **Open in browser**) or **Auth key** (password input sent once and never persisted), and displays machine-approval status until connected. **Sign out** confirms before leaving the tailnet and purging identity backups.
- **Tailscale form** (`tsFormView`): Edits **Network** (name, device name), **Connections** (**Proxy only | Whole computer**, UDP port, loopback SOCKS5 and HTTP proxies, block incoming connections), **Routing** (use shared subnets, advertise subnets, offer as exit node), **Advanced** (custom control server URL), and **Delete network**, rewriting only changed TOML spans.

## Settings

Use the gear or Ctrl+, (⌘, on macOS) to open Settings. Drag the empty strip above the panel to move the window. Clicking outside preserves the current page and edits. Press Escape or use the close button to dismiss it. In compact windows, open the directory from the header. Selecting a search result returns to the page, scrolls to the row and highlights it. The directory groups preferences, network settings, this computer and app information.

- **General**: Interface language, theme, navigation layout (**Sidebar | Top tabs**), latency badge layout (**Inline | Stacked**, with a live preview), **Node EasyTier version** (`Prefs.ShowPeerVersion`), tray / menu-bar icon style (**Color**, **Monochrome** template, **White**, or **Custom** 64×64 image with optional template tinting), startup & close behavior (open at login, start hidden in tray, close-to-tray, hide macOS Dock icon when closed), and connection notifications.
- **Run mode**: Switch between **No privileges**, **Follow GUI**, and **Background service**, install/update/remove the privileged helper, and configure **Network mode** (**Independent | Fusion (Beta)**, live TUN or proxy ingress status, custom No-privileges proxy address, active **Address conflicts**, and **Network priority** ordering).
  - **Fusion adapter** appears for desktop helpers advertising adapter support. It shows live host prefixes, lets you choose the device and a supported stack, and applies automatic or manual addresses together. A reconnect may interrupt open connections.
- **EasyTier**: Installed EasyTier cores (`tested` status, active selection, removal), daily update checks, channel (**Stable | Pre-releases**), unattended automatic install schedule (**Any time** or local hour `0–23`) with last update status, downloadable official releases, and optional **EasyTier mini** releases.
- **Tailscale**: Per-tailnet account summary (Sign in / Sign out / Connect, control server, key expiry), read-only detection of any standalone system Tailscale app (`internal/systs`), unattended update settings, LocalAPI v0 contract & reference version badge, downloadable `pkgs.tailscale.com` releases (with downgrade safety notes), and macOS core sources (**MyGo build**, **Build here** with optional **Keep the build tools** and **Build new versions on this Mac**, and **Homebrew**).
- **Exit node (Beta)**: Global **None** / **Allow LAN access** controls and candidate peers grouped by running EasyTier and Tailscale networks, indicating active selection or why an ineligible peer cannot be selected.
- **Certificates**: Private CA creation, import, replacement, public/keypair export, and OS trust-store status with one-click copyable admin commands; certificate jobs list with validity, **Renew now** / **Approve & renew** (single-prompt elevation when helper approval changed), and an **Add / Edit certificate** dialog supporting Private CA or **Let's Encrypt (Tailscale)** plus **Command** or inline **PowerShell / Shell script** reload hooks.
- **DNS**: **MyGo DNS** and **Handle all DNS** toggles (with live pause diagnostics), per-network DNS label renaming, legacy name conflict resolution, custom `mygo.internal` aliases, **Other names** query strategy (**Ordered**, **Strict order**, **Parallel**, **Fastest**), ordered upstream servers (**System default DNS** plus custom UDP/TCP/DoT/DoH entries with optional Bootstrap IP and independent **Direct | Exit node** routing), domain forwarding rules, and an interactive **Look up** tester.
- **Same computer (Beta)**: Displays **This device**'s unified `4x4` **Node ID** with one-click **Copy**, global and per-computer connection-spreading switches, mode prerequisite notices, grouped multi-network computers with formatted titles, service badges, and live per-path latency/relay metrics, plus **Recognized MyGo devices** for verified single-network peers.
- **App Network Assistant**: Displays **This device**'s `4x4` **Node ID** with one-click **Copy**, the master **Enable App Network Assistant** switch (`Settings.AppBridge`), live **Sharing mode** (`Virtual network device`, `Built-in local proxy (no privileges)`, `Android VPN`, `No-VPN coexistence mode`, or `On-demand standby`) with active wake-lease counts, and the live **Connected apps** list showing attached supported MyGo apps, their registered local services/ports, and `Keep awake` lease badges ([app-assistant.md](app-assistant.md)).
- **About & updates**: Product and engine versions, GPL-3.0 / LGPL-3.0 / BSD-3-Clause notices and design credits, signed GitHub release self-updater (manual **Install and restart** or automatic install **When idle** / **Daily**, holding cleanly around active core updates via `coresHold`), **Export diagnostics…**, and log folder shortcut.

## First run

First desktop launch presents a six-step illustrated tour (`welcomeShell`, `tourView`): **Welcome**, **Virtual device** (interactive comparison with/without TUN), **Run modes**, **Startup and sign-in**, **Staying online** (with OS power-settings shortcuts on Windows and macOS), and **Ready** (installing the helper with a single elevation prompt if Follow GUI or Background service was chosen, or starting immediately in No privileges when skipped). Vector illustrations (`tourart.go`) adapt to the host platform (Windows PC, Mac mini, or Linux mini PC) and honor OS Reduce Motion settings. Open **Settings › About & updates › Help** to review the guide. Closing it returns to Help and leaves the current run mode unchanged.

## Peer rows

- **Sorting & filtering** (`orderPeers`): Lists this device first, then sorts by **Name** (default), **Status** (direct, relayed, offline), **Address**, or **Latency** (EasyTier), plus **Show EasyTier version** on EasyTier networks (`Prefs.ShowPeerVersion`, on by default, formatting peer versions cleanly without commit hashes) and **Hide offline nodes** on Tailscale networks (persisted in `gui.json`).
- **Path & latency capsule** (`peerPathChip`): Neutral text (**Direct**, **Relay**, **Offline**, **Idle**) paired with a semantic status dot (green, orange, red, grey) and fixed-width tabular latency figures — arranged **Horizontal** side by side by default or **Stacked** on two lines (configurable with a live preview in **Settings › General**, `Prefs.PathBadge`). On EasyTier rows, packet loss ≥2 % appears to the left of `peerPathChip` only when present so every row's trailing capsule aligns flush right with **Acting as exit** and Tailscale rows without shifting as loss changes; tooltips detail relay hops, DERP regions, peer relays, latency, loss, and the peer's EasyTier version.
- **Friendly names & vendor avatars** (`friendlyName`, `vendorLogo`): Formats ASCII machine hostnames (`macbook-pro` → **MacBook Pro**, preserving user capitalization and Tailscale admin-console machine names) and matches whole-word hardware/OS tokens (`mac`, `iphone`, `nuc`, `windows`, `linux`, `aws`, …) to bundled monochrome SVG vendor logos (`internal/gui/assets/logos/`), falling back to an initial avatar.
- **Quick actions & badges**: Context menus (right-click, Control-click, `Shift+F10`) and hover buttons copy the peer's IP address, MyGo/MagicDNS name, verified `4x4` **Node ID** (**Copy Node ID**), or raw hostname, or toggle **Use as exit node**. Verified MyGo peers display their `4x4` **Node ID** and registered **MyGo services**, and multi-network peers additionally list sibling network names and connection-spreading status.

## Wording rules

- Interface copy speaks directly to everyday users in plain sentences.
- Internal reason codes, SHA-256 revision hashes, health policy constants, socket paths, and internal profile UUIDs never appear in main views; technical diagnostics belong exclusively in exported diagnostic bundles and collapsed log detail disclosures.

## Visual language

- Adapts to system light/dark themes and desktop accent colors using named design tokens (`style.go`, `rows.go`) and Lucide line icons (`icons.go`).
- Download rates render in blue and upload rates in orange using base-1024 units.
- Live-updating metrics and status words occupy fixed-width tabular slots (`textSlot`) so adjacent elements never jitter. Typography uses 14 pt body text, 20–24 pt headings, and never drops below 12 pt.

## Traffic chart

- The desktop overview shows current rates and a summary above the node list. Choose **Show traffic chart** to inspect history. Collapsing the chart leaves collection running. Stale data hides the rates and chart until new measurements arrive.
- Built on MyGo `ui/chart` with 1-, 5-, and 15-minute windows, monotone area series, hover readouts, and adaptive vertical scaling.
- Missing telemetry intervals render as explicit gaps in the curve rather than false drops to zero.

## Tray

- **Quick panel & click routing** (`App.trayPanelView`, `tray.ClickRouter`):
  - **Single click** on Windows and macOS (and KDE/Waybar `Activate` on Linux) toggles a native anchored Quick panel flyout (`NSPopover` on macOS, rounded DWM flyout on Windows 11) bound to its own independent signal set (`trayPanelSignals`): shows active run mode and Fusion badge, aggregate live download/upload rates, quick active exit-node turn-off, one-click Fusion proxy copy, a live **App Assistant** summary strip whenever sibling MyGo apps are attached (clicking opens **Settings › App Network Assistant**), ordered per-network connect switches and IP copy, plus **Open**, **Disconnect all**, and **Quit**.
  - **Double click** (within 250 ms) opens and focuses the main window directly.
  - **Right click** (or Control-click on macOS) opens the native OS menu with status, per-network toggles, **Show**, **Settings**, and run-mode-aware **Quit** (adding **Disconnect all and quit** in Background service mode).
- **Icon styles & macOS Dock integration**: Supports **Color** (adapting contrast to light/dark taskbars), **Monochrome** template, **White**, and **Custom** icons. Closing the window hides to the tray (and optionally hides the macOS Dock icon until reopened).

## Phones

The network detail page groups **Wi-Fi only** and **Keep available for apps**. The second control limits passive wake for this network under the global background policy. The assistant explains a Trusted Wi-Fi pause without claiming that a remote service is reachable. Android diagnostics include `android_power` totals read at export time. They cover link refreshes, standby transitions, suppressed wake requests and local multiplexer packets. Android accounts separately for the underlying transports.

The Android interface (`phone.go`, `phone_theme.go`, `phone_vpn.go`, `phone_pages.go`; engine architecture in [android.md](android.md)) follows Material Design 3 Expressive, adopting Android 12+ dynamic system color tones (falling back to `#0061A4` seed palette) with proper keyboard, status-bar, and floating-bar insets:

- **Adaptive navigation & foldables** (`App.phoneView`): Three primary destinations — **Networks**, **Devices**, and **Settings** — presented in a centered floating bottom navigation island (`App.phoneIsland`, hidden automatically while typing) or a left/right **Side navigation rail** (`App.phoneRail`) configurable in **Settings › App › Navigation**. Tablets and unfolded foldables (`≥ 600×480 dp` with aspect ratio `≥ 0.82`, or `≥ 520 dp` across a vertical half-open hinge) display a two-pane master-detail layout, with Android predictive-back gesture support (`BackRouter.FollowStack`).
- **Networks home** (`App.phoneHome`): Features a state-tinted master VPN card (connecting all saved networks concurrently or disconnecting active ones, or summarizing **Assistant mode** when running in **No-system-VPN coexistence mode** alongside Clash or another third-party VPN), a live **App Network Assistant** readiness/fallback banner when active, an **Address conflicts** banner linking directly to **Network priority** whenever running networks overlap, and an identity-keyed list of all EasyTier and Tailscale network cards with live virtual IP, online peer count, download sparkline, and standby **Wake** controls.
- **Network detail, Devices & Settings**: Tapping a network opens live charts, **Edit configuration** (**Form | TOML** with responsive stacked controls below 600 px), **Sleep / Wake**, **Exit node**, **Relay** toggle, **Wi-Fi only**, and peer rows (including verified peer `4x4` **Node ID** and **MyGo services**). **Devices** aggregates active peers across all running networks, and **Settings** displays this phone's `4x4` **Node ID** with one-click **Copy** and manages **App Network Assistant** (master switch, **No-system-VPN coexistence mode** toggle for running without Android's `VpnService` slot, and live connected sibling MyGo apps), **Always-on VPN**, **Power saving** (on-demand standby timeout vs. Keep always awake), **Trusted Wi-Fi** (with location permission guidance), **Apps using the VPN**, **Network priority**, **DNS**, **Exit node**, **VPN status notification**, appearance, latency badge layout (with live preview), **Node EasyTier version**, language, and **About**.

## Languages

Localized into **English**, **Simplified Chinese (简体中文)**, **Traditional Chinese (繁體中文)**, and **Japanese (日本語)** via MyGo ARB catalogs (`locales/*.json`, verified by `go tool mygo i18n check`), following the OS locale by default with manual override in Settings.
