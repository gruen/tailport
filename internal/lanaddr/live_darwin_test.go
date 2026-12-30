//go:build darwin

package lanaddr

import (
	"os/exec"
	"strings"
	"testing"
)

// TestLiveDarwinName runs the real scutil and interface picker on a Mac (the
// darwin-tests CI runner; kata 8tvd). The unit tests seam both out, so this is
// the only check that macOS really answers `scutil --get LocalHostName` the way
// Lookup expects, and that the picker finds a LAN address on real interfaces.
func TestLiveDarwinName(t *testing.T) {
	ip := Primary()
	t.Logf("Primary() = %q", ip)

	out, err := exec.Command("scutil", "--get", "LocalHostName").CombinedOutput()
	if err != nil {
		t.Skipf("scutil --get LocalHostName: %v (%s); this Mac has no LocalHostName", err, strings.TrimSpace(string(out)))
	}
	want := strings.TrimSpace(string(out)) + ".local"

	n := Lookup(ip)
	t.Logf("Lookup(%q) = %+v", ip, n)
	if !n.Answered || n.Host != want {
		t.Fatalf("Lookup = %+v, want {Host:%q Answered:true}", n, want)
	}
	if ip == "" {
		t.Error("Primary() found no LAN address on a Mac with a LocalHostName; check the interface filter against `ifconfig`")
	}
}
