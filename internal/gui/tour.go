package gui

import (
	"strconv"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

// tourStep is a step of the tour (doc/en-us/gui.md, "First run").
type tourStep int

const (
	tourWelcome tourStep = iota
	tourDevice           // the virtual device, with and without
	tourModes            // the three run modes side by side
	tourStartup          // when networks come up after the computer starts
	tourAwake            // sleep takes the computer offline
	tourReady            // what was chosen; finishing installs the helper if needed
	tourSteps            // how many steps there are
)

// Layout of the tour.
const (
	tourArtW    float32 = 340  // the illustration's column
	tourArtPad  float32 = 16   // around the illustration in it
	tourBodyW   float32 = 540  // the step's column, at most
	tourPadX    float32 = 44   // the steps' side margins
	tourTopH    float32 = 60   // the row of dots, language and Skip
	tourFootH   float32 = 72   // the row of Back and Continue
	tourDot     float32 = 6    // a step's dot
	tourDotOn   float32 = 20   // the current step's dot
	tourIcon    float32 = 56   // the app's icon on the welcome
	tourTitle   float32 = 26   // a step's title
	tourLead    float32 = 15   // the welcome's sentence
	tourSlide   float32 = 28   // how far a step slides in
	tourSkipW   float32 = 320  // the card Skip opens
	tourLabelW  float32 = 132  // the run modes' row labels
	tourMark    float32 = 20   // a fact's round mark
	tourLangW   float32 = 170  // the language picker
	tourSheetW  float32 = 1040 // the tour over the window (from Settings), at most
	tourSheetH  float32 = 680
	tourSheetMW float32 = 720 // and at least
	tourSheetMH float32 = 520
)

// tourPopIn is how the ready step's check appears.
var tourPopIn = ui.CubicBezier(0.3, 1.6, 0.5, 1)

// tour is the tour's state while it shows (App.tour, under App.mu).
type tour struct {
	step    tourStep
	dir     int       // the last move: 1 forward, -1 back
	mode    runChoice // the run mode looked at; the first run's choice
	noTUN   bool      // the device step shows a network without a virtual device
	replay  bool      // opened from Settings: closing it changes nothing
	askSkip bool      // Skip asks before it skips
}

// tourEdit changes the tour's state, if it still shows.
func (a *App) tourEdit(fn func(tr *tour)) {
	a.update(func() {
		if a.tour != nil {
			fn(a.tour)
		}
	})
}

// openTour shows the tour again over the window, from Settings › Run mode,
// the run mode in use looked at first.
func (a *App) openTour() {
	a.update(func() {
		a.settingsOpen, a.settingsFocus = false, settingsFocus{}
		a.tour = &tour{replay: true, mode: a.currentChoice()}
	})
}

// closeTour closes the tour shown from Settings and goes back there.
func (a *App) closeTour() {
	a.update(func() {
		a.tour = nil
		a.settingsOpen, a.settingsAt = true, setRunMode
	})
}

// currentChoiceSig returns the active runChoice derived from the main window's
// reactive signals.
func (a *App) currentChoiceSig() runChoice {
	return currentChoiceOf(a.sig.prefs, a.sig.settings)
}

// currentChoiceOf returns the active runChoice derived from prefs and settings signals.
func currentChoiceOf(prefs *ui.Signal[Prefs], settings *ui.Signal[localapi.Settings]) runChoice {
	p := prefs.Get()
	st := settings.Get()
	switch {
	case p.Mode != ModeHelper:
		return choiceUser
	case st.Background:
		return choiceBackground
	}
	return choiceFollow
}

// tourSheet is the tour shown again from Settings: a sheet over the
// window dimmed, as Settings is. Escape, a click outside or Close closes
// it; nothing changes unless its last step switches the run mode.
func (a *App) tourSheet() {
	c := ui.Current()
	sig := a.sig
	dialogOverlay(sig.tourSheetOpen, a.closeTour, func(back, panel ui.Element) {
		back.Style(style.Background(sheetScrim), style.Padding(sheetTop, sheetX, sheetBottom, sheetX))
		panel.Style(
			style.Radius(paneRadius),
			style.Background(style.Palette.Background),
			style.Shadow(style.BoxShadow{X: 0, Y: 10, Blur: 30, Color: sheetShadow}),
			style.Overflow(style.Clip),
		)
		ui.Column().Key("tour-sheet").
			Style(
				style.Width(func() float32 { return min(max(c.Size().Get().Width-2*sheetX, tourSheetMW), tourSheetW) }),
				style.Height(func() float32 { return min(max(c.Size().Get().Height-sheetTop-sheetBottom, tourSheetMH), tourSheetH) }),
			).
			Children(func() { a.tourView() })
	})
	a.scrimWindowButtons("tour-win", sig.tourSheetOpen)
}

// tourView is the tour in the space it has (doc/en-us/gui.md, "First
// run"): the step's illustration on the left; beside it the dots of the
// steps, the language and Skip, the step, then Back and Continue.
func (a *App) tourView() {
	sig, k := a.sig, tok()
	busyFn := func() bool { return sig.busy.Get()["mode"] }
	move := func(by int) {
		a.tourEdit(func(tr *tour) {
			tr.step = max(0, min(tr.step+tourStep(by), tourReady))
			tr.dir, tr.askSkip = by, false
		})
	}
	ui.Row().Key("tour").Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Stretch)).Children(func() {
		a.tourArt()
		ui.Column().Key("tour-main").Style(style.Grow(1), style.MinWidth(0)).Children(func() {
			ui.Row().Key("tour-top").Style(style.Height(tourTopH), style.NoShrink(true), style.Padding(0, tourPadX), style.Gap(12), style.Align(style.Center)).Children(func() {
				a.tourDots()
				ui.Box().Style(style.Grow(1))
				a.languageSelect("tour-lang", tourLangW)
				ui.Show(func() bool { return sig.tourState.Get().replay }, func() {
					ui.Button(L.ActionClose()).Key("tour-close").OnClick(func() {
						a.closeTour()
					})
				})
				ui.Show(func() bool {
					ts := sig.tourState.Get()
					return !ts.replay && ts.step != tourReady
				}, func() {
					ui.Button(L.TourSkip()).Key("tour-skip").Disabled(busyFn).OnClick(func() {
						a.tourEdit(func(tr *tour) { tr.askSkip = !tr.askSkip })
					})
				})
			})
			ui.ScrollView().Key("tour-scroll").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(8, tourPadX), style.Justify(style.Center), style.Overflow(style.ClipX)).Children(func() {
				ui.DynamicOn(func() tourStep { return sig.tourState.Get().step }, func(step tourStep) {
					dir := ui.Untrack(func() int { return sig.tourState.Get().dir })
					enterX, enterY := tourSlide*float32(dir), float32(0)
					if dir == 0 {
						enterX, enterY = 0, 10
					}
					ui.Column().Key("tour-step-"+strconv.Itoa(int(step))).Style(
						style.Width(style.Fill),
						style.MaxWidth(tourBodyW),
						style.Enter(style.Opacity(0), style.Translate(enterX, enterY)),
						style.Exit(style.Opacity(0), style.Scale(0.98)),
						ui.Animate(&ui.Transition{
							Animation: ui.Animation{Duration: 320 * time.Millisecond, Ease: ui.EaseOut},
							Opacity:   true,
							Pose:      true,
						}),
					).Children(func() { a.tourStepView(step) })
				})
			})
			ui.Row().Key("tour-foot").Style(style.Height(tourFootH), style.NoShrink(true), style.Padding(0, tourPadX), style.Gap(10), style.Align(style.Center)).Children(func() {
				ui.Show(func() bool { return sig.tourState.Get().step > tourWelcome }, func() {
					ui.Button(L.TourBack()).Key("tour-back").Disabled(busyFn).OnClick(func() {
						move(-1)
					})
				})
				ui.DynamicOn(func() bool {
					ts := sig.tourState.Get()
					toast := sig.toast.Get()
					return toast.err && toast.text != "" && !ts.replay && !busyFn() && ts.step == tourReady
				}, func(showErr bool) {
					if showErr {
						ui.Text(func() string { return sig.toast.Get().text }).Style(style.FontSize(sizeSmall), style.TextColor(k.bad), style.Grow(1), style.MinWidth(0))
						return
					}
					ui.Box().Style(style.Grow(1))
				})
				ui.Show(busyFn, func() {
					ui.Spinner()
					ui.Text(L.ModeSwitching()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
				})
				nextLabel := func() string {
					ts := sig.tourState.Get()
					switch {
					case ts.step == tourWelcome:
						return L.TourStart()
					case ts.step == tourReady && ts.replay:
						return L.TourDone()
					case ts.step == tourReady && ts.mode != choiceUser:
						return L.TourInstallFinish()
					case ts.step == tourReady:
						return L.TourFinish()
					}
					return L.TourNext()
				}
				ui.PrimaryButton(nextLabel).Key("tour-next").Disabled(busyFn).OnClick(func() {
					a.mu.Lock()
					if a.tour == nil {
						a.mu.Unlock()
						return
					}
					step, replay, mode := a.tour.step, a.tour.replay, a.tour.mode
					a.mu.Unlock()
					switch {
					case step < tourReady:
						move(1)
					case replay:
						a.closeTour()
					default:
						a.chooseMode(mode)
					}
				})
			})
			ui.Show(func() bool {
				ts := sig.tourState.Get()
				return ts.active && ts.askSkip && !ts.replay
			}, func() {
				a.tourSkipCard()
			})
		})
	})
}

// tourDots are the steps as dots, the current one long.
func (a *App) tourDots() {
	sig := a.sig
	ui.Row().Key("tour-dots").Style(style.Gap(5), style.Align(style.Center)).Children(func() {
		for i := range tourSteps {
			step := i
			w := ui.AnimateTo(func() float32 {
				if sig.tourState.Get().step == step {
					return tourDotOn
				}
				return tourDot
			}, ui.Snappy)
			col := func() style.Color {
				at := sig.tourState.Get().step
				switch {
				case step == at:
					return style.Palette.Text
				case step < at:
					return style.Palette.TextMuted
				}
				return style.Palette.Border
			}
			ui.Box().Key("tour-dot-"+strconv.Itoa(int(step))).Style(
				style.Width(w.Get),
				style.Height(tourDot),
				style.Radius(tourDot/2),
				style.Background(col),
			)
		}
	})
}

// tourSkipCard asks before Skip: the first run then starts in No
// privileges, which needs no approval.
func (a *App) tourSkipCard() {
	ui.Column().Key("tour-skip-card").Style(
		style.Position(style.Absolute), style.Top(tourTopH-4), style.Right(tourPadX-12), style.Width(tourSkipW),
		style.Padding(16), style.Gap(10), style.Radius(cardRadius), style.Background(style.Palette.Background),
		style.BorderWidth(1), style.BorderColor(style.Palette.Border),
		style.Shadow(style.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: 0, Color: sheetShadow.Alpha(0.4)}),
		style.Enter(style.Opacity(0), style.Translate(0, -6)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut},
			Opacity:   true,
			Pose:      true,
		}),
	).Children(func() {
		ui.Text(L.TourSkipTitle()).Style(style.FontWeight(style.Bold))
		ui.Text(L.TourSkipBody()).Style(style.FontSize(sizeSmall+1), style.TextColor(style.Palette.TextMuted))
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Justify(style.End)).Children(func() {
			ui.Button(L.TourSkipKeep()).Key("tour-skip-keep").OnClick(func() {
				a.tourEdit(func(tr *tour) { tr.askSkip = false })
			})
			ui.PrimaryButton(L.TourSkip()).Key("tour-skip-go").OnClick(func() {
				a.tourEdit(func(tr *tour) { tr.askSkip = false })
				a.chooseMode(choiceUser)
			})
		})
	})
}

// tourArt is the step's illustration (tourart.go), its values animated
// here as the step's choices change.
func (a *App) tourArt() {
	sig, k := a.sig, tok()
	col := artColors{
		text: style.Palette.Text, muted: style.Palette.TextMuted, card: style.Palette.Background, edge: style.Palette.Border,
		flow: k.download, inbound: k.local, cross: k.bad, accent: style.Palette.Accent, good: k.good,
	}
	bool1 := func(b bool) float32 {
		if b {
			return 1
		}
		return 0
	}
	tunAnim := ui.AnimateTo(func() float32 { return bool1(!sig.tourState.Get().noTUN) }, ui.Smooth)
	modeAnim := ui.AnimateTo(func() float32 { return float32(sig.tourState.Get().mode) }, ui.Smooth)
	loginAnim := ui.AnimateTo(func() float32 { return bool1(sig.openAtLogin.Get()) }, ui.Smooth)
	barYAnim := ui.AnimateTo(func() float32 {
		ts := sig.tourState.Get()
		login := sig.openAtLogin.Get()
		if ts.mode != choiceBackground {
			if login {
				return 316
			}
			return 356
		}
		return 136
	}, ui.Smooth)
	barHAnim := ui.AnimateTo(func() float32 {
		ts := sig.tourState.Get()
		login := sig.openAtLogin.Get()
		if ts.mode != choiceBackground {
			if login {
				return 84
			}
			return 44
		}
		return 334
	}, ui.Smooth)
	waitAnim := ui.AnimateTo(func() float32 {
		ts := sig.tourState.Get()
		return bool1(ts.mode != choiceBackground && !sig.openAtLogin.Get())
	}, ui.Smooth)

	ui.Box().Key("tour-art").Style(style.Width(tourArtW), style.NoShrink(true), style.Height(style.Fill), style.Background(style.Palette.Surface), style.Overflow(style.Clip)).Children(func() {
		ui.DynamicOn(func() tourStep { return sig.tourState.Get().step }, func(step tourStep) {
			var popAnim *ui.Animated
			if step == tourReady {
				popAnim = ui.Keyframes(
					[]ui.Keyframe{{Value: 0}, {At: 450 * time.Millisecond, Value: 1, Ease: tourPopIn}},
					ui.KeyframeOptions{Delay: 300 * time.Millisecond},
				)
			}
			var latest artState
			scene := ui.Box().Key("tour-art-"+strconv.Itoa(int(step))).Style(
				style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0),
				style.Enter(style.Opacity(0)),
				style.Exit(style.Opacity(0)),
				ui.Animate(&ui.Transition{
					Animation: ui.Animation{Duration: 300 * time.Millisecond, Ease: ui.EaseOut},
					Opacity:   true,
				}),
			)
			ui.Effect(func() {
				ts := sig.tourState.Get()
				mode0 := ts.mode
				if ts.replay {
					mode0 = a.currentChoiceSig()
				}
				var pop float32
				if popAnim != nil {
					pop = popAnim.Get()
				}
				latest = artState{
					step:  step,
					tun:   tunAnim.Get(),
					mode:  modeAnim.Get(),
					login: loginAnim.Get(),
					barY:  barYAnim.Get(),
					barH:  barHAnim.Get(),
					wait:  waitAnim.Get(),
					pop:   pop,
					mode0: mode0,
				}
				scene.Repaint()
			})
			scene.Draw(func(p *ui.Painter, r ui.Rect) {
				s := latest
				s.still = p.ReduceMotion()
				drawArt(p, ui.Rect{X: r.X + tourArtPad, Y: r.Y + tourArtPad, W: r.W - 2*tourArtPad, H: r.H - 2*tourArtPad}, s, col)
			})
		})
	})
}

// tourHeading is a step's title and its sentence.
func tourHeading[T1, T2 ui.StringValue](title T1, body T2) {
	ui.Text(title).Style(style.FontSize(tourTitle), style.FontWeight(style.Bold))
	ui.Text(body).Style(style.TextColor(style.Palette.TextMuted), style.Margin(10, 0, 0, 0))
}

// tourStepView is the content of a step.
func (a *App) tourStepView(step tourStep) {
	switch step {
	case tourWelcome:
		a.tourWelcomeStep()
	case tourDevice:
		a.tourDeviceStep()
	case tourModes:
		a.tourModesStep()
	case tourStartup:
		a.tourStartupStep()
	case tourAwake:
		tourAwakeStep()
	case tourReady:
		a.tourReadyStep()
	}
}

// tourWelcomeStep: the app, what it does, and what the tour covers.
func (a *App) tourWelcomeStep() {
	if appIcon != nil {
		ui.Image(appIcon).Style(style.Width(tourIcon), style.Height(tourIcon))
	}
	ui.Text(L.WelcomeTitle()).Style(style.FontSize(sizeTitle+6), style.FontWeight(style.Bold), style.Margin(16, 0, 0, 0))
	ui.Text(L.TourWelcomeBody()).Style(style.FontSize(tourLead), style.TextColor(style.Palette.TextMuted), style.Margin(10, 0, 0, 0))
	ui.Row().Key("tour-topics").Style(style.Wrap(true), style.Gap(8), style.Margin(18, 0, 0, 0)).Children(func() {
		for _, s := range []string{L.TourTopicDevice(), L.TourTopicModes(), L.TourTopicStartup(), L.TourTopicAwake()} {
			ui.Row().Style(style.Height(26), style.Padding(0, 11), style.Radius(999), style.Align(style.Center), style.Background(style.Palette.Surface)).Children(func() {
				ui.Text(s).Style(style.FontSize(sizeSmall), style.NoWrap(true))
			})
		}
	})
	ui.Text(L.TourWelcomeNote()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted), style.Margin(16, 0, 0, 0))
}

// tourFact is a line with a mark: yes (1), no (-1) or a note (0).
func tourFact(kind int, text string) {
	k := tok()
	icon, ink := iconInfo, style.Palette.TextMuted
	switch kind {
	case 1:
		icon, ink = iconCheck, k.good
	case -1:
		icon, ink = iconClose, k.bad
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Start), style.Margin(10, 0, 0, 0)).Children(func() {
		ui.Box().Style(style.Width(tourMark), style.Height(tourMark), style.NoShrink(true), style.Radius(tourMark/2), style.Align(style.Center), style.Justify(style.Center), style.Background(ink.Alpha(0.14))).Children(func() {
			ui.Icon(icon).Style(style.Width(12), style.Height(12), style.TextColor(ink))
		})
		ui.Text(text).Style(style.Grow(1), style.MinWidth(0))
	})
}

// tourDeviceStep: what a virtual device gives, with a switch to see the
// network without one.
func (a *App) tourDeviceStep() {
	sig := a.sig
	tourHeading(L.TourDeviceTitle(), L.TourDeviceBody())
	ui.Row().Style(style.Margin(18, 0, 6, 0)).Children(func() {
		syncSegmented(func() int {
			if sig.tourState.Get().noTUN {
				return 1
			}
			return 0
		}, func(idx int) {
			a.tourEdit(func(tr *tour) { tr.noTUN = idx == 1 })
		}, L.TourWithDevice(), L.TourWithoutDevice()).Key("tour-tun")
	})
	ui.DynamicOn(func() bool { return sig.tourState.Get().noTUN }, func(noTUN bool) {
		if noTUN {
			tourFact(-1, L.TourDeviceAppsNo())
			tourFact(1, L.TourDeviceInboundNo())
			tourFact(0, L.TourDeviceNoApproval())
			return
		}
		tourFact(1, L.TourDeviceAppsYes())
		tourFact(1, L.TourDeviceInbound())
		tourFact(0, L.TourDeviceNeedsHelper())
	})
}

// tourModesStep: the three run modes as columns to choose from, what sets
// them apart as rows, and what the one chosen suits.
func (a *App) tourModesStep() {
	sig := a.sig
	tourHeading(L.TourModesTitle(), L.TourModesBody())
	tint := style.Palette.Accent.Alpha(0.1)
	lines := []string{L.TourModeUserLine(), L.TourModeFollowLine(), L.TourModeBackgroundLine()}
	busyFn := func() bool { return sig.busy.Get()["mode"] }

	ui.Row().Key("tour-mode-heads").Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Stretch), style.Margin(20, 0, 0, 0)).Children(func() {
		ui.Box().Style(style.Width(tourLabelW), style.NoShrink(true))
		for idx, item := range runModes() {
			i, m := idx, item
			activeFn := func() bool { return sig.tourState.Get().mode == m.choice }
			onSig := ui.NewSignal(ui.Untrack(activeFn))
			ui.Watch(activeFn, func(v, _ bool) {
				if onSig.Peek() != v {
					onSig.Set(v)
				}
			})
			b := ui.ToggleBase(onSig).Key("tour-mode-"+strconv.Itoa(i)).Style(
				style.Grow(1), style.Basis(0), style.MinWidth(0), style.Padding(10), style.Radius(10, 10, 0, 0),
				style.BorderWidth(3, 0, 0, 0), style.BorderColor(style.Transparent), style.Background(style.Palette.Surface),
				style.Hover(style.Background(style.Palette.SurfaceHover)),
				style.When(activeFn, style.BorderColor(style.Palette.Accent), style.Background(tint)),
			).Label(m.title).Disabled(busyFn).OnChange(func() {
				a.tourEdit(func(tr *tour) { tr.mode = m.choice })
				if !onSig.Peek() {
					onSig.Set(true)
				}
			})
			b.Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
					ui.Text(m.title).Style(style.FontWeight(style.Bold), style.TextColor(func() style.Color {
						if activeFn() {
							return style.Palette.Accent
						}
						return style.Palette.Text
					}))
					ui.Text(lines[i]).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
				})
			})
		}
	})
	rows := [][4]string{
		{L.TourRowDevice(), L.TourDeviceNo(), L.TourDeviceYes(), L.TourDeviceYes()},
		{L.TourRowApps(), L.TourAppsNo(), L.TourAppsYes(), L.TourAppsYes()},
		{L.TourRowWhen(), L.TourWhenOpen(), L.TourWhenOpen(), L.TourWhenStartup()},
		{L.TourRowApproval(), L.TourApprovalNone(), L.TourApprovalOnce(), L.TourApprovalOnce()},
	}
	for ri, row := range rows {
		ui.Row().Key("tour-mode-row-"+strconv.Itoa(ri)).Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Stretch)).Children(func() {
			ui.Box().Style(style.Width(tourLabelW), style.NoShrink(true), style.Padding(8, 0), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
				ui.Text(row[0]).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
			})
			for idx := range 3 {
				i := idx
				activeFn := func() bool { return sig.tourState.Get().mode == runChoice(i) }
				activeAttr := style.Background(tint)
				if ri == len(rows)-1 {
					activeAttr = style.Of(style.Background(tint), style.Radius(0, 0, 10, 10))
				}
				cell := ui.Box().Style(
					style.Grow(1), style.Basis(0), style.MinWidth(0), style.Padding(8, 10),
					style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0),
					style.When(activeFn, activeAttr),
				)
				cell.Children(func() {
					ui.Text(row[i+1]).Style(
						style.FontSize(sizeSmall+1),
						style.TextColor(style.Palette.Text),
						style.FontWeight(func() style.Weight {
							if activeFn() {
								return style.Bold
							}
							return style.Regular
						}),
					)
				})
			}
		})
	}
	ui.Text(func() string {
		m := sig.tourState.Get().mode
		return []string{L.TourModeUserNote(), L.TourModeFollowNote(), L.TourModeBackgroundNote()}[m]
	}).Style(style.FontSize(sizeSmall+1), style.Margin(14, 0, 0, 0))
}

// tourStartupStep: when the networks come up after the computer starts in
// the run mode looked at, and the open-at-login switch.
func (a *App) tourStartupStep() {
	sig := a.sig
	tourHeading(func() string {
		if sig.tourState.Get().mode == choiceBackground {
			return L.TourStartupSvcTitle()
		}
		return L.TourStartupAppTitle()
	}, func() string {
		m := sig.tourState.Get().mode
		if m == choiceBackground {
			return L.TourStartupSvcBody()
		}
		return L.TourStartupAppBody(modeTitle(m))
	})
	subFn := func() string {
		switch {
		case sig.tourState.Get().mode == choiceBackground:
			return L.TourLoginSvc()
		case sig.openAtLogin.Get():
			return L.TourLoginOn()
		}
		return L.TourLoginOff()
	}
	ui.Row().Key("tour-login-row").Style(style.Width(style.Fill), style.Gap(12), style.Padding(12, 14), style.Radius(cardRadius), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Align(style.Center), style.Margin(18, 0, 0, 0)).Children(func() {
		ui.Box().Style(style.Width(tileSize), style.Height(tileSize), style.NoShrink(true), style.Radius(8), style.Align(style.Center), style.Justify(style.Center), style.Background(tileBackground())).Children(func() {
			ui.Icon(iconPower).Style(style.Width(16), style.Height(16), style.TextColor(style.Palette.TextMuted))
		})
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
			ui.Text(L.SettingsLaunchAtLogin()).Style(style.FontWeight(style.Bold))
			ui.Text(subFn).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
		})
		syncSwitch(func() bool { return sig.openAtLogin.Get() }, L.SettingsLaunchAtLogin(), a.setOpenAtLogin).Key("tour-login")
	})
	ui.Show(func() bool { return sig.tourState.Get().mode != choiceBackground }, func() {
		ui.Row().Key("tour-use-svc").Style(style.Gap(6), style.Align(style.Center), style.Margin(14, 0, 0, 0)).Children(func() {
			ui.Text(L.TourUseBackgroundAsk()).Style(style.FontSize(sizeSmall + 1))
			b := ui.ButtonBase().Key("tour-use-svc-btn").Label(L.TourUseBackground())
			b.Children(func() {
				ui.Text(L.TourUseBackground()).Style(style.FontSize(sizeSmall+1), style.TextColor(style.Palette.Accent), style.Underline(true))
			})
			b.OnClick(func() {
				a.tourEdit(func(tr *tour) { tr.mode = choiceBackground })
			})
		})
	})
}

// tourAwakeStep: sleep takes the computer offline in every run mode, and
// where this system keeps it awake.
func tourAwakeStep() {
	tourHeading(L.TourAwakeTitle(), L.TourAwakeBody())
	tips := []string{L.TourAwakeLinux1(), L.TourAwakeLinux2()}
	switch artPlatform {
	case "windows":
		tips = []string{L.TourAwakeWin1(), L.TourAwakeWin2()}
	case "darwin":
		tips = []string{L.TourAwakeMac1(), L.TourAwakeMac2()}
	}
	for i, tip := range tips {
		ui.Row().Style(style.Width(style.Fill), style.Gap(10), style.Align(style.Start), style.Margin(12, 0, 0, 0)).Children(func() {
			ui.Box().Style(style.Width(tourMark), style.Height(tourMark), style.NoShrink(true), style.Radius(tourMark/2), style.Align(style.Center), style.Justify(style.Center), style.Background(style.Palette.Surface)).Children(func() {
				ui.Text(strconv.Itoa(i+1)).Style(style.FontSize(sizeSmall), style.FontWeight(style.Bold))
			})
			ui.Text(tip).Style(style.Grow(1), style.MinWidth(0))
		})
	}
	ui.Row().Key("tour-power").Style(style.Gap(12), style.Align(style.Center), style.Margin(18, 0, 0, 0)).Children(func() {
		if url := powerSettingsURL(artPlatform); url != "" {
			ui.Button(L.TourOpenPower()).Key("tour-power-btn").OnClick(func() {
				go func() { _ = mygo.Shell.OpenExternal(url) }()
			})
		}
		ui.Text(L.TourAwakeScreen()).Style(style.FontSize(sizeSmall), style.TextColor(style.Palette.TextMuted))
	})
}

// powerSettingsURL opens the system's power settings, or "" where there is
// no one place for them (Linux desktops differ).
func powerSettingsURL(goos string) string {
	switch goos {
	case "windows":
		return "ms-settings:powersleep"
	case "darwin":
		return "x-apple.systempreferences:com.apple.Battery-Settings.extension"
	}
	return ""
}

// tourReadyStep: what was chosen and what finishing does; shown again from
// Settings, the run mode in use and, when another was looked at, Switch.
func (a *App) tourReadyStep() {
	sig := a.sig
	ui.Dynamic(func() {
		ts := sig.tourState.Get()
		login := sig.openAtLogin.Get()
		current := a.currentChoiceSig()
		busy := sig.busy.Get()["mode"]
		shown := ts.mode
		switch {
		case ts.replay && ts.mode != current:
			shown = current
			tourHeading(L.TourReplayTitle(), L.TourReplayOther(modeTitle(current), modeTitle(ts.mode)))
		case ts.replay:
			shown = current
			tourHeading(L.TourReplayTitle(), L.TourReplayCurrent(modeTitle(current)))
		case ts.mode == choiceUser:
			tourHeading(L.TourReadyTitle(), L.TourReadyUser())
		default:
			auth := L.TourReadyAuthLinux()
			switch artPlatform {
			case "windows":
				auth = L.TourReadyAuthWin()
			case "darwin":
				auth = L.TourReadyAuthMac()
			}
			tourHeading(L.TourReadyTitle(), auth)
		}
		device, when, opens := L.TourDeviceNo(), L.TourWhenOpen(), L.TourOff()
		if shown != choiceUser {
			device = L.TourDeviceYes()
		}
		if shown == choiceBackground {
			when = L.TourWhenStartup()
		}
		if login {
			opens = L.TourOn()
		}
		r := &rows{}
		ui.Column().Style(style.Width(style.Fill), style.Margin(14, 0, 0, 0)).Children(func() {
			r.section("tour-sum", L.TourSummary(), nil, func(r *rows) {
				r.row("tour-sum-mode", iconShield, L.SettingsRunMode(), modeTitle(shown), nil)
				r.row("tour-sum-device", iconNetwork, L.TourRowDevice(), device, nil)
				r.row("tour-sum-when", iconActivity, L.TourRowWhen(), when, nil)
				r.row("tour-sum-login", iconPower, L.SettingsLaunchAtLogin(), opens, nil)
			})
		})
		if ts.replay && ts.mode != current {
			ui.Row().Style(style.Margin(16, 0, 0, 0)).Children(func() {
				ui.Button(L.TourSwitchTo(modeTitle(ts.mode))).Key("tour-switch").Disabled(busy).OnClick(func() {
					a.closeTour()
					a.chooseMode(ts.mode)
				})
			})
		}
	})
}

// modeTitle is a run mode's name.
func modeTitle(m runChoice) string {
	for _, r := range runModes() {
		if r.choice == m {
			return r.title
		}
	}
	return ""
}
