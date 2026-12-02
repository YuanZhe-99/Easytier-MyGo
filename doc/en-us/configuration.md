# Configuration

## Raw documents

Each network is a raw TOML document: EasyTier's own format, or for a Tailscale network this
application's small format ([Tailscale documents](#tailscale-documents)). The raw text is the
source of truth: nothing parses a model and re-serializes it over the user's file, so comments,
unknown fields and formatting survive.

- **Revisions** are SHA-256 hashes of the text. A save names the revision it edited from; a
  mismatch fails with a conflict and leaves the file untouched.
- **Writes** are atomic, and the previous content is backed up (ten backups per document).
- **Invalid drafts may be saved.** Activation refuses them, and runs the selected core's
  `--check-config` first. Values the core refuses without a reason are checked by the app first
  and named: an `instance_id` that is not a UUID (an empty one included), and `exit_nodes` entries
  that carry a CIDR prefix length or are not valid IP addresses.

## Form projection

The form edits a projection of the document (`configdoc.Values`). `configdoc.Changes` computes
the fields the user changed and `configdoc.ApplyValues` rewrites only their spans; every write
re-parses its result. Structures the form cannot represent stay raw-text only.

The form shows `instance_id`. When it is empty or missing, a fresh UUID is filled in and written
by the next save; a button replaces it with a new one. New networks get one when created.

ACL rules are edited in the TOML editor; the structured ACL editor returns in a later release.

## Core versions and EasyTier mini

The projection reads both EasyTier 2.6 and 2.7 documents: the VPN portal in either format (a
client range, or named clients), `tcp_stun_servers`, `socket_mark` and `prefer_peer_relay`.
The editor names what the network's core cannot run (`configdoc.VersionConflicts`): on 2.7 or
later the 2.6 portal format, before 2.7 the settings 2.7 added. Prefer existing relays is offered
on 2.7 cores, or when the document sets it.

**Mini copies.** EasyTier mini silently ignores much of a document. Instead of changing a network,
"Make a mini copy" (`network.mini-copy`) adds a new one named "<name> (mini)" ("(mini 2)", … when
taken) from its saved document with what mini ignores removed (`configdoc.StripForMini`) and a
fresh `instance_id`; the original stays as its backup. In a mini copy's editor a notice lists
what mini would still ignore, and rows mini does not run say so.

## Tailscale documents

A Tailscale network (`network.create` with engine `tailscale`, `easytier-mygo-ctl tailscale
create`) starts from `tsdoc.Template()`. `tsdoc.Parse` refuses unknown keys, so a typo or an
EasyTier setting never silently does nothing:

| Key | Default | Meaning |
|---|---|---|
| `mode` | `"userspace"` | `"userspace"`: no administrator rights, programs reach the tailnet through the proxies. `"tun"`: a network device for the whole computer; privileged helper only, one such network per computer ([run-modes.md](run-modes.md)). |
| `hostname` | `""` | The node's name in the tailnet (`""`: the computer's name); at most 63 bytes. `easytier-mygo-ctl tailscale hostname` sets it (only that value is rewritten, `tsdoc.SetHostname`) and applies it; the MagicDNS name follows unless the device was renamed in Tailscale's admin console. |
| `port` | `0` | UDP port for direct connections (`0`: a free one at each start). |
| `socks5`, `http_proxy` | `""` | Proxy listen addresses for programs; userspace mode only, loopback only, never the same address. |
| `accept_routes` | `false` | Use the subnet routes other nodes share. |
| `advertise_routes` | `[]` | Networks this node shares; no host bits, no `/0`. |
| `advertise_exit_node` | `false` | Offer this node as an exit node (adds `0.0.0.0/0` and `::/0`). |
| `shields_up` | `false` | Refuse every incoming connection. |
| `control_url` | `""` | Advanced: a control server of your own, such as Headscale (PLAN.md D9). HTTPS only (plain HTTP only on this computer), no user name, password or query; Tailscale's own names mean `""`. Set only while the node is signed out; a signed-in node keeps its server and reports `control_changed` until the next sign-in. |

The daemon enforces these as tailscaled preferences (`tsdoc.Prefs`) after each start, every
minute, and when the backend was stopped from outside, together with the managed ones: MagicDNS
inside tailscaled only in userspace mode (`CorpDNS`), Tailscale's own updater off, unattended
mode on (`ForceDaemon`). A preference tailscaled refuses marks the core failed, so a new revision
rolls back. Signing in, the exit node and DNS sources are not document settings: signing in is
`tailscale.login` (a sign-in URL or an auth key) and `tailscale.logout`, and the account (state,
login, tailnet, node name, key expiry, control server) is reported in `NetworkStatus.Tailscale`.

## Save and apply

Saving writes the document. Applying is a separate, explicit action that restarts that network's
core with a frozen copy of the saved revision. If the new revision fails during its grace period,
the daemon returns to the previously applied revision and reports why.

**Projection at start.** While MyGo DNS takes over EasyTier's MagicDNS ([dns.md](dns.md)), a core
whose revision sets `[flags] accept_dns = true` starts with a copy of it in which only that value
is `false` (`<state>/run/<id>/core.toml`, 0600, rewritten by `configdoc.SetBool` so the rest of
the text stays as it is). The revision, the document and what the editor shows do not change.

## Secrets

`network_secret` and secure-mode private keys are masked in the form, never logged, never put into
API snapshots or diagnostics, and never persisted outside the user's documents, their frozen
copies and the copy a core starts with (all 0600 in the state directory).

A Tailscale document holds no secret. The network's identity (`tailscaled.state`) lives in
`<state>/identities/<id>/` (0700; the file 0600) with up to five backups, taken after signing in,
after a key change and before a core change. A missing, empty or damaged file is restored from
the newest good backup before tailscaled starts, since an empty one would make tailscaled create
a new node; a damaged file with no good backup blocks the start and is left as it is. Only
deleting the network removes the identity; signing out deletes its backups, which then hold a
node the control server no longer accepts. An auth key is used for one sign-in and never stored,
logged or put into an error.
