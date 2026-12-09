package ui

// QR overlay (kata gt9p): `Q` shows a scannable QR code of exactly the URL
// `c`/`y` would copy for the focused route. Both keys resolve the route
// through focusedRoute, so they can never disagree.

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"rsc.io/qr"
)

// qrQuiet is the quiet zone, in modules, on every side (QR spec minimum: 4).
const qrQuiet = 4

// qrOverlay is the snapshot taken when Q is pressed: the URL is frozen at open
// so a background refresh can't change what the on-screen code encodes.
type qrOverlay struct {
	port  int
	label string
	kind  routeKind
	url   string
}

// qrStyle forces dark modules on a light background regardless of the
// terminal theme; many scanners fail on inverted (light-on-dark) codes.
var qrStyle = lipgloss.NewStyle().
	Foreground(lipgloss.Color("#000000")).
	Background(lipgloss.Color("#ffffff"))

// focusedRoute resolves the route under the cursor: the selected service's
// route at m.routeIdx (clamped). Shared by copy (c/y) and the QR overlay.
func (m model) focusedRoute() (portItem, route, bool) {
	sel, ok := m.list.SelectedItem().(portItem)
	if !ok {
		return portItem{}, route{}, false
	}
	routes := sel.routes()
	if len(routes) == 0 {
		return sel, route{}, false
	}
	return sel, routes[clampInt(m.routeIdx, 0, len(routes)-1)], true
}

// qrMatrix encodes url at error-correction level M and returns the module
// matrix including the quiet zone (true = dark).
func qrMatrix(url string) ([][]bool, error) {
	c, err := qr.Encode(url, qr.M)
	if err != nil {
		return nil, err
	}
	n := c.Size + 2*qrQuiet
	grid := make([][]bool, n)
	for y := range grid {
		grid[y] = make([]bool, n)
		for x := range grid[y] {
			grid[y][x] = c.Black(x-qrQuiet, y-qrQuiet)
		}
	}
	return grid, nil
}

// qrHalfBlocks renders the matrix two modules per text row using ▀ ▄ █ and
// space, one column per module. Each line is styled dark-on-light (the quiet
// zone is part of the grid, so it is drawn light too). An odd trailing row
// pairs with an implicit light row.
func qrHalfBlocks(grid [][]bool) []string {
	var lines []string
	for y := 0; y < len(grid); y += 2 {
		var b strings.Builder
		for x := range grid[y] {
			top := grid[y][x]
			bot := y+1 < len(grid) && grid[y+1][x]
			switch {
			case top && bot:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bot:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		lines = append(lines, qrStyle.Render(b.String()))
	}
	return lines
}

// qrHint is the one-line caveat for routes a phone may not reach; "" for
// public routes.
func qrHint(k routeKind) string {
	switch k {
	case routeLocalhost, routeOffline:
		return "only reachable on this machine"
	case routeTailnet, routePaused:
		return "scan from a device on your tailnet"
	}
	return ""
}

// wrapHard splits s into chunks of at most w cells (URLs have no spaces).
func wrapHard(s string, w int) []string {
	if w < 1 {
		w = 1
	}
	r := []rune(s)
	var out []string
	for len(r) > w {
		out = append(out, string(r[:w]))
		r = r[w:]
	}
	return append(out, string(r))
}

// qrNeed returns the smallest terminal (cols x rows) that shows the full code
// plus its text for a terminal currently w columns wide.
func (o qrOverlay) need(w int) (int, int, [][]bool, error) {
	grid, err := qrMatrix(o.url)
	if err != nil {
		return 0, 0, nil, err
	}
	qrW := len(grid)
	urlLines := wrapHard(o.url, maxInt(w, qrW))
	// Chrome: title, blank, [qr], blank, url lines, [hint], footer.
	chrome := 2 + 1 + len(urlLines) + 1
	if qrHint(o.kind) != "" {
		chrome++
	}
	return qrW, (len(grid)+1)/2 + chrome, grid, nil
}

// view draws the overlay for a terminal of w x h cells.
func (o qrOverlay) view(w, h int) string {
	title := helpTitleStyle.Render(fmt.Sprintf("QR code · :%d %s", o.port, o.label))
	footer := helpStyle.Render("esc Q q close")
	hint := qrHint(o.kind)

	needW, needH, grid, err := o.need(w)
	if err != nil {
		return title + "\n\n" + helpTextStyle.Render(o.url) + "\n\n" +
			errStyle.Render("can't encode this URL: "+err.Error()) + "\n" + footer
	}
	center := func(s string) string {
		if pad := (w - lipgloss.Width(s)) / 2; pad > 0 {
			return strings.Repeat(" ", pad) + s
		}
		return s
	}
	out := []string{center(title), ""}
	if w < needW || h < needH {
		// Never draw a clipped code.
		for _, l := range wrapHard(o.url, maxInt(w, 1)) {
			out = append(out, helpTextStyle.Render(l))
		}
		out = append(out, "", helpTextStyle.Render(fmt.Sprintf("enlarge the terminal to at least %d×%d to show the QR code", needW, needH)))
		if hint != "" {
			out = append(out, helpStyle.Render(hint))
		}
		out = append(out, footer)
		return strings.Join(out, "\n")
	}
	for _, l := range qrHalfBlocks(grid) {
		out = append(out, center(l))
	}
	out = append(out, "")
	for _, l := range wrapHard(o.url, maxInt(w, needW)) {
		out = append(out, center(helpTextStyle.Render(l)))
	}
	if hint != "" {
		out = append(out, center(helpStyle.Render(hint)))
	}
	out = append(out, center(footer))
	return strings.Join(out, "\n")
}
