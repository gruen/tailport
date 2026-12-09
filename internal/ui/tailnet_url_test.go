package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/gruen/tailport/internal/config"
	"github.com/gruen/tailport/internal/portscan"
	"github.com/gruen/tailport/internal/tsserve"
)

// Kata 690y: in IP addressing, a tailnet row reachable directly on the tailnet
// IP shows http://<ipv4>:<port>; a SERVE row keeps the name (tailscale serve
// 404s an IP Host) plus a dim "needs DNS" hint; copy always equals display.
// Name mode is byte-for-byte the pre-690y output.
func TestTailnetURLAddressing(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const ip = "100.64.0.9"
	cases := []struct {
		name     string
		served   bool
		addr     config.Addressing
		ip       string
		wantURL  string
		wantHint bool
	}{
		{"direct/name/known", false, config.AddressingMagicDNS, ip, "http://host:8080", false},
		{"direct/unset/known", false, "", ip, "http://host:8080", false},
		{"direct/ip/known", false, config.AddressingIP, ip, "http://100.64.0.9:8080", false},
		{"direct/ip/unknown", false, config.AddressingIP, "", "http://host:8080", false},
		{"direct/name/unknown", false, config.AddressingMagicDNS, "", "http://host:8080", false},
		{"serve/name/known", true, config.AddressingMagicDNS, ip, "http://host:8080", false},
		{"serve/unset/known", true, "", ip, "http://host:8080", false},
		{"serve/ip/known", true, config.AddressingIP, ip, "http://host:8080", true},
		{"serve/ip/unknown", true, config.AddressingIP, "", "http://host:8080", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := New(config.Config{Ports: map[int]config.PortMeta{8080: {Favorite: true}}})
			m.host = "host"
			m.width = 120
			m.addressing = tc.addr
			m.tailnet = tsserve.Tailnet{SelfIPv4: tc.ip}
			m.allPorts = []portscan.Port{{Number: 8080, Process: "web", BindScope: portscan.ScopeWildcard}}
			if tc.served {
				m.active = map[int]bool{8080: true}
			}
			m.showAllPorts = true
			m.rebuildItems()

			// Cursor to the tailnet route (index 1, after localhost).
			res, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
			m = res.(model)
			body, _, _ := m.bodyLines()
			shown := stripANSI(strings.Join(body, "\n"))
			if !strings.Contains(shown, tc.wantURL) {
				t.Errorf("display = %q, want it to contain %q", shown, tc.wantURL)
			}
			if !tc.served && tc.addr == config.AddressingIP && tc.ip != "" && strings.Contains(shown, "http://host:") {
				t.Errorf("IP-mode direct row still shows the name: %q", shown)
			}
			if got := strings.Contains(shown, needsDNSHint); got != tc.wantHint {
				t.Errorf("hint shown = %v, want %v; display = %q", got, tc.wantHint, shown)
			}
			if tc.served && strings.Contains(shown, "http://"+ip) {
				t.Errorf("serve row must never show an IP URL: %q", shown)
			}
			_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
			copied := drainClipCopy(cmd)
			if len(copied) != 1 || copied[0] != tc.wantURL {
				t.Errorf("copied = %q, want exactly [%q] (copy must equal display)", copied, tc.wantURL)
			}
		})
	}
}

// The hint is the lowest-priority adornment: on a narrow terminal it falls back
// to the short form, then drops, but never wraps a line past the width or
// truncates the URL.
func TestNeedsDNSHintFitsNarrowWidths(t *testing.T) {
	r := route{kind: routeTailnet, served: true, url: "http://host:8080", needsDNS: true}
	mk := func(w int) []string {
		return blockLines(t, blockInput{port: 8080, name: "web", routes: []route{r}, selectedRoute: -1, copiedRoute: -1, width: w})
	}
	for _, w := range []int{30, 40, 44, 60, 80, 120} {
		lines := mk(w)
		for _, l := range lines {
			if cells := len([]rune(l)); cells > w {
				t.Errorf("width %d: line %q is %d cells", w, l, cells)
			}
		}
		if w >= 40 && !strings.Contains(lines[1], "http://host:8080") {
			t.Errorf("width %d: URL was truncated for the hint: %q", w, lines[1])
		}
	}
	if wide := mk(120)[1]; !strings.Contains(wide, needsDNSHint) {
		t.Errorf("wide terminal should show the full hint: %q", wide)
	}
	if short := mk(52)[1]; !strings.Contains(short, needsDNSHintShort) || strings.Contains(short, needsDNSHint) {
		t.Errorf("narrow terminal should show the short hint: %q", short)
	}
}
