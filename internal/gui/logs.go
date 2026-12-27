package gui

import (
	"errors"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/health"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// logsView is the timeline of every network's events.
func (a *App) logsView() {
	sig := a.sig
	head := paneHead{icon: iconActivity, title: L.PageLogs(), sub: L.ActivitySub(), actions: func() {
		ui.Button(L.ActionExportDiagnostics()).Key("export").OnClick(func() {
			a.exportDiagnostics()
		})
	}}
	a.pane(head, func() {
		pageColumn("logs-page", activityW, func() {
			ui.Dynamic(func() {
				_ = sig.eventsVer.Get()
				nets := sig.networks.Get()
				a.mu.Lock()
				evs := slices.Clone(a.events)
				a.mu.Unlock()
				names := make(map[string]string, len(nets))
				for _, n := range nets {
					names[n.ID] = n.Name
				}
				for i := range evs {
					if name := names[evs[i].Component.ID]; name != "" {
						evs[i].Component.ID = name
					}
				}
				eventTimeline(evs, true)
			})
		})
	})
}

// activityW is the Activity page's column, at most; eventTimeW its times'.
const (
	activityW    float32 = 820
	eventTimeW   float32 = 64
	eventOriginW float32 = 132
)

// eventTimeline lists the newest 100 events, newest first, by day: a
// muted day over a rounded list whose rows hold the time, the state's
// dot, the sentence with its detail and, when withNetwork, the network.
func eventTimeline(evs []health.Event, withNetwork bool) {
	k := tok()
	if len(evs) == 0 {
		ui.Text(L.EventsEmpty()).Style(s.TextColor(s.Palette.TextMuted), s.Margin(14, 4, 0, 4))
		return
	}
	bg := s.LightDark(s.Palette.Background, s.Palette.Surface)
	now := time.Now()
	for i := len(evs) - 1; i >= 0 && i >= len(evs)-100; {
		day := evs[i].Time.Local().Format(time.DateOnly)
		ui.Text(dayName(evs[i].Time, now)).Style(s.FontSize(sizeSmall), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted), s.Padding(18, 4, 8, 4))
		ui.Column().Key("day-"+day).Style(s.Width(s.Fill), s.Radius(listRadius), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(bg), s.Overflow(s.Clip)).Children(func() {
			first := true
			for ; i >= 0 && i >= len(evs)-100 && evs[i].Time.Local().Format(time.DateOnly) == day; i-- {
				e := evs[i]
				if !first {
					ui.Box().Style(s.Height(1), s.Width(s.Fill), s.Background(s.Palette.Border))
				}
				first = false
				text, col := eventSentence(e, k)
				ui.Row().Key(i).Style(s.Width(s.Fill), s.Gap(14), s.Padding(11, 16), s.Align(s.Start)).Children(func() {
					ui.Text(e.Time.Local().Format("15:04:05")).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.Width(eventTimeW), s.FontFeatures("tnum"), s.NoShrink(true))
					ui.Column().Style(s.Width(10), s.NoShrink(true), s.Align(s.Center), s.Padding(4, 0, 4, 0)).Children(func() { dot(col, 8) })
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(text).Selectable()
						if e.Detail != "" {
							long := len([]rune(e.Detail)) > 96
							expanded := ui.NewSignal(false)
							ui.Text(e.Detail).Style(s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.When(func() bool { return long && !expanded.Get() }, s.MaxLines(3), s.Ellipsis("…"))).Selectable()
							if long {
								ui.Button(func() string {
									if expanded.Get() {
										return L.HideEventDetails()
									}
									return L.ShowEventDetails()
								}).Expanded(expanded).OnClick(func() { expanded.Set(!expanded.Peek()) })
							}
						}
					})
					if withNetwork {
						ui.Box().Style(s.Width(eventOriginW), s.Padding(2, 8), s.Radius(6), s.Background(s.Palette.SurfaceHover), s.NoShrink(true)).Children(func() {
							ui.Text(e.Component.ID).Tooltip(e.Component.ID).Style(s.Width(s.Fill), s.FontSize(sizeSmall), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Ellipsis("…"))
						})
					}
				})
			}
		})
	}
}

// dayName names an event's day: Today, Yesterday, else its date.
func dayName(at, now time.Time) string {
	y, m, d := at.Local().Date()
	ny, nm, nd := now.Local().Date()
	today := time.Date(ny, nm, nd, 0, 0, 0, 0, time.Local)
	switch time.Date(y, m, d, 0, 0, 0, 0, time.Local) {
	case today:
		return L.DayToday()
	case today.AddDate(0, 0, -1):
		return L.DayYesterday()
	}
	return at.Local().Format(time.DateOnly)
}

// eventSentence turns a health event into words and a color.
func eventSentence(e health.Event, k tokens) (string, s.Color) {
	core := e.Component.Kind == health.KindCore
	switch e.Kind {
	case health.EventLevelChanged:
		switch e.To {
		case health.LevelHealthy:
			if core {
				return L.EventCoreHealthy(), k.good
			}
			return L.EventConnected(), k.good
		case health.LevelFailed:
			return L.EventFailed(reasonText(e.Reason)), k.bad
		case health.LevelDegraded:
			return L.EventDegraded(reasonText(e.Reason)), k.warn
		default:
			return L.EventUnknown(reasonText(e.Reason)), k.muted
		}
	case health.EventRecoveryScheduled:
		return L.EventRecoveryScheduled(), k.warn
	case health.EventRecoveryStarted:
		return L.EventRecoveryStarted(e.Attempt), k.warn
	case health.EventRecoveryFinished:
		return L.EventRecoveryFinished(), k.good
	case health.EventRecoveryExhausted:
		return L.EventRecoveryExhausted(), k.bad
	case health.EventConfigApplied:
		return L.EventConfigApplied(), k.good
	case health.EventConfigRollback:
		return L.EventConfigRollback(), k.bad
	case health.EventPathChanged:
		switch e.Reason {
		case "up":
			return L.EventPathUp(), k.good
		case "down":
			return L.EventPathDown(), k.warn
		}
		return L.EventPathGone(), k.muted
	}
	return e.Kind.String(), k.muted
}

// reasonText explains a machine reason in words.
func reasonText(r string) string {
	switch r {
	case "process-exited":
		return L.ReasonExited()
	case "rpc-timeout":
		return L.ReasonTimeout()
	case "rpc-unreachable", "no-instances", "core-not-answering":
		return L.ReasonUnreachable()
	case "starting", "core-starting":
		return L.ReasonStarting()
	case "no-peers":
		return L.ReasonNoPeers()
	case "awaiting-address":
		return L.ReasonAwaitingAddress()
	case "", "manual-stop", "core-not-running":
		return L.ReasonStopped()
	}
	return L.ReasonCollector()
}

// msgNotConnected is the toast when no daemon is connected.
func msgNotConnected() string { return L.ToastNotConnected() }

// describeError makes a daemon error readable.
func describeError(err error) string {
	switch localapi.CodeOf(err) {
	case localapi.CodeNeedsHelper:
		return L.ErrorNeedsHelper()
	case localapi.CodeConflict:
		return L.EditConflict()
	case localapi.CodeInvalidConfig:
		return L.ErrorInvalidConfig(err.Error())
	case localapi.CodeNeedsAdmin:
		return L.ErrorNeedsAdmin()
	}
	if errors.Is(err, localapi.ErrNotRunning) {
		return L.ToastNotConnected()
	}
	return err.Error()
}
