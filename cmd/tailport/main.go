// Command tailport is a TUI for toggling tailscale serve (tailnet-only,
// plain HTTP) on and off per locally listening port.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/gruen/tailport/internal/cftunnel"
	"github.com/gruen/tailport/internal/config"
	"github.com/gruen/tailport/internal/selfupdate"
	"github.com/gruen/tailport/internal/statusreport"
	"github.com/gruen/tailport/internal/ui"
)

// devVersion is the version string of a build with no identifiable release
// version: an honest "I don't know", not a value anything should parse.
const devVersion = "dev"

// version is the build version, injected at release time via the linker:
// -ldflags "-X main.version=<pkgver>" (see .github/workflows/build.yml and the
// AUR PKGBUILDs). It stays "dev" for plain `go build`/`go run`. Read it via
// buildVersion(), not directly -- an unstamped `go install` can still recover
// the real version from the module info Go embeds.
var version = devVersion

// pseudoVersionRe matches the timestamp-and-commit tail Go synthesizes for a
// module version with no release tag behind it -- the "20260713001843-f1c0508a5634"
// in v0.1.4-0.20260713001843-f1c0508a5634. It's the marker that distinguishes a
// PSEUDO-version (an untagged commit, or a build from a working tree) from a
// real published tag, and it's why buildVersion can't just trust Main.Version.
var pseudoVersionRe = regexp.MustCompile(`\d{14}-[0-9a-f]{12}`)

// buildVersion reports the version this binary should claim to be.
func buildVersion() string {
	bi, ok := debug.ReadBuildInfo()
	return resolveVersion(version, bi, ok)
}

// resolveVersion picks the version from the linker stamp, falling back to the
// module version Go embeds in every binary. The fallback is what makes
// `go install github.com/gruen/tailport/cmd/tailport@latest` -- a documented
// install path (README) -- report a real version: `go install` applies no
// -ldflags, so main.version stays "dev" even though the binary demonstrably
// knows it was built from module v0.1.4.
//
// Main.Version is NOT trusted blindly, because Go also synthesizes it for
// builds with no tag behind them, and those must stay "dev":
//   - "(devel)"/"" -- older toolchains, and `go test`.
//   - a pseudo-version (v0.1.4-0.20260713001843-f1c0508a5634) -- `go install`
//     of a bare commit, or a `go build` in a clone: the tag is the NEAREST one,
//     not the built code, so reporting it would be a lie.
//   - "+dirty"/"+incompatible" build metadata -- a modified working tree.
//
// Claiming a release version for any of those would be worse than "dev": it
// would make an arbitrary working tree indistinguishable from the shipped
// artifact, and selfupdate (which treats an unparseable version as "older than
// every release", see Check.CurrentIsDev) would silently stop offering the
// upgrade that repairs it.
//
// Returns a BARE semver ("0.1.4") to match what -ldflags stamps, so both paths
// feed versionLine and the TUI header identically. Pure (build info is passed
// in, not read) so every branch is table-testable.
func resolveVersion(stamped string, bi *debug.BuildInfo, ok bool) string {
	if stamped != devVersion {
		return stamped // an explicit stamp is authoritative; never second-guess it
	}
	if !ok || bi == nil {
		return devVersion
	}
	v := strings.TrimPrefix(bi.Main.Version, "v")
	switch {
	case v == "" || v == "(devel)":
		return devVersion
	case strings.Contains(v, "+"): // +dirty, +incompatible
		return devVersion
	case pseudoVersionRe.MatchString(v):
		return devVersion
	}
	// Reuse the project's one semver parser rather than a second opinion on
	// what a version is: if selfupdate can't compare it, don't report it.
	if _, err := selfupdate.ParseVersion(v); err != nil {
		return devVersion
	}
	return v
}

// versionLine is the string printed by --version. Kept tiny and pure so it can
// be asserted in a test without standing up the whole TUI.
func versionLine() string {
	return "tailport " + buildVersion()
}

// cliFlags holds tailport's global flags: the set shared by the default
// (TUI) path and, eventually, every subcommand, so --config/--no-color/etc.
// behave identically everywhere they're accepted.
type cliFlags struct {
	showVersion bool
	configPath  string // -c/--config override; "" means "resolve normally" (y4gt)
	noColor     bool   // --no-color (63c6); NO_COLOR env is handled separately, see applyNoColor
	markers     string // --markers value, unvalidated; "" means "not passed" (zn2x)
	theme       string // --theme value, unvalidated; "" means "not passed" (n7gc)
}

// newFlagSet builds tailport's shared flag.FlagSet: the same flags, in the
// same shape, for the default TUI path and every future subcommand. It uses
// ContinueOnError and discards the flag package's own error/usage output so
// parseFlags has full control over where usage text goes and what exit code
// follows (5dgj) -- stdlib's ExitOnError default conflates "-h" and "bad
// flag" onto the same stream/exit-code pair, which isn't what we want here.
func newFlagSet(name string) (*flag.FlagSet, *cliFlags) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {} // parseFlags prints usage itself; see below.

	cf := &cliFlags{}
	fs.BoolVar(&cf.showVersion, "version", false, "print version and exit")
	fs.BoolVar(&cf.showVersion, "v", false, "print version and exit (shorthand)")
	fs.StringVar(&cf.configPath, "config", "", "config file path (default: $XDG_CONFIG_HOME/tailport/config.yaml, else ~/.config/tailport/config.yaml)")
	fs.StringVar(&cf.configPath, "c", "", "shorthand for --config")
	fs.BoolVar(&cf.noColor, "no-color", false, "disable ANSI color output (also honors NO_COLOR)")
	fs.StringVar(&cf.markers, "markers", "", "exposure-glyph style override: auto, emoji, or ascii")
	fs.StringVar(&cf.theme, "theme", "", "color-scheme override: auto, light, or dark")
	return fs, cf
}

// parseFlags parses args with tailport's shared flag set and applies 5dgj's
// usage/exit-code contract: -h/--help prints the custom usage to stdout and
// the caller should exit 0; any other parse error (bad/unknown flag, a flag
// missing its value, ...) prints the error plus usage to stderr and the
// caller should exit 2. handled reports whether one of those two terminal
// cases fired, in which case code is the exit code to use and cf should be
// ignored.
func parseFlags(args []string, stdout, stderr io.Writer) (cf *cliFlags, code int, handled bool) {
	fs, cf := newFlagSet("tailport")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stdout, cf.configPath)
			return cf, 0, true
		}
		fmt.Fprintln(stderr, "tailport:", err)
		printUsage(stderr, cf.configPath)
		return cf, 2, true
	}
	return cf, 0, false
}

// printUsage writes tailport's help text: a one-line description, the usage
// synopsis, the flag list, the subcommands (quickstart/status/clean/update -- most
// still extension points, see runSubcommand), and the resolved config path
// (reusing config.Path's own resolution, honoring configOverride if one is
// already known). It deliberately excludes the in-TUI keybinding legend --
// that belongs to `tailport quickstart` (kata x4cg), not --help.
func printUsage(w io.Writer, configOverride string) {
	fmt.Fprintln(w, "tailport -- share local ports on your tailnet (`tailscale serve`, the")
	fmt.Fprintln(w, "default) or, as a deliberate per-port opt-in, publicly via Tailscale")
	fmt.Fprintln(w, "Funnel, your own Caddy edge, or a Cloudflare Tunnel.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  tailport [flags]              launch the interactive TUI")
	fmt.Fprintln(w, "  tailport <command> [flags]    run a subcommand")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Flags:")
	fmt.Fprintln(w, "  -v, --version         print version and exit")
	fmt.Fprintln(w, "  -c, --config <path>   config file path (default: $XDG_CONFIG_HOME/tailport/config.yaml, else ~/.config/tailport/config.yaml)")
	fmt.Fprintln(w, "      --no-color        disable ANSI color output (also honors NO_COLOR)")
	fmt.Fprintln(w, "      --markers <mode>  exposure-marker glyph style: auto, emoji, or ascii (default: ascii)")
	fmt.Fprintln(w, "      --theme <mode>    color scheme: auto, light, or dark (default: auto)")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  quickstart   non-interactive onboarding and keybinding legend")
	fmt.Fprintln(w, "  status       headless, read-only report of current port exposure")
	fmt.Fprintln(w, "  clean        turn off dangling serve forwards (--dry-run to preview)")
	fmt.Fprintln(w, "  update       self-update tailport to the latest release")
	fmt.Fprintln(w)
	path, err := config.Path(configOverride)
	if err != nil {
		fmt.Fprintf(w, "Config path: <unresolved: %v>\n", err)
		return
	}
	fmt.Fprintln(w, "Config path:", path)
}

// validMarkersModes are the only values --markers (zn2x) accepts, matching
// what internal/ui.resolveMarkerEmoji understands for cfg.Markers: "auto"
// explicitly opts into terminal auto-detection, empty ("" -- not passed)
// defaults to mono (qwcw), and "emoji"/"ascii" force a set either way.
var validMarkersModes = map[string]bool{"": true, "auto": true, "emoji": true, "ascii": true}

// validateMarkers rejects any --markers value other than "" (not passed),
// "auto", "emoji", or "ascii" (case-insensitive, trimmed), returning a clean
// error for the caller to report on one stderr line -- never a panic/stack
// trace.
func validateMarkers(v string) error {
	if validMarkersModes[strings.ToLower(strings.TrimSpace(v))] {
		return nil
	}
	return fmt.Errorf("invalid --markers %q: want one of auto, emoji, ascii", v)
}

// validThemeModes are the only values --theme/theme (kata n7gc) accept,
// matching what internal/ui.resolveTheme understands: "auto" (or empty)
// defers to lipgloss/termenv's own background detection, "light"/"dark"
// force it. Mirrors validMarkersModes exactly.
var validThemeModes = map[string]bool{"": true, "auto": true, "light": true, "dark": true}

// validateTheme rejects any --theme value other than "" (not passed),
// "auto", "light", or "dark" (case-insensitive, trimmed), returning a clean
// error for the caller to report on one stderr line -- never a panic/stack
// trace. Mirrors validateMarkers exactly.
func validateTheme(v string) error {
	if validThemeModes[strings.ToLower(strings.TrimSpace(v))] {
		return nil
	}
	return fmt.Errorf("invalid --theme %q: want one of auto, light, dark", v)
}

// resolveThemeMode applies n7gc's theme precedence: an explicit --theme flag
// value wins outright; otherwise the persisted cfg.Theme; otherwise "" (which
// internal/ui.ApplyTheme/resolveTheme treats as "auto" -- leave lipgloss's
// own detection alone). Mirrors the inline markersMode precedence used for
// --markers (see runQuickstart, and ui.New's doc comment) but factored into
// a named, directly-testable function: unlike markers, the resolved theme
// isn't threaded through ui.New's return value -- it's applied via a
// package-level side effect (ui.ApplyTheme, called once at startup below),
// so the precedence itself needs a seam a test can call without also
// launching the TUI.
func resolveThemeMode(flagVal, cfgVal string) string {
	if flagVal != "" {
		return flagVal
	}
	return cfgVal
}

// applyNoColor forces lipgloss/termenv to the Ascii (no-color) profile when
// flagSet is true or NO_COLOR (https://no-color.org) is set to a non-empty
// value (63c6). It mutates lipgloss's shared default renderer, which every
// package-level style in internal/ui (and any future non-interactive output
// built the same way) renders through, so this single call covers both the
// TUI and any headless subcommand output. Safe to call more than once.
func applyNoColor(flagSet bool) {
	if flagSet || os.Getenv("NO_COLOR") != "" {
		lipgloss.SetColorProfile(termenv.Ascii)
	}
}

// runSubcommand handles a recognized os.Args[1] that doesn't look like a
// flag (see run). quickstart (kata x4cg), status (kata m7jc), and update
// (kata prh1) all have real handlers -- see runQuickstart/runStatus/runUpdate.
// Anything else is an unknown subcommand: a clear error plus usage, exit 2.
func runSubcommand(args []string, stdout, stderr io.Writer) int {
	switch args[0] {
	case "quickstart":
		return runQuickstart(args[1:], stdout, stderr)
	case "status":
		return runStatus(args[1:], stdout, stderr)
	case "clean":
		// Grace-free sibling of the TUI's stale-forward auto-clear (kata 9p43).
		return runClean(args[1:], stdout, stderr)
	case "update":
		// Built-in self-updater (kata prh1). runUpdate lives in update.go and
		// parses its own flags (--check/-y/--yes/-f/--force); args[1:] is
		// everything after the subcommand name.
		return runUpdate(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "tailport: unknown subcommand %q\n", args[0])
		printUsage(stderr, "")
		return 2
	}
}

// runQuickstart implements `tailport quickstart` (kata x4cg): non-interactive
// onboarding printed straight to stdout, then exit -- no TUI is launched. It
// parses the same shared flags every subcommand gets (parseFlags: -c/--config,
// --no-color, --markers, -v/--version), so e.g. `tailport quickstart -c
// other.yaml` or `tailport quickstart --markers ascii` behave exactly like
// the equivalent flags do everywhere else.
func runQuickstart(args []string, stdout, stderr io.Writer) int {
	cf, code, handled := parseFlags(args, stdout, stderr)
	if handled {
		return code
	}
	applyNoColor(cf.noColor)

	if cf.showVersion {
		fmt.Fprintln(stdout, versionLine())
		return 0
	}
	if err := validateMarkers(cf.markers); err != nil {
		fmt.Fprintln(stderr, "tailport:", err)
		return 2
	}
	if err := validateTheme(cf.theme); err != nil {
		fmt.Fprintln(stderr, "tailport:", err)
		return 2
	}

	// config.Load only reads -- unlike the default TUI path, quickstart never
	// calls config.WriteDefault, so merely running `tailport quickstart` has
	// no side effect on a machine that's never run tailport before. Load
	// still resolves and returns the exact path (honoring -c/--config and
	// XDG_CONFIG_HOME) and, if a config already exists, its persisted
	// Markers preference -- both needed so this output matches what the TUI
	// would actually show.
	cfg, err := config.Load(cf.configPath)
	if err != nil {
		fmt.Fprintln(stderr, "tailport: resolving config:", err)
		return 1
	}

	// Exposure-marker glyph precedence mirrors ui.New: this run's --markers
	// flag wins, else the persisted cfg.Markers, else mono by default (qwcw --
	// ui.ResolveMarkerEmoji only detects/emojifies on an explicit "auto" or
	// "emoji"). This governs the legend's exposure glyphs only; the egg/
	// fireworks (not shown by quickstart) always auto-detect independently.
	markersMode := cf.markers
	if markersMode == "" {
		markersMode = cfg.Markers
	}

	// Theme precedence mirrors markers above (n7gc): flag > cfg.Theme > auto.
	// Applied here too (not just the default TUI path in run()) since
	// quickstart's legend is rendered through the exact same colored styles
	// (ui.RenderKeyLegendGroups -> helpKeyStyle/helpTextStyle/etc.) the "?"
	// overlay uses, so a light-terminal user piping quickstart's output
	// should see the same legible colors --theme light gives the TUI.
	ui.ApplyTheme(resolveThemeMode(cf.theme, cfg.Theme))

	fmt.Fprint(stdout, quickstartText(cfg.ResolvedPath(), ui.ResolveMarkerEmoji(markersMode)))
	return 0
}

// quickstartText builds `tailport quickstart`'s entire stdout output: a short
// paragraph on what tailport does, a prerequisites note (tailscale's own
// operator requirement -- kata tapv), its safety model (serve is
// tailnet-only and the only automatic path; funnel is public and opt-in
// ONLY through three independent per-port paths (`p` funnel, `d` Caddy edge,
// `o`/`O` Cloudflare Tunnel), each behind its own strong confirm; :22 is
// hard-blocked from all three -- see AGENTS.md's "Design constraints" section, which this
// wording tracks closely), the resolved config path, and the full
// keybinding legend.
//
// SINGLE SOURCE OF TRUTH: the grouped legend comes from ui.KeyLegendGroups,
// rendered by ui.RenderKeyLegendGroups -- the exact same function calls
// internal/ui.helpView uses for the in-TUI "?" overlay, and the same
// keyMap.groups() grouping the bottom-bar grid uses. Nothing here hand-copies a
// key, a section, or a description, so quickstart's legend cannot drift from
// what "?" shows; a future edit has only one place to change. The
// prerequisites note is likewise shared verbatim with the "?" overlay via
// ui.OperatorSetupText, so the two can't drift either.
//
// Kept as a pure string builder (like versionLine) rather than writing
// straight to an io.Writer, so it's testable without stdout/exit-code
// plumbing. The operator fix command is a fixed $(whoami) form (see
// ui.OperatorSetupText), so the output no longer depends on whichever OS user
// runs it -- deterministic without a pinned username.
func quickstartText(configPath string, emoji bool) string {
	var b strings.Builder

	fmt.Fprintln(&b, "tailport exposes your machine's locally listening TCP ports across your")
	fmt.Fprintln(&b, "tailnet -- or, as a deliberate per-port opt-in, to the public internet. It")
	fmt.Fprintln(&b, "discovers what's listening with `ss` (Linux) / `lsof` (macOS) and toggles")
	fmt.Fprintln(&b, "`tailscale serve` on and off per port -- from an interactive list (run")
	fmt.Fprintln(&b, "`tailport` with no arguments) or headlessly via its subcommands.")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "Prerequisites:")
	for _, line := range strings.Split(ui.OperatorSetupText(), "\n") {
		fmt.Fprintln(&b, "  "+line)
	}
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "Safety model:")
	fmt.Fprintln(&b, "  Tailnet-first. `tailscale serve` (tailnet-only exposure) is the default")
	fmt.Fprintln(&b, "  path for every port you expose: plain HTTP, reachable only by your other")
	fmt.Fprintln(&b, "  tailnet devices at http://<host>:<port>, always a 1:1 port mapping (same")
	fmt.Fprintln(&b, "  port in and out).")
	fmt.Fprintln(&b, "  With MagicDNS off (or tailnet.addressing: ip), apps bound straight to the")
	fmt.Fprintln(&b, "  tailnet IP show http://<tailnet-ip>:<port>; served ports keep the name,")
	fmt.Fprintln(&b, "  which then needs DNS (MagicDNS or a hosts entry): serve rejects an IP.")
	fmt.Fprintln(&b, "  Public internet exposure IS supported, but only through three independent")
	fmt.Fprintln(&b, "  paths, each a deliberate, per-port opt-in behind its own strong y/n")
	fmt.Fprintln(&b, "  confirm, and they can run side by side on one port: `tailscale funnel` (`p`),")
	fmt.Fprintln(&b, "  your own Caddy edge (`d`), and a Cloudflare Tunnel (`o` quick, `O` named).")
	fmt.Fprintln(&b, "  tailport never exposes publicly implicitly or in bulk. `:22` (SSH) is")
	fmt.Fprintln(&b, "  hard-blocked from all three.")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "Config path:", configPath)
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "Keybinding legend (interactive TUI; run `tailport` with no arguments):")
	b.WriteString(ui.RenderKeyLegendGroups(ui.KeyLegendGroups(emoji)))

	return b.String()
}

// statusGather is the data source runStatus reads from. It's a package-level
// var -- not a hardcoded statusreport.Gather() call -- purely so tests can
// substitute a fake without touching live tailscaled/portscan/a Caddy edge/
// cloudflared; see main_test.go's TestRunStatus*. Production code never
// reassigns it. Its type follows statusreport.Gather's signature, which now
// takes a config.Config (kata v1z5 step 6: status needs cfg.Caddy.* to query
// published state; kata afk4 adds cfg.Cloudflared.Binary for tunnel state) --
// see runStatus, which loads that config honoring -c/--config.
var statusGather = statusreport.Gather

// newStatusFlagSet builds the flag.FlagSet for `tailport status`: --json,
// --no-color, and -c/--config, reusing 5dgj's ContinueOnError/io.Discard-
// output/silent-Usage pattern (see newFlagSet) so parse errors and -h/--help
// are handled the same way as the top-level flags. --config is no longer
// meaningless here (kata v1z5 step 6): status reads cfg.Caddy.* to query a
// published route's state, so an explicit -c/--config override behaves
// identically to every other subcommand. --version/--markers still don't
// mean anything for a one-shot status report, so they stay undefined here
// rather than silently accepted and ignored.
func newStatusFlagSet() (fs *flag.FlagSet, jsonOut, noColor *bool, configPath *string) {
	fs = flag.NewFlagSet("tailport status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	jsonOut = fs.Bool("json", false, "emit machine-readable JSON (stable schema) instead of a table")
	noColor = fs.Bool("no-color", false, "disable ANSI color output (also honors NO_COLOR)")
	configPath = fs.String("config", "", "config file path (default: $XDG_CONFIG_HOME/tailport/config.yaml, else ~/.config/tailport/config.yaml)")
	fs.StringVar(configPath, "c", "", "shorthand for --config")
	return fs, jsonOut, noColor, configPath
}

// printStatusUsage writes `tailport status`'s help text.
func printStatusUsage(w io.Writer) {
	fmt.Fprintln(w, "tailport status -- headless, READ-ONLY report of ports currently exposed")
	fmt.Fprintln(w, "via tailscale serve (tailnet), funnel (public internet), a Caddy-edge")
	fmt.Fprintln(w, "publish (public internet at a custom hostname), or a Cloudflare tunnel")
	fmt.Fprintln(w, "(public internet at a trycloudflare.com or custom hostname). Never")
	fmt.Fprintln(w, "launches the TUI and never mutates serve/funnel/publish/tunnel state.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  tailport status [flags]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Flags:")
	fmt.Fprintln(w, "      --json               emit machine-readable JSON (stable schema) instead of a table")
	fmt.Fprintln(w, "      --no-color           disable ANSI color output (also honors NO_COLOR)")
	fmt.Fprintln(w, "  -c, --config <path>      config file path (default: $XDG_CONFIG_HOME/tailport/config.yaml, else ~/.config/tailport/config.yaml)")
}

// runStatus implements `tailport status [--json] [-c/--config <path>]`: kata
// m7jc, tailport's first non-interactive mode, extended by v1z5 step 6 to
// also report Caddy-edge publish state and by kata afk4 to report Cloudflare
// tunnel state. It is strictly READ-ONLY (it never calls
// tsserve.On/Off/FunnelOn/FunnelOff, caddyedge's Publish/Unpublish, or
// cftunnel's Start/Stop) and reuses the exact same status functions the TUI's
// own refresh reads, via statusGather -- see internal/statusreport's
// package doc for why that matters (drift prevention between the TUI and
// this report). Loading config here (honoring -c/--config, same as every
// other subcommand) is what lets statusGather reach cfg.Caddy.* to query the
// edge and cfg.Cloudflared.Binary to find tunnel processes. A gather error
// that still produced rows (a tailscaled failure with a live tunnel) prints
// those rows and the error, and exits 1 (roborev 5416).
func runStatus(args []string, stdout, stderr io.Writer) int {
	fs, jsonOut, noColor, configPath := newStatusFlagSet()
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printStatusUsage(stdout)
			return 0
		}
		fmt.Fprintln(stderr, "tailport status:", err)
		printStatusUsage(stderr)
		return 2
	}
	applyNoColor(*noColor)

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(stderr, "tailport status: resolving config:", err)
		return 1
	}

	rows, gatherErr := statusGather(cfg)
	if gatherErr != nil {
		fmt.Fprintln(stderr, "tailport status:", gatherErr)
	}

	// A gather error does not always mean there is nothing worth reporting: a
	// tailscale failure still leaves Cloudflare tunnel rows (and any reachable
	// publish rows) real and public, so print them and keep the non-zero exit
	// code (roborev 5416). With no rows this is exactly the old behavior --
	// stderr only, nothing on stdout.
	if len(rows) > 0 || gatherErr == nil {
		if *jsonOut {
			if err := statusreport.WriteJSON(stdout, rows); err != nil {
				fmt.Fprintln(stderr, "tailport status:", err)
				return 1
			}
		} else {
			statusreport.WriteTable(stdout, rows)
		}
	}
	if gatherErr != nil {
		return 1
	}
	return 0
}

// liveTunnelDetect / liveTunnelDiscover / liveTunnelHealth are the data
// sources printLiveTunnelReminders reads, package-level vars purely so tests
// can substitute fakes without a real cloudflared binary or a running tunnel
// -- the same injectable-var pattern statusGather uses. Production code never
// reassigns them.
var (
	liveTunnelDetect = func(c *cftunnel.Client) (string, error) { return c.Detect() }
	// liveTunnelDiscover lists cloudflared processes from the OS process table.
	liveTunnelDiscover = func(c *cftunnel.Client) ([]cftunnel.Running, error) { return c.Discover() }
	// liveTunnelHealth polls a tunnel's loopback metrics endpoint.
	liveTunnelHealth = func(ctx context.Context, c *cftunnel.Client, metricsPort int) cftunnel.Health {
		return c.Health(ctx, metricsPort)
	}
)

// liveTunnelTimeout bounds the whole post-exit discovery (one Health poll per
// quick tunnel, all sharing this deadline). Quitting must never hang: a wedged
// metrics endpoint just yields "URL pending" instead of a URL.
const liveTunnelTimeout = 2 * time.Second

// liveTunnel is one still-live, tailport-OWNED public tunnel as the quit
// reminder needs it: the local port it exposes, its flavour, and its public
// hostname (empty when a quick tunnel hasn't been assigned one yet).
type liveTunnel struct {
	Port     int
	Mode     cftunnel.Mode
	Hostname string
}

// liveTunnelPendingURL stands in for a quick tunnel's not-yet-assigned public
// URL. cloudflared assigns *.trycloudflare.com only once the tunnel is up, so a
// tunnel that just started can legitimately still be public with an unknown
// URL.
const liveTunnelPendingURL = "https://… (URL pending)"

// formatLiveTunnels renders one reminder line per still-live public tunnel,
// sorted by local port, so quitting tailport names exactly what is still
// reachable from the internet and which key stops it (kata wj0x). Pure, so it
// is unit-tested directly; the key letters come from ui.TunnelKeys() (keyMap's
// own Tunnel/TunnelNamed bindings), never literals, so a rebind can't drift
// the hint. An empty/nil input yields no lines: quitting silently is correct
// when nothing is public.
func formatLiveTunnels(ts []liveTunnel) []string {
	if len(ts) == 0 {
		return nil
	}
	quickKey, namedKey := ui.TunnelKeys()
	sorted := append([]liveTunnel(nil), ts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Port < sorted[j].Port })
	out := make([]string, 0, len(sorted))
	for _, t := range sorted {
		url := liveTunnelPendingURL
		if t.Hostname != "" {
			url = "https://" + t.Hostname
		}
		key := quickKey
		if t.Mode == cftunnel.ModeNamed {
			key = namedKey
		}
		out = append(out, fmt.Sprintf(
			"still public: %s → :%d (cloudflare %s) — run tailport and press %s on :%d to stop it",
			url, t.Port, t.Mode, key, t.Port))
	}
	return out
}

// printLiveTunnelReminders writes the post-exit reminder for every tunnel
// tailport still owns after its TUI has closed (kata wj0x). Tunnels are
// spawned detached and deliberately SURVIVE tailport exiting (see the
// Cloudflare Tunnel bullet in AGENTS.md and README.md's "Tunnels survive
// tailport exiting" paragraph), so an unauthenticated quick tunnel can
// otherwise stay public, with no notice, indefinitely.
//
// It reads the process table FRESH rather than any TUI state -- the TUI is
// gone, and the process table is the live source of truth -- and is strictly
// best-effort and silent: cloudflared absent, a discovery error, or no owned
// tunnels all print nothing, and nothing here ever prompts or blocks the exit
// beyond liveTunnelTimeout.
func printLiveTunnelReminders(cfg config.Config, stdout io.Writer) {
	client := &cftunnel.Client{Binary: cfg.Cloudflared.Binary}
	// Gate on cloudflared being installed at all, matching the TUI's own
	// cfAvailable gate: an absent binary means this feature never ran, so there
	// is nothing to remind about and no process scan to pay for.
	if _, err := liveTunnelDetect(client); err != nil {
		return
	}
	running, err := liveTunnelDiscover(client)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), liveTunnelTimeout)
	defer cancel()
	tunnels := make([]liveTunnel, 0, len(running))
	for _, r := range running {
		// Foreign tunnels are deliberately left alone everywhere in tailport;
		// they're not ours to report, and we never signal or touch them.
		if !r.Owned {
			continue
		}
		t := liveTunnel{Port: r.Port, Mode: r.Mode}
		if r.Mode == cftunnel.ModeNamed {
			// A named tunnel's public hostname was bound by DNS, never passed
			// to cloudflared; it comes back from the --logfile sentinel.
			t.Hostname = r.Hostname
		} else {
			// A quick tunnel's hostname lives only in cloudflared's metrics
			// server, and Health itself rejects anything that isn't shaped like
			// *.trycloudflare.com.
			t.Hostname = liveTunnelHealth(ctx, client, r.MetricsPort).Hostname
		}
		tunnels = append(tunnels, t)
	}
	for _, line := range formatLiveTunnels(tunnels) {
		fmt.Fprintln(stdout, line)
	}
}

// run implements tailport's entire CLI behavior, returning the process exit
// code rather than calling os.Exit directly so it -- and every branch below
// -- is unit-testable against plain io.Writers.
//
// Dispatch scaffold: os.Args[1] is inspected BEFORE flag parsing. If it's
// present and doesn't start with "-", it's treated as a subcommand name
// (runSubcommand); otherwise args are parsed as tailport's global flags and
// the default TUI path runs. A future subcommand's handler should call
// parseFlags(args[1:], stdout, stderr) itself to get the same --config/
// --no-color/--markers/--version handling as the TUI path, then add its own
// flags to a FlagSet built the same way as newFlagSet if it needs more.
func run(args []string, stdout, stderr io.Writer) int {
	// NO_COLOR (https://no-color.org) must be honored regardless of which
	// path runs below; --no-color itself only exists once flags are parsed,
	// which happens differently per path (or not at all yet, for the
	// still-unimplemented subcommands), so check the env var up front.
	applyNoColor(false)

	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return runSubcommand(args, stdout, stderr)
	}

	cf, code, handled := parseFlags(args, stdout, stderr)
	if handled {
		return code
	}
	applyNoColor(cf.noColor)

	if cf.showVersion {
		fmt.Fprintln(stdout, versionLine())
		return 0
	}

	if err := validateMarkers(cf.markers); err != nil {
		fmt.Fprintln(stderr, "tailport:", err)
		return 2
	}
	if err := validateTheme(cf.theme); err != nil {
		fmt.Fprintln(stderr, "tailport:", err)
		return 2
	}

	if err := config.WriteDefault(cf.configPath); err != nil {
		fmt.Fprintln(stderr, "tailport: writing default config:", err)
		return 1
	}
	cfg, err := config.Load(cf.configPath)
	if err != nil {
		fmt.Fprintln(stderr, "tailport: loading config:", err)
		return 1
	}

	// Theme override hook (n7gc): applied once, here, before the TUI's first
	// render -- flag > cfg.Theme > auto (resolveThemeMode). "auto" (or an
	// unrecognized cfg.Theme) leaves lipgloss's own background detection, and
	// its dark fallback, alone; see ui.ApplyTheme/resolveTheme's doc comment
	// for why that fallback already satisfies "undetectable -> treat as dark"
	// with no extra code here. Unlike cf.markers (below), this is a
	// process-global lipgloss side effect, not per-model state, so it's
	// applied directly rather than threaded through ui.Run/ui.New.
	ui.ApplyTheme(resolveThemeMode(cf.theme, cfg.Theme))

	// cf.markers is passed through as a separate, run-only override (zn2x)
	// rather than written into cfg.Markers here: cfg is the exact value the
	// TUI keeps as its live state and later Save()s back to disk on any
	// unrelated mutation (favorite/label/lock/etc.), so mutating cfg.Markers
	// in place would leak this run's --markers flag into the persisted
	// config on the next unrelated save. ui.Run/ui.New apply the override to
	// rendering only. See internal/ui/ui.go's New doc comment for the full
	// reasoning.
	err = ui.Run(cfg, cf.markers, buildVersion())
	// The TUI has exited and the alt screen is gone: a tunnel spawned detached
	// earlier is still public, so name it on the normal terminal before
	// returning (kata wj0x). Silent when nothing is live, and never a prompt.
	printLiveTunnelReminders(cfg, stdout)
	if err != nil {
		fmt.Fprintln(stderr, "tailport:", err)
		return 1
	}
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
