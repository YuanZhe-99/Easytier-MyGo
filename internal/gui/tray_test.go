package gui

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
)

func decodePNGImage(t *testing.T, data []byte) *image.NRGBA {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			out.SetNRGBA(x-b.Min.X, y-b.Min.Y, color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA))
		}
	}
	return out
}

func maxAlpha(img *image.NRGBA) uint8 {
	var best uint8
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] > best {
			best = img.Pix[i]
		}
	}
	return best
}

func makeTestPNG(w, h int, fill color.NRGBA) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, fill)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestRenderTrayIcons(t *testing.T) {
	customFill := color.NRGBA{0x12, 0xab, 0x56, 0xff}
	customPNG := makeTestPNG(64, 64, customFill)

	for _, tc := range []struct {
		name         string
		style        string
		custom       []byte
		tpl          bool
		dark         bool
		wantTpl      bool
		wantRGB      *color.NRGBA // non-nil when every visible pixel must match this RGB
		wantFallback bool
	}{
		{"color light", TrayIconColor, nil, false, false, false, nil, false},
		{"color dark", "", nil, false, true, false, nil, false},
		{"monochrome light", TrayIconMonochrome, nil, false, false, true, &color.NRGBA{0, 0, 0, 0}, false},
		{"monochrome dark", TrayIconMonochrome, nil, false, true, true, &color.NRGBA{0, 0, 0, 0}, false},
		{"white light", TrayIconWhite, nil, false, false, false, &color.NRGBA{0xff, 0xff, 0xff, 0}, false},
		{"white dark", TrayIconWhite, nil, false, true, false, &color.NRGBA{0xff, 0xff, 0xff, 0}, false},
		{"custom colored", TrayIconCustom, customPNG, false, false, false, &customFill, false},
		{"custom template", TrayIconCustom, customPNG, true, true, true, &color.NRGBA{0, 0, 0, 0}, false},
		{"custom empty fallback", TrayIconCustom, nil, true, false, false, nil, true},
		{"custom corrupt fallback", TrayIconCustom, []byte("not-a-png"), false, false, false, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := renderTrayIcons(tc.style, tc.custom, tc.tpl, tc.dark)
			if set.template != tc.wantTpl {
				t.Fatalf("template = %v, want %v", set.template, tc.wantTpl)
			}
			for _, st := range []trayState{trayOff, trayOn, trayWarn} {
				if len(set.icons[st]) == 0 {
					t.Fatalf("missing icon bytes for state %d", st)
				}
			}
			off := decodePNGImage(t, set.icons[trayOff])
			on := decodePNGImage(t, set.icons[trayOn])
			warn := decodePNGImage(t, set.icons[trayWarn])

			if tc.wantRGB != nil {
				for _, img := range []*image.NRGBA{off, on} {
					for i := 0; i < len(img.Pix); i += 4 {
						if img.Pix[i+3] == 0 {
							continue
						}
						if img.Pix[i] != tc.wantRGB.R || img.Pix[i+1] != tc.wantRGB.G || img.Pix[i+2] != tc.wantRGB.B {
							t.Fatalf("pixel RGB = (%d,%d,%d), want (%d,%d,%d)", img.Pix[i], img.Pix[i+1], img.Pix[i+2], tc.wantRGB.R, tc.wantRGB.G, tc.wantRGB.B)
						}
					}
				}
				if maxAlpha(off) >= maxAlpha(on) {
					t.Fatalf("off alpha %d not dimmed below on alpha %d", maxAlpha(off), maxAlpha(on))
				}
			}
			if bytes.Equal(set.icons[trayOn], set.icons[trayWarn]) {
				t.Fatalf("warn icon did not render badge over on icon")
			}
			if tc.style == TrayIconCustom && !tc.tpl && !tc.wantFallback {
				// Bottom-right corner of warn icon carries the red warning dot.
				b := warn.Bounds()
				r := max(b.Dx()/4, 3)
				dot := warn.NRGBAAt(b.Max.X-r-1, b.Max.Y-r-1)
				if dot != (color.NRGBA{0xe5, 0x3e, 0x3e, 0xff}) {
					t.Fatalf("custom warn dot = %+v, want red", dot)
				}
			}
			if tc.wantFallback {
				ref := renderTrayIcons(TrayIconColor, nil, false, tc.dark)
				if !bytes.Equal(set.icons[trayOn], ref.icons[trayOn]) {
					t.Fatalf("expected fallback to color tray icon")
				}
			}
		})
	}
}

func TestNormalizeCustomIcon(t *testing.T) {
	// Wide PNG (120x60) -> centered 64x32 inside 64x64 with transparent top/bottom bands.
	wide := makeTestPNG(120, 60, color.NRGBA{0x20, 0x80, 0xf0, 0xff})
	normWide, err := normalizeCustomIcon(wide)
	if err != nil {
		t.Fatalf("normalize wide png: %v", err)
	}
	imgWide := decodePNGImage(t, normWide)
	if imgWide.Bounds().Dx() != customIconSize || imgWide.Bounds().Dy() != customIconSize {
		t.Fatalf("bounds = %v, want %dx%d", imgWide.Bounds(), customIconSize, customIconSize)
	}
	if a := imgWide.NRGBAAt(32, 0).A; a != 0 {
		t.Fatalf("top margin alpha = %d, want 0", a)
	}
	if px := imgWide.NRGBAAt(32, 32); px.A != 255 || px.B < 200 {
		t.Fatalf("center pixel = %+v, want opaque blue", px)
	}

	// Tall JPEG (30x90) -> centered 21x64 inside 64x64 with transparent left/right bands.
	srcTall := image.NewRGBA(image.Rect(0, 0, 30, 90))
	for y := 0; y < 90; y++ {
		for x := 0; x < 30; x++ {
			srcTall.SetRGBA(x, y, color.RGBA{220, 40, 40, 255})
		}
	}
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, srcTall, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	normTall, err := normalizeCustomIcon(jpgBuf.Bytes())
	if err != nil {
		t.Fatalf("normalize tall jpeg: %v", err)
	}
	imgTall := decodePNGImage(t, normTall)
	if a := imgTall.NRGBAAt(0, 32).A; a != 0 {
		t.Fatalf("left margin alpha = %d, want 0", a)
	}
	if px := imgTall.NRGBAAt(32, 32); px.A != 255 || px.R < 180 {
		t.Fatalf("center pixel = %+v, want opaque red", px)
	}

	// Invalid / empty inputs are rejected.
	for _, bad := range [][]byte{nil, {}, []byte("not an image")} {
		if _, err := normalizeCustomIcon(bad); err == nil {
			t.Fatalf("expected error for invalid image %q", bad)
		}
	}
}

func TestSaveLoadRemoveCustomTrayIcon(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	srcFile := t.TempDir() + "/icon.png"
	if err := os.WriteFile(srcFile, makeTestPNG(16, 16, color.NRGBA{0xff, 0xff, 0xff, 0xff}), 0o600); err != nil {
		t.Fatal(err)
	}
	saved, err := saveCustomTrayIcon(srcFile)
	if err != nil {
		t.Fatalf("saveCustomTrayIcon: %v", err)
	}
	if _, err := ui.DecodeBitmap(saved); err != nil {
		t.Fatalf("ui.DecodeBitmap: %v", err)
	}
	loaded := loadCustomTrayIcon()
	if !bytes.Equal(loaded, saved) {
		t.Fatalf("loaded custom icon differs from saved bytes")
	}
	if err := removeCustomTrayIcon(); err != nil {
		t.Fatalf("removeCustomTrayIcon: %v", err)
	}
	if got := loadCustomTrayIcon(); len(got) != 0 {
		t.Fatalf("expected empty custom icon after remove, got %d bytes", len(got))
	}
}
