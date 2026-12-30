package ui

// Tests for the LAN two-code QR overlay (kata fxss).

import (
	"image"
	"image/color"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	zqr "github.com/makiuchi-d/gozxing/qrcode"

	"github.com/gruen/tailport/internal/config"
	"github.com/gruen/tailport/internal/portscan"
)

const (
	fxName = "http://lysander.local:8080"
	fxIP   = "http://192.168.1.20:8080"
)

func lanOverlay(name, ip string, needs bool) qrOverlay {
	return qrOverlay{port: 8080, label: "LAN", kind: routeLAN, url: name, ipURL: ip, needsMDNS: needs}
}

func TestRoutesForIPURLOnlyWhenNameShown(t *testing.T) {
	const ip, name = "192.168.1.20", "lysander.local"
	wild := func(l lanInfo) serviceState {
		return serviceState{port: 8080, bindScope: portscan.ScopeWildcard, listening: true, lan: l}
	}
	lanOf := func(s serviceState) route {
		for _, r := range routesFor(s) {
			if r.kind == routeLAN {
				return r
			}
		}
		t.Fatal("no LAN route")
		return route{}
	}
	scoped := serviceState{port: 8080, bindScope: portscan.ScopeLAN, bindHost: ip, listening: true,
		lan: lanInfo{mode: config.LANAuto, ip: ip, name: name, answered: true}}
	for _, tc := range []struct {
		n       string
		s       serviceState
		wantURL string
		wantIP  string
	}{
		{"wildcard name", wild(lanInfo{mode: config.LANMDNS, ip: ip, name: name}), "http://" + name + ":8080", "http://" + ip + ":8080"},
		{"scoped name", scoped, "http://" + name + ":8080", "http://" + ip + ":8080"},
		{"wildcard ip mode", wild(lanInfo{mode: config.LANIP, ip: ip, name: name, answered: true}), "http://" + ip + ":8080", ""},
		{"wildcard auto unanswered", wild(lanInfo{mode: config.LANAuto, ip: ip, name: name}), "http://" + ip + ":8080", ""},
	} {
		r := lanOf(tc.s)
		if r.url != tc.wantURL || r.ipURL != tc.wantIP {
			t.Errorf("%s: url=%q ipURL=%q, want %q / %q", tc.n, r.url, r.ipURL, tc.wantURL, tc.wantIP)
		}
	}
	for _, r := range routesFor(wild(lanInfo{mode: config.LANMDNS, ip: ip, name: name})) {
		if r.kind != routeLAN && r.ipURL != "" {
			t.Errorf("%s route carries ipURL", r.label())
		}
	}
}

func TestQRHintLAN(t *testing.T) {
	if got := qrHint(routeLAN); got != "scan from a device on the same network" {
		t.Errorf("LAN hint = %q", got)
	}
}

func TestQRLANLayoutDecisionTable(t *testing.T) {
	two := lanOverlay(fxName, fxIP, false)
	sd, ok := two.needSide()
	if !ok {
		t.Fatal("no side layout")
	}
	_, medH, _, _ := two.need(60)
	hint := "scan from a device on the same network"
	cases := []struct {
		name      string
		o         qrOverlay
		w, h      int
		wantCodes int // code blocks drawn, as top-left finder rows
		enlarge   bool
		both      bool // both labeled URLs present as text
	}{
		{"wide: side by side", two, sd.cols + 10, sd.rows + 5, 2, false, true},
		{"exactly fits side by side", two, sd.cols, sd.rows, 2, false, true},
		{"medium width: name code + both labels", two, sd.cols - 1, sd.rows + 5, 1, false, true},
		{"medium height: name code + both labels", two, sd.cols + 10, sd.rows - 1, 1, false, true},
		{"tiny: enlarge", two, 20, 8, 0, true, true},
		{"IP-only row: single code + hint", lanOverlay(fxIP, "", false), 100, 40, 1, false, false},
	}
	_ = medH
	for _, tc := range cases {
		v := stripANSI(tc.o.view(tc.w, tc.h))
		if tc.name == "medium height: name code + both labels" && tc.h < medH {
			continue // too short even for one code; covered by "tiny"
		}
		if got := strings.Count(v, "▀") > 0 || strings.ContainsAny(v, "▄█"); got != (tc.wantCodes > 0) {
			t.Errorf("%s: code drawn = %v\n%s", tc.name, got, v)
		}
		if has := strings.Contains(v, "enlarge the terminal"); has != tc.enlarge {
			t.Errorf("%s: enlarge = %v\n%s", tc.name, has, v)
		}
		flat := strings.ReplaceAll(v, "\n", "")
		if tc.both {
			for _, s := range []string{fxName, fxIP, "by name (mDNS)", "by IP"} {
				if !strings.Contains(strings.Join(strings.Fields(flat), ""), strings.Join(strings.Fields(s), "")) {
					t.Errorf("%s: missing %q\n%s", tc.name, s, v)
				}
			}
		} else if strings.Contains(v, "by IP") || strings.Contains(v, "by name") {
			t.Errorf("%s: unexpected captions\n%s", tc.name, v)
		}
		if tc.name == "IP-only row: single code + hint" && !strings.Contains(v, hint) {
			t.Errorf("%s: hint missing\n%s", tc.name, v)
		}
		if !tc.enlarge && !strings.Contains(v, hint) {
			t.Errorf("%s: hint missing\n%s", tc.name, v)
		}
		// Side-by-side means the two codes share rows: the first code row
		// carries blocks on both halves.
		if tc.wantCodes == 2 {
			lines := strings.Split(v, "\n")
			if !sideBySide(lines, sd) {
				t.Errorf("%s: codes not side by side\n%s", tc.name, v)
			}
		}
	}
}

func sideBySide(lines []string, sd qrSide) bool {
	for _, l := range lines {
		if strings.ContainsAny(l, "▀▄█") {
			r := []rune(l)
			left, right := false, false
			for i, c := range r {
				if c == '▀' || c == '▄' || c == '█' {
					if i < len(r)/2 {
						left = true
					} else {
						right = true
					}
				}
			}
			return left && right
		}
	}
	return false
}

func TestQRLANNeedsMDNSCaption(t *testing.T) {
	v := stripANSI(lanOverlay(fxName, fxIP, true).view(120, 40))
	if !strings.Contains(v, "by name (needs mDNS)") || strings.Contains(v, "by name (mDNS)") {
		t.Errorf("needsMDNS caption wrong:\n%s", v)
	}
	if !strings.Contains(v, "by IP") || !strings.Contains(v, "QR code · :8080 LAN") {
		t.Errorf("missing IP caption/title:\n%s", v)
	}
}

// decodeBlocks decodes the half-block code found in the given rune columns
// [x0,x1) of the rendered lines.
func decodeBlocks(t *testing.T, lines []string, x0, x1 int) string {
	t.Helper()
	var crop []string
	for _, l := range lines {
		r := []rune(l)
		if !strings.ContainsAny(l, "▀▄█") {
			continue
		}
		if x1 > len(r) {
			x1 = len(r)
		}
		crop = append(crop, string(r[x0:x1]))
	}
	grid := parseHalfBlocks(crop)
	const scale = 8
	// Blank (all-light) quiet-zone rows carry no block glyph, so re-add a
	// generous white border around what was cropped.
	const pad = 10
	n := len(grid) + 2*pad
	img := image.NewGray(image.Rect(0, 0, n*scale, n*scale))
	for y := 0; y < n*scale; y++ {
		for x := 0; x < n*scale; x++ {
			c := color.Gray{Y: 255}
			gy, gx := y/scale-pad, x/scale-pad
			if gy >= 0 && gy < len(grid) && gx >= 0 && gx < len(grid[gy]) && grid[gy][gx] {
				c = color.Gray{Y: 0}
			}
			img.SetGray(x, y, c)
		}
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		t.Fatal(err)
	}
	res, err := zqr.NewQRCodeReader().Decode(bmp, nil)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return res.GetText()
}

func TestQRLANSideBySideDecodes(t *testing.T) {
	o := lanOverlay(fxName, fxIP, false)
	sd, _ := o.needSide()
	lines := strings.Split(stripANSI(o.view(sd.cols, sd.rows)), "\n")
	// view() pads nothing at exact fit: columns are [0,colL) and [colL+gap, end).
	if got := decodeBlocks(t, lines, 0, sd.colL); got != fxName {
		t.Errorf("left decodes to %q, want %q", got, fxName)
	}
	if got := decodeBlocks(t, lines, sd.colL+qrGap, sd.cols); got != fxIP {
		t.Errorf("right decodes to %q, want %q", got, fxIP)
	}
}
