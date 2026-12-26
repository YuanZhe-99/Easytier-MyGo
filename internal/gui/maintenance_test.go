package gui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

type diagStubHandler struct {
	localapi.Handler
	logs map[string][]string
}

func (h diagStubHandler) Handle(_ context.Context, req localapi.Request, _ localapi.Access) localapi.Response {
	if req.Type == localapi.RequestCoreLogs {
		return localapi.Response{OK: true, CoreLogs: h.logs}
	}
	return localapi.Response{OK: true}
}

// TestDiagnosticsCoreLogs verifies exported diagnostics include redacted
// core_logs per network (retaining Wintun fatal errors while scrubbing secrets
// even defensively on the GUI side).
func TestDiagnosticsCoreLogs(t *testing.T) {
	sock := testUserSocket(t)
	if len(sock) >= 80 {
		t.Fatalf("testUserSocket path too long (%d bytes): %s", len(sock), sock)
	}
	ln, err := localapi.Listen(sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- localapi.Serve(ctx, ln, diagStubHandler{
			logs: map[string][]string{
				"n1": {
					`network_secret = "never-export-this"`,
					`2026-12-26T07:44:00Z ERROR wintun::log: WinTun: Failed to setup adapter (problem code: 0x1F, ntstatus: 0xC00002F0)`,
				},
			},
		})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	a := demoApp(t)
	a.connected = true
	a.socket = sock

	d := a.buildDiagnostics(ctx)
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"core_logs"`) {
		t.Fatalf("diagnostics JSON missing core_logs: %s", text)
	}
	if !strings.Contains(text, "WinTun: Failed to setup adapter") {
		t.Fatalf("diagnostics JSON missing Wintun error line: %s", text)
	}
	if strings.Contains(text, "never-export-this") {
		t.Fatalf("diagnostics JSON leaked network_secret: %s", text)
	}
}
