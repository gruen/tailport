package statusreport

import (
	"strings"
	"testing"

	"github.com/gruen/tailport/internal/config"
	"github.com/gruen/tailport/internal/portscan"
)

// Kata 690y: under IP addressing a ModeTailnet row shows the tailnet IPv4 URL,
// a ModeServe row keeps the name URL (serve 404s an IP Host) and is flagged
// NeedsDNS; name mode (and an unknown IPv4) is byte-for-byte unchanged.
func TestBuildAddressedTailnetURLs(t *testing.T) {
	ports := []portscan.Port{
		{Number: 3000, Process: "served", BindScope: portscan.ScopeLoopback},
		{Number: 4000, Process: "bound", BindScope: portscan.ScopeTailnet},
	}
	build := func(a TailnetAddr) map[int]Row {
		out := map[int]Row{}
		for _, r := range BuildAddressed(ports, []int{3000}, nil, nil, nil, "host-a", "host-a.x.ts.net", a) {
			out[r.Port] = r
		}
		return out
	}
	cases := []struct {
		name                 string
		addr                 TailnetAddr
		serveURL, tailnetURL string
		needsDNS             bool
	}{
		{"zero (Build)", TailnetAddr{}, "http://host-a:3000", "http://host-a:4000", false},
		{"magicdns", TailnetAddr{Addressing: config.AddressingMagicDNS, SelfIPv4: "100.64.0.9"}, "http://host-a:3000", "http://host-a:4000", false},
		{"ip", TailnetAddr{Addressing: config.AddressingIP, SelfIPv4: "100.64.0.9"}, "http://host-a:3000", "http://100.64.0.9:4000", true},
		{"ip, IPv4 unknown", TailnetAddr{Addressing: config.AddressingIP}, "http://host-a:3000", "http://host-a:4000", true},
	}
	for _, tc := range cases {
		got := build(tc.addr)
		if r := got[3000]; r.Mode != ModeServe || r.URL != tc.serveURL || r.NeedsDNS != tc.needsDNS {
			t.Errorf("%s: serve row = %+v, want URL %q NeedsDNS %v", tc.name, r, tc.serveURL, tc.needsDNS)
		}
		if r := got[4000]; r.Mode != ModeTailnet || r.URL != tc.tailnetURL || r.NeedsDNS {
			t.Errorf("%s: tailnet row = %+v, want URL %q", tc.name, r, tc.tailnetURL)
		}
	}
	// Build is exactly BuildAddressed with the zero value.
	a := Build(ports, []int{3000}, nil, nil, nil, "host-a", "f")
	b := BuildAddressed(ports, []int{3000}, nil, nil, nil, "host-a", "f", TailnetAddr{})
	if len(a) != len(b) || a[0] != b[0] || a[1] != b[1] {
		t.Errorf("Build != BuildAddressed(zero): %+v vs %+v", a, b)
	}
}

// The table note appears only when a serve row needs DNS.
func TestWriteTableNeedsDNSNote(t *testing.T) {
	var with, without strings.Builder
	WriteTable(&with, []Row{{Port: 1, Mode: ModeServe, URL: "http://h:1", NeedsDNS: true}})
	WriteTable(&without, []Row{{Port: 1, Mode: ModeServe, URL: "http://h:1"}})
	if !strings.Contains(with.String(), NeedsDNSNote) {
		t.Errorf("IP-mode serve table lacks the DNS note:\n%s", with.String())
	}
	if strings.Contains(without.String(), "needs DNS") {
		t.Errorf("name-mode table must not carry the note:\n%s", without.String())
	}
}
