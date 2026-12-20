# Certificates

Virtual network names such as `laptop.et.net` or `nas.home.mygo.internal` cannot obtain certificates from public Certificate Authorities. On desktop, the daemon includes an automated certificate manager (`internal/certmanager`) supporting two certificate sources:

1. **Built-in Private Certificate Authority (CA)**: Issues TLS server certificates for a network's MagicDNS names, MyGo DNS names, hostnames, virtual IPs, and custom SANs, renews them automatically before expiration, writes them atomically to disk for Caddy, Nginx, or containers, and executes reload hooks. Client devices trust your private CA once.
2. **Let's Encrypt through Tailscale**: Orders and renews publicly trusted TLS certificates for a signed-in Tailscale node's `<host>.<tailnet>.ts.net` domain via `tailscaled` ([Let's Encrypt through Tailscale](#lets-encrypt-through-tailscale)), writing the same output files and running the same reload hooks.

## Certificate authority

- **Generate**: Creates an ECDSA P-256 root CA by default (RSA 2048 and RSA 4096 are also supported) with a 10-year lifetime (configurable from 1 to 30 years), `IsCA: true`, path length `0` (leaf-issuing only), CRL signing permission, and a `SubjectKeyId`.
- **Import**: Accepts an unencrypted PEM CA certificate and matching private key (PKCS #8, PKCS #1, or SEC 1), verifying key ownership, CA basic constraints, and current validity before saving.
- **Replace**: Generating or importing over an existing CA requires explicit confirmation (`replace`). Previous files are preserved as `ca.crt.old` and `ca.key.old`, and all private-CA certificate jobs immediately re-issue against the new CA.
- **Export**: Exports either the public CA certificate alone (safe to distribute to phones, browsers, and other computers) or a combined PEM bundle containing the private key (written with mode `0600` after an explicit security warning).

CA and job metadata live under `<state>/certs/`: `ca.crt` (`0644`), `ca.key` (`0600`), `jobs.json`, `state.json`, and default output folders `out/<job-id>/`.

## Trust store

Modifying the operating system's root trust store affects every application on the machine, so the background daemon never alters system trust automatically. Instead, **Settings › Certificates** shows whether the active CA is trusted and provides a one-click command to copy, while `easytier-mygo-ctl cert trust install|uninstall|status` runs directly in your terminal (executing the native OS trust tool when elevated, or printing the exact command to run otherwise).

| Operating System | Detection | Install Command | Verification |
|---|---|---|---|
| **Windows** | Built-in | `certutil -addstore -f Root <ca.crt>` | `certutil -store Root <SHA-1>` |
| **macOS** | Built-in | `security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain <ca.crt>` | SHA-1 present in `security find-certificate -a -Z` on System keychain |
| **Debian, Ubuntu, Alpine** | `/etc/os-release` or `update-ca-certificates` | Copy to `/usr/local/share/ca-certificates/<name>.crt` and run `update-ca-certificates` | Present in system CA bundle |
| **RHEL, CentOS, Fedora** | `/etc/os-release` or `update-ca-trust` | Copy to `/etc/pki/ca-trust/source/anchors/<name>.crt` and run `update-ca-trust extract` | Present in system CA bundle |
| **openSUSE** | `/etc/os-release` | Copy to `/etc/pki/trust/anchors/<name>.crt` and run `update-ca-certificates` | Present in system CA bundle |
| **Arch Linux** | `/etc/os-release` or `trust` | `trust anchor --store <ca.crt>` | Present in system CA bundle |

Installed trust filenames use `easytier-mygo-ca-<8-hex-sha256>` so rotating a CA never overwrites an older CA entry prematurely. Note that macOS prompts for interactive confirmation even under `sudo`, and Firefox uses its own root store unless `security.enterprise_roots.enabled` is enabled.

## Jobs

Each certificate job (`certmanager.Job` in `jobs.json`) keeps one certificate set current on disk:

| Field | Default | Meaning |
|---|---|---|
| `issuer` | Private CA (`""`) | Empty for this computer's private CA, or `"tailscale"` for Let's Encrypt via the network's `tailscaled` |
| `network` | — | Optional bound network ID whose live names are included automatically: `<hostname>`, `<hostname>.<zone>` (when `accept_dns = true`), `<host>.<network>.mygo.internal` (when MyGo DNS is active), and its virtual IPv4 address |
| `dns_names`, `ips` | — | Additional SAN DNS names (single leading wildcard label such as `*.laptop.et.net` supported) and IP addresses |
| `out_dir` | `<state>/certs/out/<id>` | Absolute target directory (created with `0755` if absent) |
| `cert_file`, `fullchain_file`, `key_file` | `cert.pem`, `fullchain.pem`, `key.pem` | Output filenames (`-` omits `cert_file` or `fullchain_file`) |
| `cert_mode`, `key_mode` | `0644`, `0600` | Non-executable octal file permissions on Unix (up to `0666`, e.g. `0640` for service group access) |
| `validity_days` | `90` | Certificate lifetime in days (maximum `397`, matching Apple and Chrome TLS limits) |
| `renew_before_days` | `30` | Renewal lead window (at least one-third of `validity_days` is always honored) |
| `key_type` | `ecdsa-p256` | Leaf key algorithm (`ecdsa-p256`, `rsa-2048`, or `rsa-4096`) |
| `hook` | Disabled | Optional command or inline script run after writing a new certificate |

Leaf certificates place all names and IPs into X.509 Subject Alternative Names (`DNSNames`, `IPAddresses`), carry `ExtKeyUsageServerAuth`, never outlive their issuing CA, and write `fullchain.pem` as leaf followed by CA intermediates.

When a bound network stops temporarily, the manager retains its last observed hostnames and IPs so stopping a VPN never strips SANs from an active web server certificate. If a bound network has never run yet, the job waits in phase `waiting` until the network connects once (unless forced with `cert renew -force`).

## Renewal

The certificate manager checks jobs at daemon startup, every 6 hours while active, within 1 minute of a bound network changing its virtual IP or DNS names, immediately when a job or CA is updated, and on demand via `cert.renew`. Active checks run under a cancellable per-job context and re-read the latest job definition when starting: editing or deleting a job cancels any in-flight check immediately so a late response can never write stale files or trigger an obsolete hook.

A new certificate is written when any of the following conditions holds:

| Reason | Condition |
|---|---|
| `missing` | One or more configured output files do not exist |
| `corrupt` | An output file cannot be parsed, the private key does not match the leaf, or `cert.pem` and `fullchain.pem` disagree |
| `ca-changed` | The existing leaf certificate no longer chains to the current private CA |
| `san-changed` | The desired SAN DNS names or IP addresses differ from the existing certificate |
| `expiring` | Remaining validity is within the renewal window (or already expired) |
| `forced` | Explicit user-requested forced renewal |
| `renewed` | Let's Encrypt jobs only: `tailscaled` holds a newer certificate than the files on disk |

If none apply (`none`), files remain untouched and the hook does not run. Outputs are staged to temporary files inside the target directory, `fsync`ed, and atomically renamed into place (`key.pem` last) so partial failures leave existing certificates intact. Automatic checks pause whenever the active run mode prevents networks from running (`Options.Active`, such as Follow GUI mode while the GUI is closed) and resume immediately when a session attaches.

## Let's Encrypt through Tailscale

Setting `issuer` to `"tailscale"` obtains publicly trusted certificates via the bound Tailscale network's `tailscaled` (`CertPair`):

- **Domain and requirements**: Certifies the node's `<host>.<tailnet>.ts.net` domain when HTTPS certificates are enabled in the Tailscale admin console (`CertDomains`). Only official Tailscale coordination servers are supported (custom Headscale servers are rejected because Tailscale's DNS-01 ACME responder is not involved). Custom SANs, IP addresses, validity durations, and key types are disallowed because Let's Encrypt controls leaf parameters (90-day ECDSA P-256).
- **Certificate Transparency notice**: Because Let's Encrypt logs all issued certificates publicly in CT logs, both the GUI and `cert job-set` display a visibility notice before configuring a Let's Encrypt job.
- **Renewal and rate-limit handling**: `tailscaled` manages ACME renewal automatically (via ACME ARI or at two-thirds lifetime). MyGo updates disk files and runs reload hooks whenever `tailscaled` returns a newer certificate, and forces an early refresh only if less than one-sixth of the lifetime remains. Manual **Renew now** rewrites current files and re-runs the hook without spamming duplicate Let's Encrypt orders. Transient failures back off exponentially from 1 hour to 24 hours (honoring `Retry-After` on HTTP 429).

## Hooks

A reload hook executes only after new certificate files are committed to disk. Hooks support either:
- A **command** (`sh -c` on macOS/Linux, `cmd /C` or `powershell.exe` on Windows, or a direct argv array without a shell), or
- An **inline script** (`Hook.Script`: PowerShell on Windows, POSIX shell on macOS/Linux).

Placeholders `{{CERT_PATH}}`, `{{KEY_PATH}}`, `{{FULLCHAIN_PATH}}`, and `{{OUT_DIR}}` are expanded in commands, and matching environment variables (`EASYTIER_MYGO_CERT_PATH`, `EASYTIER_MYGO_KEY_PATH`, `EASYTIER_MYGO_FULLCHAIN_PATH`, `EASYTIER_MYGO_OUT_DIR`, plus `EASYTIER_MYGO_HOOK_ORIG_DIR` for snapshotted scripts) are provided. Hook timeouts are validated in whole seconds (30 s default, 600 s maximum); on timeout the entire Unix process group or Windows process tree is terminated. The last 16 KiB of combined output and exit status are recorded in job status without rolling back the newly written certificate.

## Privileged helper

Because the privileged helper runs as `root` or `LocalSystem` while accepting local API requests from the unprivileged operator, custom output directories (`out_dir`) and reload hooks require explicit administrator approval so unprivileged processes cannot overwrite system files or execute arbitrary root commands:

- **Administrator approval (`helper approve-cert`)**: Saving a helper job with a custom `out_dir` or hook triggers one native elevation prompt (or prints `easytier-mygo-svc helper approve-cert -file JOB.json` in the CLI; `-renew` approves and renews in one prompt). Approval resolves symlinks and NTFS junctions (`fsutil.ResolveRealPath`), rejects user-writable native executables, SHA-256-pins referenced scripts (`Approval.Files`), and copies inline or user-folder text scripts into an immutable administrator-owned snapshot under `<state>/certs/hooks/<job-id>/` to eliminate TOCTOU modification risks. Unclaimed approvals expire after 15 minutes (`PendingApprovalTTL`), and `helper revoke-cert -id JOB_ID` revokes an approval explicitly.
- **Continuous verification**: Output files are written through `os.OpenRoot` (`WriteOutputsVerified`) to block symlink/junction escapes. Any change to `out_dir`, filenames, file modes, hook command/script, resolved paths, or pinned script SHA-256 marks `JobStatus.NeedsApproval` and halts writes/hooks until re-approved via **Approve & renew**. SAN names and validity days can change freely without re-approval.
- **Forced renewal & cooldowns**: Forcing renewal (`cert.renew -force`) on a hooked job in the helper requires administrator elevation (`helper renew-cert -id JOB_ID`), and automatic hook executions enforce a 1-minute cooldown (`DefaultHookCooldown`). Restricted hooks run with system-only `PATH` (`fsutil.TrustedPATH`), sanitized environment variables, and an administrator-owned working directory whenever `out_dir` is user-writable.
- **Viewing helper certificates in No privileges mode**: In No privileges mode, user-daemon jobs run as the current user and need no approval. If an installed privileged helper already holds a CA or certificate jobs, **Settings › Certificates** displays them read-only with export and trust commands and links to **Run mode** to manage them.

## Local API and CLI

All `cert.*` requests require write-tier authorization.

| Request | Arguments (`Request.Cert`) | Response |
|---|---|---|
| `cert.status` | — | `Response.Cert` (`certmanager.Status`) |
| `cert.ca.generate` | `ca`, `replace` | Updated status after re-checking jobs |
| `cert.ca.import` | `cert_pem`, `key_pem`, `replace` | Updated status after re-checking jobs |
| `cert.ca.export` | `with_key` | `Response.CertExport` |
| `cert.job.set` | `job` (upserted by ID) | Updated status after checking the job |
| `cert.job.remove` | `job_id` | Updated status (existing certificate files on disk are preserved) |
| `cert.renew` | `job_id` (empty = all jobs), `force` | Updated status |

```bash
easytier-mygo-ctl cert ca-generate -cn "Home CA"
easytier-mygo-ctl cert trust install          # installs if elevated, else prints exact command
easytier-mygo-ctl cert job-set -id web -network NETWORK-ID -dns '*.laptop.et.net' \
  -out "$HOME/certs/web" -hook 'caddy reload --config /etc/caddy/Caddyfile'
easytier-mygo-ctl cert status
easytier-mygo-ctl cert renew -force web
easytier-mygo-ctl cert ca-export home-ca.crt  # distribute to phones and other computers
easytier-mygo-ctl cert job-set -id ts-web -issuer tailscale -network TAILSCALE-NETWORK-ID \
  -out "$HOME/certs/ts-web"                    # Let's Encrypt via Tailscale
```
