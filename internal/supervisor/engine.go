package supervisor

import (
	"context"
	"path/filepath"
	"time"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/telemetry"
)

// Engine is one network engine as the worker drives it (EasyTier, full or
// mini, today; Tailscale next). The worker owns the process, the health
// engine, revisions, confirmation and rollback, recovery and the traffic
// curve; the engine knows how to check a revision, which process to start,
// how to read one round of state and which system effects a round has.
//
// Notes: every method runs on the worker's goroutine, so an engine needs no
// locking of its own.
type Engine interface {
	// Kind names the engine in the local API (a profiles.Engine value).
	Kind() string
	// Binary is the executable the network's process runs.
	Binary() string
	// SetBinaries switches the executables after the old process exits.
	// Returns: an error if the old pair must be retained.
	SetBinaries(core, cli string) error
	// Preflight checks a revision file before it is started.
	// Returns: a *ConfigError when the engine refuses it.
	Preflight(ctx context.Context, path string) error
	// Prepare runs right before the process starts, after any earlier one
	// stopped (Tailscale checks the network's identity here).
	// Inputs: path is the frozen revision file.
	// Returns: an error that keeps the process from starting.
	Prepare(path string) error
	// Args are the process arguments for a run file.
	Args(path string) []string
	// Started tells the engine that a revision's process started (path is
	// the file it started with: the projected run file when there is one).
	Started(path string)
	// Stopped tells the engine the network stopped: it withdraws its
	// system effects and forgets the running revision.
	Stopped()
	// Withdraw removes the engine's system effects (such as exit routes)
	// without forgetting the revision.
	Withdraw()
	// Observe queries the running process once.
	// Inputs: starting is true inside the startup window.
	// Returns: the round; Core and Instance carry level, cause, reason
	// and detail (the worker sets their components and lifecycle).
	Observe(ctx context.Context, starting bool) Round
	// Finish runs after the worker's recovery and confirmation decisions:
	// it applies the round's system effects and fills Facts and Detail.
	// Inputs: run is the user's intent, alive whether the process runs.
	Finish(r *Round, run, alive bool)
}

// runner runs a network's engine: a child process on desktops
// (coreProcess), a library inside the daemon's process on Android
// (libRunner).
type runner interface {
	// Start starts the engine with an Engine.Args result.
	Start(args []string) error
	// Stop stops it, waiting up to timeout.
	Stop(timeout time.Duration) error
	// Alive reports whether it runs; otherwise detail says why not.
	Alive() (alive bool, detail string)
	// StartedAt is when the running engine started (zero when none).
	StartedAt() time.Time
	// Exited receives one value whenever a started engine stops by itself.
	Exited() <-chan struct{}
}

// newEngineProcess prepares the engine's runner: the engine's own when it
// runs inside this process, else a child process with its log filter
// (errors only unless the engine has its own) and extra environment, its
// output going to core.log in the network's directory.
func newEngineProcess(e Engine, dir string) runner {
	if r, ok := e.(interface{ newRunner(dir string) runner }); ok {
		if x := r.newRunner(dir); x != nil {
			return x
		}
	}
	var filter logFilter
	if f, ok := e.(interface{ logFilter() logFilter }); ok {
		filter = f.logFilter()
	}
	p := newCoreProcess(e.Binary(), filepath.Join(dir, "core.log"), filter)
	if f, ok := e.(interface{ env() []string }); ok {
		p.env = f.env()
	}
	return p
}

// Round is one observation round of an engine.
type Round struct {
	// Answered reports that the engine's management interface answered.
	Answered bool
	// Core and Instance are the round's observations.
	Core, Instance health.Observation
	// Conns are the traffic counters; Counted is false when they could
	// not be read (a gap in the curve).
	Conns   []telemetry.ConnSample
	Counted bool
	// Facts and Detail are filled by Finish for answered rounds.
	Facts  Facts
	Detail localapi.NetworkDetail
	// data is the engine's own round data, read back by Finish.
	data any
}

// Facts are a round's facts about this computer's node.
type Facts struct {
	Hostname, VirtualIPv4, CoreVersion, NATType string
	PeerCount                                   int
	// Exit is the exit-node state (nil when none is configured or used).
	Exit *localapi.ExitNodeStatus
	// Tailscale is a Tailscale network's account (nil for EasyTier).
	Tailscale *localapi.TailscaleAccount
}
