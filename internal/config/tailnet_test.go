package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Kata e055: the top-level tailnet.addressing knob (auto | magicdns | ip).

// TestParseAddressing pins the accepted spellings and the fall-back: blank is
// the auto default, case and surrounding space don't matter, and anything else
// is auto with ok=false (the README's "unknown value falls back to auto" claim).
func TestParseAddressing(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Addressing
		ok   bool
	}{
		{"", AddressingAuto, true},
		{"  ", AddressingAuto, true},
		{"auto", AddressingAuto, true},
		{"AUTO", AddressingAuto, true},
		{"magicdns", AddressingMagicDNS, true},
		{" MagicDNS ", AddressingMagicDNS, true},
		{"ip", AddressingIP, true},
		{"IP", AddressingIP, true},
		{"ipv4", AddressingAuto, false},
		{"dns", AddressingAuto, false},
		{"names", AddressingAuto, false},
	} {
		got, ok := ParseAddressing(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseAddressing(%q) = %q,%v want %q,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// TestAddressingResolve pins the one effective-addressing decision: auto
// prefers MagicDNS names (on, or not reported) and uses tailnet IPs only on a
// tailnet that positively reports MagicDNS off; magicdns and ip are fixed
// regardless of detection. The result is never auto.
func TestAddressingResolve(t *testing.T) {
	for _, tc := range []struct {
		knob            Addressing
		magicDNS, known bool
		want            Addressing
	}{
		{AddressingAuto, true, true, AddressingMagicDNS},
		{AddressingAuto, false, true, AddressingIP},
		{AddressingAuto, false, false, AddressingMagicDNS}, // not reported: keep names
		{AddressingMagicDNS, false, true, AddressingMagicDNS},
		{AddressingMagicDNS, true, true, AddressingMagicDNS},
		{AddressingIP, true, true, AddressingIP},
		{AddressingIP, false, false, AddressingIP},
		{"", false, true, AddressingIP}, // a zero knob behaves as auto
	} {
		if got := tc.knob.Resolve(tc.magicDNS, tc.known); got != tc.want {
			t.Errorf("%q.Resolve(magicDNS=%v, known=%v) = %q, want %q", tc.knob, tc.magicDNS, tc.known, got, tc.want)
		}
	}
}

// TestAddressingWarnings: an unrecognized value is reported once, names the
// bad value, says it is using auto -- and TailnetAddressing really does use
// auto for it. Valid values (and the default) warn about nothing.
func TestAddressingWarnings(t *testing.T) {
	bad := Config{Tailnet: TailnetConfig{Addressing: "dns-please"}}
	w := bad.AddressingWarnings()
	if len(w) != 1 || !strings.Contains(w[0], `tailnet.addressing "dns-please"`) || !strings.Contains(w[0], "using auto") {
		t.Fatalf("warnings = %q", w)
	}
	if got := bad.TailnetAddressing(); got != AddressingAuto {
		t.Errorf("TailnetAddressing() for a bad value = %q, want auto", got)
	}
	// The fallback is really auto: it still follows MagicDNS detection.
	if got := bad.TailnetAddressing().Resolve(false, true); got != AddressingIP {
		t.Errorf("bad value with MagicDNS off resolved to %q, want ip (auto's choice)", got)
	}
	for _, v := range []string{"", "auto", "magicdns", "ip"} {
		if got := (Config{Tailnet: TailnetConfig{Addressing: v}}).AddressingWarnings(); len(got) != 0 {
			t.Errorf("addressing %q warned: %q", v, got)
		}
	}
}

// TestTailnetBlockDefaultAndComment: a pre-e055 file (no tailnet: block) loads
// as auto and gains the commented block on its next Save; the comments survive
// a second save byte for byte.
func TestTailnetBlockDefaultAndComment(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("ports: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tailnet.Addressing != "auto" {
		t.Fatalf("missing block should default to auto, got %q", cfg.Tailnet.Addressing)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	out := string(b)
	for _, want := range []string{
		"tailnet:",
		"addressing: auto",
		"# Tailnet-wide settings.",
		"auto uses MagicDNS names when the tailnet has MagicDNS on and tailnet",
		"magicdns always uses names; ip always uses IPs.",
		"Default auto.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("saved config missing %q:\n%s", want, out)
		}
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	b2, _ := os.ReadFile(path)
	if string(b2) != out {
		t.Errorf("second save changed the file:\n%s\n---\n%s", out, b2)
	}
}

// TestFreshSeedIncludesTailnetBlock: the first-run seed carries the knob with
// its default and description, like the other always-present blocks.
func TestFreshSeedIncludesTailnetBlock(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := WriteDefault(""); err != nil {
		t.Fatal(err)
	}
	path, err := Path("")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"tailnet:", "addressing: auto", "How tailport reaches other tailnet machines"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("seeded config missing %q:\n%s", want, raw)
		}
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TailnetAddressing() != AddressingAuto {
		t.Errorf("seeded TailnetAddressing() = %q, want auto", cfg.TailnetAddressing())
	}
}

// TestReadmeTailnetBlockMatchesSeed pins the README's "Tailnet addressing"
// YAML block to what tailport actually writes ("Docs stay honest": a
// structured doc surface checked against the code), so the knob's documented
// values and description can't drift from the seeded comment.
func TestReadmeTailnetBlockMatchesSeed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := WriteDefault(""); err != nil {
		t.Fatal(err)
	}
	path, _ := Path("")
	seed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The seeded tailnet: block, from its key line through the addressing value.
	s := string(seed)
	start := strings.Index(s, "\ntailnet:\n")
	end := strings.Index(s, "addressing: auto\n")
	if start < 0 || end < start {
		t.Fatalf("seed has no tailnet block:\n%s", s)
	}
	block := s[start+1 : end+len("addressing: auto\n")]
	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "```yaml\n"+block+"```") {
		t.Errorf("README's tailnet block differs from the seeded config; want exactly:\n%s", block)
	}
}

// TestTailnetAddressingRoundTrip: a hand-set value (in any case) survives a
// Load/Save/Load cycle verbatim and parses to the right mode.
func TestTailnetAddressingRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("tailnet:\n  addressing: IP\nports: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TailnetAddressing() != AddressingIP {
		t.Fatalf("loaded TailnetAddressing() = %q, want ip", cfg.TailnetAddressing())
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.Tailnet.Addressing != "IP" || again.TailnetAddressing() != AddressingIP {
		t.Errorf("round trip: %q / %q, want the value kept verbatim and parsed as ip", again.Tailnet.Addressing, again.TailnetAddressing())
	}
}
