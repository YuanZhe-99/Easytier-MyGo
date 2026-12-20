package phonehost

import (
	"context"
	"errors"
	"slices"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// ManualRequest sends one explicit network action after checking the original consent epoch.
type ManualRequest func(context.Context, *localapi.Client, localapi.Request) error

// ErrPolicySave indicates that a durable hold could not be read or removed.
var ErrPolicySave = errors.New("could not save VPN policy")

// stopEmptyVPN decides whether to stop the service when no routes are installed.
// Notes: missing state during a daemon start cannot confirm a manual stop.
func stopEmptyVPN(alwaysOn, known, desired bool) bool { return !alwaysOn && known && !desired }

// rememberStop records the list to restore after a service event.
func (p *Policy) rememberStop(reason string, off []string) {
	ids := uniqueIDs(off, p.Paused, p.Slept, p.AwaitConsent)
	if reason == "revoke" {
		p.AwaitConsent = ids
	} else {
		p.Resume = uniqueIDs(ids, p.Resume)
		p.AwaitConsent = nil
	}
	p.Paused = nil
	p.Slept = nil
}

// resumeAfter selects the remembered networks for the next service start.
func (p Policy) resumeAfter(source string, authorized bool) []string {
	if !authorized {
		return nil
	}
	if source == "tile" {
		return uniqueIDs(p.AwaitConsent, p.Resume)
	}
	return slices.Clone(p.AwaitConsent)
}

// uniqueIDs merges remembered sets without changing their order or their backing slices.
func uniqueIDs(lists ...[]string) []string {
	var ids []string
	for _, list := range lists {
		for _, id := range list {
			if id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}
