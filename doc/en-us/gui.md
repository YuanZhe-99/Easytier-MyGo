# GUI

The interface is a desktop VPN client, not an engineering console (`internal/gui`). This document
states the rules it follows; `internal/gui/gui_test.go` renders every page and can write
screenshots (`SCREENSHOT_DIR`).

## Window

`MyGo-UI` supplies the window shell, caption controls, settings rows, overlays, tray, tour geometry and mobile controls. EasyTier owns the navigation order, network state, actions, icons and translations. Each flyout registers an independent signal set. A late second click after 250 ms counts as a separate click even if the first timer is still queued.

- The window has no system title bar (`TitleBarOptions`): the navigation — a sidebar, or a bar of
  top tabs ([Top tabs](#top-tabs)) — on the window's material — Mica on Windows 11, the sidebar
  material on macOS, a shade off the pane elsewhere (`windowBase`) — and with it one pane, a
  rounded box (corners per "Corners at the window's" below, a border and a faint shadow) 8 points
  from the window's edges and the navigation (`App.pane`). The pane's 44-point header
  (`paneHeader`) holds the page's icon, title and a line beside it, then a status pill or a
  choice, the page's actions, and with the sidebar on Windows and Linux the window's buttons. With the sidebar the header is the
  window's title bar; with top tabs the bar is. The title and empty room drag the window; a
  double click maximizes it.
- **Window buttons:** on Windows and Linux the window hides the system's (`HideWindowButtons`):
  Windows' would sit on the window's corner, half outside the pane, and a Linux desktop's (GTK's
  header-bar buttons) over the pane's own controls and the top tab bar's. The view draws
  minimize, maximize or restore, and close after a separator (`windowButtons`) at the end of the
  pane's header, or of the top tab bar; maximize brings Windows 11's snap layouts. Over the
  Settings sheet or a dialog they stay in place, light on the dimming. On macOS the window's
  title bar is `TitleBarHiddenInset`: AppKit puts the traffic lights at the system's standard
  inset and rounds the window's corners to match, as its own apps with a toolbar; no position is
  set by the app. In full screen there are no traffic lights and no room is kept for them
  (`App.titleRoom`).
- **The traffic lights' row** (`titleBarMetrics`): every control in it — the sidebar's top row,
  the rail, the top tab bar, the first run's strip and the pane's header beside the sidebar —
  follows the title bar MyGo reports (`ui.Context.TitleBar`, zero on Windows, on Linux and in
  full screen). Its vertical centre is the lights' centre line, `Bottom` − 7 (they are 14 points
  across), and it starts after `Left`. Heights come from `Bottom`, never from `Height`: on
  macOS 26 and 27 a hidden-inset title bar reports about 67 points, the toolbar's safe area
  included, which as a height would leave empty room above the controls and over the rail. A bar
  is as tall as its own height or the room above its controls, the controls and 4 points,
  whichever is more; the rail's first control starts 6 points under `Bottom` and the rail is
  `Left` + 4 points wide at least (`railMacWidth`, `railTopSpacerH`); the pane beside the
  sidebar moves up, to 8 points from the window's top at most, until its header's centre meets
  the lights' (`paneTop`).
- **Corners at the window's.** On Windows and Linux every corner of the pane — beside the sidebar
  or the rail, under the top tabs, and the first run's tour — takes 4 points instead of 14
  (`paneCorner`, `paneTightRadius`): a corner that meets the window's never bulges past its curve
  (Windows 11 rounds the window at 8), and the left and right corners match whatever the
  navigation does. macOS keeps 14, its window corners being larger; full screen is unchanged (no
  corners). The Settings sheet, dialogs and the tour shown again from Settings float over the
  dimmed window, never meet its edge, and keep 14 points everywhere.
- **Notices:** what needs the user whatever page shows — the helper older than the app (Update
  helper), the helper not installed or not running (Run mode settings, Start helper), the
  background service not attached, data that stopped arriving — is a card in the warning color
  under the header (`noticesView`).
- **Toast** (`App.toastView`): a passing message (“Copied …”, an error in the danger color) is a
  card centred at the window's foot, at most 520 points wide, with rounded corners and a shadow.
  Each message gets an overlay of its own, made as it comes, so it shows above the Settings sheet
  or a dialog open then rather than dimmed under it; the row it sits in lets clicks through
  around the card.

## Sidebar

- At the top Hide the sidebar and + (Add network), after the traffic lights on macOS; then
  Networks with how many, and a row per network (`sidebarNetwork`): its tile with the state's dot
  on the corner (grey while the state is unknown), its name, and its virtual address while
  connected (with an Exit label when that network routes this computer's internet traffic), else
  its state in words. The network shown stands out. A Tailscale network's tile shows waypoints
  instead of the network icon (`networkIcon`).
- At the foot: Activity, the appearance — follow the system, light and dark in turn (a sun with a
  moon, a sun, a moon) —, Settings, and the run mode as a dot and its name, or what keeps the
  background service away (Helper not installed, Helper not running, Service not running,
  Connecting…), which opens Settings at Run mode (`runChip`). The word sits in a slot as wide as
  the longest it may say, so that the dot stays put as the background service comes and goes.
- Hidden, the sidebar is a rail of icons (`sidebar_rail` in `gui.json`): show the sidebar, +, a
  tile per network named with its state in its tooltip, then the foot's buttons and the run
  mode's dot. On macOS the rail is as wide as the traffic lights' room and 4 points more
  (`railMacWidth`), so that the lights sit over it and its icons share about their centre line.
- **Navigation layout** (`Prefs.NavLayout`, `nav_layout` in `gui.json`): Settings › General ›
  Navigation chooses Sidebar (the default) or Top tabs, which applies at once
  (`App.setNavLayout`). Folding the sidebar to the rail belongs to the sidebar and is kept while
  top tabs show.
- A network's row, and its tile in the rail, can be dragged to another place in the list
  ([Network order](#network-order)).

## Top tabs

- With Top tabs no sidebar shows: a bar across the window's top (`App.topTabsView`) is its
  title bar, and the pane fills the room under it. On macOS the bar starts after the traffic
  lights. In it: + (Add network); a pill per network (`topTabPill`) — its icon with the state's
  dot on the corner, and its name, its state in the tooltip — the network shown on the pane's
  background with a border and its name in bold; then Activity, the appearance, Settings and
  the run mode as at the sidebar's foot, and on Windows and Linux the window's buttons. With
  many networks the pills scroll sideways in their strip, and the controls after it keep their
  width.
- **Live rows:** the sidebar's rows, the rail's tiles and the pills are made once per network
  (`navItem`: its ID, name and engine) and read its state as it changes, so the dot, the line
  under the name and the tooltip follow new frames without the row being made again (an open
  tooltip stays open).
- **Moving the window:** the bar itself, the room around the traffic lights and a stretch after
  the pills (24 points at least, `top-drag`) move the window, and a double click maximizes it
  (zooms it on macOS), on every system. The pills' strip only shrinks to fit (`Shrink(1)`,
  `MinWidth(0)`): it never grows over the empty room, so that room always moves the window and a
  drag on a pill never scrolls the strip. A click on a pill shows its network; a press on a pill
  or a button never moves the window.

## Network order

- The sidebar, the rail and the top tabs show the networks in one order (`orderNetworks`): the
  order the user dragged them into (`Prefs.NetworkOrder`, `network_order` in `gui.json`), then
  networks never moved, in the order they were added. The order belongs to this computer's GUI;
  Fusion's Network priority (Settings › Run mode) is the daemon's and stays apart.
- **Dragging:** a pill, a sidebar row or a rail tile drags its network within the window
  (`netDrag`). Over another network a 2-point accent bar shows on the side the dragged one would
  go — the left or right half of a pill, the top or bottom half of a row or tile; over itself
  nothing shows and nothing moves; leaving clears the bar. Dropped, the new order is saved
  (`App.moveNetwork`); dropped on the bar's or the list's empty room, the network goes last.
- A drag is no click: it never switches the network shown. Let go outside the window, nothing
  happens and the network stays where it was; a network never becomes a window of its own.

## Network pane

- **Header:** the network's name, its network name, the core version and "No virtual device"
  when it runs without one, the state as a pill (its name in a slot as wide as the longest state,
  changed in place); Edit configuration (the pencil) and Connect
  (primary) or Disconnect. A Tailscale network shows its tailnet, "Tailscale <version>" and
  "Proxy only" when it is not the whole-computer network; its pill says Sign-in needed or
  Awaiting approval while the tailnet waits for the user.
- **Connected:** why it is not fully connected when it is not (with Try again once automatic
  restarts gave up); saved changes not applied yet as an accent callout with Apply now; exit-node
  status callouts (`exitNotes`: active with Test and Edit, or why a configured exit node is not
  routing host traffic, plus IPv6-bypass and acting-as-exit notes); route overlaps as a warning
  callout (`routeNotes`, [configuration.md](configuration.md)); the
  traffic card (download, upload, the chart and its window); tiles for the virtual IPv4, the NAT
  type (a Tailscale network: its tailnet), nodes online and how long it has been connected; then
  Nodes | Activity, with a hint that a node's row copies its address on right-click and the
  node list's Sort menu ([Peer rows](#peer-rows)), and the node list. A Tailscale network adds its own callouts first ([Tailscale](#tailscale)).
- **Disconnected** (`stoppedView`): that it is not connected, the callouts above, and its
  configuration as rows (`summaryOf`, read once per saved revision, never the secret): network
  name, peers, address, virtual device, listening addresses, and exit nodes when configured, with
  Edit configuration; a document the summary cannot read says so. A Tailscale network's summary
  (`tsSummary`) is how it connects, its device name, its proxies and the subnets it shares.
- **Without current data** from the daemon (no session, or no update for a few seconds) the
  pill reads Unknown, Edit and Disconnect are off, and the pane shows only "No current data", so a
  last reported state never looks current (`shownStatus`).
- **No networks:** the pane shows "No networks yet" with Add network and Import file….

## Editing

- Dialogs that hold a form (Add network, a certificate, the certificate authority, a DNS rule,
  sign-in) close with ×, Cancel or Escape, never with a click outside, so a stray click keeps
  what was typed (`formDialogBase`).
- Edit configuration opens in the network's pane; its header has Form | TOML, Cancel, Save and
  Save and apply (saving and applying stay separate).
- The form is rows like Settings' (`formView`): Network (name, network name, secret with Show,
  device name, instance ID with Generate new), Address (automatic, virtual IPv4), Connections
  (peers and listening addresses as text areas under their rows, the virtual device), Routing
  (subnets to share, exit nodes with inline IP/no-TUN checks and an automatic internet-routing
  switch), Advanced (folded: the flags, device name, MTU), Core (Make a
  mini copy; in a mini copy, that it runs on EasyTier mini), and Delete network last. TOML is
  MyGo's editor with line numbers; switching carries unsaved edits.
- Notices above the form (`coreNotes`): in a mini copy, that it runs on EasyTier mini and which
  saved settings mini ignores; for any network, settings its core version refuses or ignores
  ([configuration.md](configuration.md)). In a mini copy, the rows mini does not run (peers and
  listening addresses beyond TCP and UDP, subnets, exit nodes, MagicDNS, KCP, QUIC) say so in the
  warning color. Make a mini copy opens the new network with a notice of what was left out.
- **Add network** (`createDialogView`) is a dialog over the dimmed window: EasyTier | Tailscale,
  then for EasyTier name, network name, secret, first peer and the virtual device as rows, then
  Import file…, Cancel and Create. For Tailscale: name, device name and Whole computer (off and
  explained without the privileged helper), a note that Create downloads Tailscale when it is
  not installed yet, Cancel and Create. With no installed core, Create installs the newest
  downloadable stable version, shows progress, creates the network, connects it and opens Sign in
  (`createTailscale`).
- **Activity** (`logsView`, the sidebar's clock): every network's events, newest 100, by day
  (Today, Yesterday, else the date), each with its time, the state's dot, the sentence with its
  detail and the network; Export diagnostics… in the header.

## Tailscale

- **Callouts** (`tsNotes`) on a running Tailscale network: Sign in while the tailnet waits for
  one (also for an expired key); the custom control server's host, a warning that it decides
  which devices this computer can reach ([configuration.md](configuration.md)); a changed control
  server with Sign in again; and when the node key expires within 30 days its date with the advice
  to turn key expiry off for an unattended computer.
- **Sign in** (`signInView`) is a dialog: the device name (saved into the document, and applied
  when the network runs, before signing in), Browser | Auth key (the key is a password field, sent
  once and never kept), and the control-server warning when the document names one. Sign in
  connects the network when it is stopped, asks the daemon for a link for up to 45 seconds while
  Tailscale starts, opens the browser on it and then shows the link with Copy link and Open in
  browser until the tailnet accepts the device; an approval the tailnet asks for is said. Signed
  in names the account and the tailnet; until the status carries them it says Finishing sign-in.
  The link is never stored.
- **Sign out** asks first: the computer leaves the tailnet until it signs in again, and the
  identity's backups are deleted.
- **Editing** a Tailscale network (`tsFormView`) shows its own form: Network (name, device name),
  Connections (Proxy only | Whole computer, port, SOCKS5 and HTTP proxies, block incoming
  connections), Routing (use shared subnets, subnets to share, offer as exit node), Advanced (the
  control server) and Delete network. Saving rewrites only the values changed (`tsForm.text`).
- **Peer rows** of a tailnet show the node's address and operating system, and capsules for an
  exit node available, and the path chip with the word alone (Direct, Relay, Offline or Idle); the
  DERP region or peer relay is in its tooltip ([Peer rows](#peer-rows)).

## Settings

- Settings opens from the gear and the run mode in the sidebar or the top tab bar, and from the
  tray, never in the pane (`settingsSheet`): a sheet over the whole window, navigation included, 64 points from its
  sides, 48 from its top and 32 from its bottom, over the window dimmed. Its header says Settings
  with ×; Escape, a click outside or × closes it.
- On the left a search field and the sections (`settingsGroups`): Preferences › General; This
  computer › Run mode, EasyTier, Tailscale, Exit node (Beta), Certificates, DNS, Same computer (Beta); EasyTier MyGo › About & updates. While the search holds
  words, the settings whose title or words hold every one of them, ignoring case, replace the
  sections, titles that match first, each with its page (`settingsHits`, `searchSettings`; every
  hit shows on its page, `TestSettingsHitsShow`); choosing one opens its page scrolled to it and
  tints it for two seconds.
- A page is a title and one sentence, no wider than 720 points, then sections: a muted title,
  with a note or buttons on its right, over a rounded list of rows (`rows`). A row starts with an
  icon in a tile, then its title and one short sentence, and ends with its control.
- **General:** Language and look (language, appearance, navigation: Sidebar | Top tabs, menu bar / tray icon style: Color, Monochrome template, White, or Custom with a 64×64 PNG preview and optional template tinting); Start and close (open at login, start
  in the tray when opened at login, the close button, on macOS hiding the Dock icon);
  Notifications (connection changes).
- **Run mode:** the three run modes as rows, the one in use marked Current and the others with
  Switch, a loading indicator while switching ([run-modes.md](run-modes.md)), then "What is the
  difference between the modes?" with Watch tour ([First run](#first-run)); the privileged
  helper, installed with its version (Update helper when it is older, Remove helper) or not; and
  **Network mode** (`fusionSettingsSection`): Independent | Fusion (Beta) toggle, live Fusion ingress
  status (single TUN device name or unified SOCKS5/HTTP proxy address), editable Fusion proxy
  address in No privileges mode, active **Address conflicts** with winner badges, and **Network
  priority** reordering (Move up / Move down).
- **EasyTier:** a callout when the daily check found a newer release; the cores
  installed (tested or untested, In use, Use, Remove); Updates — the daily check, the channel
  (Stable | Pre-releases), Install updates automatically, while it is on Install at (Any time or an
  hour, like the app's own; [architecture.md](architecture.md)), and the last automatic update
  (being updated now, installed,
  untested, rolled back with why, a failed download, a custom build kept, or checked with nothing
  to install; `coreUpdateRows`, read every 10 seconds); the official releases
  with Show pre-releases and Check for releases, each with Download (size) or Installed; then
  EasyTier mini, optional (`miniReleases`): what it is, Check for releases, and its releases, all
  of them since mini marks most as pre-releases. An installed mini core shows In use when mini
  copies run on it and has no Use: it is never the selected core.
- **Tailscale** (`tailscalePage`) lists each Tailscale network with its account (login,
  tailnet, node name, or not signed in or not connected), Proxy only or Whole computer, and
  Connect, Sign in or Sign out; its control server and its key's expiry as rows under it (the
  advice to turn key expiry off only for a key that expires); Add
  Tailscale network; when Tailscale's own app is installed on this computer, a read-only row for
  it (`loadSystemTS`, from `internal/systs`, read again every 30 seconds): its version, whether it
  runs and has its own network device, and that a Whole computer network cannot start beside it
  while it does. Updates — the daily check for a newer Tailscale (only while a version is
  installed), the channel, Install updates automatically and the last automatic update, as on the
  EasyTier core page. Versions shows the adapter's LocalAPI version and reference implementation
  once for all releases. It explains installation, lists installed versions (In use, Remove)
  and offers releases from pkgs.tailscale.com with Install, Show pre-releases and Check for
  releases. A release older than the version in use states the limit of a downgrade: an older
  tailscaled may not read an identity a newer one wrote, and a network that does not come up
  again goes back to the backup taken before the move. On macOS (`tsView.mac`) each installed version
  says where it came from (`tsSourceAbout`: MyGo build, built here, Homebrew), a stable release has
  Build here beside Install (one MyGo has not built yet has only Build here, and says Install
  comes once the build is published), and Homebrew's Tailscale, when present, has Use (`useHomebrewTS`;
  in the background service through the administrator prompt); while a version builds the list
  shows it in progress. Keep the build tools (with their size) keeps Go and Tailscale's source for
  later builds, and with automatic installs on, Build new versions on this Mac builds them here
  instead of downloading MyGo's build ([tailscale-upstream.md](tailscale-upstream.md)).

- **Exit node (Beta)** (`exitPage`, [configuration.md](configuration.md)): This computer — None and
  Allow LAN access (only for a Tailscale exit node); then every running network's candidates by
  network: an EasyTier network's exit-node list and its peers, a tailnet's nodes that offer
  themselves, each with its address and how it is known to be an exit node, and Use, Chosen,
  Active, or why it cannot be used (needs a whole-computer network, the virtual device, not on
  EasyTier mini, or on macOS in Independent mode that switching to Fusion mode is required for a
  Tailscale exit node). The page reads the daemon's state every 5 seconds.
- **Certificates** (`certsPage`, [certificates.md](certificates.md)): the certificate authority —
  Create or Import… while there is none, else its name and end date with Replace…; Export with
  Certificate… and With private key… (after a warning: one PEM file that Import accepts for both
  fields); whether this computer trusts it, and when not the command to run in an administrator
  terminal with Copy command (the GUI never asks for administrator rights). Then the certificates,
  each with its state (valid until, waiting for its network, failed — including missing bound
  network or outdated approval), Renew now (or **Approve & renew** when `JobStatus.NeedsApproval`
  is set, completing re-approval and forced renewal in one elevation prompt, and reporting any
  renewal/hook failure accurately instead of a false success toast) and Edit, its
  names, who issued it, after a failure when it tries again by itself, its folder, and a failed
  command after renewal with its last lines of output. Add certificate and Edit open a dialog
  (name, network, more names and addresses, lifetime, folder with Choose…, renewal hook choosing
  between **Command** and inline **PowerShell script** on Windows or **Shell script** on macOS and
  Linux; Remove when editing) whose buttons stay in view while its rows scroll; settings it does not
  show, made with the CLI, are kept (`jobFromDialog`). For a Tailscale network on Tailscale's
  control server the dialog offers Issued by: Let's Encrypt (Tailscale), the default, or this
  computer's authority. With Let's Encrypt it shows, in place of names, addresses and lifetime,
  the name Tailscale gives (or that HTTPS certificates are off in the tailnet, or that the name
  shows once the network is connected), and the public-log notice. Without an authority Add
  certificate stays available while a Tailscale network exists, offering only those networks and
  Let's Encrypt. In the
  privileged helper a notice and the rows say that a folder of your choice and the command need
  administrator approval: Save then asks for it (the one prompt, `approve-cert`) and saves again.
  In No privileges mode, while the helper holds an authority or certificates (`helperCerts`), the
  page shows those read-only under a notice that they are not renewed in this mode and can be
  changed in Run mode; Export and Copy command still work.
- **DNS** (`dnsPage`, [dns.md](dns.md)): Names — the Network names switch (MyGo DNS on or off),
  a row saying what it does now (working, waiting for a network, off, needs the privileged helper
  in No privileges with a Run mode button, not supported on this computer or not working with the
  reason), and the Handle all DNS switch (in No privileges Fusion mode, enables upstream resolution
  inside the unified proxy without changing OS DNS; disabled in No privileges Independent mode),
  with a warning row while it is paused (`unreachable`, `no-answer`, or `loop`,
  [dns.md](dns.md#system-dns)); Networks — each running network with the end of its names (and its
  older `et.net` names when it has them; without a virtual device, that apps here cannot reach the
  addresses) and Rename (a dialog for the name in its addresses; left empty, it follows the
  network's name, shown as the placeholder); Same names — names not answered, with Use <network>
  when several networks claim an older name; Aliases — names of the user's own with Add alias (an
  alias and the name it points at) and Remove; Other names — always visible with a context hint
  when Handle all DNS is off or in No privileges mode: Query strategy (`Ordered`, `Strict order`,
  `Parallel` with mixed-route privacy note, `Fastest`), the ordered upstream DNS list starting with
  the dynamic **System default DNS** entry (showing live detected servers) plus custom UDP/TCP/DoT/DoH
  servers with Move up / Move down / Edit / Remove / Add DNS (dialog with server address,
  conditional optional Bootstrap IP for hostname DoH/DoT, Direct | Exit node segmented control
  defaulting to Direct, and independent exit-node picker; exit entries falling back to direct show a
  warning subtitle) and Add system DNS when removed, followed by forwarding rules (Add rule: a
  domain and its servers; Remove); Look up — a name and Look up, showing its addresses and what
  answered (including exit network or direct fallback). The page reads the daemon's state every 5
  seconds.
- **Same computer (Beta)** (`computersPage`, [same-computer.md](same-computer.md)): a callout when
  connections are not spread (needs Fusion mode, needs the privileged helper, not available on this
  system, could not start with the reason); Spreading connections — the switch for every computer; then each computer
  seen on two or more networks. The heading uses an alias, a readable device name or a formatted
  hostname. A path address distinguishes duplicate headings. Spreading marks active balancing.
  Each path has a row (its network, address, working with the round trip or not responding, direct
  or relayed, connections) and the switch for that computer. With none, a row says the other
  computer needs EasyTier MyGo and both networks running here. The page
  reads the daemon's list every 5 seconds.
- **About & updates:** the version with Source code, the license with EasyTier's source code,
  the design credit with EasyTier-iOS; the app's updates — a new version with Install and
  restart, the download's progress, or when it was last checked with Check for updates — and the
  daily check with, when it is on, the automatic install (off, when idle, or daily at an hour);
  Diagnostics: the diagnostics file (Export diagnostics…) and the log folder.
- **App updates:** the daily check and "Check for updates" read the signed update of the latest
  GitHub release; "Install and restart" installs it in place and relaunches. In No privileges
  mode the user daemon stops during the install (Windows cannot replace running programs) and
  starts again with the new version; the helper then updates itself from the signed bundle (on
  macOS by code signature, [packaging.md](packaging.md)). Copies installed by a package manager
  (`.deb`) and development builds say they cannot update themselves.
- **Automatic install:** off by default. "When idle" installs a version the daily check found
  once the keyboard and mouse have been unused for 15 minutes (a desktop that does not report
  idle time never counts as idle); "Daily" installs it within the chosen hour, local time. The
  GUI looks every five minutes while it runs; a failed attempt waits six hours. An update
  installed while the window was closed into the tray relaunches into the tray
  (`autoInstallDue`, `Prefs.RelaunchHidden`). It waits while a core update runs or is due within
  15 minutes (`coresHold`), so in a shared hour the cores go first.

## First run

- The first run is a tour of six steps in one pane, no sidebar (`welcomeShell`, `tourView`); on
  macOS a strip of the window's material as wide as the rail keeps the traffic lights off it,
  and the pane's header shares their row. On
  the left the step's illustration; beside it the steps as dots, the language and Skip, the
  step, then Back and Continue. A step slides in from the side it is moved to.
- The steps: **Welcome** (what the app does, what the tour covers); **Virtual device** (with and
  without, a switch to compare: apps on this computer reach the network only with one, other
  devices reach this computer either way); **Run modes** (the three as columns to choose from,
  No privileges at first: virtual device, apps reaching the network, when networks run,
  administrator approval); **Startup and sign-in** (Background service is online from startup
  with nobody signed in; the other two only once you sign in with Open at login on, which the
  step switches); **Staying online** (sleep takes the computer offline in every run mode; where
  this system keeps it awake, with Open power settings on Windows and macOS); **Ready** (the
  choices; finishing installs the helper when the run mode needs it, one administrator prompt).
- Skip asks first, then starts in No privileges, which needs no approval. A failed finish (a
  cancelled prompt, a failed install) is said beside the buttons until the next attempt.
- The illustrations (`tourart.go`) are drawn, not pictures: this computer, seen from the front
  left above, as the system it runs on — a Windows Dev Kit, a Mac mini, a mini PC on Linux —
  with the system's logo on its top (`tour.ComputerModel`, the logos of `assets/logos`); the network's
  devices with data moving as dashes; the run modes as layers of the computer, the running
  network on the one that runs it; the startup timeline with the stretch that is online; the
  computer awake and asleep in turn. With Reduce Motion nothing moves by itself.
- Watch tour in Settings › Run mode shows the tour again as a sheet over the window
  (`tourSheet`), the run mode in use looked at first. Close, Escape or a click outside go back
  to Settings and change nothing; the last step offers to switch to a run mode looked at.
- Every page scrolls.

## Peer rows

- **Order** (`orderPeers`): this device first, then by Name (the default), Status (direct, then
  relayed, then offline), Address (numerically, none last) or Latency (EasyTier only, unknown
  last); ties go by name. A Tailscale network's Sort menu also offers Hide offline nodes, and a
  line under the list says how many are hidden. Both are remembered for every network
  (`Prefs.PeerSort`, `Prefs.HideOffline`).
- **Path** (`peerPathChip`, `viewPeerPath`): at a row's end a capsule with a light and a short word
  over the latency. The color is on the light alone — green direct, orange relayed (EasyTier
  hops, a DERP server, a peer relay), red offline, grey idle — and the words stay neutral: Direct,
  Relay, Offline, Idle. The tooltip says how it is relayed (hops, the DERP region, a peer relay),
  the latency and the loss. A tailnet's node reports no latency, so its chip has the word alone.
  An EasyTier peer's loss of 2 % or more shows after the chip in a slot kept for it, so the chip
  never moves as it comes and goes.
- **Live rows** (`App.peerList`): rows are keyed by the peer's identity and made once; their
  address line, badges, path, latency, loss and tooltips follow each new frame in place, so an
  open tooltip stays open. An expanded row's connections are made again only as they come or go.
- **Name** (`friendlyName`): a machine-style hostname (only ASCII letters, digits, `-` and `_`)
  is shown with spaces and the usual capitalization: `macbook-pro` → MacBook Pro,
  `Intel-NUC8i5BEH` → Intel NUC8i5BEH, `Mac-mini-2024` → Mac mini 2024. Words the user already
  capitalized keep their spelling; lower-case words mixing letters and digits (`nuc8i5beh`) are left
  alone. Any other hostname is shown as it is. The raw hostname is the row's tooltip. A Tailscale
  node renamed in the admin console goes by that machine name instead (`PeerInfo.Name`,
  `TailnetName`: the first MagicDNS label, unless it is the automatic name Tailscale made from the
  hostname), in the node list, its sorting and the exit-node choices.
- **Avatar** (`vendorLogo`): when a hostname word names a known maker, product line, operating
  system or provider (`mac`, `iphone`, `nuc`, `linksys`, `windows`, `aws`, …), the avatar shows that
  vendor's monochrome logo in the row's color; otherwise the first letter of the name. Only whole
  words match (split at separators, letter–digit and lower–upper boundaries), so `hp` does not match
  `php-dev`. Makers come before operating systems. This device keeps its dot.
- **Copy:** right-clicking a row (Ctrl-click on macOS, Shift+F10) offers Copy IP address, Copy
  MagicDNS name and Copy hostname, plus Use as exit node / Stop using as exit node on remote member
  peers; a copy button beside the address appears while the row is hovered or focused. A toast
  confirms what was copied. Active/selected exit peers and this device when acting as an exit node
  carry badges.
- **Same computer:** a peer that is a computer recognized on other running networks says so under
  its address ("Same computer as on <networks>", with "connections spread" while they are;
  `PeerInfo.Computer`, [same-computer.md](same-computer.md)).
- **MagicDNS name** (`peerDNSName`): while MyGo DNS answers the network (`NetworkStatus.DNSZone`),
  the node's MyGo name `PeerInfo.DNSName` (`nas.home.mygo.internal`; not offered for a name two
  nodes claim). Otherwise (`magicDNSName`) `<hostname>.<zone>` in lower case, offered only when the
  network's saved configuration has `accept_dns = true` and the hostname is a single DNS label. The
  zone is `tld_dns_zone` without its trailing dot, `et.net` by default (see `easytier-upstream.md`).
- Vendor logos are trademarks of their owners, used only to identify a device's maker; their sources
  are listed in `internal/gui/assets/logos/SOURCES.md` (see `packaging.md`, "Vendor logos").

## Wording rules

- Copy is written for the person using the app.
- Never shown in the main interface: reason codes, revision hashes, policy numbers, socket paths,
  profile IDs. Technical detail goes to the diagnostics bundle and to a collapsed "Details" area on
  the log page.

## Visual language

- MyGo light/dark themes plus the desktop accent color; status, traffic and layout values are named
  tokens (`style.go`, `rows.go`). Icons are Lucide line icons (ISC, `resources/NOTICE`) gathered in
  `icons.go`; the window buttons drawn on Windows and Linux copy Windows 11's glyphs.
- Download is blue and upload is orange; rates use 1024-based units.
- Numbers and states that change in place (rates, latencies, loss, the status pill, the run mode)
  sit in slots as wide as the widest they may say (`textSlot`), numbers in tabular figures, so
  nothing beside them moves. Latency reads in milliseconds with one decimal below a second, then
  in seconds (`formatLatency`).
- Body text 14, titles 20–24, nothing below 12.
- Design cues (colors, peer rows, status badge, timeline) follow
  [EasyTier-iOS](https://github.com/EasyTier/EasyTier-iOS); the app icon uses its artwork
  (GPL-3.0-or-later, see `resources/NOTICE`).

## Traffic chart

- Drawn with MyGo `ui/chart`: time axis, area plus monotone line, hover read-out, rounded ticks,
  legend; 1/5/15-minute windows.
- The vertical scale changes only when the data leaves it or stays below a third of it for a while.
- A missing sample is a break in the line, never a dip to zero.
- The view updates only when a new sample arrives.

## Tray

- **Clicks and Quick panel (`App.trayPanelView`, `tray.ClickRouter`):**
  - On Windows and macOS, a **single click** toggles a native floating Quick panel anchored to the
    tray icon (`mygo.NewFlyout`, `NSPopover` on macOS with system vibrancy, DWM-rounded flyout
    above the taskbar on Windows 11): header with run mode, Fusion tag, Open and Settings buttons;
    aggregate status and live download/upload rates; optional active exit-node strip (with quick
    Turn off) and Fusion proxy copy strip; scrollable network list following `Prefs.NetworkOrder`
    with per-network switches, click-to-open-network, and hover IP copy; and footer with Open,
    Disconnect all, and Quit. Opening the panel wakes daemon pushes (`setTrayPanel`) so data is
    live, and closing returns to background idle when the main window is hidden. Each open panel
    binds its own lightweight signal subset (`trayPanelSignals`, `App.initTraySignals`) synced
    alongside the main window's `appSignals` so opening or closing the panel never detaches the main
    window's signals.
  - A **double click** (within `trayDoubleClickWindow`, 250 ms) opens and focuses the main window
    without flashing the panel open.
  - A **right click** (or Control-click on macOS) opens the native context menu: status line, one
    toggle per network, Show, Settings, and Quit.
  - On Linux, the StatusNotifierItem keeps its native menu attached (with an extra Quick panel
    entry) and routes `Activate` through `tray.ClickRouter` (so KDE/Waybar clicks toggle the panel
    or focus the window on double-click).
- Quit wording follows the run mode: in No privileges and Follow GUI it disconnects every network;
  in Background service the networks keep running, with a separate "Disconnect all and quit".
- The icon reflects connected / disconnected / error. In the default Color style its gray and blue are
  lighter on a dark menu bar or taskbar and follow it when it changes, even when the app's own theme
  differs. Settings › General also offers Monochrome (automatic template tinting), White (always white),
  and Custom (any PNG, JPEG, or GIF normalized to 64×64 PNG beside `gui.json` as `tray-icon.png`,
  with an optional template-tint toggle; falls back to Color if missing). Closing the window hides
  it to the tray and says so the first time; without a tray, closing quits.
- macOS: closing into the tray also hides the Dock icon (Settings → General, on by default; also
  when started hidden at login). Minimizing keeps it; showing the window brings it back.
- macOS: a login item gets no command-line argument, and the system says it was opened at login
  only while the app finishes launching, so the GUI asks once it is ready, not before.

## Phones

MyGo already insets the root for the keyboard and system bars. Reserve 92 dp inside it for the navigation island, 20 dp beside the rail and 16 dp when the bottom inset reaches 120 dp. Hide the island while typing. Full-screen pages without navigation retain their own padding.

The Android client's screens (`phone.go`, `phone_theme.go`, `phone_vpn.go`, `phone_pages.go`; the app itself is in
[android.md](android.md)). They follow Material Design 3 Expressive as the My Apps family does
([MyApps UI](https://github.com/YuanZhe-99/MyApps-UI); Kyokai's Android client is the model
for MyGo). A phone runs in Fusion mode by default, allowing arbitrary concurrent EasyTier and
Tailscale networks under one VPN.

- **Colour and shape** (`m3Scheme`, `m3Theme`): the shared display module reads system tones on Android 12 and newer at window mount. The static Material 3 palette uses seed `#0061A4` when system tones are unavailable. Text on plain surfaces has its own contrast check. MyGo's theme takes
  the scheme's colours, so views shared with the desktop (node rows, the traffic chart, notes)
  match. Cards round 20 dp, tiles 16 dp, chips 12 dp; buttons are stadiums that square to 12 dp
  while pressed (`m3Morph`); titles are emphasized.
- **Navigation** (`App.phoneView`): three destinations, Networks, Devices and Settings. By
  default a floating bar (`App.phoneIsland`): a stadium as wide as its items, centred above the
  gesture area, over the screen's bottom on phones and unfolded foldables alike; the chosen
  destination shows its icon and label in a tinted pill, the others their icon with the label as
  a tooltip. Settings › App › Navigation position chooses Bottom, Side on wide or Side
  (`Prefs.PhoneNav`); Side navigation position puts the rail (`App.phoneRail`) on the left or the
  right (`Prefs.PhoneRailRight`). Content scrolls under the floating bar and ends clear of it.
  A vertical half-open hinge can enable two panes from 520 dp. Without it, require at least 600 by 480 dp and a width-to-height ratio of 0.82 or greater. Window-local scroll positions follow each page and network independently.
- **Back** (`App.phoneBack`): closes a sheet, a sign-in, the editor, a full screen page, Add
  network, a network, then returns to Networks. The window's `BackRouter.FollowStack` previews
  the previous page during Android predictive back. Only a completed gesture changes the host's
  selection. At Networks the system handles Back. Resuming a hidden window shows the latest state.
- **Sheets**: each sheet's open state is a `ui.Signal[bool]` in `appSignals.phoneSheets`
  (mirrored with `phoneSheets` and closed via `phoneSheetOverlay` / `phoneActionSheetOverlay`) so
  `mobile.Sheet` and `mobile.ActionSheet` preserve dismissal and animation state across updates.
- **Networks** (`App.phoneHome`): the VPN card, tinted by its state (primary container when
  connected, surface high when all active networks are on standby, error container when a network
  needs attention), with a switch that turns every saved network on concurrently or every
  running one off (`App.phoneConnectAll`), an **Address conflicts** banner (`App.phoneConflictBanner`)
  linking to Network priority whenever two running networks share a peer IP or LAN CIDR, and a
  dynamic list of all saved EasyTier and Tailscale networks (`App.phoneNetworkList` /
  `App.phoneNetworkCard`, identity-keyed `ui.For`): avatar, name, engine label, status chip
  (`StateStandby` shows standby text and a Wake button without stale stats) and switch; while
  connected, a tile with the address, nodes online and a sparkline with the download rate. With none
  saved a dashed card offers Add. Turning a network on connects it alongside any other running
  networks (`App.phoneConnect`). The first connection asks for Android's VPN consent; refused, a
  toast says the networks cannot connect.
- **A network** (`App.phoneNetworkScreen`): Back, its name and Edit; state and switch, the
  desktop's notes, the traffic chart (its hint says to touch), four tiles, Edit configuration,
  Sleep/Wake (when connected or on standby), Exit node, Wi-Fi only (`App.phoneWiFiOnlyRow`),
  then the node rows; screens shared with the desktop use "this phone" phrasing when in phone
  layout.
- **Devices** (`App.phoneDevices`): the nodes of every running (non-standby) network, network by network.
- **Settings** (`App.phoneSettings`): VPN (Always-on VPN, Power saving, trusted Wi-Fi, apps that use the VPN),
  Networks (Network priority, DNS, Exit node), App (VPN status notification, `Policy.HideStatusNotification`;
  connection notifications, `Prefs.Notify`; appearance, navigation, language, About). Network priority (`App.phonePriorityPage`) opens full screen to
  display active conflicts and reorder networks with compact M3 chevron icon buttons; DNS and Exit node
  open the desktop's Settings pages full screen (`App.phonePage`), the DNS page's dialogs
  narrowed to the window; appearance, navigation and language open a sheet of choices; About is
  the versions, the source code, the license of what the app includes and the design's credit
  (`App.phoneAbout`). The VPN rows
  (`App.phoneVPNRows`, `App.phoneVPNSheets`): Always-on VPN shows Android's setting (off, on, or
  on and blocking connections without the VPN) and opens Android's VPN settings; Power saving
  opens a sheet to switch between automatic on-demand standby (`Policy.IdleMinutes`, 1/3/5/15 min)
  and `Keep always awake` (`Policy.KeepAwake`); Trusted Wi-Fi opens a sheet that lists the names
  with a remove button, adds the current Wi-Fi (`App.addTrustedWiFi`, which asks for the location
  permission first) or a typed name, has the Reconnect when leaving switch, warns if background
  location permission (`Allow all the time`) is missing when Trusted Wi-Fi or Always-on VPN is
  active, explains under Always-on VPN why the VPN stays and warns while lockdown is on; Apps that
  use the VPN opens a sheet with a switch per launchable app.
- **Add network** (`App.phoneAdd`): Join a network (`App.phoneJoin`: display name, network name,
  secret, a peer); Import a configuration (`App.phoneImport`: a name and a TOML document, pasted
  or opened with the system's picker, in a text area of fixed height that scrolls a long
  document so Create stays on screen); Sign in to Tailscale (`App.phoneAddTailscale`), which
  adds a network named Tailscale (numbered when taken), connects it and opens its sign-in. The
  app carries Tailscale, so nothing is downloaded first. Connecting asks for the VPN consent
  first (`App.connectNetwork`).
- **Sign-in** (`App.phoneSignIn`): the desktop's sign-in as a full screen: the device name and the
  browser or an auth key; then the link with Open in browser and Copy link; then the account.
- **Editing** (`App.phoneEdit`): Form or TOML in a segmented button, the desktop's rows, and
  Save and Save and apply at the bottom. Below a 600 px wide window a row's control wraps under
  its words when it does not fit beside them (`forms.Rows.RowIn`).
- **Wide screens** (at least 600 by 480 dp and width divided by height of at least 0.82) show the Networks list in a 372 dp pane beside the
  chosen network.
- `TestPhoneRender` draws every screen at 412 × 915, and the wide layout at 904 × 1060 with the
  bottom bar and both rails, in the four languages and in dark; with `SCREENSHOT_DIR` set it
  writes them for review. `TestPhoneRowsOpen` taps every row of Settings and Add network (including
  Network priority) and checks that each opens and that a sheet comes to rest;
  `TestPhoneMultiNetworkFusionList` and `TestDesktopFusionModeView` verify multi-network Fusion UI
  rendering and zero reactive violations.

## Languages

English, Simplified Chinese, Traditional Chinese and Japanese through MyGo's ARB catalogs
(`go tool mygo i18n check`). The app follows the system language and can be switched manually.
