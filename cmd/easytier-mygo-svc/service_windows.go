package main

import (
	"context"
	"log"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/svc"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/helper"
)

// runService runs the daemon under the Windows service manager when it
// started us; ok is false when running from a console.
// Side effects: verifies StateDir is admin-owned and not a reparse point, then
// redirects standard log output to <helper state>/helper.log for Session 0 diagnosis.
func runService(run func(ctx context.Context) error) (ok bool, err error) {
	if is, _ := svc.IsWindowsService(); !is {
		return false, nil
	}
	if rp, err := fsutil.IsReparseOrSymlink(helper.StateDir); err == nil && !rp {
		if err := os.MkdirAll(helper.StateDir, 0o700); err == nil {
			if fsutil.VerifyAdminOnlyPath(helper.StateDir, true) == nil {
				logPath := filepath.Join(helper.StateDir, "helper.log")
				if lrp, err := fsutil.IsReparseOrSymlink(logPath); err == nil && !lrp {
					if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
						defer f.Close()
						log.SetOutput(f)
						log.SetFlags(log.LstdFlags)
					}
				}
			}
		}
	}
	return true, svc.Run("EasyTierMyGoHelper", handler{run})
}

type handler struct {
	run func(ctx context.Context) error
}

// Execute reports the service running, and stops the daemon when the
// service manager asks.
func (h handler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.run(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			cancel()
			if err != nil {
				log.Printf("helper exited: %v", err)
				return false, 1
			}
			return false, 0
		case r := <-req:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				<-done
				return false, 0
			}
		}
	}
}
