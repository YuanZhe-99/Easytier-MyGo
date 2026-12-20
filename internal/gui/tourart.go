package gui

import (
	"math"
	"runtime"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
	walkthrough "github.com/YuanZhe-99/MyGo-UI/tour"
)

// Layout and timing of the tour's illustrations (doc/en-us/gui.md, "First
// run"). Each is drawn in an artW×artH space and scaled to fit its column.
const (
	artW        float32 = 320
	artH        float32 = 580
	artPeerR    float32 = 22 // a peer's round node
	artTileR    float32 = 11 // an app's tile
	artDash     float32 = 3  // a flow's dash
	artDashGap  float32 = 7  // and the gap after it
	artFlowW    float32 = 2  // a flow's width
	artOrbR     float32 = 11 // the running network on the run-mode layers
	artFlowTime         = 900 * time.Millisecond
	artPulse            = 1800 * time.Millisecond
	artSleep            = 8 * time.Second // awake, asleep and back
)

// The illustrations' fixed colors: the computers are real objects and keep
// their finish in both appearances; the light's, the check's, the sleeping
// light's.
var (
	artLED      = style.Hex("#34D399")
	artLEDSleep = style.Hex("#F59E0B")
	artWhite    = style.Hex("#FFFFFF")
)

// artPlatform is the system whose computer the illustrations show; tests
// set it to draw each one.
var artPlatform = runtime.GOOS

// artState is what an illustration shows. The view animates the values and
// the illustration only draws them.
type artState struct {
	step  tourStep
	tun   float32 // the device step: 1 with a virtual device, 0 without
	mode  float32 // the run mode looked at, easing between 0, 1 and 2
	login float32 // open at login: 1 on
	barY  float32 // the startup step's online bar, its top
	barH  float32 // and its height
	wait  float32 // the startup step: 1 while networks wait for the app
	pop   float32 // the ready step's check, 0 to 1
	still bool    // Reduce Motion: nothing moves by itself
	mode0 runChoice
}

// artColors are an illustration's theme colors.
type artColors struct {
	text, muted, card, edge, flow, inbound, cross, accent, good style.Color
}

// artPainter draws in the illustration's space.
type artPainter struct {
	p   *ui.Painter
	col artColors
	now time.Time
	st  artState
}

// drawArt draws the illustration of s into r, centred and scaled to fit.
// Side effects: asks for the next frame while something moves.
func drawArt(p *ui.Painter, r ui.Rect, s artState, col artColors) {
	th := p.Theme()
	col = artColors{
		text:    th.Resolve(col.text),
		muted:   th.Resolve(col.muted),
		card:    th.Resolve(col.card),
		edge:    th.Resolve(col.edge),
		flow:    th.Resolve(col.flow),
		inbound: th.Resolve(col.inbound),
		cross:   th.Resolve(col.cross),
		accent:  th.Resolve(col.accent),
		good:    th.Resolve(col.good),
	}
	scale := min(r.W/artW, r.H/artH)
	ox, oy := r.X+(r.W-artW*scale)/2, r.Y+(r.H-artH*scale)/2
	if !s.still {
		p.AnimationFrame()
	}
	d := artPainter{p: p, col: col, now: p.Now(), st: s}
	p.Transform(ui.Scaling(scale, scale).Then(ui.Translation(ox, oy)), func() {
		switch s.step {
		case tourDevice:
			d.deviceScene()
		case tourModes:
			d.modesScene()
		case tourStartup:
			d.startupScene()
		case tourAwake:
			d.awakeScene()
		default:
			d.networkScene(s.step == tourReady)
		}
	})
}

// phase is how far a loop of period has come, from 0 to 1 (0 when still).
func (d artPainter) phase(period time.Duration) float32 {
	return walkthrough.Phase(d.p, d.now, period, d.st.still)
}

// text draws s with its top-left corner at x, y (align 0), centred on x
// (align 1) or ending at x (align 2), wrapping at width when it is not 0.
func (d artPainter) text(x, y float32, s string, size float32, weight int, c style.Color, align int, width float32) {
	if c.A == 0 { // a span without a color would take the default one
		return
	}
	l := d.p.ShapeText(s, style.Of(style.FontSize(size), style.FontWeight(style.Weight(weight))), width)
	switch align {
	case 1:
		x -= l.Width / 2
	case 2:
		x -= l.Width
	}
	d.p.Text(l, x, y, c)
}

// flow draws a dashed line from (x0, y0) to (x1, y1) whose dashes move
// toward its end, as data going that way.
func (d artPainter) flow(x0, y0, x1, y1 float32, c style.Color, moving bool) {
	dx, dy := x1-x0, y1-y0
	n := float32(math.Hypot(float64(dx), float64(dy)))
	if n == 0 || c.A == 0 {
		return
	}
	period := artDash + artDashGap
	off := float32(0)
	if moving {
		off = d.phase(artFlowTime) * period
	}
	var path ui.Path
	for s := off - period; s < n; s += period {
		a, b := max(s, 0), min(s+artDash, n)
		if b <= a {
			continue
		}
		path.MoveTo(x0+dx*a/n, y0+dy*a/n).LineTo(x0+dx*b/n, y0+dy*b/n)
	}
	d.p.StrokePath(&path, artFlowW, c)
}

// peer draws a device of the network: a round node with its icon.
func (d artPainter) peer(x, y float32, icon *ui.SVG) {
	node := (&ui.Path{}).Circle(x, y, artPeerR)
	d.p.FillPath(node, d.col.card)
	d.p.StrokePath(node, 1.5, d.col.edge)
	d.p.Icon(icon, ui.Rect{X: x - 10, Y: y - 10, W: 20, H: 20}, d.col.text)
}

// chip draws a rounded label, at most the width of the space: its left
// edge at x (or its centre, centred), its middle at y.
func (d artPainter) chip(x, y float32, s string, face, ink style.Color, centred bool) {
	l := d.p.ShapeText(s, style.Of(style.FontSize(sizeSmall), style.FontWeight(600)), 0)
	cw := l.Width + 20
	if centred {
		x -= cw / 2
	}
	x = min(max(x, 4), artW-4-cw)
	d.p.Fill(ui.Rect{X: x, Y: y - 12, W: cw, H: 24}, face, 12)
	d.p.Text(l, x+10, y-l.Height/2, ink)
}

// computer draws this computer with its top's centre at
// (x, y), and its light, lit or asleep.
func (d artPainter) computer(x, y float32, asleep float32) {
	name := artPlatform
	if name == "darwin" {
		name = "apple"
	} else if name != "windows" {
		name = "linux"
	}
	m := walkthrough.ComputerModel(artPlatform, loadLogo(name))
	m.Draw(d.p, x, y)
	light := m.Indicator()
	led := artLED.Mix(artLEDSleep, asleep)
	d.p.FillPath((&ui.Path{}).Circle(x+light[0], y+light[1], 2.4), led)
}

// networkScene is the welcome's and the ready step's: this computer and
// three devices of its network, data flowing between them; ready adds a
// check and the run mode chosen.
func (d artPainter) networkScene(ready bool) {
	c := d.col
	d.flow(160, 310, 60, 192, c.flow, true)
	d.flow(160, 142, 160, 300, c.flow, true)
	d.flow(160, 310, 260, 192, c.flow, true)
	d.peer(60, 170, iconLaptop)
	d.peer(160, 120, iconPhone)
	d.peer(260, 170, iconServer)
	if !ready {
		d.text(60, 128, L.TourArtLaptop(), sizeSmall, 400, c.muted, 1, 0)
		d.text(160, 78, L.TourArtPhone(), sizeSmall, 400, c.muted, 1, 0)
		d.text(260, 128, L.TourArtNAS(), sizeSmall, 400, c.muted, 1, 0)
	}
	bob := float32(0)
	if !d.st.still {
		bob = -2.5 + 2.5*float32(math.Cos(2*math.Pi*float64(d.phase(5*time.Second))))
	}
	d.computer(160, 330+bob, 0)
	if !ready {
		d.text(160, 446, L.TourArtThis(), 13, 600, c.text, 1, 0)
		return
	}
	if d.st.pop > 0 {
		k := d.st.pop
		d.p.Transform(ui.Scaling(k, k).Around(222, 300), func() {
			badge := (&ui.Path{}).Circle(222, 300, 17)
			d.p.FillPath(badge, c.good)
			d.p.StrokePath(badge, 3, c.card)
			check := (&ui.Path{}).MoveTo(215, 300).LineTo(220, 305).LineTo(229, 295)
			d.p.StrokePath(check, 2.6, artWhite)
		})
	}
	mode := modeTitle(d.st.mode0)
	d.text(160, 446, mode, 13, 600, c.text, 1, 0)
	when := L.TourArtWhenOpen()
	if d.st.mode0 == choiceBackground {
		when = L.TourArtFromStartup()
	}
	d.text(160, 466, when, sizeSmall, 400, c.muted, 1, 0)
}

// deviceScene is the virtual device step: apps on this computer reach the
// network through the virtual device, or are stopped without it, while
// other devices reach this computer either way.
func (d artPainter) deviceScene() {
	c, tun := d.col, d.st.tun
	for i, icon := range []*ui.SVG{iconGlobe, iconTerminal, iconGamepad} {
		x := float32(80 + 80*i)
		d.p.Fill(ui.Rect{X: x - 22, Y: 78, W: 44, H: 44}, c.card, artTileR)
		d.p.Border(ui.Rect{X: x - 22, Y: 78, W: 44, H: 44}, c.edge, 1.5, artTileR)
		d.p.Icon(icon, ui.Rect{X: x - 10, Y: 90, W: 20, H: 20}, c.text)
	}
	d.text(160, 132, L.TourArtApps(), sizeSmall, 400, c.muted, 1, 0)
	line := c.muted.Alpha(0.5).Mix(c.flow, tun)
	moving := tun > 0.5
	d.flow(84, 154, 150, 280, line, moving)
	d.flow(160, 154, 160, 280, line, moving)
	d.flow(236, 154, 170, 280, line, moving)
	if no := 1 - tun; no > 0.01 {
		for _, x := range []float32{117, 160, 203} {
			mark := (&ui.Path{}).Circle(x, 217, 9)
			d.p.FillPath(mark, c.card.Alpha(no))
			d.p.StrokePath(mark, 1.6, c.cross.Alpha(no))
			cross := (&ui.Path{}).MoveTo(x-3.5, 213.5).LineTo(x+3.5, 220.5).MoveTo(x+3.5, 213.5).LineTo(x-3.5, 220.5)
			d.p.StrokePath(cross, 1.8, c.cross.Alpha(no))
		}
	}
	d.computer(160, 310, 0)
	if tun > 0.01 {
		d.p.Line(174, 427, 186, 427, 1.5, c.accent.Alpha(tun))
		d.chip(186, 427, L.TourArtDevice(), c.accent.Alpha(tun), artWhite.Alpha(tun), false)
	}
	d.flow(150, 402, 150, 452, c.flow.Alpha(tun), true)
	d.flow(170, 452, 170, 402, c.inbound, true)
	d.peer(160, 480, iconLaptop)
	d.text(160, 508, L.TourArtOther(), sizeSmall, 400, c.muted, 1, 0)
	d.flow(48, 548, 68, 548, c.flow, false)
	d.text(76, 540, L.TourArtOut(), sizeSmall, 400, c.muted, 0, 0)
	d.flow(48, 568, 68, 568, c.inbound, false)
	d.text(76, 560, L.TourArtIn(), sizeSmall, 400, c.muted, 0, 0)
}

// modesScene is the run modes step: the app, the helper and the system as
// layers of this computer, the running network on the one that runs it.
func (d artPainter) modesScene() {
	c, m := d.col, d.st.mode
	clamp := func(v float32) float32 { return max(0, min(v, 1)) }
	helperA := 0.3 + 0.7*clamp(m)
	appA := 1 - 0.55*clamp(m-1)
	sessionA := clamp(1 - float32(math.Abs(float64(m-1))))
	slab := func(y float32, face style.Color, label string, alpha float32) {
		walkthrough.LayerModel(face).DrawAlpha(d.p, 150, y, alpha)
		d.text(242, y-8, label, sizeSmall, 400, c.text.Alpha(alpha), 0, 76)
	}
	slab(410, style.Hex("#2C2D31"), L.TourArtSystem(), 1)
	slab(280, c.accent.Mix(artWhite, 0.72), L.TourArtHelper(), helperA)
	slab(150, c.card, L.TourArtApp(), appA)
	if sessionA > 0.01 {
		d.flow(150, 166, 150, 266, c.flow.Alpha(sessionA), true)
		d.text(160, 208, L.TourArtSession(), sizeSmall, 400, c.accent.Alpha(sessionA), 0, 0)
	}
	orbY := 150 + 130*clamp(m)
	pulse := d.phase(artPulse)
	if !d.st.still {
		d.p.FillPath((&ui.Path{}).Circle(150, orbY, artOrbR*(1+1.6*pulse)), c.accent.Alpha(0.55*(1-pulse)))
	}
	d.p.FillPath((&ui.Path{}).Circle(150, orbY, artOrbR), c.accent)
	d.p.FillPath((&ui.Path{}).Circle(150, orbY, 4), artWhite)
	if a := clamp(m); a > 0.01 {
		d.chip(110, 488, L.TourArtDevice(), c.accent.Alpha(a), artWhite.Alpha(a), true)
	}
	if a := clamp(m - 1); a > 0.01 {
		d.chip(214, 488, L.TourArtStartup(), c.text.Alpha(a), c.card.Alpha(a), true)
	}
	caption := []string{L.TourArtUserCaption(), L.TourArtFollowCaption(), L.TourArtBackgroundCaption()}[int(m+0.5)]
	d.text(160, 516, caption, sizeSmall, 400, c.text, 1, 300)
	d.p.FillPath((&ui.Path{}).Circle(100, 556, 6), c.accent)
	d.text(112, 548, L.TourArtLegend(), sizeSmall, 400, c.muted, 0, 0)
}

// startupScene is the startup step: what happens after the computer
// starts, and the stretch of it in which this computer is online.
func (d artPainter) startupScene() {
	c, s := d.col, d.st
	d.text(40, 76, L.TourArtAfterStart(), sizeSmall, 600, c.muted, 0, 0)
	d.p.Line(48, 124, 48, 470, 2, c.edge)
	d.p.Fill(ui.Rect{X: 204, Y: 124, W: 16, H: 346}, c.edge.Alpha(0.6), 8)
	if s.wait > 0.01 {
		d.p.StrokeDashed(ui.Rect{X: 204, Y: 316, W: 16, H: 40}, c.accent.Alpha(s.wait), 8, 1.2)
	}
	d.p.Fill(ui.Rect{X: 204, Y: s.barY, W: 16, H: s.barH}, c.accent, 8)
	node := func(y float32, label, sub string, ink style.Color, r float32, alpha float32) {
		dot := (&ui.Path{}).Circle(48, y, r)
		d.p.FillPath(dot, c.card.Alpha(alpha))
		d.p.StrokePath(dot, 2, ink.Alpha(alpha))
		d.text(68, y-9, label, 13, 400, ink.Alpha(alpha), 0, 128)
		if sub != "" {
			d.text(68, y+9, sub, sizeSmall, 400, c.muted.Alpha(alpha), 0, 128)
		}
	}
	node(130, L.TourArtPower(), "", c.text, 7, 1)
	node(220, L.TourArtSignInScreen(), L.TourArtNobody(), c.text, 7, 1)
	node(316, L.TourArtSignIn(), "", c.text, 7, 1)
	node(356, L.TourArtOpenApp(), "", c.accent, 5, s.wait)
	node(400, L.TourArtQuit(), "", c.text, 7, 1)
	label, caption := L.TourArtAlways(), L.TourArtAlwaysCaption()
	switch {
	case s.mode < 1.5 && s.login > 0.5:
		label, caption = L.TourArtAfterSignIn(), L.TourArtAfterSignInCaption()
	case s.mode < 1.5:
		label, caption = L.TourArtAfterOpen(), L.TourArtAfterOpenCaption()
	}
	d.text(228, s.barY+s.barH/2-8, label, sizeSmall, 600, c.accent, 0, 88)
	d.text(160, 506, caption, sizeSmall, 400, c.text, 1, 300)
}

// awakeScene is the staying-online step: this computer awake and online,
// then asleep and offline, in turn.
func (d artPainter) awakeScene() {
	c := d.col
	awake := float32(1)
	if !d.st.still {
		ph := d.phase(artSleep)
		switch {
		case ph < 0.42:
			awake = 1
		case ph < 0.5:
			awake = 1 - (ph-0.42)/0.08
		case ph < 0.92:
			awake = 0
		default:
			awake = (ph - 0.92) / 0.08
		}
	}
	asleep := 1 - awake
	d.flow(160, 300, 64, 182, c.flow.Alpha(awake), true)
	d.flow(256, 182, 160, 300, c.flow.Alpha(awake), true)
	if asleep > 0.01 {
		d.flow(160, 300, 64, 182, c.muted.Alpha(0.5*asleep), false)
		d.flow(256, 182, 160, 300, c.muted.Alpha(0.5*asleep), false)
	}
	d.p.Icon(iconSun, ui.Rect{X: 228, Y: 220, W: 24, H: 24}, style.Hex("#D97706").Alpha(awake))
	d.p.Icon(iconMoon, ui.Rect{X: 228, Y: 220, W: 24, H: 24}, c.muted.Alpha(asleep))
	if asleep > 0.01 {
		z := d.phase(2400 * time.Millisecond)
		d.text(256, 206-8*z, "z", 13, 700, c.muted.Alpha(asleep*(1-z)), 0, 0)
		d.text(268, 192-8*z, "z", 16, 700, c.muted.Alpha(asleep*z), 0, 0)
	}
	d.peer(64, 160, iconLaptop)
	d.peer(256, 160, iconPhone)
	d.computer(160, 320, asleep)
	d.text(160, 456, L.TourArtAwake(), 13, 600, c.good.Alpha(awake), 1, 0)
	d.text(160, 456, L.TourArtAsleep(), 13, 600, c.muted.Alpha(asleep), 1, 0)
	d.text(160, 486, L.TourArtScreenOK(), sizeSmall, 400, c.muted, 1, 300)
}
