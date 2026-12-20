# Same computer

When another computer running EasyTier MyGo is on two or more of this computer's networks (for
example an EasyTier network and a tailnet), the daemon recognizes it as one computer, shows it
once, and spreads this computer's new connections to any of its addresses over all its working
networks. Nothing is paired or confirmed: an address belongs to a computer when that computer
proves it ([Recognition](#recognition)).

## Display names

Settings uses a name already supplied by a recognized peer, preferring a tailnet rename or a
readable device name. It keeps custom spelling. For machine names it formats a single local
hostname such as `MacBook-Pro.local` as **MacBook Pro** and `Mac-mini.local` as **Mac mini**.
Other domain names stay intact. Computers with the same title are distinguished by a path
address. Only the heading changes. The signed proof, computer ID, original name, DNS names,
routes and the ID used by the exclusion switch stay unchanged. No additional name is requested
from the remote operating system or sent in the recognition protocol.

## Computer ID

- Each daemon has an Ed25519 key in `<state>/computer.json` (`samehost.LoadIdentity`), made on
  first start. The computer ID shown everywhere is the first 8 bytes of SHA-256 of the public key
  in hex. The private key never leaves the file: it is not in snapshots, events, diagnostics or
  logs.
- The file also holds a hash of the operating system's machine ID (`/etc/machine-id`, Windows
  `MachineGuid`, macOS `IOPlatformUUID`). When that changes (a cloned disk or VM) a new key is
  made, so a clone is another computer.
- The user daemon and the privileged helper have separate state, so they have separate IDs. A
  run-mode change gives the other daemon's ID; nothing depends on it staying the same.

## Recognition

Every daemon answers on TCP port 25880 (`samehost.Port`) of each running network's virtual
address, and on `127.0.0.1` while a network runs without a virtual device (`samehost.Server`).
The protocol is one JSON line each way (`mygo-same/1`), 3 seconds at most:

| Question | Answer |
|---|---|
| a 32-byte nonce and the address dialed | for each running network whose address is the one dialed: a signature over the nonce, that address and the public key, and a network tag; the public key and the computer's name |
| a probe | an empty answer (the path's round trip) |

- **Only its own addresses.** A daemon signs only for an address that is its own on a running
  network. A peer cannot forward a question to another computer and present that answer as its
  own, because the signature names the address it arrived at.
- **Network tag.** The tag is an HMAC of the statement with a key only members of that network
  know: for EasyTier, derived from `network_name` and `network_secret` of the running revision
  (read from its frozen copy, never stored); for Tailscale, from the tailnet's name. An answer
  for another network with the same address fails.
- **Who asks.** Same computer (Beta) runs exclusively inside **Fusion mode** ([run-modes.md](run-modes.md)),
  where every participating EasyTier and Tailscale engine has a userspace bridge registered in
  `internal/netmux`. In Fusion mode, both the privileged helper (single TUN) and the unprivileged
  user daemon (single SOCKS5/HTTP proxy) ask online peers of every running Fusion backend, except
  public servers: new peers at once, verified ones again every 60 s, the rest every 5 minutes, at
  most 8 at a time, dialing through `netmux.DialBackend` (`Daemon.fusionDial`). In Independent mode,
  the discovery ticker is disarmed and the page reports `needs-fusion`.
- Peers without MyGo do not answer and stay as they are. A peer answering with this computer's
  own key (a loop through another network) is ignored.
- On Windows the helper adds the inbound firewall rule "EasyTier MyGo - same computer" (TCP 25880,
  for the helper's program only) at start and removes it on uninstall
  (`samehost.AllowInbound`, `RemoveInbound`).

## Paths

A path is one address of a recognized computer on one network. A computer with two or more paths
is listed (`computers`, Settings › Same computer).

- **Probe.** Every 10 s each path is probed over the same port. Two missed probes make it down;
  one answer makes it up again, with its round trip. Relayed or direct comes from the engine's
  peer list.
- **Gone.** A path whose peer leaves the network, or whose network stops on either side, is down
  at once and kept for 5 minutes, so its address still reaches the computer over its other
  paths. A path that comes back is asked again before it is trusted. After 5 minutes it is
  removed.
- **Never stale.** A path is up only while its network runs and its last probe answered.
- **Weight.** An up path takes a share of new connections of `1000 / (RTT ms + 10)` (50 ms while
  its round trip is unknown), halved when relayed (`weight`). A down path takes none.
- **Events.** A path going down, up or away is an event of kind `computer` (`path-changed`, reason
  `down`, `up` or `gone`), with the computer's name, the network and the address.

## Spreading connections

In **Fusion mode**, `internal/netmux` spreads this computer's own new connections to any recognized
computer that has two or more paths with at least one up (`Mux.SetComputers`). Nothing is forwarded
between networks, no route, ACL or other computer changes; the other computer must already accept
this one on each network.

- **Unified Fusion data plane (no separate sidecar TUN).** Connection spreading is built directly
  into `internal/netmux` (retiring the separate `internal/balancer` `mygobal0` sidecar TUN). In
  privileged Fusion mode, new outgoing connections arriving on MyGo's single Fusion TUN (`etmygo0` /
  `utun` / `EasyTier MyGo`) pass through `netmux.TUNBridge` and dial the selected path's backend; in
  No privileges Fusion mode, new connections arriving on MyGo's single Fusion SOCKS5/HTTP proxy
  (`netmux.Proxy`) spread over the exact same weighted paths. Applications keep using address X or Y
  as before.
- **Per connection.** Each new TCP connection picks an up path by weight (`ComputerPaths.Pick()`); a
  refused or failed dial tries the next path in priority order. A connection stays on its path for
  its life and is never split. UDP prefers its own address's path while that path is up, else the
  highest-weight working path.
- **Only outgoing.** Only this computer's own new outgoing connections entering MyGo's Fusion TUN or
  Fusion proxy are spread; inbound connections opened by remote peers stay on their originating
  backend.
- **Lifetime & cleanup.** The Fusion TUN and its routes are owned by `internal/netmux` (which also
  cleans up any leftover legacy table 5280 rules on Linux startup). The discovery loop disarms its
  timer (`sameNextTick == 0`) whenever Same computer is off, fewer than two networks run, or
  Independent mode is active, waking on config or network changes (`Daemon.wakeSame`).
- **Settings.** Off by default while Beta (`Settings.NoBalance` starts `true` when unset; an
  explicit `false` persists in `settings.json`). Settings › Same computer turns it on or off for
  every computer, or excludes single computers (`Settings.NoBalance`, `Settings.NoBalanceComputers`;
  `easytier-mygo-ctl computers balance on|off`, `exclude|include <id>`). The page says why it does
  not run: needs Fusion mode (`needs-fusion`), needs the privileged helper, not available on this
  system, or could not start with the reason.
- **Independent mode:** networks in Independent mode still answer on port 25880 so Fusion peers can
  recognize this computer, but this computer does not ask or spread connections until Fusion mode is
  enabled. Settings › Same computer shows a Fusion-required notice with a shortcut to Run mode and
  disables the balancing switches while Independent mode is active.

## Local API

| Request or field | Meaning |
|---|---|
| `computers` → `Response.Computers` | this computer's ID, the balancing state (`on`, `off`, `needs-fusion`, `needs-helper`, `unsupported`, `error` with `Error`), open connections, and each computer with its name, whether it is balanced or excluded, and its paths (network, address, up, round trip, relayed, connections) |
| `PeerInfo.Computer` | on a peer that is a recognized computer: its ID and the other networks it is on, and whether connections to it are spread |
| `Settings.NoBalance`, `Settings.NoBalanceComputers` | the switches above |

The fields were added within protocol version 2.
