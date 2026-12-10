package config

import (
	"os"
	"strings"
	"testing"
)

// TestKillEnabledRoundTrip (kata q1cy): kill.enabled defaults false, is written
// (with its explanatory comment) on every Save, and persists once opted in.
func TestKillEnabledRoundTrip(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if Default().Kill.Enabled {
		t.Fatal("Default().Kill.Enabled = true, want false (safe default)")
	}
	path, err := Path("")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Default()
	cfg.path = path
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"kill:", "enabled: false", "ctrl+k"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("saved config missing %q:\n%s", want, data)
		}
	}
	cfg.Kill.Enabled = true
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Kill.Enabled {
		t.Error("Load().Kill.Enabled = false after saving true")
	}
}
