package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Kata 8tvd: the lan.addressing knob (auto | mdns | ip | off).

func TestParseLANAddressing(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want LANAddressing
		ok   bool
	}{
		{"", LANAuto, true}, {" AUTO ", LANAuto, true}, {"mdns", LANMDNS, true},
		{"IP", LANIP, true}, {"Off", LANOff, true}, {"avahi", LANAuto, false},
		{"false", LANAuto, false},
	} {
		got, ok := ParseLANAddressing(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseLANAddressing(%q) = %q,%v want %q,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	if w := (Config{LAN: LANConfig{Addressing: "bogus"}}).LANAddressingWarnings(); len(w) != 1 {
		t.Errorf("want one warning, got %v", w)
	}
	if w := (Config{LAN: LANConfig{Addressing: "off"}}).LANAddressingWarnings(); len(w) != 0 {
		t.Errorf("unexpected warning %v", w)
	}
}

func TestLANURLHost(t *testing.T) {
	const ip, name = "192.168.1.224", "lysander.local"
	for _, tc := range []struct {
		a        LANAddressing
		bind     string
		name     string
		answered bool
		host     string
		hint     bool
	}{
		{LANAuto, ip, name, true, name, false},
		{LANAuto, ip, name, false, ip, false}, // no responder: IP, no hint
		{LANAuto, ip, "", false, ip, false},
		{LANMDNS, ip, name, true, name, false},
		{LANMDNS, ip, name, false, name, true}, // name + hint
		{LANIP, ip, name, true, ip, false},
		{LANOff, ip, name, true, ip, false},
		{LANAuto, "192.168.1.99", name, true, "192.168.1.99", false}, // other LAN IP keeps IP
		{LANMDNS, "192.168.1.99", name, false, "192.168.1.99", false},
	} {
		h, hint := tc.a.LANURLHost(tc.bind, ip, tc.name, tc.answered)
		if h != tc.host || hint != tc.hint {
			t.Errorf("%q bind=%s name=%q answered=%v = %q,%v want %q,%v", tc.a, tc.bind, tc.name, tc.answered, h, hint, tc.host, tc.hint)
		}
	}
}

func TestLANBlockDefaultCommentAndRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("ports: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LAN.Addressing != "auto" || cfg.LANAddressing() != LANAuto {
		t.Fatalf("default = %q", cfg.LAN.Addressing)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	out := string(b)
	for _, want := range []string{"lan:", "addressing: auto", "# Local-network settings.", "off hides that row", "Default auto."} {
		if !strings.Contains(out, want) {
			t.Errorf("saved config missing %q:\n%s", want, out)
		}
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	if b2, _ := os.ReadFile(path); string(b2) != out {
		t.Errorf("second save changed the file")
	}
	// A hand-set value survives Load/Save/Load verbatim.
	if err := os.WriteFile(path, []byte("lan:\n  addressing: OFF\nports: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c2, _ := Load(path)
	if c2.LANAddressing() != LANOff {
		t.Fatalf("got %q", c2.LANAddressing())
	}
	_ = c2.Save()
	c3, _ := Load(path)
	if c3.LAN.Addressing != "OFF" || c3.LANAddressing() != LANOff {
		t.Errorf("round trip: %q", c3.LAN.Addressing)
	}
}

func TestFreshSeedIncludesLANBlock(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := WriteDefault(""); err != nil {
		t.Fatal(err)
	}
	path, _ := Path("")
	raw, _ := os.ReadFile(path)
	for _, want := range []string{"lan:", "addressing: auto", "Local-network settings."} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("seed missing %q", want)
		}
	}
}

// TestReadmeLANBlockMatchesSeed pins the README's "LAN addressing" YAML block
// to what tailport writes ("Docs stay honest").
func TestReadmeLANBlockMatchesSeed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := WriteDefault(""); err != nil {
		t.Fatal(err)
	}
	path, _ := Path("")
	seed, _ := os.ReadFile(path)
	s := string(seed)
	start := strings.Index(s, "\nlan:\n")
	end := strings.Index(s[start+1:], "addressing: auto\n")
	if start < 0 || end < 0 {
		t.Fatalf("seed has no lan block:\n%s", s)
	}
	block := s[start+1 : start+1+end+len("addressing: auto\n")]
	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "```yaml\n"+block+"```") {
		t.Errorf("README's lan block differs from the seeded config; want exactly:\n%s", block)
	}
}
