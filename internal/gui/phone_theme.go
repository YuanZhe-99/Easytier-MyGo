package gui

import (
	"time"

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

// m3Colors is the Material 3 colour scheme of the phone layout. It is a
// fixed blue scheme (seed #0061A4, generated as Material Theme Builder
// does); on Android 12 and later the system's dynamic colours replace it
// once the VPN module reports them (PLAN.md, M5.2).
type m3Colors struct {
	Dark bool

	Primary, OnPrimary                       ui.Color
	PrimaryContainer, OnPrimaryContainer     ui.Color
	SecondaryContainer, OnSecondaryContainer ui.Color
	TertiaryContainer, OnTertiaryContainer   ui.Color

	Surface                                     ui.Color
	SurfaceLowest, SurfaceLow, SurfaceContainer ui.Color
	SurfaceHigh, SurfaceHighest                 ui.Color
	OnSurface, OnSurfaceVariant                 ui.Color
	Outline, OutlineVariant                     ui.Color

	Error, ErrorContainer, OnErrorContainer ui.Color
	Success, Warning                        ui.Color
}

// m3Scheme is the colour scheme for the light or the dark appearance.
func m3Scheme(dark bool) m3Colors {
	if dark {
		return m3Colors{
			Dark:    true,
			Primary: ui.Hex("#9ECAFF"), OnPrimary: ui.Hex("#003258"),
			PrimaryContainer: ui.Hex("#00497D"), OnPrimaryContainer: ui.Hex("#D1E4FF"),
			SecondaryContainer: ui.Hex("#3B4858"), OnSecondaryContainer: ui.Hex("#D7E3F7"),
			TertiaryContainer: ui.Hex("#54456E"), OnTertiaryContainer: ui.Hex("#F0DBFF"),
			Surface:       ui.Hex("#111418"),
			SurfaceLowest: ui.Hex("#0C0E13"), SurfaceLow: ui.Hex("#191C20"), SurfaceContainer: ui.Hex("#1D2024"),
			SurfaceHigh: ui.Hex("#282A2F"), SurfaceHighest: ui.Hex("#33353A"),
			OnSurface: ui.Hex("#E1E2E8"), OnSurfaceVariant: ui.Hex("#C3C7CF"),
			Outline: ui.Hex("#8D9199"), OutlineVariant: ui.Hex("#43474E"),
			Error: ui.Hex("#FFB4AB"), ErrorContainer: ui.Hex("#93000A"), OnErrorContainer: ui.Hex("#FFDAD6"),
			Success: ui.Hex("#6DD58C"), Warning: ui.Hex("#FFB74D"),
		}
	}
	return m3Colors{
		Primary: ui.Hex("#0061A4"), OnPrimary: ui.Hex("#FFFFFF"),
		PrimaryContainer: ui.Hex("#D1E4FF"), OnPrimaryContainer: ui.Hex("#001D36"),
		SecondaryContainer: ui.Hex("#D7E3F7"), OnSecondaryContainer: ui.Hex("#101C2B"),
		TertiaryContainer: ui.Hex("#F0DBFF"), OnTertiaryContainer: ui.Hex("#251431"),
		Surface:       ui.Hex("#F8F9FF"),
		SurfaceLowest: ui.Hex("#FFFFFF"), SurfaceLow: ui.Hex("#F2F3FA"), SurfaceContainer: ui.Hex("#ECEEF4"),
		SurfaceHigh: ui.Hex("#E6E8EE"), SurfaceHighest: ui.Hex("#E1E2E8"),
		OnSurface: ui.Hex("#191C20"), OnSurfaceVariant: ui.Hex("#43474E"),
		Outline: ui.Hex("#73777F"), OutlineVariant: ui.Hex("#C3C7CF"),
		Error: ui.Hex("#BA1A1A"), ErrorContainer: ui.Hex("#FFDAD6"), OnErrorContainer: ui.Hex("#410002"),
		Success: ui.Hex("#146C2E"), Warning: ui.Hex("#8C5000"),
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

// m3TopBar is a small top app bar: an optional leading button, the title,
// and trailing actions.
func m3TopBar(c *ui.Context, mc m3Colors, title string, leading, trailing func()) {
	left, right := m3Pad, m3Pad
	if leading != nil {
		left = 4
	}
	if trailing != nil {
		right = 8
	}
	ui.Row(c.Key("m3-top")).FillWidth().Height(m3TopBarH).Shrink(0).Padding(0, right, 0, left).Gap(4).
		Background(mc.Surface).AlignItems(ui.Center).Children(func() {
		if leading != nil {
			leading()
		}
		ui.Text(c, title).FontSize(22).FontWeight(600).TextColor(mc.OnSurface).SingleLine().Ellipsis("…").
			Grow(1).MinWidth(0).Margin(0, 0, 0, 4).Role(ui.RoleHeading).Level(1)
		if trailing != nil {
			ui.Row(c).AlignItems(ui.Center).Gap(0).Children(trailing)
		}
	})
}

// m3IconButton is a round 48 dp icon button with a ripple.
func m3IconButton(c *ui.Context, key string, icon *ui.SVG, label string, fg, bg ui.Color) bool {
	b := ui.ButtonBase(c.Key(key)).Size(48, 48).Background(bg).Center().Clip().Label(label).Tooltip(label)
	m3Morph(b, 24)
	mobile.Ink(b)
	b.Children(func() { ui.Icon(c, icon).Size(22, 22).TextColor(fg) })
	return b.Clicked()
}

// m3Button is a pill button: filled (the primary action), tonal, or text.
type m3Kind int

const (
	m3Filled m3Kind = iota
	m3Tonal
	m3Text
)

// m3Button draws a pill button of a kind and reports a tap.
func m3Button(c *ui.Context, mc m3Colors, key, label string, kind m3Kind, disabled bool) bool {
	bg, fg := mc.Primary, mc.OnPrimary
	switch kind {
	case m3Tonal:
		bg, fg = mc.SecondaryContainer, mc.OnSecondaryContainer
	case m3Text:
		bg, fg = ui.Transparent, mc.Primary
	}
	if disabled {
		if kind != m3Text {
			bg = mc.OnSurface.Alpha(0.12)
		}
		fg = mc.OnSurface.Alpha(0.38)
	}
	pad := float32(24)
	if kind == m3Text {
		pad = 12
	}
	b := ui.ButtonBase(c.Key(key)).Height(40).PaddingX(pad).Background(bg).Center().Clip().
		Disabled(disabled).Label(label)
	m3Morph(b, m3BtnRadius)
	mobile.Ink(b)
	b.Children(func() { ui.Text(c, label).FontSize(14).FontWeight(500).TextColor(fg).SingleLine() })
	return b.Clicked()
}

// m3Morph rounds a button as Expressive does: a stadium at rest that
// squares to 12 dp corners while pressed.
func m3Morph(b ui.Element, rest float32) {
	to := rest
	if b.Pressed() {
		to = 12
	}
	b.Radius(b.Animate("morph", to, 200*time.Millisecond))
}

// m3Card is an outlined card, the container of one thing.
func m3Card(c *ui.Context, mc m3Colors, key string) ui.Element {
	return ui.Column(c.Key(key)).FillWidth().Padding(m3Pad).Gap(12).Radius(m3CardRadius).
		Background(mc.SurfaceLow).Border(1, mc.OutlineVariant.Alpha(0.6)).Clip()
}

// m3Tile is a filled tile inside a card or a grid.
func m3Tile(c *ui.Context, mc m3Colors) ui.Element {
	return ui.Column(c).Padding(12, 14).Gap(4).Radius(m3TileRadius).Background(mc.SurfaceContainer)
}

// m3Section is a section's title above its cards, with an optional action
// at its end.
func m3Section(c *ui.Context, mc m3Colors, key, title string, action func()) {
	ui.Row(c.Key(key)).FillWidth().MinHeight(40).Padding(8, 0, 0, 4).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(mc.Primary).Grow(1).Role(ui.RoleHeading).Level(2)
		if action != nil {
			action()
		}
	})
}

// m3Chip is a status chip: a coloured dot and a word on the colour's tint.
func m3Chip(c *ui.Context, mc m3Colors, text string, col ui.Color) {
	bg, fg := col.Alpha(0.16), chipText(mc, col)
	if col == mc.OnSurfaceVariant {
		bg, fg = mc.SurfaceHigh, mc.OnSurfaceVariant
	}
	ui.Row(c).Height(26).PaddingX(10).Gap(6).Radius(12).Background(bg).AlignItems(ui.Center).AlignSelf(ui.Start).Shrink(0).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(col).Shrink(0)
		ui.Text(c, text).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
	})
}

// chipText is a status colour as the colour of words on its own tint:
// darker in the light appearance, lighter in the dark one.
func chipText(mc m3Colors, col ui.Color) ui.Color {
	to := ui.Hex("#000000")
	if mc.Dark {
		to = ui.Hex("#FFFFFF")
	}
	return col.Mix(to, 0.3)
}

// m3Avatar is a round avatar holding an icon.
func m3Avatar(c *ui.Context, icon *ui.SVG, size float32, fg, bg ui.Color) {
	ui.Box(c).Size(size, size).Radius(size / 2).Background(bg).Shrink(0).Center().Children(func() {
		ui.Icon(c, icon).Size(size*0.48, size*0.48).TextColor(fg)
	})
}

// m3ListRow is a row of a list card: a round icon, a title and a
// supporting line, and a chevron when it opens something. It reports a
// tap.
func m3ListRow(c *ui.Context, mc m3Colors, key string, icon *ui.SVG, title, sub string, opens bool) bool {
	row := ui.Row(c.Key(key)).FillWidth().MinHeight(72).Padding(12, m3Pad).Gap(m3Pad).AlignItems(ui.Center).Clip().Label(title)
	mobile.Ink(row)
	row.Children(func() {
		m3Avatar(c, icon, m3Badge, mc.OnSecondaryContainer, mc.SecondaryContainer)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(16).TextColor(mc.OnSurface).SingleLine().Ellipsis("…")
			if sub != "" {
				ui.Text(c, sub).FontSize(14).TextColor(mc.OnSurfaceVariant)
			}
		})
		if opens {
			ui.Icon(c, iconChevronRight).Size(20, 20).TextColor(mc.OnSurfaceVariant)
		}
	})
	return row.Clicked()
}

// m3SwitchRow is a list row with a switch at its end.
// Returns: whether the user flipped it (*on is then the new value).
func m3SwitchRow(c *ui.Context, mc m3Colors, key string, icon *ui.SVG, title, sub string, on *bool) bool {
	changed := false
	ui.Row(c.Key(key)).FillWidth().MinHeight(72).Padding(12, m3Pad).Gap(m3Pad).AlignItems(ui.Center).Children(func() {
		m3Avatar(c, icon, m3Badge, mc.OnSecondaryContainer, mc.SecondaryContainer)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(16).TextColor(mc.OnSurface)
			if sub != "" {
				ui.Text(c, sub).FontSize(14).TextColor(mc.OnSurfaceVariant)
			}
		})
		changed = mobile.Switch(c.Key(key+"-sw"), on).Label(title).Changed()
	})
	return changed
}

// m3ListCard is a card holding list rows, divided by inset hairlines.
func m3ListCard(c *ui.Context, mc m3Colors, key string, rows ...func()) {
	ui.Column(c.Key(key)).FillWidth().Radius(m3CardRadius).Background(mc.SurfaceLow).
		Border(1, mc.OutlineVariant.Alpha(0.6)).Clip().Children(func() {
		for i, r := range rows {
			if i > 0 {
				ui.Box(c).FillWidth().Height(1).Margin(0, 0, 0, m3Pad*2+m3Badge).Background(mc.OutlineVariant.Alpha(0.6))
			}
			r()
		}
	})
}

// m3Segmented is a segmented button: the chosen segment tinted, with a
// check. It reports a change of *sel.
func m3Segmented(c *ui.Context, mc m3Colors, key string, sel *int, labels ...string) bool {
	parts := ui.SegmentedBase(c.Key(key), sel, len(labels))
	track := parts.Track.FillWidth().Height(40).Radius(20).Border(1, mc.Outline).Clip()
	track.Children(func() {
		for i, label := range labels {
			if i > 0 {
				ui.Box(c).Width(1).FillHeight().Background(mc.Outline)
			}
			on := i == *sel
			seg := parts.Segment(i).Grow(1).Basis(0).MinWidth(0).FillHeight().PaddingX(12).Center().Clip()
			fg := mc.OnSurface
			if on {
				seg.Background(mc.SecondaryContainer)
				fg = mc.OnSecondaryContainer
			}
			mobile.Ink(seg)
			seg.Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if on {
						ui.Icon(c, iconCheck).Size(16, 16).TextColor(fg)
					}
					ui.Text(c, label).FontSize(14).FontWeight(500).TextColor(fg).SingleLine()
				})
			})
		}
	})
	return track.Changed()
}

// m3Field is a labelled text field the width of its column; password
// hides what is typed.
func m3Field(c *ui.Context, mc m3Colors, key, label string, v *string, placeholder string, password bool) {
	ui.Column(c.Key(key)).FillWidth().Gap(6).Children(func() {
		ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(mc.OnSurfaceVariant)
		in := ui.TextInput(c.Key(key+"-in"), v).Placeholder(placeholder).FillWidth()
		if password {
			in.Password()
		}
	})
}
