//go:build !android

package phonehost

import (
	"context"
	"errors"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
)

// GetPowerStats omits phone-specific counters on desktop.
func GetPowerStats() *PowerStats { return nil }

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
func SetPolicy(Policy) bool { return true }

// StopAll does nothing outside Android.
func StopAll() {}

// BeginManual sends directly to the desktop daemon without Android policy.
func BeginManual() ManualRequest {
	return func(ctx context.Context, c *localapi.Client, r localapi.Request) error {
		_, err := c.Do(ctx, r)
		return err
	}
}

// OpenSettings does nothing outside Android.
func OpenSettings() {}

// AlwaysOn is off outside Android.
func AlwaysOn() (on, lockdown bool) { return false, false }

// CurrentLink is empty outside Android.
func CurrentLink() Link { return Link{} }

// SetLinkListener does nothing outside Android.
func SetLinkListener(func(Link)) {}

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

// BatteryOptimizationIgnored is true outside Android.
func BatteryOptimizationIgnored() bool { return true }

// RequestIgnoreBatteryOptimizations does nothing outside Android.
func RequestIgnoreBatteryOptimizations() {}
