# Same computer

When another computer running EasyTier MyGo is on two or more of this computer's networks (for
example an EasyTier network and a tailnet), the daemon recognizes it as one computer, shows it
once, and spreads this computer's new connections to any of its addresses over all its working
networks. Nothing is paired or confirmed: an address belongs to a computer when that computer
proves it ([Recognition](#recognition)).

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
- **Who asks.** Only the privileged helper asks (`Daemon.discovers`), since only a network with
  a virtual device can reach its peers from the daemon. It asks each online peer of each running
  TUN network, except public servers: new peers at once, verified ones again every 60 s, the rest
  every 5 minutes, at most 8 at a time. The connection leaves from this computer's address on
  that network and is bound to its interface (`balancer.BoundDialer`).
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

The privileged helper spreads this computer's own new connections to a computer that has two or
more paths with at least one up (`balancer.Routable`). Nothing is forwarded between networks, no
route, ACL or other computer changes; the other computer must already accept this one on each
network.

- **Adapter.** The helper creates its own network adapter (`balancer`: Linux `mygobal0`, Windows
  `MyGo Balance` through WinTun, macOS `utun`) with the address `169.254.83.1` and routes each of
  the computer's addresses to it. A user-space TCP/IP stack (gVisor) takes the connection, and the
  helper opens a new one to the chosen path's address, from this computer's address on that network
  and bound to its interface (Linux `SO_BINDTODEVICE`, Windows `IP_UNICAST_IF`, macOS
  `IP_BOUND_IF` with `-ifscope` host routes), then copies data both ways. Applications keep using
  address X or Y as before.
- **Per connection.** Each new TCP connection picks an up path by weight; a refused or failed dial
  tries the next path. A connection stays on its path for its life and is never split. UDP uses
  its own address's path while that path is up, else the best other one. A ping is answered by a
  real ping over a path.
- **Only outgoing.** Linux routes only new connections from this computer (rules at priority 5200
  for an unset source and the adapter's address, table 5280), so replies to connections the other
  computer opened keep their own network. Windows does the same by its strong host model. On macOS,
  interface-scoped routes (`-ifscope`) are installed before the global host routes and removed after
  them; new outgoing connections take `169.254.83.1` into gVisor, while packets entering the
  balancer adapter from one of this computer's own network addresses (inbound replies or
  source-bound sockets) bypass gVisor and are injected out that network's interface via
  `SOCK_RAW` + `IP_HDRINCL` + `IP_BOUND_IF` (`Balancer.passthrough`, `prepareRawIPv4`).
- **IPv4 only.** IPv6 addresses are not routed to the adapter.
- **Lifetime.** The adapter is created when the first computer is balanced and closed when none is
  and no connection is open. Rules, routes and the adapter are removed on stop, and anything a
  crashed helper left is removed at its next start.
- **Settings.** Off by default while Beta (`Settings.NoBalance` starts `true` when unset; an
  explicit `false` persists in `settings.json`). Settings › Same computer turns it on or off for
  every computer, or excludes single computers (`Settings.NoBalance`, `Settings.NoBalanceComputers`;
  `easytier-mygo-ctl computers balance on|off`, `exclude|include <id>`). The page says why it does
  not run: needs the privileged helper, not available on this system, or could not start with the
  reason.
- **Not spread:** networks without a virtual device (No privileges, `no_tun`, Tailscale userspace)
  are answered and recognized by others, but this computer does not ask over them or spread to
  them.

## Local API

| Request or field | Meaning |
|---|---|
| `computers` → `Response.Computers` | this computer's ID, the balancing state (`on`, `off`, `needs-helper`, `unsupported`, `error` with `Error`), open connections, and each computer with its name, whether it is balanced or excluded, and its paths (network, address, up, round trip, relayed, connections) |
| `PeerInfo.Computer` | on a peer that is a recognized computer: its ID and the other networks it is on, and whether connections to it are spread |
| `Settings.NoBalance`, `Settings.NoBalanceComputers` | the switches above |

The fields were added within protocol version 2.
