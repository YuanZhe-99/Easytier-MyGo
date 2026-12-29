# Health monitoring

A virtual network process can remain alive in the OS process table while its RPC portal is deadlocked or its internal network instance has exited. Process-exit supervision alone misses silent hangs, whereas blind restart loops disrupt intentional sign-in states or harmless single-node networks. EasyTier MyGo evaluates health per component, attributes faults precisely, and restarts an engine **only** when evidence proves a local failure on this device.

## Model

| Dimension | Values | Meaning |
|---|---|---|
| **Desired** | `run`, `stop` | User intent. `stop` overrides everything; automatic recovery never starts a stopped network. |
| **Lifecycle** | `starting`, `running`, `stopping`, `stopped`, `unknown` | Observed runtime state of the managed engine worker. |
| **Level** | `unknown`, `healthy`, `degraded`, `failed` | Settled health verdict after applying confirmation thresholds. |
| **Cause** | `none`, `local-fault`, `unresponsive`, `external`, `collector`, `awaiting` | Fault attribution. **Only `local-fault` and `unresponsive` can trigger automatic recovery.** |
| **Recovery** | `idle`, `scheduled`, `running`, `exhausted` | Current stage of the bounded automatic recovery pipeline. |

## What a check observes

Each **EasyTier** health probe evaluates three layers in order:

1. **Engine process**: An unexpected child-process exit classifies immediately as `failed` / `local-fault`.
2. **Management RPC response**: Collected via a bounded loopback RPC observer, the paired `easytier-cli`, or Android FFI `collect_network_infos`:
   - Node query timeout → `failed` / `unresponsive`.
   - Connection refused or `"no running instances found"` → `failed` / `local-fault`.
   - Missing CLI binary, unparsable payload, or partial peer/route failure after the node itself answered → `unknown` / `collector` (blames the observer rather than restarting a working tunnel; if the instance vanishes mid-collection, the entire observation round is discarded).
3. **Network instance**: Running with an assigned virtual IPv4 (or static/no-IP setup with peers) → `healthy`. Still waiting for DHCP address assignment or zero online peers → `degraded` / `awaiting` (a quiet single-node network never triggers restarts).

Observation accounting and routing side effects follow strict boundaries:
- **True observation counting**: Confirmation thresholds count real probe rounds only — pausing chart subscriptions or coalescing concurrent refresh requests never re-counts an older sample as fresh health evidence, while process exits, 30-second apply confirmation deadlines, and recovery timers run independently of UI chart demand ([architecture.md](architecture.md)).
- **Fault-scoped counters & route stability**: Consecutive failure counters increment solely on attributably local faults (`local-fault` and `unresponsive`). During a transient `collector` error, Fusion mode retains already-installed exit routes for the active selection without adding new routes or extending an already-confirmed offline deadline, while stopping a network or changing the exit choice still withdraws prior routes immediately.

## Tailscale networks

For **Tailscale** networks, checks query the instance's LocalAPI (`status`, 5-second deadline):

- **Engine component**: Missing socket or refused connection outside the initial startup grace window → `failed` / `local-fault`; LocalAPI timeout → `failed` / `unresponsive`; unexpected parse/observer error → `unknown` / `collector`. A preference rejected by `tailscaled` classifies as `failed` / `local-fault` so bad configuration revisions roll back automatically.
- **Tailnet node state**: `Running` with at least one online peer → `healthy`. Waiting for interactive login (`needs-login`), device approval (`needs-approval`), key renewal (`key-expired`), initial handshake, or peers (`no-peers`) → `degraded` / `awaiting`. System TUN conflict with another Windows user session → `degraded` / `external`. None of these external or user-action states ever triggers process restarts.

## Policy

`internal/health.Policy` defines the confirmation and recovery bounds:

| Parameter | Default | Effect |
|---|---|---|
| `FailThreshold` | `3` | Consecutive local failure observations required before transitioning to `failed` |
| `OKThreshold` | `2` | Consecutive healthy observations required to clear a fault |
| `GracePeriod` | `15 s` | Post-start / post-apply / post-wake window where faults are visible in telemetry but recovery is withheld |
| `BackoffBase` / `Max` | `5 s` / `60 s` | Exponential retry delay (`2×` per attempt, capped at 60 s, with ±20 % jitter) |
| `MaxAttempts` / `Window` | `3` / `10 min` | Sliding restart budget per component, persisted across recovery episodes and daemon restarts |
| `RecoveryEnabled` | `true` | Enables bounded automatic restarts (can be disabled for monitor-only operation) |

## Recovery rules

1. **Confirmed teardown before replacement**: Before launching a replacement instance, swapping engine binaries, or restoring a Tailscale identity backup, the supervisor requires confirmed shutdown of the previous engine instance. A rejected standby request leaves the network awake, and a failed disconnect preserves user `stop` intent so the next reconciliation retries stopping cleanly.
2. **Single scheduled action with self-cancellation**: A `failed` component schedules at most one recovery timer. If subsequent probes observe `healthy` before the backoff timer fires, the scheduled restart is cancelled (`BeginRecovery` refuses components that are no longer `failed` and `scheduled`).
3. **Evidence-based confirmation**: Launching a restart consumes one attempt from the sliding budget immediately; recovery counts as successful only when subsequent probes reach `healthy`, never merely because a process spawned.
4. **Startup grace**: Every restarted instance receives `GracePeriod` so normal initialization transients do not consume additional budget.
5. **Persisted sliding window**: Restart timestamps are persisted on disk so crash loops or daemon restarts cannot restart indefinitely. A manual **Connect** or **Try again** resets and re-authorizes the recovery budget; a manual **Disconnect** is never overridden.
6. **Graceful exhaustion**: Once `MaxAttempts` within `Window` is exhausted, automatic restarts stop (`exhausted`), a clear event is logged, and passive health monitoring continues so the network recovers automatically if it self-heals or when the user clicks **Try again**.

## Events

Health level transitions, recovery scheduling/execution, budget exhaustion, and multi-network peer path changes (`computer` / `path-changed`) are persisted as structured events carrying timestamp, component, old/new level, cause, reason code, attempt count, and secret-scrubbed details. Opening the GUI later displays the complete history of events that occurred while the window was closed.

## Presentation

The GUI translates health states into clear everyday language. Internal reason codes, policy thresholds, and revision hashes appear only in diagnostic bundles and expandable log details — never in primary status pills. If daemon telemetry becomes stale or disconnects, the UI marks the status `Unknown` immediately so a green connected badge never outlives live evidence. Stopped networks publish lifecycle `stopped` with level `unknown`, and newly started networks begin without stale metrics until the first fresh probe completes.
