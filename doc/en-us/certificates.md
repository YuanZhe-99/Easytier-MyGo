# Certificates

Checks wait for their turn with a cancellable context and read the current job when they start. Saving a replacement or removing a job cancels its active check. A late network response cannot write the old output or run its hook. A hook timeout is validated in seconds before conversion, with a maximum of 600 seconds.

EasyTier's MagicDNS gives every computer a name (`laptop.et.net`), but no certificate for HTTPS.
The daemon runs a private certificate authority (`internal/certmanager`): it issues TLS server
certificates for a network's MagicDNS name, hostname and virtual IP, writes them where a web server
(Caddy, Nginx, a Docker container) reads them, renews them before they expire, and runs a command
afterwards. Devices that should accept these certificates trust the CA once.

A Tailscale network can instead get a publicly trusted certificate from Let's Encrypt for the
node's own `<host>.<tailnet>.ts.net` name, through its tailscaled
([Let's Encrypt through Tailscale](#lets-encrypt-through-tailscale)); the same jobs write it and run
the same command.

## Certificate authority

- **Generate**: ECDSA P-256 by default (RSA 2048 or 4096 on request), 10 years by default (1 to
  30). The certificate is a CA limited to issuing leaves (`IsCA`, path length 0), may sign
  certificates and CRLs, and carries a SubjectKeyId.
- **Import**: a PEM certificate and its private key (PKCS #8, PKCS #1 or SEC 1, unencrypted). The
  import is refused unless the key belongs to the certificate, the certificate is a CA allowed to
  sign certificates, and it is valid now.
- **Replace**: generating or importing when a CA exists needs an explicit replace; the old files
  stay as `ca.crt.old` / `ca.key.old` and every job is re-issued.
- **Export**: the CA certificate (to install on phones and other computers), or, as a separate
  option, the certificate with its private key to run the same CA on another computer. The key is
  written with mode 0600 and the CLI warns that anyone holding it can issue trusted certificates.

Files live in `<state>/certs/`: `ca.crt` (0644), `ca.key` (0600), `jobs.json`, `state.json`
(history, last hook results) and the default output directories `out/<job>/`.

## Trust store

Installing the CA into the operating system's trust store changes what every program on the
computer trusts, so the daemon never does it on a client's behalf. `easytier-mygo-ctl cert trust
install|uninstall|status` runs in the caller's own process: elevated, it runs the platform's tool;
otherwise it changes nothing and prints the command to run in an administrator shell. The daemon's
status reports whether the CA is trusted and the same commands.

| System | Detected by | Install | Installed check |
|---|---|---|---|
| Windows | — | `certutil -addstore -f Root <ca.crt>` | `certutil -store Root <SHA-1>` |
| macOS | — | `security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain <ca.crt>` | SHA-1 in `security find-certificate -a -Z` of the System keychain |
| Debian, Ubuntu, Alpine | `/etc/os-release`, else `update-ca-certificates` on PATH | copy to `/usr/local/share/ca-certificates/<name>.crt`, `update-ca-certificates` | the system bundle contains the CA |
| RHEL, CentOS, Fedora | `/etc/os-release`, else `update-ca-trust` on PATH | copy to `/etc/pki/ca-trust/source/anchors/<name>.crt`, `update-ca-trust extract` | same |
| openSUSE | `/etc/os-release` | copy to `/etc/pki/trust/anchors/<name>.crt`, `update-ca-certificates` | same |
| Arch | `/etc/os-release`, else `trust` on PATH | `trust anchor --store <ca.crt>` | same |

`<name>` is `easytier-mygo-ca-` plus the first 8 hex digits of the CA's SHA-256, so a replaced CA
never overwrites the old one's file. macOS asks for confirmation in a dialog even under `sudo`.
Firefox keeps its own store unless its enterprise roots setting is on.

## Jobs

A job is one certificate kept current (`certmanager.Job`, stored in `jobs.json`):

| Field | Default | Meaning |
|---|---|---|
| `issuer` | this computer's CA | `tailscale`: Let's Encrypt through the network's tailscaled (below) |
| `network` | — | Network ID whose names the certificate carries: `<hostname>`, `<hostname>.<zone>` (when the document turns MagicDNS on), `<host>.<network>.mygo.internal` (while MyGo DNS is on, [dns.md](dns.md)) and the virtual IPv4, as its running core reports them; for a Tailscale network its hostname, MyGo name and 100.x address (not the `ts.net` name, which only Let's Encrypt can certify) |
| `dns_names`, `ips` | — | Extra names; DNS names may start with one wildcard label (`*.et.net`) |
| `out_dir` | `<state>/certs/out/<id>` | Absolute directory, created (0755) when missing |
| `cert_file`, `fullchain_file`, `key_file` | `cert.pem`, `fullchain.pem`, `key.pem` | Plain file names; `-` leaves the certificate or the full chain out |
| `cert_mode`, `key_mode` | `0644`, `0600` | Non-executable octal permissions (Unix, up to `0666`); e.g. `0640` for a container's group |
| `validity_days` | 90 | At most 397, the longest Apple platforms and Chrome accept |
| `renew_before_days` | 30 | Renewal window; a third of the lifetime counts too, whichever is longer |
| `key_type` | `ecdsa-p256` | Or `rsa-2048`, `rsa-4096` |
| `hook` | off | Command after a new certificate, see below |

Certificates carry every name in the SAN extension (`DNSNames`, `IPAddresses`); the common name
only repeats the first one. Extended key usage is server authentication. A leaf never outlives its
CA. `fullchain.pem` is the leaf followed by the CA.

Network names come only from a running core. While the network is stopped the last names seen are
kept, so stopping a network never shrinks a certificate. A job whose network was never seen
running waits (phase `waiting`) instead of issuing a certificate without those names; a forced
renewal issues with the configured names alone.

## Renewal

The manager checks every job when the daemon starts, every 6 hours after that, and within a minute
of a network reporting other names. Requests that change a job or the CA check at once, and
`cert.renew` checks on demand (`force` issues regardless). A check issues a new certificate when:

| Reason | When |
|---|---|
| `missing` | the certificate, full chain or key file is absent |
| `corrupt` | a file does not parse, the key does not match, or the two certificate files differ |
| `ca-changed` | the certificate does not verify against the current CA |
| `san-changed` | the wanted names differ from the certificate's |
| `expiring` | less than the renewal window remains, or it has expired |
| `forced` | the user asked |
| `renewed` | Let's Encrypt only: tailscaled has a newer certificate than the files |

Otherwise nothing is written and the hook does not run (`none`). New files are written as
temporary files in the target directory, synced, and renamed over the old ones only when all of
them are complete, key last; a failed write leaves the old files. Renewal runs only while the
daemon is in use: in Follow GUI mode while the app is open, in Background service mode from boot.
The privileged helper on Windows stays running after the app closes in Follow GUI mode, and the
helper keeps running for a while in No privileges mode, so the manager checks only while its daemon
would let networks run (`Options.Active`); a check that came due meanwhile runs once it is in use
again.

## Let's Encrypt through Tailscale

A job with `issuer` `tailscale` takes its certificate from the Tailscale network's own tailscaled
(`tailscale cert`), which orders it from Let's Encrypt:

- **Names:** only the node's own `<host>.<tailnet>.ts.net`, while the tailnet offers it (HTTPS
  certificates turned on in the Tailscale admin console; the status's `CertDomains`). Such a job
  takes no other names or addresses, lifetime, renewal window or key type: Let's Encrypt and
  tailscaled set them (90 days today, an ECDSA P-256 key). While HTTPS certificates are off the job
  fails with a message saying where to turn them on.
- **Public:** Let's Encrypt publishes every certificate in the Certificate Transparency logs, so
  the name becomes visible to anyone. The GUI and `cert job-set` say so before the first one.
- **Only Tailscale's own control server:** a network on a custom control server (Headscale) is
  refused, and so is any network but a Tailscale one.
- **Never another account's certificate:** the daemon asks only the job's network's tailscaled,
  only for the name that network's latest status offers; the answer must carry that name and no
  address, belong to its key, serve TLS servers and be valid now, or the files stay as they are.
  Signing in with another account changes the name, which writes that account's certificate.
- **Renewal is tailscaled's:** every check asks tailscaled for its cached certificate, which it
  renews when Let's Encrypt's renewal window (ARI) opens, else after two thirds of its lifetime.
  The files change only when the certificate does (`renewed`). Only if tailscaled is late, with less
  than a sixth of the lifetime left, does the check ask for one valid at least a third of it,
  which renews at once. Renew now rewrites the current certificate and runs the command, but
  orders nothing: Let's Encrypt limits duplicates.
- **Bounded retries:** after a failure the automatic checks wait 1 hour, then 2, 4, … up to 24
  hours, or longer when Let's Encrypt's rate limit says so (`failures`, `retry_at` in the job's
  status). A requested check (Renew now, `cert renew`, saving the job) tries at once. A network
  that is stopped, or whose tailscaled is still starting or not yet signed in, is not a failure:
  the job waits and its files stay as they are.
- **Files:** `cert.pem` is the leaf, `fullchain.pem` the leaf and Let's Encrypt's intermediates
  (never this computer's CA), `key.pem` the key as tailscaled made it (SEC 1). No private CA is
  needed. Folders, permissions, the command and the helper's approvals work as for any job.

## Hooks

A hook runs only after a new certificate was written: either a **command** (`sh -c` on Linux and
macOS, `cmd /C` on Windows, `powershell -NoLogo -NoProfile -NonInteractive -InputFormat None -Command`,
or an argument list without a shell), or an **inline script** (`Hook.Script`: PowerShell on Windows,
POSIX shell on macOS and Linux, run from a temporary script file in the user daemon or from an
administrator-owned snapshot in the privileged helper). System shells, `powershell.exe` and `taskkill`
are resolved strictly from OS system directories (on Windows `TrustedPATH` includes `System32`,
`System32\WindowsPowerShell\v1.0` and `Windows`, and the helper pins `PSModulePath`, `SystemDrive`,
`ProgramData` and `ProgramFiles` to Win32 system paths while preserving any host
`PSModuleAnalysisCachePath` so PowerShell does not re-index system modules).
`{{CERT_PATH}}`, `{{KEY_PATH}}`, `{{FULLCHAIN_PATH}}` and `{{OUT_DIR}}` are replaced, and the same
values are in `EASYTIER_MYGO_CERT_PATH`, `…_KEY_PATH`, `…_FULLCHAIN_PATH` and `…_OUT_DIR` (plus
`EASYTIER_MYGO_HOOK_ORIG_DIR` when a snapshotted user script runs). In the
user daemon the hook runs in the output directory; in the privileged helper it runs as root/SYSTEM
only when approved, with a sanitized system `PATH` and stripped loader/shell-startup environment
variables, and uses a safe administrator-owned working directory whenever `out_dir` is not
administrator-only writable (preventing Windows CWD command/DLL hijacking). It runs for at most its
timeout (30 s by default, 600 s at most); on Unix its whole process group is killed then, on Windows
its process tree. The last 16 KiB of its output, its exit code and whether the failure looks like
missing rights (exit code 126, "permission denied", the Docker socket, …) are kept in the job's
status and the daemon log. A failed hook never undoes the new certificate: the job shows a hook
warning.

## Privileged helper

The helper runs as root/SYSTEM and accepts writes from the operator and the `easytier-mygo`
group. So that an unprivileged process cannot make root/SYSTEM write arbitrary files or execute
unauthorized commands, a job in the helper writes to a folder of its own (`out_dir`) or runs a
command only while an administrator has approved exactly those settings; otherwise it writes to
`<state>/certs/out/<id>/` and saving it fails with `needs-admin`.

- **Approving** is `easytier-mygo-svc helper approve-cert -file JOB.json` (or `-job` with the job
  as base64url JSON; optional `-renew` also claims the approval and force-renews the job in one
  elevation), run with administrator rights; it refuses to run without them. It records
  the job's ID, the folder (and where it resolves, symbolic links and Windows NTFS junctions
  followed via `fsutil.ResolveRealPath`), the file names and non-executable permissions, the
  command or inline script, and the canonical resolved path and SHA-256 digest of every referenced
  hook executable or script (`Approval.Files`) in `<state>/certs/approved.json`
  (`certmanager.Approve`). Relative or missing hook script paths and user-writable native binaries
  (`.exe`, `.dll`, etc.) are refused. For inline scripts (`Hook.Script`) or text script files
  living in a user-owned folder (for example under `C:\Users\...` or `$HOME`), `Approve` copies
  the verified bytes into an immutable administrator-owned snapshot under
  `<state>/certs/hooks/<job-id>/` (`ApprovedFile.Snapshot`) and executes only the snapshot (zero
  TOCTOU), while still checking the original script's SHA-256 so user edits prompt re-approval
  rather than running a stale copy. Unclaimed pending approvals expire after 15 minutes
  (`PendingApprovalTTL`). No local API request adds an approval; removing a job or saving it
  without `out_dir`/hook drops its approval and deletes its snapshots immediately, and
  `easytier-mygo-svc helper revoke-cert -id JOB_ID` revokes an approval explicitly.
- **Checked on save, before writing, and before running:** outputs are written atomically inside
  an `os.OpenRoot` directory handle (`WriteOutputsVerified`) and inspected with
  `ReadRegularFileLimited`, blocking symlinks and NTFS junction escapes. A changed folder, file
  name, permission, command or script, a replaced/revoked approval, a missing bound network
  (`ErrNetworkMissing`), a folder or script resolving elsewhere, or a modified hook script (SHA-256
  mismatch) stops the job (it fails, nothing is written or run) until it is fixed or approved
  again (`JobStatus.NeedsApproval`). Names and the lifetime may change without approval.
- **Forced renewal and rate limits:** in the privileged helper, forcing renewal (`cert.renew
  -force`) on a job with a command requires administrator rights (`needs-admin`; run elevated via
  `easytier-mygo-svc helper renew-cert -id JOB_ID` or an elevated client). Non-admin hook runs are
  also bounded by `DefaultHookCooldown` (1 minute) so rapid config or CA changes cannot spam
  privileged command executions.
- **The command runs as root/SYSTEM.** User-owned script files are snapshotted into the helper's
  administrator-only directory on approval (use absolute paths or `EASYTIER_MYGO_HOOK_ORIG_DIR`
  for sibling files); native binaries referenced by hooks must live in administrator-only folders.
- **GUI:** saving such a job (or clicking Approve & renew / Renew now on a hooked job in the helper)
  asks for administrator approval (pkexec, the macOS password, UAC; on Windows a single-use named
  pipe `-err-pipe` returns the real error text on failure), then completes the action. **CLI:**
  `cert job-set` writes the job to a file and prints the `approve-cert` command, then `cert job-set
  -file` saves it.

The user daemon (No privileges mode) needs no approval; its hooks run as the user.

In No privileges mode the helper's certificates stay in the helper. While the helper is installed
and holds an authority or a certificate, Settings › Certificates shows them instead of the user
daemon's: the authority, its export and whether this computer trusts it, and each certificate's
state. They are not renewed in this mode and cannot be changed from here; the page says so and
points to Run mode. Exporting reads the helper's authority.

## Local API and CLI

All `cert.*` requests are write tier: they carry paths, hook output and, on export, the CA key.
A Tailscale network's status reports the name Let's Encrypt can certify as
`tailscale.cert_domain` (empty while HTTPS certificates are off or on a custom control server);
`easytier-mygo-ctl tailscale accounts` shows whether they are on.

| Request | Arguments (`Request.Cert`) | Answer |
|---|---|---|
| `cert.status` | — | `Response.Cert` (`certmanager.Status`) |
| `cert.ca.generate` | `ca`, `replace` | status, after checking every job |
| `cert.ca.import` | `cert_pem`, `key_pem`, `replace` | same |
| `cert.ca.export` | `with_key` | `Response.CertExport` |
| `cert.job.set` | `job` (replaced by ID) | status, after checking that job |
| `cert.job.remove` | `job_id` | status; the job's files stay |
| `cert.renew` | `job_id` (empty: every job), `force` | status |

The GUI offers the same in Settings › Certificates ([gui.md](gui.md)). `easytier-mygo-ctl cert`
wraps them:

```bash
easytier-mygo-ctl cert ca-generate -cn "Home CA"
easytier-mygo-ctl cert trust install          # elevated, or prints the command to run
easytier-mygo-ctl cert job-set -id web -network NETWORK-ID -dns '*.laptop.et.net' \
  -out "$HOME/certs/web" -hook 'caddy reload --config /etc/caddy/Caddyfile'
easytier-mygo-ctl cert status
easytier-mygo-ctl cert renew -force web
easytier-mygo-ctl cert ca-export home-ca.crt  # for phones and other computers
easytier-mygo-ctl cert job-set -id ts-web -issuer tailscale -network TAILSCALE-NETWORK-ID \
  -out "$HOME/certs/ts-web"                    # Let's Encrypt; prints the public-log notice
```
