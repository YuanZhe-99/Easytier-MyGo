package gui

import (
	"bytes"
	_ "embed"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/YuanZhe-99/Easytier-MyGo/internal/fsutil"
	"github.com/YuanZhe-99/Easytier-MyGo/internal/localapi"
	L "github.com/YuanZhe-99/Easytier-MyGo/locales"
)

//go:embed assets/tray.png
var trayGlyph []byte

const (
	customIconSize    = 64       // normalized canvas size (32pt @2x Retina)
	maxCustomIconFile = 10 << 20 // 10 MiB upload limit
	maxCustomIconDim  = 8192     // reject oversized images before pixel allocation
)

// trayState is the aggregate shown by the tray icon.
type trayState int

const (
	trayOff trayState = iota
	trayOn
	trayWarn
)

// trayIconSet holds the rendered tray PNGs for every state and whether the
// host should treat them as a template image.
type trayIconSet struct {
	icons    map[trayState][]byte
	template bool
}

// trayIcons renders the built-in colored glyph in three states.
// Inputs: dark, whether the bar the icon shows on is dark.
// Returns: PNG bytes keyed by trayState.
func trayIcons(dark bool) map[trayState][]byte {
	return renderTrayIcons(TrayIconColor, nil, false, dark).icons
}

// renderTrayIcons renders the tray icon set for the chosen style.
// Inputs: style is one of TrayIconColor (or ""), TrayIconMonochrome,
// TrayIconWhite, or TrayIconCustom; customPNG is the normalized custom
// PNG when style is TrayIconCustom; customTemplate enables template
// tinting on custom icons; dark reports whether the desktop bar is dark.
// Returns: the PNGs for trayOff, trayOn, and trayWarn, plus whether the
// host should treat them as template icons.
// Notes: template icons use pure black RGB so Windows and Linux show them
// black on light bars and MyGo's whiten() turns them white on dark bars,
// while macOS NSImage template mode uses alpha alone. If customPNG is
// empty or unreadable, rendering falls back to TrayIconColor.
func renderTrayIcons(style string, customPNG []byte, customTemplate, dark bool) trayIconSet {
	if style == TrayIconCustom && len(customPNG) > 0 {
		if src, _, err := image.Decode(bytes.NewReader(customPNG)); err == nil {
			if customTemplate {
				black := color.NRGBA{0, 0, 0, 0xff}
				return trayIconSet{
					template: true,
					icons: map[trayState][]byte{
						trayOff:  tintTrayImage(src, black, 45, badgeNone),
						trayOn:   tintTrayImage(src, black, 100, badgeNone),
						trayWarn: tintTrayImage(src, black, 100, badgeCutoutDot),
					},
				}
			}
			return trayIconSet{
				template: false,
				icons: map[trayState][]byte{
					trayOff:  preserveTrayImage(src, 55, badgeNone),
					trayOn:   preserveTrayImage(src, 100, badgeNone),
					trayWarn: preserveTrayImage(src, 100, badgeCutoutRed),
				},
			}
		}
	}

	src, err := png.Decode(bytes.NewReader(trayGlyph))
	if err != nil {
		return trayIconSet{}
	}
	switch style {
	case TrayIconMonochrome:
		black := color.NRGBA{0, 0, 0, 0xff}
		return trayIconSet{
			template: true,
			icons: map[trayState][]byte{
				trayOff:  tintTrayImage(src, black, 45, badgeNone),
				trayOn:   tintTrayImage(src, black, 100, badgeNone),
				trayWarn: tintTrayImage(src, black, 100, badgeCutoutDot),
			},
		}
	case TrayIconWhite:
		white := color.NRGBA{0xff, 0xff, 0xff, 0xff}
		return trayIconSet{
			template: false,
			icons: map[trayState][]byte{
				trayOff:  tintTrayImage(src, white, 45, badgeNone),
				trayOn:   tintTrayImage(src, white, 100, badgeNone),
				trayWarn: tintTrayImage(src, white, 100, badgeCutoutDot),
			},
		}
	default:
		off, on := color.NRGBA{0x6b, 0x70, 0x79, 0xff}, color.NRGBA{0x2f, 0x7b, 0xf5, 0xff}
		if dark {
			off, on = color.NRGBA{0xb4, 0xb9, 0xc1, 0xff}, color.NRGBA{0x5b, 0x9b, 0xff, 0xff}
		}
		return trayIconSet{
			template: false,
			icons: map[trayState][]byte{
				trayOff:  tintTrayImage(src, off, 100, badgeNone),
				trayOn:   tintTrayImage(src, on, 100, badgeNone),
				trayWarn: tintTrayImage(src, on, 100, badgeRed),
			},
		}
	}
}

type trayBadge int

const (
	badgeNone trayBadge = iota
	badgeRed
	badgeCutoutDot
	badgeCutoutRed
)

// tintTrayImage tints every pixel of src to c with alpha scaled by alphaPct
// and optionally draws a warning dot in the bottom-right corner.
func tintTrayImage(src image.Image, c color.NRGBA, alphaPct int, badge trayBadge) []byte {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := src.At(x, y).RGBA()
			a8 := uint8((int(a>>8) * alphaPct) / 100)
			dst.SetNRGBA(x-b.Min.X, y-b.Min.Y, color.NRGBA{c.R, c.G, c.B, a8})
		}
	}
	drawTrayBadge(dst, c, badge)
	return encodePNG(dst)
}

// preserveTrayImage keeps src's colors with alpha scaled by alphaPct and
// optionally draws a warning dot in the bottom-right corner.
func preserveTrayImage(src image.Image, alphaPct int, badge trayBadge) []byte {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			c.A = uint8((int(c.A) * alphaPct) / 100)
			dst.SetNRGBA(x-b.Min.X, y-b.Min.Y, c)
		}
	}
	drawTrayBadge(dst, color.NRGBA{0xe5, 0x3e, 0x3e, 0xff}, badge)
	return encodePNG(dst)
}

func drawTrayBadge(dst *image.NRGBA, dotColor color.NRGBA, badge trayBadge) {
	b := dst.Bounds()
	switch badge {
	case badgeRed:
		r := b.Dx() / 3
		cx, cy := b.Max.X-r, b.Max.Y-r
		for y := cy - r; y < cy+r; y++ {
			for x := cx - r; x < cx+r; x++ {
				if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r {
					dst.SetNRGBA(x, y, color.NRGBA{0xe5, 0x3e, 0x3e, 0xff})
				}
			}
		}
	case badgeCutoutDot, badgeCutoutRed:
		r := max(b.Dx()/4, 3)
		halo := r + max(b.Dx()/18, 2)
		cx, cy := b.Max.X-r-1, b.Max.Y-r-1
		for y := max(b.Min.Y, cy-halo); y <= min(b.Max.Y-1, cy+halo); y++ {
			for x := max(b.Min.X, cx-halo); x <= min(b.Max.X-1, cx+halo); x++ {
				if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= halo*halo {
					dst.SetNRGBA(x, y, color.NRGBA{})
				}
			}
		}
		fill := dotColor
		if badge == badgeCutoutRed {
			fill = color.NRGBA{0xe5, 0x3e, 0x3e, 0xff}
		}
		fill.A = 0xff
		for y := max(b.Min.Y, cy-r); y <= min(b.Max.Y-1, cy+r); y++ {
			for x := max(b.Min.X, cx-r); x <= min(b.Max.X-1, cx+r); x++ {
				if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r {
					dst.SetNRGBA(x, y, fill)
				}
			}
		}
	}
}

func encodePNG(img image.Image) []byte {
	var out bytes.Buffer
	_ = png.Encode(&out, img)
	return out.Bytes()
}

// normalizeCustomIcon decodes a PNG, JPEG or GIF image and centers it
// aspect-preserving inside a 64×64 transparent PNG.
// Inputs: data is the raw image bytes.
// Returns: normalized 64×64 RGBA PNG bytes, or an error if empty,
// malformed, or larger than maxCustomIconDim.
func normalizeCustomIcon(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("empty image")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxCustomIconDim || cfg.Height > maxCustomIconDim {
		return nil, errors.New("unsupported image dimensions")
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return nil, errors.New("empty image bounds")
	}
	var tw, th int
	if sw >= sh {
		tw = customIconSize
		th = max(1, (sh*customIconSize+sw/2)/sw)
	} else {
		th = customIconSize
		tw = max(1, (sw*customIconSize+sh/2)/sh)
	}
	ox := (customIconSize - tw) / 2
	oy := (customIconSize - th) / 2
	dst := image.NewNRGBA(image.Rect(0, 0, customIconSize, customIconSize))
	resampleNRGBA(dst, ox, oy, tw, th, src)
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// resampleNRGBA scales src into dst at (ox, oy, tw, th) using premultiplied
// area averaging when shrinking and premultiplied bilinear interpolation
// when enlarging so transparent edges stay clean.
func resampleNRGBA(dst *image.NRGBA, ox, oy, tw, th int, src image.Image) {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	premul := func(ix, iy int) (r, g, b, a float64) {
		cx := min(max(ix, 0), sw-1) + sb.Min.X
		cy := min(max(iy, 0), sh-1) + sb.Min.Y
		pr, pg, pb, pa := src.At(cx, cy).RGBA()
		return float64(pr) / 65535.0, float64(pg) / 65535.0, float64(pb) / 65535.0, float64(pa) / 65535.0
	}
	unpremul := func(r, g, b, a float64) color.NRGBA {
		if a <= 0 {
			return color.NRGBA{}
		}
		if a > 1 {
			a = 1
		}
		clamp8 := func(v float64) uint8 {
			if v <= 0 {
				return 0
			}
			if v >= 1 {
				return 255
			}
			return uint8(math.Round(v * 255.0))
		}
		return color.NRGBA{R: clamp8(r / a), G: clamp8(g / a), B: clamp8(b / a), A: clamp8(a)}
	}
	if sw > tw || sh > th {
		for dy := 0; dy < th; dy++ {
			sy0 := float64(dy) * float64(sh) / float64(th)
			sy1 := float64(dy+1) * float64(sh) / float64(th)
			iy0 := int(math.Floor(sy0))
			iy1 := min(sh-1, int(math.Floor(math.Nextafter(sy1, sy0))))
			for dx := 0; dx < tw; dx++ {
				sx0 := float64(dx) * float64(sw) / float64(tw)
				sx1 := float64(dx+1) * float64(sw) / float64(tw)
				ix0 := int(math.Floor(sx0))
				ix1 := min(sw-1, int(math.Floor(math.Nextafter(sx1, sx0))))
				var sr, sg, sbSum, sa, area float64
				for iy := iy0; iy <= iy1; iy++ {
					wy := min(sy1, float64(iy+1)) - max(sy0, float64(iy))
					if wy <= 0 {
						continue
					}
					for ix := ix0; ix <= ix1; ix++ {
						wx := min(sx1, float64(ix+1)) - max(sx0, float64(ix))
						if wx <= 0 {
							continue
						}
						w := wx * wy
						r, g, b, a := premul(ix, iy)
						sr += r * w
						sg += g * w
						sbSum += b * w
						sa += a * w
						area += w
					}
				}
				if area > 0 {
					dst.SetNRGBA(ox+dx, oy+dy, unpremul(sr/area, sg/area, sbSum/area, sa/area))
				}
			}
		}
		return
	}
	for dy := 0; dy < th; dy++ {
		fy := (float64(dy)+0.5)*float64(sh)/float64(th) - 0.5
		y0 := int(math.Floor(fy))
		wy := fy - float64(y0)
		y1 := y0 + 1
		for dx := 0; dx < tw; dx++ {
			fx := (float64(dx)+0.5)*float64(sw)/float64(tw) - 0.5
			x0 := int(math.Floor(fx))
			wx := fx - float64(x0)
			x1 := x0 + 1
			r00, g00, b00, a00 := premul(x0, y0)
			r10, g10, b10, a10 := premul(x1, y0)
			r01, g01, b01, a01 := premul(x0, y1)
			r11, g11, b11, a11 := premul(x1, y1)
			w00 := (1 - wx) * (1 - wy)
			w10 := wx * (1 - wy)
			w01 := (1 - wx) * wy
			w11 := wx * wy
			dst.SetNRGBA(ox+dx, oy+dy, unpremul(
				r00*w00+r10*w10+r01*w01+r11*w11,
				g00*w00+g10*w10+g01*w01+g11*w11,
				b00*w00+b10*w10+b01*w01+b11*w11,
				a00*w00+a10*w10+a01*w01+a11*w11,
			))
		}
	}
}

// saveCustomTrayIcon reads an image file up to maxCustomIconFile, normalizes
// it to a 64×64 PNG, and writes it atomically to customTrayIconPath.
// Side effects: creates or replaces customTrayIconPath on disk.
func saveCustomTrayIcon(srcPath string) ([]byte, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxCustomIconFile+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxCustomIconFile {
		return nil, errors.New("image file is larger than 10 MB")
	}
	norm, err := normalizeCustomIcon(raw)
	if err != nil {
		return nil, err
	}
	if err := fsutil.WriteFileAtomic(customTrayIconPath(), norm, 0o600); err != nil {
		return nil, err
	}
	return norm, nil
}

// loadCustomTrayIcon reads the saved custom tray icon PNG if present.
func loadCustomTrayIcon() []byte {
	b, err := os.ReadFile(customTrayIconPath())
	if err != nil || len(b) == 0 {
		return nil
	}
	return b
}

// removeCustomTrayIcon deletes the saved custom tray icon file if present.
func removeCustomTrayIcon() error {
	err := os.Remove(customTrayIconPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// trayModel is what the tray shows; the menu is rebuilt when it changes.
type trayModel struct {
	state    trayState
	status   string
	networks []localapi.NetworkStatus
	mode     runChoice
}

func (m trayModel) key() string {
	var b strings.Builder
	b.WriteString(m.status)
	for _, n := range m.networks {
		b.WriteString("|" + n.ID + n.Name + string(n.State))
		if n.Run {
			b.WriteString("+")
		}
	}
	b.WriteByte(byte('0' + m.mode))
	return b.String()
}

// trayDoubleClickWindow is the maximum interval between two primary clicks on
// the tray icon that counts as a double-click (opening the main window) rather
// than a single-click (toggling the quick panel).
const trayDoubleClickWindow = 250 * time.Millisecond

// trayClickRouter disambiguates single-click quick-panel toggles from
// double-click main-window focus on desktop tray icons without flashing the
// panel open on a double-click. All methods run on the UI main thread.
type trayClickRouter struct {
	window      time.Duration
	now         func() time.Time
	after       func(d time.Duration, fn func()) func()
	isOpen      func() bool
	openPanel   func()
	closePanel  func()
	focusWindow func()

	cancelPending func()
	closedAt      time.Time
}

// Click handles one primary click on the tray icon.
func (r *trayClickRouter) Click() {
	now := r.now()
	if r.cancelPending != nil {
		r.cancelPending()
		r.cancelPending = nil
		r.closedAt = time.Time{}
		if r.isOpen() {
			r.closePanel()
		}
		r.focusWindow()
		return
	}
	if r.isOpen() {
		r.closePanel()
		r.closedAt = now
		return
	}
	if !r.closedAt.IsZero() && now.Sub(r.closedAt) <= r.window {
		r.closedAt = time.Time{}
		r.focusWindow()
		return
	}
	r.closedAt = time.Time{}
	r.cancelPending = r.after(r.window, func() {
		r.cancelPending = nil
		if !r.isOpen() {
			r.openPanel()
		}
	})
}

// RightClick cancels any pending single-click open and closes an open panel
// before showing the native context menu.
func (r *trayClickRouter) RightClick() {
	r.Cancel()
	r.closedAt = time.Time{}
	if r.isOpen() {
		r.closePanel()
	}
}

// PanelClosed records when the panel dismissed (including native macOS
// NSPopover anchor clicks, which close the popover before OnClick).
func (r *trayClickRouter) PanelClosed() {
	r.closedAt = r.now()
}

// Cancel stops any pending single-click timer.
func (r *trayClickRouter) Cancel() {
	if r.cancelPending != nil {
		r.cancelPending()
		r.cancelPending = nil
	}
}

// Tray owns the status icon and its desktop quick panel.
type Tray struct {
	app    *App
	tray   *mygo.Tray
	panel  *mygo.Window
	router *trayClickRouter
	set    trayIconSet
	last   string
	state  trayState
	gen    uint64
}

// NewTray creates the status icon (main thread). It returns nil when the
// desktop has no tray; closing the window then quits. The glyph follows the
// bar it shows on, which on Windows may be dark while the app is light.
// On Windows and macOS, a single click opens the quick panel, a double click
// opens the main window, and a right click (or Control-click) opens the native
// menu; on Linux, the menu stays attached to the StatusNotifierItem and
// Activate toggles the quick panel or opens the main window.
func (a *App) NewTray() *Tray {
	style, customPNG, customTpl, gen := a.trayIconSpec()
	initSet := renderTrayIcons(style, customPNG, customTpl, false)
	t, err := mygo.NewTray(mygo.TrayOptions{
		Icon:           initSet.icons[trayOff],
		IconIsTemplate: initSet.template,
		ToolTip:        "EasyTier MyGo",
	})
	if err != nil {
		return nil
	}
	tr := &Tray{app: a, tray: t, set: renderTrayIcons(style, customPNG, customTpl, t.Dark()), last: "-", gen: gen}
	var timerGen uint64
	tr.router = &trayClickRouter{
		window: trayDoubleClickWindow,
		now:    time.Now,
		after: func(d time.Duration, fn func()) func() {
			timerGen++
			myGen := timerGen
			tm := time.AfterFunc(d, func() {
				a.postMain(func() {
					if timerGen == myGen {
						fn()
					}
				})
			})
			return func() {
				timerGen++
				tm.Stop()
			}
		},
		isOpen:      func() bool { return tr.panel != nil },
		openPanel:   tr.openPanel,
		closePanel:  tr.closePanel,
		focusWindow: a.Focus,
	}
	t.OnClick(tr.handleClick)
	if runtime.GOOS != "linux" {
		t.OnRightClick(tr.handleRightClick)
	}
	t.OnAppearanceChange(func() {
		st, pngData, tpl, g := a.trayIconSpec()
		tr.set = renderTrayIcons(st, pngData, tpl, t.Dark())
		tr.gen = g
		_ = t.SetIcon(tr.set.icons[tr.state], tr.set.template)
	})
	tr.Refresh()
	return tr
}

// handleClick dispatches a primary click on the tray icon (main thread).
func (t *Tray) handleClick() {
	if t == nil || t.router == nil {
		return
	}
	t.router.Click()
}

// handleRightClick closes any open quick panel and pops up the native context
// menu for this click only so primary clicks continue reaching OnClick.
func (t *Tray) handleRightClick() {
	if t == nil || t.tray == nil {
		return
	}
	if t.router != nil {
		t.router.RightClick()
	}
	m := t.menu(t.app.trayModel())
	t.tray.SetMenu(m)
	defer t.tray.SetMenu(nil)
	t.tray.PopUpMenu()
}

// openPanel opens the quick panel flyout anchored to the tray icon (main thread).
func (t *Tray) openPanel() {
	if t == nil || t.tray == nil || t.panel != nil {
		return
	}
	p := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:       t.tray,
		Placement:  mygo.PlacementBottom,
		Gap:        6,
		Width:      int(trayPanelW),
		Height:     320,
		FitContent: true,
		MinWidth:   int(trayPanelW),
		MaxWidth:   int(trayPanelW),
		MaxHeight:  int(trayPanelMaxH),
		Focusable:  true,
		Shadow:     true,
		Popover:    true,
		Content:    ui.View(t.app.trayPanelView),
	})
	t.panel = p
	t.app.setTrayPanel(p)
	p.OnClosed(func() {
		if t.panel == p {
			t.panel = nil
		}
		t.app.setTrayPanel(nil)
		if t.router != nil {
			t.router.PanelClosed()
		}
	})
}

// closePanel closes the quick panel if open (main thread or any goroutine).
func (t *Tray) closePanel() {
	if t == nil {
		return
	}
	if t.router != nil {
		t.router.Cancel()
	}
	if t.panel != nil {
		p := t.panel
		t.panel = nil
		t.app.setTrayPanel(nil)
		p.Close()
	}
}

// Reload rebuilds the tray icon images from current preferences and
// reapplies the active icon immediately (main thread).
func (t *Tray) Reload() {
	if t == nil {
		return
	}
	style, customPNG, customTpl, gen := t.app.trayIconSpec()
	t.set = renderTrayIcons(style, customPNG, customTpl, t.tray.Dark())
	t.gen = gen
	_ = t.tray.SetIcon(t.set.icons[t.state], t.set.template)
}

// model summarizes the app's state for the tray.
func (a *App) trayModel() trayModel {
	a.mu.Lock()
	defer a.mu.Unlock()
	m := trayModel{networks: append([]localapi.NetworkStatus(nil), a.networks...), mode: a.currentChoice()}
	on, bad := 0, false
	for _, n := range a.networks {
		if n.State == localapi.StateConnected {
			on++
		}
		if n.State == localapi.StateFailed || n.Error != "" {
			bad = true
		}
	}
	switch {
	case !a.connected:
		m.status = L.TrayDisconnected()
	case on == 0:
		m.status = L.TrayNoneConnected()
	default:
		m.status = L.TrayConnected(on)
	}
	switch {
	case bad:
		m.state = trayWarn
	case on > 0:
		m.state = trayOn
	}
	return m
}

// Refresh updates the icon and rebuilds the menu when something changed
// (main thread).
func (t *Tray) Refresh() {
	if t == nil {
		return
	}
	_, _, _, gen := t.app.trayIconSpec()
	if gen != t.gen {
		t.Reload()
	}
	m := t.app.trayModel()
	if m.state != t.state || t.last == "-" {
		_ = t.tray.SetIcon(t.set.icons[m.state], t.set.template)
		t.state = m.state
	}
	if k := m.key(); k != t.last {
		t.last = k
		t.tray.SetToolTip("EasyTier MyGo — " + m.status)
		if runtime.GOOS == "linux" {
			t.tray.SetMenu(t.menu(m))
		}
	}
}

// menu: status, one toggle per network, quick panel (Linux), show, settings, quit.
func (t *Tray) menu(m trayModel) *mygo.Menu {
	a := t.app
	items := []*mygo.MenuItem{{Label: m.status, Disabled: true}, mygo.Separator()}
	for _, n := range m.networks {
		id := n.ID
		label := n.Name
		if n.VirtualIPv4 != "" {
			label += "  " + shortIP(n.VirtualIPv4)
		}
		items = append(items, &mygo.MenuItem{Label: label, Type: mygo.MenuItemCheckbox, Checked: n.Run,
			Click: func(it *mygo.MenuItem, _ *mygo.Window) {
				req := localapi.RequestDisconnect
				if it.IsChecked() {
					req = localapi.RequestConnect
				}
				a.do("connect-"+id, localapi.Request{Type: req, Network: id}, "", nil)
			}})
	}
	if len(m.networks) > 0 {
		items = append(items, mygo.Separator())
	}
	if runtime.GOOS == "linux" {
		items = append(items, &mygo.MenuItem{Label: L.TrayQuickPanel(), Click: func(*mygo.MenuItem, *mygo.Window) {
			if t.panel != nil {
				t.closePanel()
			} else {
				t.openPanel()
			}
		}})
	}
	items = append(items,
		&mygo.MenuItem{Label: L.TrayShow(), Click: func(*mygo.MenuItem, *mygo.Window) { a.Focus() }},
		&mygo.MenuItem{Label: L.PageSettings(), Click: func(*mygo.MenuItem, *mygo.Window) {
			a.openSettings(setGeneral)
			a.Focus()
		}},
		mygo.Separator(),
	)
	if m.mode == choiceBackground {
		items = append(items,
			&mygo.MenuItem{Label: L.TrayQuitKeep(), Click: func(*mygo.MenuItem, *mygo.Window) { a.Quit(false) }},
			&mygo.MenuItem{Label: L.TrayQuitDisconnect(), Click: func(*mygo.MenuItem, *mygo.Window) { a.Quit(true) }},
		)
	} else {
		items = append(items, &mygo.MenuItem{Label: L.TrayQuit(), Click: func(*mygo.MenuItem, *mygo.Window) { a.Quit(false) }})
	}
	return mygo.NewMenu(items)
}

// Destroy removes the icon and closes any open quick panel.
func (t *Tray) Destroy() {
	if t != nil {
		t.closePanel()
		t.tray.Destroy()
	}
}
