//go:build !android

package phonehost

import (
	"context"
	"errors"
)

// Start reports errors.ErrUnsupported: the daemon runs in-process on
// Android only.
func Start(func(string, ...any)) (string, error) { return "", errors.ErrUnsupported }

// Consent has nothing to ask outside Android.
func Consent(context.Context) bool { return true }

// Retry does nothing outside Android.
func Retry() {}

// GetPolicy is empty outside Android.
func GetPolicy() Policy { return Policy{} }

// SetPolicy does nothing outside Android.
func SetPolicy(Policy) {}

// Unpause does nothing outside Android.
func Unpause(string) {}

// OpenSettings does nothing outside Android.
func OpenSettings() {}

// AlwaysOn is off outside Android.
func AlwaysOn() (on, lockdown bool) { return false, false }

// CurrentWiFi is unknown outside Android.
func CurrentWiFi() string { return "" }

// AskLocation has nothing to ask outside Android.
func AskLocation(context.Context) bool { return false }

// LocationAccess reports "" outside Android.
func LocationAccess() string { return "" }

// AskBackgroundLocation has nothing to ask outside Android.
func AskBackgroundLocation(context.Context) string { return "" }

// Apps is empty outside Android.
func Apps() []App { return nil }
