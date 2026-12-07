package gui

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

// Material Design 3 Expressive geometry of the phone layout, following
// MyApps UI (doc/en-us/gui.md,
// "Phones"), in density-independent pixels.
const (
	m3WideW        float32 = 600 // from this width: a navigation rail and two panes
	m3ListW        float32 = 372 // the list pane beside a network
	m3TopBarH      float32 = 64  // a top app bar
	m3IslandH      float32 = 64  // the floating navigation bar (Expressive)
	m3IslandBottom float32 = 12  // its gap above the system's gesture area
	m3RailW        float32 = 88  // the navigation rail
	m3PillW        float32 = 64  // a navigation item's active indicator
	m3PillH        float32 = 32  //
	m3CardRadius   float32 = 20  // cards
	m3TileRadius   float32 = 16  // tiles inside a card
	m3BtnRadius    float32 = 20  // pill buttons
	m3Pad          float32 = 16  // a screen's content from its sides
	m3AvatarSz     float32 = 44  // a network's round avatar
	m3Badge        float32 = 40  // a list row's round icon
	m3SparkH       float32 = 32  // a slot's sparkline
)

// m3Colors is the Material 3 colour scheme of the phone layout.
type m3Colors struct {
	Dark bool

	Primary, OnPrimary                       s.Color
	PrimaryContainer, OnPrimaryContainer     s.Color
	SecondaryContainer, OnSecondaryContainer s.Color
	TertiaryContainer, OnTertiaryContainer   s.Color

	Surface                                     s.Color
	SurfaceLowest, SurfaceLow, SurfaceContainer s.Color
	SurfaceHigh, SurfaceHighest                 s.Color
	OnSurface, OnSurfaceVariant                 s.Color
	Outline, OutlineVariant                     s.Color

	Error, ErrorContainer, OnErrorContainer s.Color
	Success, Warning                        s.Color

	// Adaptive foregrounds for m3Chip paired via makeM3Palette.
	ChipSuccess, ChipWarning, ChipError, ChipPrimary s.Color
}

// m3IslandShadow adapts the floating navigation island's drop shadow for light
// and dark appearances.
var m3IslandShadow = s.LightDark(s.RGBA(0, 0, 0, 0.18), s.RGBA(0, 0, 0, 0.5))

// m3Palette holds adaptive s.LightDark Material 3 tokens created once so views
// follow light and dark appearances without theme reads or token proliferation.
var m3Palette = makeM3Palette()

// m3Scheme is the colour scheme for the light or the dark appearance.
func m3Scheme(dark bool) m3Colors {
	if dark {
		return m3Colors{
			Dark:    true,
			Primary: s.Hex("#9ECAFF"), OnPrimary: s.Hex("#003258"),
			PrimaryContainer: s.Hex("#00497D"), OnPrimaryContainer: s.Hex("#D1E4FF"),
			SecondaryContainer: s.Hex("#3B4858"), OnSecondaryContainer: s.Hex("#D7E3F7"),
			TertiaryContainer: s.Hex("#54456E"), OnTertiaryContainer: s.Hex("#F0DBFF"),
			Surface:       s.Hex("#111418"),
			SurfaceLowest: s.Hex("#0C0E13"), SurfaceLow: s.Hex("#191C20"), SurfaceContainer: s.Hex("#1D2024"),
			SurfaceHigh: s.Hex("#282A2F"), SurfaceHighest: s.Hex("#33353A"),
			OnSurface: s.Hex("#E1E2E8"), OnSurfaceVariant: s.Hex("#C3C7CF"),
			Outline: s.Hex("#8D9199"), OutlineVariant: s.Hex("#43474E"),
			Error: s.Hex("#FFB4AB"), ErrorContainer: s.Hex("#93000A"), OnErrorContainer: s.Hex("#FFDAD6"),
			Success: s.Hex("#6DD58C"), Warning: s.Hex("#FFB74D"),
		}
	}
	return m3Colors{
		Primary: s.Hex("#0061A4"), OnPrimary: s.Hex("#FFFFFF"),
		PrimaryContainer: s.Hex("#D1E4FF"), OnPrimaryContainer: s.Hex("#001D36"),
		SecondaryContainer: s.Hex("#D7E3F7"), OnSecondaryContainer: s.Hex("#101C2B"),
		TertiaryContainer: s.Hex("#F0DBFF"), OnTertiaryContainer: s.Hex("#251431"),
		Surface:       s.Hex("#F8F9FF"),
		SurfaceLowest: s.Hex("#FFFFFF"), SurfaceLow: s.Hex("#F2F3FA"), SurfaceContainer: s.Hex("#ECEEF4"),
		SurfaceHigh: s.Hex("#E6E8EE"), SurfaceHighest: s.Hex("#E1E2E8"),
		OnSurface: s.Hex("#191C20"), OnSurfaceVariant: s.Hex("#43474E"),
		Outline: s.Hex("#73777F"), OutlineVariant: s.Hex("#C3C7CF"),
		Error: s.Hex("#BA1A1A"), ErrorContainer: s.Hex("#FFDAD6"), OnErrorContainer: s.Hex("#410002"),
		Success: s.Hex("#146C2E"), Warning: s.Hex("#8C5000"),
	}
}

func makeM3Palette() m3Colors {
	l, d := m3Scheme(false), m3Scheme(true)
	ld := s.LightDark
	mixChip := func(lc, dc s.Color) s.Color {
		return ld(lc.Mix(s.Hex("#000000"), 0.3), dc.Mix(s.Hex("#FFFFFF"), 0.3))
	}
	return m3Colors{
		Primary: ld(l.Primary, d.Primary), OnPrimary: ld(l.OnPrimary, d.OnPrimary),
		PrimaryContainer: ld(l.PrimaryContainer, d.PrimaryContainer), OnPrimaryContainer: ld(l.OnPrimaryContainer, d.OnPrimaryContainer),
		SecondaryContainer: ld(l.SecondaryContainer, d.SecondaryContainer), OnSecondaryContainer: ld(l.OnSecondaryContainer, d.OnSecondaryContainer),
		TertiaryContainer: ld(l.TertiaryContainer, d.TertiaryContainer), OnTertiaryContainer: ld(l.OnTertiaryContainer, d.OnTertiaryContainer),
		Surface:       ld(l.Surface, d.Surface),
		SurfaceLowest: ld(l.SurfaceLowest, d.SurfaceLowest), SurfaceLow: ld(l.SurfaceLow, d.SurfaceLow), SurfaceContainer: ld(l.SurfaceContainer, d.SurfaceContainer),
		SurfaceHigh: ld(l.SurfaceHigh, d.SurfaceHigh), SurfaceHighest: ld(l.SurfaceHighest, d.SurfaceHighest),
		OnSurface: ld(l.OnSurface, d.OnSurface), OnSurfaceVariant: ld(l.OnSurfaceVariant, d.OnSurfaceVariant),
		Outline: ld(l.Outline, d.Outline), OutlineVariant: ld(l.OutlineVariant, d.OutlineVariant),
		Error: ld(l.Error, d.Error), ErrorContainer: ld(l.ErrorContainer, d.ErrorContainer), OnErrorContainer: ld(l.OnErrorContainer, d.OnErrorContainer),
		Success: ld(l.Success, d.Success), Warning: ld(l.Warning, d.Warning),
		ChipSuccess: mixChip(l.Success, d.Success),
		ChipWarning: mixChip(l.Warning, d.Warning),
		ChipError:   mixChip(l.Error, d.Error),
		ChipPrimary: mixChip(l.Primary, d.Primary),
	}
}

// m3Theme is MyGo's theme with the scheme's colours, so views shared with
// the desktop (peer rows, the traffic chart, notes) match the phone's.
func m3Theme(base *ui.Theme, mc m3Colors) *ui.Theme {
	r := *base
	r.Dark = mc.Dark
	r.Background = mc.Surface
	r.Surface = mc.SurfaceLow
	r.SurfaceHover = mc.SurfaceHigh
	r.SurfacePressed = mc.SurfaceHighest
	r.Border = mc.OutlineVariant
	r.Text, r.TextMuted = mc.OnSurface, mc.OnSurfaceVariant
	r.Accent, r.AccentHover, r.AccentPressed, r.AccentText = mc.Primary, mc.Primary, mc.Primary, mc.OnPrimary
	r.Selection, r.Focus = mc.Primary.Alpha(0.25), mc.Primary.Alpha(0.55)
	r.Danger, r.Warning, r.Success = mc.Error, mc.Warning, mc.Success
	r.Radius = m3TileRadius
	return &r
}

var (
	m3LightTheme = m3Theme(ui.LightTheme(), m3Scheme(false))
	m3DarkTheme  = m3Theme(ui.DarkTheme(), m3Scheme(true))
)

// m3TopBar is a small top app bar: an optional leading button, the title,
// and trailing actions.
func m3TopBar[V ui.StringValue](mc m3Colors, title V, leading, trailing func()) {
	left, right := m3Pad, m3Pad
	if leading != nil {
		left = 4
	}
	if trailing != nil {
		right = 8
	}
	ui.Row().Key("m3-top").Style(s.Width(s.Fill), s.Height(m3TopBarH), s.NoShrink(true), s.Padding(0, right, 0, left), s.Gap(4), s.Background(mc.Surface), s.Align(s.Center)).Children(func() {
		if leading != nil {
			leading()
		}
		ui.Text(title).Style(s.FontSize(22), s.FontWeight(600), s.TextColor(mc.OnSurface), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0), s.Margin(0, 0, 0, 4)).Role(ui.RoleHeading).Level(1)
		if trailing != nil {
			ui.Row().Style(s.Align(s.Center), s.Gap(0)).Children(trailing)
		}
	})
}

// m3IconButton is a round 48 dp icon button with a ripple.
func m3IconButton(key string, icon *ui.SVG, label string, fg, bg s.Color, onClick func()) {
	b := ui.ButtonBase().Key(key).Style(s.Width(48), s.Height(48), s.Background(bg), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip), m3Morph(24)).Label(label).Tooltip(label)
	if onClick != nil {
		b.OnClick(onClick)
	}
	mobile.Ink(b)
	b.Children(func() { ui.Icon(icon).Style(s.Width(22), s.Height(22), s.TextColor(fg)) })
}

// m3Button is a pill button: filled (the primary action), tonal, or text.
type m3Kind int

const (
	m3Filled m3Kind = iota
	m3Tonal
	m3Text
)

func evalBoolValue[B ui.BoolValue](v B) (fn func() bool, constant bool, val bool) {
	switch x := any(v).(type) {
	case bool:
		return func() bool { return x }, true, x
	case func() bool:
		return x, false, false
	case *ui.Signal[bool]:
		return x.Get, false, false
	case *ui.Memo[bool]:
		return x.Get, false, false
	default:
		return func() bool { return false }, true, false
	}
}

func evalStringValue[V ui.StringValue](v V) (fn func() string, constant bool, val string) {
	switch x := any(v).(type) {
	case string:
		return func() string { return x }, true, x
	case func() string:
		return x, false, ""
	case *ui.Signal[string]:
		return x.Get, false, ""
	case *ui.Memo[string]:
		return x.Get, false, ""
	default:
		return func() string { return "" }, true, ""
	}
}

// m3Button draws a pill button of a kind and invokes onClick when tapped.
func m3Button[V ui.StringValue, B ui.BoolValue](mc m3Colors, key string, label V, kind m3Kind, disabled B, onClick func()) {
	baseBg, baseFg := mc.Primary, mc.OnPrimary
	switch kind {
	case m3Tonal:
		baseBg, baseFg = mc.SecondaryContainer, mc.OnSecondaryContainer
	case m3Text:
		baseBg, baseFg = s.Transparent, mc.Primary
	}
	disBg, disFg := baseBg, mc.OnSurface.Alpha(0.38)
	if kind != m3Text {
		disBg = mc.OnSurface.Alpha(0.12)
	}
	pad := float32(24)
	if kind == m3Text {
		pad = 12
	}

	disFn, isConst, constDis := evalBoolValue(disabled)
	bgAttr := s.Background(baseBg)
	fgAttr := s.TextColor(baseFg)
	if isConst {
		if constDis {
			bgAttr = s.Background(disBg)
			fgAttr = s.TextColor(disFg)
		}
	} else {
		bgAttr = s.Background(func() s.Color {
			if disFn() {
				return disBg
			}
			return baseBg
		})
		fgAttr = s.TextColor(func() s.Color {
			if disFn() {
				return disFg
			}
			return baseFg
		})
	}
	b := ui.ButtonBase().Key(key).Style(s.Height(40), s.Padding(0, pad, 0, pad), bgAttr, s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip), m3Morph(m3BtnRadius)).
		Disabled(disabled).Label(label)
	if onClick != nil {
		b.OnClick(onClick)
	}
	mobile.Ink(b)
	b.Children(func() {
		ui.Text(label).Style(s.FontSize(14), s.FontWeight(500), fgAttr, s.SingleLine(true))
	})
}

// m3Morph returns style attributes that round a button as Expressive does: a
// stadium at rest that squares to 12 dp corners while pressed.
func m3Morph(rest float32) s.Attr {
	return s.Of(
		s.Radius(rest),
		s.Pressed(s.Radius(12)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut},
			Radius:    true,
		}),
	)
}

// m3Card is an outlined card, the container of one thing.
func m3Card(mc m3Colors, key string) ui.Element {
	return ui.Column().Key(key).Style(s.Width(s.Fill), s.Padding(m3Pad), s.Gap(12), s.Radius(m3CardRadius), s.Background(mc.SurfaceLow), s.BorderWidth(1), s.BorderColor(mc.OutlineVariant.Alpha(0.6)), s.Overflow(s.Clip))
}

// m3Tile is a filled tile inside a card or a grid.
func m3Tile(mc m3Colors) ui.Element {
	return ui.Column().Style(s.Padding(12, 14), s.Gap(4), s.Radius(m3TileRadius), s.Background(mc.SurfaceContainer))
}

// m3Section is a section's title above its cards, with an optional action
// at its end.
func m3Section(mc m3Colors, key, title string, action func()) {
	ui.Row().Key(key).Style(s.Width(s.Fill), s.MinHeight(40), s.Padding(8, 0, 0, 4), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(mc.Primary), s.Grow(1)).Role(ui.RoleHeading).Level(2)
		if action != nil {
			action()
		}
	})
}

// chipText returns the ink colour paired with col for a chip in mc.
func (mc m3Colors) chipText(col s.Color) s.Color {
	switch col {
	case mc.Success:
		return mc.ChipSuccess
	case mc.Warning:
		return mc.ChipWarning
	case mc.Error:
		return mc.ChipError
	case mc.Primary:
		return mc.ChipPrimary
	default:
		return mc.OnSurfaceVariant
	}
}

// m3Chip is a reactive status chip: a coloured dot and a word on the colour's tint.
func m3Chip[V ui.StringValue](mc m3Colors, text V, col func() s.Color) {
	bgFn := func() s.Color {
		c := col()
		if c == mc.OnSurfaceVariant {
			return mc.SurfaceHigh
		}
		return c.Alpha(0.16)
	}
	fgFn := func() s.Color {
		return mc.chipText(col())
	}
	ui.Row().Style(s.Height(26), s.Padding(0, 10, 0, 10), s.Gap(6), s.Radius(12), s.Background(bgFn), s.Align(s.Center), s.AlignSelf(s.Start), s.NoShrink(true)).Children(func() {
		ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(col), s.NoShrink(true))
		ui.Text(text).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(fgFn), s.SingleLine(true))
	})
}

// m3Avatar is a round avatar holding an icon.
func m3Avatar(icon *ui.SVG, size float32, fg, bg s.Color) {
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size/2), s.Background(bg), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Icon(icon).Style(s.Width(size*0.48), s.Height(size*0.48), s.TextColor(fg))
	})
}

// m3ListRow is a row of a list card: a round icon, a title and a
// supporting line, and a chevron when it opens something.
func m3ListRow[T, U ui.StringValue](mc m3Colors, key string, icon *ui.SVG, title T, sub U, opens bool, onClick func()) {
	row := ui.Row().Key(key).Style(s.Width(s.Fill), s.MinHeight(72), s.Padding(12, m3Pad), s.Gap(m3Pad), s.Align(s.Center), s.Overflow(s.Clip)).Label(title)
	if onClick != nil {
		row.OnClick(onClick)
	}
	mobile.Ink(row)
	subFn, subConst, subVal := evalStringValue(sub)
	row.Children(func() {
		m3Avatar(icon, m3Badge, mc.OnSecondaryContainer, mc.SecondaryContainer)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(16), s.TextColor(mc.OnSurface), s.SingleLine(true), s.Ellipsis("…"))
			if subConst {
				if subVal != "" {
					ui.Text(subVal).Style(s.FontSize(14), s.TextColor(mc.OnSurfaceVariant))
				}
			} else {
				ui.Show(func() bool { return subFn() != "" }, func() {
					ui.Text(sub).Style(s.FontSize(14), s.TextColor(mc.OnSurfaceVariant))
				})
			}
		})
		if opens {
			ui.Icon(iconChevronRight).Style(s.Width(20), s.Height(20), s.TextColor(mc.OnSurfaceVariant))
		}
	})
}

// m3SwitchRow is a list row with a reactive switch at its end.
func m3SwitchRow[B ui.BoolValue](mc m3Colors, key string, icon *ui.SVG, title, sub string, get func() bool, disabled B, onChange func(bool)) {
	ui.Row().Key(key).Style(s.Width(s.Fill), s.MinHeight(72), s.Padding(12, m3Pad), s.Gap(m3Pad), s.Align(s.Center)).Children(func() {
		m3Avatar(icon, m3Badge, mc.OnSecondaryContainer, mc.SecondaryContainer)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(16), s.TextColor(mc.OnSurface))
			if sub != "" {
				ui.Text(sub).Style(s.FontSize(14), s.TextColor(mc.OnSurfaceVariant))
			}
		})
		syncMobileSwitch(get, title, onChange).Key(key + "-sw").Disabled(disabled)
	})
}

// m3ListCard is a card holding list rows, divided by inset hairlines.
func m3ListCard(mc m3Colors, key string, rows ...func()) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Radius(m3CardRadius), s.Background(mc.SurfaceLow), s.BorderWidth(1), s.BorderColor(mc.OutlineVariant.Alpha(0.6)), s.Overflow(s.Clip)).Children(func() {
		for i, r := range rows {
			if i > 0 {
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(0, 0, 0, m3Pad*2+m3Badge), s.Background(mc.OutlineVariant.Alpha(0.6)))
			}
			r()
		}
	})
}

// m3Segmented is a segmented button backed by sel: the chosen segment tinted,
// with a check, firing onChange when the user picks another segment.
func m3Segmented(mc m3Colors, key string, sel *ui.Signal[int], onChange func(), labels ...string) {
	parts := ui.SegmentedBase(sel)
	track := parts.Group.Key(key).Style(s.Width(s.Fill), s.Height(40), s.Radius(20), s.BorderWidth(1), s.BorderColor(mc.Outline), s.Overflow(s.Clip))
	if onChange != nil {
		track.OnChange(onChange)
	}
	track.Children(func() {
		for i, label := range labels {
			if i > 0 {
				ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(mc.Outline))
			}
			idx := i
			onFn := func() bool { return sel.Get() == idx }
			fgFn := func() s.Color {
				if onFn() {
					return mc.OnSecondaryContainer
				}
				return mc.OnSurface
			}
			seg := parts.Segment().Style(
				s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(s.Fill), s.Padding(0, 12),
				s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip),
				s.When(onFn, s.Background(mc.SecondaryContainer)),
			)
			mobile.Ink(seg)
			seg.Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Show(onFn, func() {
						ui.Icon(iconCheck).Style(s.Width(16), s.Height(16), s.TextColor(mc.OnSecondaryContainer))
					})
					ui.Text(label).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(fgFn), s.SingleLine(true))
				})
			})
		}
	})
}

// m3Field is a labelled text field bound to signal v the width of its column;
// password hides what is typed.
func m3Field(mc m3Colors, key, label string, v *ui.Signal[string], placeholder string, password bool, onChange func()) {
	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Text(label).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(mc.OnSurfaceVariant))
		in := ui.TextInput(v).Placeholder(placeholder).Password(password)
		el := in.Key(key + "-in").Style(s.Width(s.Fill))
		if onChange != nil {
			el.OnChange(onChange)
		}
	})
}
