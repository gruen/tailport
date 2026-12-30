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
	// LAN rows shown by name (kata fxss): ipURL is the same service by IP,
	// drawn as a second code; needsMDNS captions the name code as needing a
	// responder. Both are zero for every other row.
	ipURL     string
	needsMDNS bool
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
	case routeLAN:
		return "scan from a device on the same network"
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

// nameCaption labels the name code of a LAN overlay.
func (o qrOverlay) nameCaption() string {
	if o.needsMDNS {
		return "by name (needs mDNS)"
	}
	return "by name (mDNS)"
}

const (
	qrIPCaption = "by IP"
	qrGap       = 4 // blank columns between side-by-side codes
)

// need returns the smallest terminal (cols x rows) that shows the full code
// plus its text for a terminal currently w columns wide. For a two-code LAN
// overlay this is the single-NAME-code fallback layout (both labeled URLs
// under it); needSide gives the side-by-side size.
func (o qrOverlay) need(w int) (int, int, [][]bool, error) {
	grid, err := qrMatrix(o.url)
	if err != nil {
		return 0, 0, nil, err
	}
	qrW := len(grid)
	tail := o.tailLines(maxInt(w, qrW))
	// Chrome: title, blank, [qr], blank, text lines, [hint], footer.
	chrome := 2 + 1 + len(tail) + 1
	if qrHint(o.kind) != "" {
		chrome++
	}
	return qrW, (len(grid)+1)/2 + chrome, grid, nil
}

// tailLines is the text under the (single) code, wrapped to w: the URL, or for
// a two-code row both labeled URLs.
func (o qrOverlay) tailLines(w int) []string {
	var out []string
	for _, l := range wrapHard(o.url, w) {
		out = append(out, helpTextStyle.Render(l))
	}
	if o.ipURL == "" {
		return out
	}
	out = append(out, helpStyle.Render(o.nameCaption()))
	for _, l := range wrapHard(o.ipURL, w) {
		out = append(out, helpTextStyle.Render(l))
	}
	return append(out, helpStyle.Render(qrIPCaption))
}

// side is the geometry of the side-by-side layout.
type qrSide struct {
	left, right [][]bool
	colL, colR  int // column widths: widest of code, URL and caption
	cols, rows  int // terminal size needed
}

// needSide sizes the side-by-side layout; ok is false for a one-code overlay.
func (o qrOverlay) needSide() (qrSide, bool) {
	if o.ipURL == "" {
		return qrSide{}, false
	}
	l, err1 := qrMatrix(o.url)
	r, err2 := qrMatrix(o.ipURL)
	if err1 != nil || err2 != nil {
		return qrSide{}, false
	}
	sd := qrSide{left: l, right: r}
	sd.colL = maxInt(len(l), maxInt(len([]rune(o.url)), len(o.nameCaption())))
	sd.colR = maxInt(len(r), maxInt(len([]rune(o.ipURL)), len(qrIPCaption)))
	sd.cols = sd.colL + qrGap + sd.colR
	// title, blank, [codes], blank, url, caption, hint, footer.
	sd.rows = 2 + (maxInt(len(l), len(r))+1)/2 + 1 + 2 + 1 + 1
	return sd, true
}

// sideView draws the two codes side by side, each with its URL and caption
// underneath, centered in its column.
func (o qrOverlay) sideView(sd qrSide) []string {
	cell := func(s string, w int) string {
		pad := w - lipgloss.Width(s)
		if pad < 0 {
			pad = 0
		}
		return strings.Repeat(" ", pad/2) + s + strings.Repeat(" ", pad-pad/2)
	}
	ll, rl := qrHalfBlocks(sd.left), qrHalfBlocks(sd.right)
	n := maxInt(len(ll), len(rl))
	gap := strings.Repeat(" ", qrGap)
	var out []string
	row := func(a, b string) {
		out = append(out, cell(a, sd.colL)+gap+cell(b, sd.colR))
	}
	for i := 0; i < n; i++ {
		var a, b string
		if i < len(ll) {
			a = ll[i]
		}
		if i < len(rl) {
			b = rl[i]
		}
		row(a, b)
	}
	row("", "")
	row(helpTextStyle.Render(o.url), helpTextStyle.Render(o.ipURL))
	row(helpStyle.Render(o.nameCaption()), helpStyle.Render(qrIPCaption))
	return out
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
	if sd, ok := o.needSide(); ok && w >= sd.cols && h >= sd.rows {
		for _, l := range o.sideView(sd) {
			out = append(out, center(l))
		}
		if hint != "" {
			out = append(out, center(helpStyle.Render(hint)))
		}
		out = append(out, center(footer))
		return strings.Join(out, "\n")
	}
	if w < needW || h < needH {
		// Never draw a clipped code.
		for _, l := range wrapHard(o.url, maxInt(w, 1)) {
			out = append(out, helpTextStyle.Render(l))
		}
		if o.ipURL != "" {
			out = append(out, helpStyle.Render(o.nameCaption()))
			for _, l := range wrapHard(o.ipURL, maxInt(w, 1)) {
				out = append(out, helpTextStyle.Render(l))
			}
			out = append(out, helpStyle.Render(qrIPCaption))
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
	for _, l := range o.tailLines(maxInt(w, needW)) {
		out = append(out, center(l))
	}
	if hint != "" {
		out = append(out, center(helpStyle.Render(hint)))
	}
	out = append(out, center(footer))
	return strings.Join(out, "\n")
}
