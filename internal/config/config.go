// Package config loads and persists tailport's YAML config: a per-port
// registry of labels and favorites that drives the default (filtered) view.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// PortMeta holds user-set metadata for a single port: a custom label,
// favorite status, and/or lock state. An entry existing in the registry
// (regardless of its field values) means the port is "known" and should
// stay visible in the default view even when nothing's currently
// listening on it.
type PortMeta struct {
	Label    string `yaml:"label,omitempty"`
	Favorite bool   `yaml:"favorite,omitempty"`
	// Locked blocks the port from being exposed via tailscale serve
	// (toggled on) until explicitly unlocked. It never blocks toggling
	// off, labeling, or favoriting.
	Locked bool `yaml:"locked,omitempty"`
	// LastProcess is the most recent process name seen listening on this port.
	// It's remembered so a favorite that goes down can still show what used to
	// run there ("was mailpit") instead of an anonymous "?".
	LastProcess string `yaml:"last_process,omitempty"`
	// Cloudflare optionally binds this port to a pre-provisioned, NAMED
	// Cloudflare Tunnel (the `O` key, kata p7c5): see CloudflareBinding. Nil
	// (the default -- no cloudflare: sub-block) means the port has no named-
	// tunnel binding, so `O` refuses with a toast explaining how to add one
	// rather than prompting for it interactively. This is the ONLY memory
	// `O` has: unlike the removed prompt flow, there is no session-only
	// re-raise -- the config file itself is the source of truth every time.
	Cloudflare *CloudflareBinding `yaml:"cloudflare,omitempty"`
	// AutoPause overrides serve.auto_pause for THIS port (kata
	// p2r5): a Go duration ("5s", "2m"), or "0"/"off" to never auto-pause
	// this port. Empty (the default) inherits the global value. A string, not
	// a time.Duration, so "off" round-trips; see ParseAutoPause.
	AutoPause string `yaml:"auto_pause,omitempty"`
}

// CloudflareBinding pins a port to one pre-provisioned, named Cloudflare
// Tunnel (kata p7c5): pressing `O` on the port runs exactly this
// tunnel/hostname pair, with no prompts. Both fields are required -- a
// binding missing either one is treated the same as no binding at all (see
// requestTunnelNamed in internal/ui/cftunnel.go) -- and both are re-validated
// against cftunnel.ValidTunnelName/ValidHostname before `O` will run them,
// since this value comes from a hand-editable file, not a confirm the user
// just typed. See the README's "Tunnelling to the public internet
// (Cloudflare Tunnel)" section for how to provision Tunnel/Hostname.
type CloudflareBinding struct {
	// Tunnel is the pre-provisioned cloudflared tunnel name, created with
	// `cloudflared tunnel create <name>`. tailport never creates one itself.
	Tunnel string `yaml:"tunnel"`
	// Hostname is the public hostname already routed to Tunnel via
	// `cloudflared tunnel route dns <name> <hostname>`. tailport never routes
	// one itself, and can't verify this hostname actually reaches Tunnel.
	Hostname string `yaml:"hostname"`
}

// CaddyConfig holds the settings for publishing a tailnet-served port to a
// custom public hostname through a user-controlled Caddy edge node (the `d`
// key, kata v1z5; moved from `p` under 58ws). Unlike PortMeta entries, this block is ALWAYS present in
// the saved config -- see applyDefaults and the comment on Save -- so a new
// user sees the available knobs (and what they mean) without reading docs.
type CaddyConfig struct {
	// Hostname is the edge node's tailnet machine name; tailport reaches its
	// admin API here. Use the short name (e.g. "caddy"), not an FQDN -- the
	// edge admits only its short name, so an FQDN silently 403s (and
	// publishing rejects one). With MagicDNS names (tailnet.addressing) it is
	// resolved by DNS; with tailnet IPs it is looked up among the peers in
	// `tailscale status` instead, and the admin request still carries it as
	// the Host header (kata e055). Defaults to "caddy".
	Hostname string `yaml:"hostname"`
	// Domain is the public base domain used to build publish hostnames.
	// Blank (the default) means publishing is unconfigured: no safe
	// universal value can be inferred, and a blank domain suppresses edge
	// polling until the user sets one.
	Domain string `yaml:"domain"`
	// ServerName is the name of the shared Caddy JSON HTTP server under
	// apps.http.servers that tailport manages. Defaults to "tailport".
	ServerName string `yaml:"server_name"`
	// AdminPort is the port of the Caddy admin API on the edge node
	// (reachable tailnet-only). Defaults to 2019.
	AdminPort int `yaml:"admin_port"`
	// AuthUser, when set, is the basic-auth username enforced at the Caddy
	// edge for published hostnames. Empty by default (no auth).
	AuthUser string `yaml:"auth_user,omitempty"`
	// AuthHash, when set, is the basic-auth password hash enforced at the
	// Caddy edge. This MUST be a bcrypt MCF-formatted hash (e.g. as
	// produced by `caddy hash-password`) -- NEVER a plaintext password.
	// Empty by default.
	AuthHash string `yaml:"auth_hash,omitempty"`
	// SilentRepublish, when true, skips the `d` key's y/n confirm (kata prp1)
	// when RE-publishing a port that was already published earlier in THIS
	// session -- its hostname and auth are remembered in the TUI's in-memory
	// lastPublish map, so a repeat `d` press republishes them directly with no
	// prompt at all. This is a deliberate, owner-approved, documented
	// exception to tailport's normal always-confirm-before-publishing rule
	// (AGENTS.md): it is scoped strictly to RE-publishing an
	// already-consented hostname within the SAME session -- a port's FIRST
	// publish this session (and every funnel operation) always confirms
	// regardless of this setting. Default false (the bool zero value): the
	// confirm is shown unless the user explicitly opts in.
	SilentRepublish bool `yaml:"silent_republish"`
}

// CloudflaredConfig holds the settings for exposing a local port to the
// public internet through a Cloudflare Tunnel run by the `cloudflared` CLI
// (the `o`/`O` keys, kata nc1j/p7c5). Like CaddyConfig -- and unlike PortMeta
// entries -- this block is ALWAYS present in the saved config (see Save and
// applyCloudflaredComments) so the knobs are discoverable without reading
// docs. Binary is optional: a quick (unauthenticated) tunnel needs no
// configuration at all, and the whole feature stays dormant unless the
// `cloudflared` binary is actually installed. A NAMED tunnel is configured
// per-port instead -- see PortMeta.Cloudflare/CloudflareBinding -- not here.
type CloudflaredConfig struct {
	// Binary is an optional path to the cloudflared executable. Blank (the
	// default) means tailport looks up `cloudflared` on $PATH.
	Binary string `yaml:"binary"`
	// Domain is IGNORED since v0.3.3 (kata p7c5): the old `o`-only design
	// used it to prefill a hostname-entry prompt, but that prompt (and the
	// mode-select flow around it) is gone -- a NAMED tunnel is now driven
	// entirely by the per-port ports.<port>.cloudflare binding
	// (CloudflareBinding), never by a domain prefix. Still PARSED, so a
	// config.yaml written by an older tailport keeps loading without error,
	// but omitempty means it's silently dropped on the very next Save (no
	// default value, no comment -- see applyCloudflaredComments) rather than
	// perpetuated as a stale, misleading knob.
	Domain string `yaml:"domain,omitempty"`
}

// applyDefaults fills any zero-value field that has a sensible default,
// leaving Domain blank (see the Domain doc comment -- no safe universal
// value exists for it) and AuthUser/AuthHash blank (no auth by default).
func (c *CaddyConfig) applyDefaults() {
	if c.Hostname == "" {
		c.Hostname = "caddy"
	}
	if c.ServerName == "" {
		c.ServerName = "tailport"
	}
	if c.AdminPort == 0 {
		c.AdminPort = 2019
	}
}

// DefaultAutoPause is the grace period applied when serve.auto_pause
// is unset or unparseable (kata p2r5, replacing 9p43's auto_clear_stale).
const DefaultAutoPause = 5 * time.Second

// ServeConfig holds the settings for tailscale-serve housekeeping (kata 9p43/p2r5).
// Like CaddyConfig and CloudflaredConfig, the block is ALWAYS present in the
// saved config (see Save and applyServeComments) so the knob is discoverable.
type ServeConfig struct {
	// AutoPause is how long a serve forward may stay DANGLING (served
	// with nothing listening locally) before the TUI PAUSES it -- removes the
	// forward so it stops holding the port on the tailnet IPs, and remembers
	// the app behind it so it can resume when that app returns: a Go duration
	// ("5s", "2m"), or "0"/"off" to disable. Default "5s".
	// Overridden per port by PortMeta.AutoPause. Invalid text falls back
	// to the default (see ParseAutoPause, Config.PauseWarnings).
	AutoPause string `yaml:"auto_pause"`
}

// applyDefaults fills the default grace when the key is absent or blank.
func (s *ServeConfig) applyDefaults() {
	if strings.TrimSpace(s.AutoPause) == "" {
		s.AutoPause = DefaultAutoPause.String()
	}
}

// ParseAutoPause parses an auto_pause value. "" reports set=false (the
// value is absent: inherit/default). "off" or "0" (case-insensitive) is a valid
// disable, d == 0. Anything else must be a non-negative Go duration. ok is
// false for text that is neither, which callers treat as the default and
// surface (Config.PauseWarnings) rather than crash on.
func ParseAutoPause(v string) (d time.Duration, set, ok bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false, true
	}
	if strings.EqualFold(v, "off") || v == "0" {
		return 0, true, true
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, true, false
	}
	return d, true, true
}

// PauseGrace returns the effective auto-pause grace for port: the per-port
// override if set and valid, else the global serve.auto_pause if set and
// valid, else DefaultAutoPause. 0 means auto-pause is disabled for port.
func (c Config) PauseGrace(port int) time.Duration {
	if d, set, ok := ParseAutoPause(c.Ports[port].AutoPause); set && ok {
		return d
	}
	if d, set, ok := ParseAutoPause(c.Serve.AutoPause); set && ok {
		return d
	}
	return DefaultAutoPause
}

// PauseWarnings lists every unparseable auto_pause value (global, then
// per-port in ascending port order) as a human-readable line. Each such value
// is already being treated as inherit/default by PauseGrace.
func (c Config) PauseWarnings() []string {
	var w []string
	if _, _, ok := ParseAutoPause(c.Serve.AutoPause); !ok {
		w = append(w, fmt.Sprintf("serve.auto_pause %q is not a duration, \"0\" or \"off\"; using %s", c.Serve.AutoPause, DefaultAutoPause))
	}
	ports := make([]int, 0, len(c.Ports))
	for p := range c.Ports {
		ports = append(ports, p)
	}
	sort.Ints(ports)
	for _, p := range ports {
		if _, _, ok := ParseAutoPause(c.Ports[p].AutoPause); !ok {
			w = append(w, fmt.Sprintf("ports.%d.auto_pause %q is not a duration, \"0\" or \"off\"; inheriting the global value", p, c.Ports[p].AutoPause))
		}
	}
	return w
}

// Addressing is the tailnet.addressing knob (kata e055): how tailport
// addresses other machines on the tailnet. Owner decision 2026-12-09: detect
// and choose, prefer MagicDNS, behind a config knob.
type Addressing string

const (
	// AddressingAuto (the default) uses MagicDNS names when the tailnet has
	// MagicDNS on, and tailnet IPs when it is off. If tailscale doesn't say
	// either way, it keeps names (prefer MagicDNS).
	AddressingAuto Addressing = "auto"
	// AddressingMagicDNS always uses MagicDNS names: tailport's behavior
	// before e055.
	AddressingMagicDNS Addressing = "magicdns"
	// AddressingIP always uses tailnet IPs.
	AddressingIP Addressing = "ip"
)

// ParseAddressing parses a tailnet.addressing value, case-insensitively and
// ignoring surrounding whitespace. Blank is the default (AddressingAuto, ok).
// Anything other than auto/magicdns/ip returns AddressingAuto with ok=false;
// callers treat it as auto and surface it (Config.AddressingWarnings), the
// same fall-back-and-warn shape as ParseAutoPause.
func ParseAddressing(v string) (a Addressing, ok bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", string(AddressingAuto):
		return AddressingAuto, true
	case string(AddressingMagicDNS):
		return AddressingMagicDNS, true
	case string(AddressingIP):
		return AddressingIP, true
	default:
		return AddressingAuto, false
	}
}

// Resolve turns the knob into the EFFECTIVE choice for this session, given
// what `tailscale status` reported: magicDNS is CurrentTailnet.MagicDNSEnabled
// and known says whether status reported it at all. The result is always
// AddressingMagicDNS (dial names) or AddressingIP (dial tailnet IPs), never
// AddressingAuto. This is the ONE place auto is decided (kata e055): resolve
// it once per session and have everything read that one value. Tailnet-URL
// IP fallback (kata 690y) reuses it.
//
// auto keeps names when MagicDNS is on, and also when it is unknown: an
// older tailscaled that doesn't report the flag behaves exactly as before
// e055. Only a tailnet that positively reports MagicDNS off gets IPs.
func (a Addressing) Resolve(magicDNS, known bool) Addressing {
	switch a {
	case AddressingIP:
		return AddressingIP
	case AddressingMagicDNS:
		return AddressingMagicDNS
	default: // auto, and any unparsed value (ParseAddressing maps those to auto)
		if known && !magicDNS {
			return AddressingIP
		}
		return AddressingMagicDNS
	}
}

// TailnetURLHost is the ONE decision of which host a tailport-built tailnet
// URL uses (kata 690y); the TUI and `tailport status` both call it, so what
// is displayed, copied and reported cannot drift. a is the EFFECTIVE
// addressing (already resolved), served says the row is a `tailscale serve`
// forward, selfIPv4 is this node's tailnet IPv4 ("" if unknown) and name is
// the short machine name.
//
//   - Name mode (anything but AddressingIP): name, byte for byte as before.
//   - IP mode, row reachable directly on the tailnet IP (an app bound to it or
//     to a wildcard): selfIPv4, or name when the IPv4 is unknown (never an
//     invented URL).
//   - IP mode, serve row: ALWAYS name, with needsDNS=true. `tailscale serve`
//     routes on the Host header and 404s an IP Host (verified live), so an IP
//     URL for a serve row would be dead; the name works once something
//     resolves it (MagicDNS or a hosts-file entry).
func (a Addressing) TailnetURLHost(served bool, selfIPv4, name string) (host string, needsDNS bool) {
	if a != AddressingIP {
		return name, false
	}
	if served {
		return name, true
	}
	if selfIPv4 == "" {
		return name, false
	}
	return selfIPv4, false
}

// KillConfig holds the in-app process-kill opt-in (kata q1cy). Like the other
// blocks it is ALWAYS present in the saved config (see Save and
// applyKillComments) so the knob is discoverable without reading docs.
type KillConfig struct {
	// Enabled, when true, turns on the ctrl+k key: it opens a confirm and then
	// sends SIGTERM (y) or SIGKILL (!) to the process that owns the focused
	// port. Default false (the bool zero value): ctrl+k is inert and hidden
	// from the help legend unless the owner explicitly opts in. :22, locked
	// ports and tailport's own PID are refused regardless of this setting.
	Enabled bool `yaml:"enabled"`
}

// TailnetConfig holds tailport-wide tailnet settings (kata e055). It is
// top-level rather than under caddy: because more than the Caddy edge reads
// it (the tailnet-URL sibling, kata 690y). Like the other blocks it is ALWAYS
// present in the saved config (see Save and applyTailnetComments) so the knob
// is discoverable.
type TailnetConfig struct {
	// Addressing is "auto" (default), "magicdns" or "ip"; see Addressing.
	// Invalid text falls back to auto with a warning (AddressingWarnings).
	Addressing string `yaml:"addressing"`
}

// applyDefaults fills the default when the key is absent or blank.
func (t *TailnetConfig) applyDefaults() {
	if strings.TrimSpace(t.Addressing) == "" {
		t.Addressing = string(AddressingAuto)
	}
}

// TailnetAddressing returns the parsed tailnet.addressing knob: AddressingAuto
// for a blank or unrecognized value. Pass it through Addressing.Resolve with
// the session's MagicDNS detection to get the effective choice.
func (c Config) TailnetAddressing() Addressing {
	a, _ := ParseAddressing(c.Tailnet.Addressing)
	return a
}

// AddressingWarnings lists an unrecognized tailnet.addressing value as a
// human-readable line (empty when it parses). That value is already being
// treated as auto by TailnetAddressing; the TUI shows it once as a toast,
// alongside PauseWarnings.
func (c Config) AddressingWarnings() []string {
	if _, ok := ParseAddressing(c.Tailnet.Addressing); !ok {
		return []string{fmt.Sprintf("tailnet.addressing %q is not auto, magicdns or ip; using auto", c.Tailnet.Addressing)}
	}
	return nil
}

// LANAddressing is the lan.addressing knob (kata 8tvd): how tailport shows the
// LAN route of a port. It mirrors Addressing (tailnet.addressing).
type LANAddressing string

const (
	// LANAuto (default) shows <name>.local when this machine's mDNS responder
	// answers for it, else the LAN IP (no hint: an IP just works).
	LANAuto LANAddressing = "auto"
	// LANMDNS always shows the name; with no responder it adds a hint.
	LANMDNS LANAddressing = "mdns"
	// LANIP always shows the LAN IP.
	LANIP LANAddressing = "ip"
	// LANOff hides the LAN row a wildcard bind gains. A bind to one specific
	// LAN IP keeps its row (its only route).
	LANOff LANAddressing = "off"
)

// ParseLANAddressing parses a lan.addressing value, case-insensitively.
// Blank is the default (LANAuto, ok); anything unknown is LANAuto, ok=false.
func ParseLANAddressing(v string) (LANAddressing, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", string(LANAuto):
		return LANAuto, true
	case string(LANMDNS):
		return LANMDNS, true
	case string(LANIP):
		return LANIP, true
	case string(LANOff):
		return LANOff, true
	default:
		return LANAuto, false
	}
}

// LANURLHost is the ONE decision of which host a tailport-built LAN URL uses,
// shared by the TUI and `tailport status`. bindIP is the address the row is
// for (a wildcard bind passes lanIP; a ScopeLAN bind its own bind IP), lanIP
// is this machine's primary LAN IPv4 ("" unknown), name the .local name and
// answered whether a responder vouched for it ("" name = none known).
//
// The name is used only when bindIP is the address the name was resolved
// for (lanIP): a service bound to some other LAN IP keeps its IP. off still
// returns the IP (it only hides wildcard-gained rows; the caller does that).
// needsMDNS is true in mdns mode when the name is shown without an answer.
func (a LANAddressing) LANURLHost(bindIP, lanIP, name string, answered bool) (host string, needsMDNS bool) {
	if bindIP == "" || bindIP != lanIP || name == "" {
		return bindIP, false
	}
	switch a {
	case LANIP, LANOff:
		return bindIP, false
	case LANMDNS:
		return name, !answered
	default:
		if answered {
			return name, false
		}
		return bindIP, false
	}
}

// LANConfig holds the lan.addressing knob (kata 8tvd); always present in the
// saved config (see applyLANComments).
type LANConfig struct {
	// Addressing is "auto" (default), "mdns", "ip" or "off"; invalid text
	// falls back to auto with a warning (LANAddressingWarnings).
	Addressing string `yaml:"addressing"`
}

func (l *LANConfig) applyDefaults() {
	if strings.TrimSpace(l.Addressing) == "" {
		l.Addressing = string(LANAuto)
	}
}

// LANAddressing returns the parsed lan.addressing knob (LANAuto when blank or
// unrecognized).
func (c Config) LANAddressing() LANAddressing {
	a, _ := ParseLANAddressing(c.LAN.Addressing)
	return a
}

// LANAddressingWarnings lists an unrecognized lan.addressing value.
func (c Config) LANAddressingWarnings() []string {
	if _, ok := ParseLANAddressing(c.LAN.Addressing); !ok {
		return []string{fmt.Sprintf("lan.addressing %q is not auto, mdns, ip or off; using auto", c.LAN.Addressing)}
	}
	return nil
}

// Config is the persisted per-port registry, plus display preferences.
type Config struct {
	Ports map[int]PortMeta `yaml:"ports"`
	// Serve holds the serve-housekeeping settings (kata 9p43). Always present
	// in the saved file with its default + an explanatory comment -- see
	// ServeConfig and applyServeComments.
	Serve ServeConfig `yaml:"serve"`
	// Tailnet holds tailport-wide tailnet settings (kata e055): how other
	// tailnet machines are addressed. Always present in the saved file with
	// its default + an explanatory comment -- see TailnetConfig and
	// applyTailnetComments.
	Tailnet TailnetConfig `yaml:"tailnet"`
	// LAN holds the lan.addressing knob (kata 8tvd): how the LAN route of a
	// port is addressed. Always present in the saved file with its default +
	// an explanatory comment -- see LANConfig and applyLANComments.
	LAN LANConfig `yaml:"lan"`
	// Kill holds the in-app process-kill opt-in (kata q1cy), default OFF.
	// Always present in the saved file with an explanatory comment -- see
	// KillConfig and applyKillComments.
	Kill KillConfig `yaml:"kill"`
	// Caddy holds the publish-via-Caddy-edge settings (kata v1z5). Always
	// present in the saved file with defaults + explanatory comments --
	// see CaddyConfig and applyCaddyComments.
	Caddy CaddyConfig `yaml:"caddy"`
	// Cloudflared holds the publish-via-Cloudflare-Tunnel settings (kata
	// nc1j). Always present in the saved file with defaults + explanatory
	// comments -- see CloudflaredConfig and applyCloudflaredComments.
	Cloudflared CloudflaredConfig `yaml:"cloudflared"`
	// Markers selects the EXPOSURE-marker glyph style (qwcw): the port-state
	// moon-phase ramp 🌕 localhost/🌔 local network/🌒 on tailnet (served or
	// app bound)/🌑 funnelled to the internet (plus the off-ramp 🌫️ stale/
	// ✕ offline), or its mono fallback ○/◔/◉/●/▲/✕. Empty (the default, ""
	// -- not set) means MONO/ASCII; "auto" opts into detecting a
	// UTF-8-capable terminal and picking emoji there; "emoji"/"ascii" force
	// a set outright regardless of the terminal. This governs the exposure
	// markers ONLY -- the hidden Easter-egg overlay and its fireworks always
	// auto-detect their own glyph style independently of this setting.
	Markers string `yaml:"markers,omitempty"`

	// Theme selects the color-scheme mode (kata n7gc): "auto" (default;
	// detect the terminal's background via lipgloss/termenv, falling back to
	// dark if it can't be detected), "light" (force light-background
	// colors), or "dark" (force dark-background colors -- tailport's
	// original, pre-n7gc look). Empty means auto. See internal/ui's
	// ApplyTheme for how this is applied.
	Theme string `yaml:"theme,omitempty"`

	// StickyHeader gates the single-column body's sticky service header (kata
	// k4cj): when the viewport's top clips mid-block, the top row is pinned to
	// the owning service's header instead of showing an orphan route line with
	// no visible service context. A POINTER, deliberately with NO omitempty:
	// a plain bool's zero value (false) can't distinguish "explicitly turned
	// off" from "key absent", and this defaults to ON -- including for a
	// config file written before this feature existed -- so the pointer stays
	// nil until Default()/Load() normalize it. See StickyHeaderEnabled.
	StickyHeader *bool `yaml:"sticky_header"`

	// path is the file this Config was resolved against by Load/WriteDefault
	// (see Path), and what Save writes back to. Unexported so it never
	// round-trips into the YAML file itself. Zero value ("") means "not yet
	// resolved" -- kata 34km: Save, SaveCaddyDomain, and SaveCaddyHostname all
	// now REFUSE to write in that case (ErrNoPath, via saveTarget) rather than
	// falling back to Path(""), the real ~/.config/tailport/config.yaml. A
	// caller (mainly tests) that builds a Config literal directly instead of
	// going through Load/WriteDefault must call WithPath first if it needs a
	// save to succeed.
	path string
}

// ResolvedPath returns the file this Config is bound to: what Load resolved
// it from, or what WriteDefault seeded it at. Empty if the Config was never
// routed through either (e.g. a literal built directly by a test) and
// WithPath was never called.
func (c Config) ResolvedPath() string { return c.path }

// WithPath returns a copy of c bound to path, as if it had been resolved
// there by Load or WriteDefault (kata 34km). It exists for callers -- mainly
// tests -- that build a Config literal directly but still need Save/
// SaveCaddyDomain/SaveCaddyHostname to actually write: those now return
// ErrNoPath for an unset path instead of silently falling back to the real
// ~/.config/tailport/config.yaml (see the path field's doc comment and
// saveTarget). No production caller needs this: main.go always routes cfg
// through config.Load or config.WriteDefault first, both of which already
// set path.
func (c Config) WithPath(path string) Config {
	c.path = path
	return c
}

// ErrNoPath is returned by Save, SaveCaddyDomain, and SaveCaddyHostname when
// the Config's path is unset (kata 34km). Before this guard, all three
// silently fell back to Path(""), the real ~/.config/tailport/config.yaml,
// for any Config whose path was never resolved by Load/WriteDefault -- a
// footgun for a stray Config literal built directly (as most tests, and a
// bug, would) that happens to call one of these. TestMain's per-package
// XDG_CONFIG_HOME isolation (see each package's testmain_test.go) remains as
// defence in depth, but this guard is the primary defence: it makes the
// unsafe write impossible outright rather than merely redirecting it to a
// throwaway directory. See saveTarget and TestSaveRefusesUnsetPath.
var ErrNoPath = errors.New("config: no path set; call Load, WriteDefault, or WithPath first")

// saveTarget returns the path Save, SaveCaddyDomain, and SaveCaddyHostname
// should write to, or ErrNoPath if c.path is unset. See ErrNoPath's doc
// comment for why this replaced the old Path("") fallback.
func (c Config) saveTarget() (string, error) {
	if c.path == "" {
		return "", ErrNoPath
	}
	return c.path, nil
}

// StickyHeaderEnabled reports whether the sticky service header (kata k4cj)
// is on: true when StickyHeader is unset (nil -- including a Config literal
// built directly, e.g. in tests) or explicitly true; false only when the
// config file has an explicit `sticky_header: false`.
func (c Config) StickyHeaderEnabled() bool { return c.StickyHeader == nil || *c.StickyHeader }

// Default returns a registry seeded with port 22 (SSH) locked, so a
// fresh install doesn't accidentally expose it via tailscale serve
// before the user has looked at the tool. All other ports start
// unregistered.
func Default() Config {
	cfg := Config{Ports: map[int]PortMeta{22: {Locked: true}}}
	cfg.Caddy.applyDefaults()
	cfg.Serve.applyDefaults()
	cfg.Tailnet.applyDefaults()
	cfg.LAN.applyDefaults()
	t := true
	cfg.StickyHeader = &t
	return cfg
}

// Path returns the config file location. override, when non-empty, is an
// explicit `-c`/`--config <path>` value and wins outright. Otherwise the
// location honors XDG_CONFIG_HOME, falling back to ~/.config/tailport. The
// full precedence is: override > $XDG_CONFIG_HOME > ~/.config.
func Path(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "tailport", "config.yaml"), nil
}

// Load reads the config file, returning defaults if it doesn't exist yet.
// override behaves as in Path: a non-empty value pins the file read (and any
// later Save on the returned Config) to that exact path.
func Load(override string) (Config, error) {
	path, err := Path(override)
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		cfg := Default()
		cfg.path = path
		return cfg, nil
	}
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	if cfg.Ports == nil {
		cfg.Ports = map[int]PortMeta{}
	}
	// A pre-existing config file from before v1z5 (or one with no caddy:
	// block for any other reason) still ends up with the defaults in the
	// in-memory struct here, and the block appears -- with its comments --
	// on the next Save.
	cfg.Caddy.applyDefaults()
	// Likewise a file from before p2r5 has no serve: block; it gets the 5s
	// default in memory and the commented block on the next Save.
	cfg.Serve.applyDefaults()
	// And a file from before e055 has no tailnet: block: auto in memory, the
	// commented block on the next Save.
	cfg.Tailnet.applyDefaults()
	cfg.LAN.applyDefaults()
	// A pre-existing config file from before k4cj has no sticky_header key at
	// all, which unmarshals to a nil pointer here -- same as an explicit
	// `sticky_header: null`. Normalize that to true (the default) rather than
	// leaving it nil, so an old install's very first render already has the
	// sticky header on, not merely "on until the next Save re-derives it".
	if cfg.StickyHeader == nil {
		t := true
		cfg.StickyHeader = &t
	}
	cfg.path = path
	return cfg, nil
}

// Save writes the config to disk, creating the parent directory if needed.
// It writes to the path this Config was resolved against by Load or
// WriteDefault (ResolvedPath); if the Config was never routed through either
// -- path is unset, e.g. a literal built directly by a test -- it now
// REFUSES with ErrNoPath (kata 34km; see saveTarget) instead of the old
// silent fallback to Path(""), the real ~/.config/tailport/config.yaml. Call
// WithPath first if a literal needs to save. Called immediately after any
// registry mutation (label set, favorite toggled, port remembered) so
// changes survive restarts without requiring a clean exit.
//
// Save deliberately does NOT do plain yaml.Marshal(c): that discards
// comments, and the caddy: block's explanatory comments are a UX
// requirement (kata v1z5) -- a new user must understand
// hostname/domain/server_name/admin_port without reading docs. Instead it
// encodes the struct into a fresh yaml.Node tree (which carries the
// current field values, generated fresh every call) and then re-applies
// the caddy comments onto that tree (applyCaddyComments) before
// marshaling. Because both steps run unconditionally on every Save,
// values and comments both survive every save -- including one that only
// changed an unrelated field (e.g. a port label) -- without needing to
// retain a parsed Node tree across calls.
//
// The file is written 0600 from creation, never written-then-chmod'd: the
// caddy block can hold a bcrypt auth_hash, and a world-readable hash invites
// offline cracking by other local users. roborev mzvh found that the
// original write-then-chmod sequence left a window (and, if Chmod failed, an
// indefinite window) where a pre-existing 0644 config held the freshly
// written hash before its mode was tightened. Save now writes the new
// content to a 0600 temp file in the SAME directory as path and renames it
// over path -- an atomic same-filesystem swap (mirroring
// selfupdate.ReplaceExecutable) that is secure from the first byte and also
// eliminates any torn-write risk. On any error the temp file is removed and
// the existing config is left byte-for-byte untouched.
//
// If path is itself a symlink (e.g. a user symlinks config.yaml into a
// dotfiles repo), renaming onto path would replace the link with a plain
// file, silently breaking it -- unlike the pre-atomic-write os.WriteFile,
// which wrote through the symlink to its target. roborev 3f5t/870 caught
// this regression. resolveSaveTarget resolves that case: the temp file is
// created in the REAL target's directory and the rename lands on the real
// target path, leaving the symlink itself untouched and now pointing at the
// freshly written file. A non-symlink or not-yet-existing path resolves to
// itself, matching the prior behavior exactly.
//
// c is a value receiver, so applying the caddy defaults here is local to
// this copy and just makes the "saved caddy block always carries visible
// defaults" invariant hold even for a Config literal that never went through
// Default()/Load().
func (c Config) Save() error {
	c.Caddy.applyDefaults()
	c.Serve.applyDefaults()
	c.Tailnet.applyDefaults()
	c.LAN.applyDefaults()
	// Cloudflared.Domain is IGNORED (kata p7c5) -- see its doc comment. c is
	// a value receiver, so clearing it here is local to THIS copy: an old
	// config's on-disk `cloudflared.domain: <anything>` still loads fine
	// into the caller's in-memory Config (Load never touches it), but it is
	// NEVER written back, regardless of what value it held, the moment
	// anything saves -- combined with its omitempty tag, that drops the key
	// outright rather than perpetuating a knob nothing reads any more.
	c.Cloudflared.Domain = ""
	// Defensive nil->true normalization (mirrors Load), so a raw Config
	// literal built directly (never routed through Default()/Load()) never
	// marshals a bare `sticky_header: null` -- it always writes an explicit
	// true or false.
	if c.StickyHeader == nil {
		t := true
		c.StickyHeader = &t
	}
	path, err := c.saveTarget()
	if err != nil {
		return err
	}
	target, err := resolveSaveTarget(path)
	if err != nil {
		return err
	}
	var root yaml.Node
	if err := root.Encode(c); err != nil {
		return err
	}
	applyCaddyComments(&root)
	applyCloudflaredComments(&root)
	applyServeComments(&root)
	applyTailnetComments(&root)
	applyLANComments(&root)
	applyKillComments(&root)
	applyStickyHeaderComment(&root)
	data, err := yaml.Marshal(&root)
	if err != nil {
		return err
	}
	return writeConfigAtomic(target, data)
}

// writeConfigAtomic writes data to target using the symlink-safe atomic swap
// Save's doc comment describes: a 0600 temp file in target's OWN directory,
// written, explicitly Chmod'd 0600, closed, then os.Rename'd over target -- an
// atomic same-filesystem replace that is secure from the first byte (never
// written-then-chmod'd in place, so an auth_hash is never transiently
// world-readable) and free of torn-write risk. target must ALREADY be the
// resolved save target (see resolveSaveTarget); the parent directory is created
// if needed. On any error the temp file is removed and target is left
// byte-for-byte untouched.
//
// Factored out of Save so Save and SaveCaddyDomain share one audited write
// path (mzvh/3f5t/kg6f all live here) rather than diverging copies.
func writeConfigAtomic(target string, data []byte) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	// os.CreateTemp creates the file 0600 already, but the umask can still
	// widen that in principle, so Chmod explicitly rather than relying on
	// the creation mode alone.
	tmp, err := os.CreateTemp(dir, ".config-*.yaml.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	remove := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		remove()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		remove()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// SaveCaddyDomain persists ONLY the caddy.domain field to the on-disk config,
// leaving every other byte of the file -- its comments, its formatting, and any
// top-level keys this build's Config struct does not model -- untouched. It is
// the write-back primitive the TUI's mid-flow domain-capture prompt (kata w131)
// calls after the user types a domain during a `d` publish.
//
// Unlike Save, it deliberately does NOT re-encode the in-memory Config. A
// struct re-encode would DROP any unknown top-level key on disk (a field a
// newer/foreign tailport wrote, or a hand `$EDITOR` addition) and would
// stale-overwrite a concurrent edit -- e.g. a second tailport instance changing
// a port label/marker between this Config's Load and this call. That
// last-writer-wins clobber is exactly the config-clobber history the ycv1
// design (OQ3) set out to avoid. Instead this method RE-READS the file's
// current bytes, parses them into a yaml.Node tree, mutates only the
// caddy.domain scalar in that tree (inserting the caddy block and/or the domain
// key if a hand-minimal file lacks them, then re-applying the caddy
// head-comments via applyCaddyComments so a freshly inserted domain still
// documents itself -- matching Save's self-documenting caddy-block invariant),
// and re-marshals. Everything else already on disk therefore survives verbatim.
//
// Before overwriting, it copies the file's CURRENT on-disk bytes to
// <resolved-target>.bak at mode 0600 (via the same atomic 0600 write path as
// the main file): the config can hold a bcrypt auth_hash, and a world-readable
// backup would defeat the 0600 protection the main write maintains. If no config
// file exists yet there is nothing to back up -- it seeds a fresh Default() with
// the domain set and writes that, with no .bak. The overwrite reuses the
// symlink-safe atomic temp-file+rename (writeConfigAtomic), so on any failure
// the existing config is left byte-for-byte intact (the temp is removed).
//
// The target and its .bak resolve exactly as Save's write does: the Config's
// resolved path (c.path), run through resolveSaveTarget so a symlinked
// config is written THROUGH to its real target and the .bak lands next to
// that real target. Like Save, an unset c.path now REFUSES with ErrNoPath
// (kata 34km; see saveTarget) instead of falling back to Path("").
//
// It persists to DISK ONLY. The caller must update its own in-memory
// cfg.Caddy.Domain after a successful return -- this method intentionally does
// not read the file's (possibly newer) values for the OTHER caddy/port fields
// back into the struct, so it cannot and must not mutate the caller's struct
// view of fields it did not touch. No domain validation happens here: this is a
// pure persistence primitive, and the caller (w131) validates the domain string
// before calling.
func (c Config) SaveCaddyDomain(domain string) error {
	path, err := c.saveTarget()
	if err != nil {
		return err
	}
	target, err := resolveSaveTarget(path)
	if err != nil {
		return err
	}

	current, readErr := os.ReadFile(target)
	if os.IsNotExist(readErr) {
		// Nothing on disk to merge or back up: seed a fresh default with the
		// domain set, matching what a first Save would write (defaults +
		// caddy comments), and skip the .bak.
		cfg := Default()
		cfg.Caddy.Domain = domain
		var root yaml.Node
		if err := root.Encode(cfg); err != nil {
			return err
		}
		applyCaddyComments(&root)
		applyStickyHeaderComment(&root)
		data, err := yaml.Marshal(&root)
		if err != nil {
			return err
		}
		return writeConfigAtomic(target, data)
	}
	if readErr != nil {
		return readErr
	}

	// Merge path: parse the current file into a Node tree and set only
	// caddy.domain, so comments and unknown/foreign keys are preserved.
	var root yaml.Node
	if err := yaml.Unmarshal(current, &root); err != nil {
		return err
	}
	if err := setCaddyDomainNode(&root, domain); err != nil {
		return err
	}
	data, err := yaml.Marshal(&root)
	if err != nil {
		return err
	}

	// Back up the CURRENT on-disk bytes (0600) BEFORE overwriting, so a
	// failure or a bad merge is recoverable and the backup never leaks a hash.
	if err := writeConfigAtomic(target+".bak", current); err != nil {
		return err
	}
	return writeConfigAtomic(target, data)
}

// setCaddyDomainNode mutates a parsed config Node tree in place so that
// caddy.domain equals domain, touching nothing else. doc is what
// yaml.Unmarshal produced (a DocumentNode, or a bare node for an empty file).
// If the caddy mapping and/or the domain key are absent (a hand-minimal file),
// they are inserted so the value lands. A present-but-empty `caddy:` block
// (which YAML parses as a null scalar, not a mapping) is converted to a mapping
// first -- otherwise appending children to a scalar node is silently dropped on
// marshal and the domain would not persist despite a nil-error return (roborev
// 2ex0). A present caddy value that is some OTHER non-mapping (e.g. `caddy: 42`)
// is malformed; it is rejected rather than destroyed. It then re-applies the
// caddy head-comments (applyCaddyComments) so a freshly inserted domain key
// still carries its explanatory comment, exactly as Save keeps the caddy block
// self-documenting on every write.
func setCaddyDomainNode(doc *yaml.Node, domain string) error {
	root := documentRootMapping(doc)
	caddy := mappingValueNode(root, "caddy")
	switch {
	case caddy == nil:
		caddy = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "caddy"},
			caddy,
		)
	case caddy.Kind != yaml.MappingNode:
		// An empty `caddy:` block parses to a null scalar -- convert it in
		// place to an empty mapping so the domain key has somewhere to land.
		// Any non-null, non-mapping value is malformed; refuse rather than
		// silently overwrite whatever the user put there.
		if caddy.Kind == yaml.ScalarNode && (caddy.Tag == "!!null" || (caddy.Tag == "" && caddy.Value == "")) {
			caddy.Kind = yaml.MappingNode
			caddy.Tag = "!!map"
			caddy.Value = ""
			caddy.Content = nil
		} else {
			return fmt.Errorf("config: caddy is not a mapping (found %s); refusing to overwrite it", caddy.Tag)
		}
	}
	if v := mappingValueNode(caddy, "domain"); v != nil {
		// Update in place; reset Style so a real domain renders plain
		// (domain: apps.example.com) the way an encoded struct would, rather
		// than inheriting a quoted style from a prior `domain: ""`.
		v.Kind = yaml.ScalarNode
		v.Tag = "!!str"
		v.Value = domain
		v.Style = 0
	} else {
		caddy.Content = append(caddy.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "domain"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: domain},
		)
	}
	applyCaddyComments(root)
	return nil
}

// SaveCaddyHostname persists ONLY the caddy.hostname field to the on-disk
// config, leaving every other byte of the file -- comments, formatting, and any
// top-level keys this build's Config struct does not model -- untouched. It is
// the write-back primitive the TUI's first-run hostname-capture prompt (kata
// ztzg) calls after the user types (or accepts the prefilled default for) the
// Caddy edge's tailnet hostname during a `p` publish, mirroring
// SaveCaddyDomain (immediately above) field-for-field: the same
// re-read-into-a-yaml.Node-tree merge (never a struct re-encode, which would
// drop unknown keys and stale-overwrite a concurrent edit -- the ycv1/OQ3
// config-clobber history), the same pre-overwrite .bak of the CURRENT on-disk
// bytes at 0600 (the config can hold a bcrypt auth_hash), the same
// symlink-safe atomic write via writeConfigAtomic/resolveSaveTarget, and the
// same no-file-yet fallback that seeds a fresh Default() with the hostname set
// and skips the .bak. See SaveCaddyDomain's doc comment for the full
// rationale -- nothing here differs except the field and the merge helper
// (setCaddyHostnameNode vs setCaddyDomainNode).
//
// It persists to DISK ONLY, exactly like SaveCaddyDomain: the caller must
// mirror the change into its own in-memory cfg.Caddy.Hostname after a
// successful return. No hostname validation happens here either -- this is a
// pure persistence primitive, and the caller (the ui's entryPublishHostname
// step) validates the label (caddyedge.ValidLabel) before calling, and skips
// the call entirely when the typed value is unchanged from the current one.
func (c Config) SaveCaddyHostname(hostname string) error {
	path, err := c.saveTarget()
	if err != nil {
		return err
	}
	target, err := resolveSaveTarget(path)
	if err != nil {
		return err
	}

	current, readErr := os.ReadFile(target)
	if os.IsNotExist(readErr) {
		// Nothing on disk to merge or back up: seed a fresh default with the
		// hostname set, matching what a first Save would write (defaults +
		// caddy comments), and skip the .bak.
		cfg := Default()
		cfg.Caddy.Hostname = hostname
		var root yaml.Node
		if err := root.Encode(cfg); err != nil {
			return err
		}
		applyCaddyComments(&root)
		applyStickyHeaderComment(&root)
		data, err := yaml.Marshal(&root)
		if err != nil {
			return err
		}
		return writeConfigAtomic(target, data)
	}
	if readErr != nil {
		return readErr
	}

	// Merge path: parse the current file into a Node tree and set only
	// caddy.hostname, so comments and unknown/foreign keys are preserved.
	var root yaml.Node
	if err := yaml.Unmarshal(current, &root); err != nil {
		return err
	}
	if err := setCaddyHostnameNode(&root, hostname); err != nil {
		return err
	}
	data, err := yaml.Marshal(&root)
	if err != nil {
		return err
	}

	// Back up the CURRENT on-disk bytes (0600) BEFORE overwriting, so a
	// failure or a bad merge is recoverable and the backup never leaks a hash.
	if err := writeConfigAtomic(target+".bak", current); err != nil {
		return err
	}
	return writeConfigAtomic(target, data)
}

// setCaddyHostnameNode mutates a parsed config Node tree in place so that
// caddy.hostname equals hostname, touching nothing else. Mirrors
// setCaddyDomainNode exactly -- see its comment for the empty-caddy-block and
// non-mapping-caddy edge cases -- only the target key differs.
func setCaddyHostnameNode(doc *yaml.Node, hostname string) error {
	root := documentRootMapping(doc)
	caddy := mappingValueNode(root, "caddy")
	switch {
	case caddy == nil:
		caddy = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "caddy"},
			caddy,
		)
	case caddy.Kind != yaml.MappingNode:
		// An empty `caddy:` block parses to a null scalar -- convert it in
		// place to an empty mapping so the hostname key has somewhere to land.
		// Any non-null, non-mapping value is malformed; refuse rather than
		// silently overwrite whatever the user put there.
		if caddy.Kind == yaml.ScalarNode && (caddy.Tag == "!!null" || (caddy.Tag == "" && caddy.Value == "")) {
			caddy.Kind = yaml.MappingNode
			caddy.Tag = "!!map"
			caddy.Value = ""
			caddy.Content = nil
		} else {
			return fmt.Errorf("config: caddy is not a mapping (found %s); refusing to overwrite it", caddy.Tag)
		}
	}
	if v := mappingValueNode(caddy, "hostname"); v != nil {
		// Update in place; reset Style so a real hostname renders plain the
		// way an encoded struct would, rather than inheriting a quoted style.
		v.Kind = yaml.ScalarNode
		v.Tag = "!!str"
		v.Value = hostname
		v.Style = 0
	} else {
		caddy.Content = append(caddy.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "hostname"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: hostname},
		)
	}
	applyCaddyComments(root)
	return nil
}

// documentRootMapping returns the mapping node setCaddyDomainNode should mutate:
// the content of a DocumentNode (the normal yaml.Unmarshal shape), a bare
// MappingNode as-is, or -- for an empty/whitespace-only file that parsed to a
// null/zero node -- a freshly initialized empty mapping installed as the tree's
// content so the caddy block has somewhere to land.
func documentRootMapping(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode {
		if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
			m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			doc.Content = []*yaml.Node{m}
			return m
		}
		return doc.Content[0]
	}
	if doc.Kind != yaml.MappingNode {
		doc.Kind = yaml.MappingNode
		doc.Tag = "!!map"
		doc.Content = nil
	}
	return doc
}

// maxSymlinkHops bounds the manual chain-walk in resolveSaveTarget's
// dangling-symlink fallback, matching typical kernel symlink-loop limits. It
// exists so a genuine loop (a -> b -> a) errors out instead of looping
// forever or (worse) getting silently truncated at an arbitrary intermediate
// link.
const maxSymlinkHops = 255

// resolveSaveTarget returns the path Save should actually write to. For a
// plain file or a not-yet-existing path, that's path itself -- preserving
// Save's pre-3f5t behavior exactly. If path is a symlink, it resolves to the
// link's real target so the atomic rename lands there instead of replacing
// the symlink with a regular file (see the symlink paragraph on Save's doc
// comment).
func resolveSaveTarget(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return path, nil
		}
		return "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return path, nil
	}
	if target, err := filepath.EvalSymlinks(path); err == nil {
		return target, nil
	}
	// EvalSymlinks failed -- most likely a dangling symlink chain (the
	// eventual target doesn't exist yet, e.g. a fresh dotfiles checkout) or
	// a symlink loop. Walk the chain by hand, one hop at a time, stopping at
	// the first component that either doesn't exist (that's the intended
	// save target -- and, for a multi-hop chain like
	// config.yaml -> second-link -> missing.yaml, that's missing.yaml, not
	// second-link) or isn't a symlink (a real file/dir to write through).
	// roborev kg6f: a single-hop fallback here renamed over an intermediate
	// symlink instead of resolving through it, and replaced a symlink loop
	// with a plain file instead of erroring.
	current := path
	for hop := 0; hop < maxSymlinkHops; hop++ {
		info, err := os.Lstat(current)
		if err != nil {
			if os.IsNotExist(err) {
				return current, nil
			}
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return current, nil
		}
		link, err := os.Readlink(current)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(current), link)
		}
		current = link
	}
	return "", fmt.Errorf("resolveSaveTarget: too many levels of symbolic links: %s", path)
}

// applyCaddyComments sets the explanatory head comments on the caddy:
// block's keys, matching mg's plan-review decision on the exact text.
// These strings are constants tailport owns (not user data), so Save
// re-applies them on every write, which is what makes them durable across
// saves that touch fields outside the caddy block.
func applyCaddyComments(root *yaml.Node) {
	caddy := mappingValueNode(root, "caddy")
	if caddy == nil {
		return
	}
	setKeyHeadComment(caddy, "hostname",
		"Tailnet machine name of the Caddy edge node; tailport reaches its admin\n"+
			"API here. Use the short name, not an FQDN. Without MagicDNS (see\n"+
			"tailnet.addressing) it is looked up in `tailscale status`, not DNS.")
	setKeyHeadComment(caddy, "domain",
		"\nPublic base domain used to build publish hostnames. Point its DNS\n"+
			"(typically a wildcard) at the public Caddy edge before publishing.")
	setKeyHeadComment(caddy, "server_name",
		"\nName of the shared Caddy JSON HTTP server under apps.http.servers.\n"+
			"Every tailport computer publishing through this same Caddy edge must\n"+
			"use the same value; this does not identify the source computer.")
	setKeyHeadComment(caddy, "admin_port",
		"\nPort of the Caddy admin API on the edge (reachable tailnet-only).")
	setKeyHeadComment(caddy, "silent_republish",
		"\nSkip the y/n confirm when re-publishing a port already published\n"+
			"earlier this session (remembered hostname + auth). First publish\n"+
			"always confirms. Default false (confirm shown).")
}

// applyCloudflaredComments sets the explanatory head comments on the
// cloudflared: key itself and its block's keys. Like applyCaddyComments,
// these strings are constants tailport owns (not user data), so Save
// re-applies them on every write, which is what makes them durable across
// saves that touch fields outside the cloudflared block. Domain gets no
// comment here (kata p7c5): it's ignored now, and omitempty means Save just
// drops it -- see CloudflaredConfig.Domain's doc comment.
func applyCloudflaredComments(root *yaml.Node) {
	// A short pointer to where a NAMED tunnel is actually configured, since
	// that isn't in this block at all -- see PortMeta.Cloudflare.
	setKeyHeadComment(root, "cloudflared",
		"\nCloudflare Tunnel settings for the o/O keys. To bind a NAMED tunnel to\n"+
			"a port, add its own cloudflare: {tunnel, hostname} under that port in\n"+
			"the ports: block above -- see the README's \"Tunnelling to the public\n"+
			"internet (Cloudflare Tunnel)\" section.")
	cf := mappingValueNode(root, "cloudflared")
	if cf == nil {
		return
	}
	setKeyHeadComment(cf, "binary",
		"Optional path to the cloudflared executable. Blank means tailport\nlooks up `cloudflared` on $PATH.")
}

// applyServeComments sets the explanatory head comments on the serve: key and
// its auto_pause knob (kata 9p43), re-applied on every Save like the
// other blocks' comments.
func applyServeComments(root *yaml.Node) {
	setKeyHeadComment(root, "serve",
		"\nServe housekeeping. A forward with nothing listening behind it still\n"+
			"holds the port on the tailnet IPs, so a wildcard bind there fails\n"+
			"with EADDRINUSE.")
	serve := mappingValueNode(root, "serve")
	if serve == nil {
		return
	}
	setKeyHeadComment(serve, "auto_pause",
		"Pause a dangling forward (served, nothing listening) once it has been\n"+
			"dangling this long without a break: the forward is removed, and\n"+
			"restored when the same app (binary + working dir) listens again. A Go\n"+
			"duration (5s, 2m), or 0 / off to disable. Per-port override:\n"+
			"ports.<n>.auto_pause. Never touches :22, locked ports, or ports with\n"+
			"funnel, publish or a tunnel. Default 5s.")
}

// applyTailnetComments sets the explanatory head comments on the tailnet: key
// and its addressing knob (kata e055), re-applied on every Save like the other
// blocks' comments.
func applyTailnetComments(root *yaml.Node) {
	setKeyHeadComment(root, "tailnet",
		"\nTailnet-wide settings.")
	tn := mappingValueNode(root, "tailnet")
	if tn == nil {
		return
	}
	setKeyHeadComment(tn, "addressing",
		"How tailport reaches other tailnet machines for Caddy edge publishing\n"+
			"(the edge's admin API, and the edge's hop back to this machine):\n"+
			"auto uses MagicDNS names when the tailnet has MagicDNS on and tailnet\n"+
			"IPs when it is off; magicdns always uses names; ip always uses IPs.\n"+
			"Names survive a tailnet rename; an IP changes if a machine is removed\n"+
			"and re-added. Default auto.")
}

// applyLANComments sets the explanatory head comments on the lan: key and its
// addressing knob (kata 8tvd), re-applied on every Save.
func applyLANComments(root *yaml.Node) {
	setKeyHeadComment(root, "lan",
		"\nLocal-network settings.")
	l := mappingValueNode(root, "lan")
	if l == nil {
		return
	}
	setKeyHeadComment(l, "addressing",
		"How the LAN route of a port bound to every interface (0.0.0.0 / ::)\n"+
			"is shown: auto uses http://<name>.local when this machine's mDNS\n"+
			"responder (avahi, Bonjour) answers for it, else the LAN IP; mdns\n"+
			"always shows the name (with a hint when nothing answers); ip always\n"+
			"shows the IP; off hides that row. A port bound to one specific LAN\n"+
			"IP keeps its row. tailport sees the bind, not your host firewall.\n"+
			"Default auto.")
}

// applyKillComments sets the explanatory head comments on the kill: key and
// its enabled knob (kata q1cy), re-applied on every Save like the other
// blocks' comments.
func applyKillComments(root *yaml.Node) {
	setKeyHeadComment(root, "kill",
		"\nIn-app process kill (the ctrl+k key). Off unless you opt in.")
	k := mappingValueNode(root, "kill")
	if k == nil {
		return
	}
	setKeyHeadComment(k, "enabled",
		"When true, ctrl+k on a port asks for a confirm, then sends SIGTERM (y)\n"+
			"or SIGKILL (!) to the process that owns it, re-checked against a fresh\n"+
			"scan first. :22, locked ports and tailport itself are always refused.\n"+
			"Default false (ctrl+k does nothing).")
}

// applyStickyHeaderComment sets the explanatory head comment on the
// TOP-LEVEL sticky_header key (kata k4cj) -- unlike applyCaddyComments/
// applyCloudflaredComments, which comment keys INSIDE a nested block,
// sticky_header sits directly on root, so this is called with the SAME root
// the caddy/cloudflared helpers are (see Save, WriteDefault via Save, and the
// no-existing-file branches of SaveCaddyDomain/SaveCaddyHostname). Like those
// helpers, the comment text is a constant tailport owns, re-applied on every
// write so it survives saves that touch unrelated fields.
func applyStickyHeaderComment(root *yaml.Node) {
	setKeyHeadComment(root, "sticky_header",
		"Pins the top-clipped service's header row at the top of the single-\n"+
			"column list, so a route sitting at the very top of the viewport\n"+
			"always shows which service it belongs to. Set to false for the plain\n"+
			"per-route scroll (no pinned header, today's classic behavior).\n"+
			"Default true.")
}

// mappingValueNode returns the value node for key within mapping node m, or
// nil if m isn't a mapping node or doesn't contain key.
func mappingValueNode(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// setKeyHeadComment sets the HeadComment on key's key-node within mapping
// node m. In yaml.v3, a head comment on a mapping pair attaches to the key
// node, not the value node.
func setKeyHeadComment(m *yaml.Node, key, comment string) {
	if m == nil || m.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i].HeadComment = comment
			return
		}
	}
}

// WriteDefault writes the default config to disk if no config exists yet,
// at the location override resolves to (see Path).
func WriteDefault(override string) error {
	path, err := Path(override)
	if err != nil {
		return err
	}
	if _, err := os.Stat(path); err == nil {
		return nil // already exists, don't clobber
	}
	d := Default()
	d.path = path
	return d.Save()
}
