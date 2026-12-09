package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/gruen/tailport/internal/cftunnel"
	"github.com/gruen/tailport/internal/config"
	"github.com/gruen/tailport/internal/portscan"
)

func qrKey(m model, r rune) (model, tea.Cmd) {
	res, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	return res.(model), cmd
}

// qrFullModel has every route kind on one port: localhost, tailnet (served),
// ts.net (funnel), caddy (publish) and cloudflare (tunnel).
func qrFullModel(t *testing.T) model {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := New(config.Config{Ports: map[int]config.PortMeta{8080: {Favorite: true}}})
	m.host = "host.tail.ts.net"
	m.width, m.height = 120, 40
	m.allPorts = []portscan.Port{{Number: 8080, Process: "srv", BindScope: portscan.ScopeWildcard}}
	m.active = map[int]bool{8080: true}
	m.funnel = map[int]int{8080: 443}
	m.published = map[int]publishInfo{8080: {hostname: "app.example.com"}}
	m.tunnels = map[int]tunnelInfo{8080: {mode: cftunnel.ModeQuick, pid: 1, hostname: "q.trycloudflare.com", ready: true}}
	m.showAllPorts = true
	m.rebuildItems()
	return m
}

func TestQRURLEqualsCopyForEveryRouteKind(t *testing.T) {
	m := qrFullModel(t)
	pi, ok := m.list.SelectedItem().(portItem)
	if !ok {
		t.Fatal("no selected item")
	}
	routes := pi.routes()
	seen := map[routeKind]bool{}
	for i, r := range routes {
		seen[r.kind] = true
		m.routeIdx = i
		if r.url == "" {
			t.Fatalf("route %d (%s) has no URL; fixture is wrong", i, r.label())
		}
		cm, _ := qrKey(m, 'c')
		if cm.copiedRouteURL != r.url {
			t.Fatalf("route %s: copy yielded %q, want %q", r.label(), cm.copiedRouteURL, r.url)
		}
		qm, _ := qrKey(m, 'Q')
		if qm.qr == nil {
			t.Fatalf("route %s: Q did not open the overlay", r.label())
		}
		if qm.qr.url != cm.copiedRouteURL {
			t.Errorf("route %s: QR url %q != copy url %q", r.label(), qm.qr.url, cm.copiedRouteURL)
		}
		view := stripANSI(qm.View())
		if !strings.Contains(view, r.url) || !strings.Contains(view, r.label()) {
			t.Errorf("route %s: overlay missing URL/label:\n%s", r.label(), view)
		}
		hint := qrHint(r.kind)
		switch r.kind {
		case routeLocalhost, routeTailnet:
			if hint == "" || !strings.Contains(view, hint) {
				t.Errorf("route %s: want hint %q in view", r.label(), hint)
			}
		default:
			if hint != "" {
				t.Errorf("route %s: public route must have no hint, got %q", r.label(), hint)
			}
		}
	}
	for _, k := range []routeKind{routeLocalhost, routeTailnet, routeFunnel, routePublish, routeTunnel} {
		if !seen[k] {
			t.Errorf("fixture lacks route kind %v", k)
		}
	}
}

// parseHalfBlocks reads rendered half-block text (ANSI already stripped) back
// into a module matrix.
func parseHalfBlocks(lines []string) [][]bool {
	var grid [][]bool
	for _, l := range lines {
		rs := []rune(l)
		top := make([]bool, len(rs))
		bot := make([]bool, len(rs))
		for i, r := range rs {
			switch r {
			case '█':
				top[i], bot[i] = true, true
			case '▀':
				top[i] = true
			case '▄':
				bot[i] = true
			}
		}
		grid = append(grid, top, bot)
	}
	return grid
}

func TestQRRenderRoundTrip(t *testing.T) {
	for _, url := range []string{"http://localhost:8080", "https://app.example.com", "https://host.tail.ts.net:8443/some/path?x=1&y=2"} {
		grid, err := qrMatrix(url)
		if err != nil {
			t.Fatal(err)
		}
		var plain []string
		for _, l := range qrHalfBlocks(grid) {
			plain = append(plain, stripANSI(l))
		}
		if want := (len(grid) + 1) / 2; len(plain) != want {
			t.Fatalf("%s: %d text rows, want %d", url, len(plain), want)
		}
		got := parseHalfBlocks(plain)
		for y := range grid {
			if len(got[y]) != len(grid[y]) {
				t.Fatalf("%s row %d width %d, want %d", url, y, len(got[y]), len(grid[y]))
			}
			for x := range grid[y] {
				if got[y][x] != grid[y][x] {
					t.Fatalf("%s: module (%d,%d) = %v, want %v", url, x, y, got[y][x], grid[y][x])
				}
			}
		}
		// Quiet zone is all light on every side.
		for y := range grid {
			for x := range grid[y] {
				edge := x < qrQuiet || y < qrQuiet || x >= len(grid)-qrQuiet || y >= len(grid)-qrQuiet
				if edge && grid[y][x] {
					t.Fatalf("%s: dark module inside quiet zone at (%d,%d)", url, x, y)
				}
			}
		}
		// Also confirm the bitmap really encodes the finder pattern corner.
		if !grid[qrQuiet][qrQuiet] {
			t.Errorf("%s: finder pattern corner not dark", url)
		}
	}
}

func TestQRTooSmallTerminal(t *testing.T) {
	m := qrFullModel(t)
	m, _ = qrKey(m, 'Q')
	url := m.qr.url
	w, h, _, err := m.qr.need(m.width)
	if err != nil {
		t.Fatal(err)
	}
	// Big enough: full code, no message.
	if v := stripANSI(m.qr.view(w+10, h)); strings.Contains(v, "enlarge") || !strings.ContainsAny(v, "▀▄█") {
		t.Errorf("full-size view should draw the code:\n%s", v)
	}
	for _, sz := range [][2]int{{w - 1, h}, {w + 20, h - 1}, {20, 10}} {
		v := stripANSI(m.qr.view(sz[0], sz[1]))
		if strings.ContainsAny(v, "▀▄█") {
			t.Errorf("%dx%d: clipped code drawn:\n%s", sz[0], sz[1], v)
		}
		if !strings.Contains(v, "enlarge the terminal to at least") {
			t.Errorf("%dx%d: missing enlarge message:\n%s", sz[0], sz[1], v)
		}
		// URL still present (possibly wrapped).
		if !strings.Contains(strings.ReplaceAll(v, "\n", ""), url) {
			t.Errorf("%dx%d: URL missing:\n%s", sz[0], sz[1], v)
		}
	}
	// Message names concrete W×H.
	v := stripANSI(m.qr.view(10, 5))
	if !strings.Contains(v, "×") {
		t.Errorf("message lacks W×H: %s", v)
	}
}

func TestQREmptyURLToasts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := New(config.Config{Ports: map[int]config.PortMeta{6379: {Favorite: true}}})
	m.host = "host"
	m.width, m.height = 80, 30
	m.active = map[int]bool{}
	m.showAllPorts = true
	m.rebuildItems()
	m, _ = qrKey(m, 'Q')
	if m.qr != nil {
		t.Error("overlay opened for an empty-URL route")
	}
	if m.flashLevel != flashWarn || !strings.Contains(m.flash, "nothing to show yet") {
		t.Errorf("flash = %q level=%v, want warn 'nothing to show yet'", m.flash, m.flashLevel)
	}
}

func TestQRQuitKeyClosesOverlayWithoutQuitting(t *testing.T) {
	for _, closer := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune{'q'}},
		{Type: tea.KeyRunes, Runes: []rune{'Q'}},
		{Type: tea.KeyEsc},
	} {
		m := qrFullModel(t)
		m, _ = qrKey(m, 'Q')
		if m.qr == nil {
			t.Fatal("overlay not open")
		}
		// A stray key is swallowed and leaves it open.
		m, _ = qrKey(m, 'j')
		if m.qr == nil {
			t.Fatal("unrelated key closed the overlay")
		}
		res, cmd := m.Update(closer)
		m = res.(model)
		if m.qr != nil {
			t.Errorf("%v did not close the overlay", closer)
		}
		if cmd != nil {
			if _, quit := cmd().(tea.QuitMsg); quit {
				t.Errorf("%v quit the app from inside the overlay", closer)
			}
		}
	}
}

func TestQRKeyDocumented(t *testing.T) {
	found := false
	for _, g := range KeyLegendGroups(false) {
		for _, r := range g.Rows {
			if r.Key == "Q" {
				found = true
				if !strings.Contains(r.Desc, "QR") {
					t.Errorf("Q legend desc = %q", r.Desc)
				}
			}
		}
	}
	if !found {
		t.Error("Q missing from the help/quickstart legend")
	}
}

// Mono marker mode must not change the code: half-blocks are not markers, and
// no emoji glyph may appear in the overlay.
func TestQRUnderMonoMarkers(t *testing.T) {
	m := qrFullModel(t)
	m.markerEmoji = false
	m, _ = qrKey(m, 'Q')
	v := stripANSI(m.View())
	if !strings.ContainsAny(v, "▀▄█") {
		t.Errorf("no half-blocks under mono markers:\n%s", v)
	}
	for _, g := range []string{authGlyphEmoji, "🌒", "🌑", "☁️"} {
		if strings.Contains(v, g) {
			t.Errorf("overlay contains marker glyph %q", g)
		}
	}
}
