package supervisor

import "testing"

// A worker without an explicit engine runs EasyTier and says so in the
// local API, so clients can tell engines apart from the first status.
func TestDefaultEngineIsEasyTier(t *testing.T) {
	w := New(Config{ID: "net1", Dir: t.TempDir()})
	if got := w.Status().Engine; got != "easytier" {
		t.Fatalf("Status().Engine = %q, want easytier", got)
	}
}
