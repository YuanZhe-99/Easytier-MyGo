package supervisor

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
)

// blockingRegistry simulates the native library replacing its entire running set.
type blockingRegistry struct {
	EasyTierLib
	entered, release chan struct{}
	live             bool
}

// Run starts the second network during a concurrent shutdown.
func (b *blockingRegistry) Run(string) error { b.live = true; return nil }

// Retain stalls between taking the old snapshot and committing it in the library.
func (b *blockingRegistry) Retain(names ...string) error {
	close(b.entered)
	<-b.release
	b.live = false
	for _, name := range names {
		if name == "second" {
			b.live = true
		}
	}
	return nil
}

// TestConcurrentRetainCannotDropNewNetwork reproduces one network shutting down a newly started sibling.
func TestConcurrentRetainCannotDropNewNetwork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "network.toml")
	if err := os.WriteFile(path, []byte("instance_name = \"work\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		b := &blockingRegistry{entered: make(chan struct{}), release: make(chan struct{})}
		first := &libRunner{name: "first", lib: b, running: true, tunFD: -1}
		second := &libRunner{name: "second", lib: b, tunFD: -1}
		defer func() { libRunning.Lock(); delete(libRunning.names, "second"); libRunning.Unlock() }()
		go first.Stop(0)
		<-b.entered
		done := make(chan error, 1)
		go func() { done <- second.Start([]string{path}) }()
		// A mutex wait is not durable to synctest. Only drain the competing
		// start before releasing the native call when the registry is unlocked.
		if libRunning.TryLock() {
			libRunning.Unlock()
			synctest.Wait()
		}
		close(b.release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !b.live {
			t.Fatal("stale Retain removed the new instance")
		}
	})
}
