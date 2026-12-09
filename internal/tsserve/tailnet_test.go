package tsserve

import (
	"strings"
	"testing"
)

// statusFixture is a trimmed `tailscale status --json` in the shape confirmed
// live for kata e055 (tailscaled 1.102.4): CurrentTailnet.MagicDNSEnabled,
// Self.DNSName / TailscaleIPs ([ipv4, ipv6]) and Peer[*].DNSName /
// TailscaleIPs. Peer map keys are node keys, deliberately out of name order.
const statusFixture = `{
  "Self": {"DNSName": "dev-box.tail1234.ts.net.", "TailscaleIPs": ["100.64.0.9", "fd7a:115c:a1e0::9"]},
  "CurrentTailnet": {"Name": "example.com", "MagicDNSSuffix": "tail1234.ts.net", "MagicDNSEnabled": %s},
  "Peer": {
    "nodekey:bbbb": {"DNSName": "caddy.tail1234.ts.net.", "TailscaleIPs": ["100.64.0.2", "fd7a:115c:a1e0::2"]},
    "nodekey:aaaa": {"DNSName": "other-box.tail1234.ts.net.", "TailscaleIPs": ["fd7a:115c:a1e0::3", "100.64.0.3"]},
    "nodekey:cccc": {"DNSName": "v6only.tail1234.ts.net.", "TailscaleIPs": ["fd7a:115c:a1e0::4"]},
    "nodekey:dddd": {"DNSName": "shared.other-tailnet.ts.net.", "TailscaleIPs": ["100.100.1.1"]},
    "nodekey:eeee": {"DNSName": "", "TailscaleIPs": ["100.64.0.99"]}
  }
}`

func TestParseTailnet(t *testing.T) {
	for _, tc := range []struct {
		flag         string
		magic, known bool
	}{
		{"true", true, true},
		{"false", false, true},
	} {
		tn, err := parseTailnet([]byte(strings.Replace(statusFixture, "%s", tc.flag, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if tn.MagicDNS != tc.magic || tn.MagicDNSKnown != tc.known {
			t.Errorf("MagicDNSEnabled=%s: got MagicDNS=%v known=%v", tc.flag, tn.MagicDNS, tn.MagicDNSKnown)
		}
		if tn.FQDN != "dev-box.tail1234.ts.net" {
			t.Errorf("FQDN = %q", tn.FQDN)
		}
		if tn.SelfIPv4 != "100.64.0.9" {
			t.Errorf("SelfIPv4 = %q, want the IPv4 entry", tn.SelfIPv4)
		}
		// Sorted by node key, nameless peers dropped.
		var names []string
		for _, p := range tn.Peers {
			names = append(names, p.Name+"="+p.IPv4)
		}
		if got := strings.Join(names, ","); got != "other-box=100.64.0.3,caddy=100.64.0.2,v6only=,shared=100.100.1.1" {
			t.Errorf("peers = %s", got)
		}
	}
}

// TestParseTailnetMagicDNSUnreported: a status without CurrentTailnet (or
// without the flag in it) reports MagicDNSKnown=false, which
// config.Addressing.Resolve treats as "keep names".
func TestParseTailnetMagicDNSUnreported(t *testing.T) {
	for _, raw := range []string{
		`{"Self": {"DNSName": "a.t.ts.net."}}`,
		`{"Self": {"DNSName": "a.t.ts.net."}, "CurrentTailnet": {"MagicDNSSuffix": "t.ts.net"}}`,
	} {
		tn, err := parseTailnet([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if tn.MagicDNSKnown || tn.MagicDNS {
			t.Errorf("%s: MagicDNS=%v known=%v, want both false", raw, tn.MagicDNS, tn.MagicDNSKnown)
		}
	}
	if _, err := parseTailnet([]byte("not json")); err == nil {
		t.Error("garbage status should be an error")
	}
}

// TestPeerIPv4 pins the edge lookup IP addressing uses for caddy.hostname:
// first-label match, case-insensitive, own tailnet only, IPv4 only, and a
// miss names the machine name it looked for.
func TestPeerIPv4(t *testing.T) {
	tn, err := parseTailnet([]byte(strings.Replace(statusFixture, "%s", "false", 1)))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, want string }{
		{"caddy", "100.64.0.2"},
		{"CADDY", "100.64.0.2"},
		{" caddy ", "100.64.0.2"},
		{"other-box", "100.64.0.3"}, // IPv4 listed second still found
	} {
		got, err := tn.PeerIPv4(tc.name)
		if err != nil || got != tc.want {
			t.Errorf("PeerIPv4(%q) = %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	for _, tc := range []struct{ name, wantErr string }{
		{"nope", `"nope" is not a machine on this tailnet`},
		{"caddy.tail1234.ts.net", `"caddy.tail1234.ts.net" is not a machine on this tailnet`}, // an FQDN is not a short name
		{"v6only", `"v6only" has no tailnet IPv4 address`},
		// A node shared in from ANOTHER tailnet is not ours, even by short name.
		{"shared", `"shared" is not a machine on this tailnet`},
	} {
		got, err := tn.PeerIPv4(tc.name)
		if err == nil || got != "" || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("PeerIPv4(%q) = %q, %v; want error containing %q", tc.name, got, err, tc.wantErr)
		}
	}
}

func TestShortName(t *testing.T) {
	for in, want := range map[string]string{
		"host.tailnet.ts.net.": "host",
		"host.tailnet.ts.net":  "host",
		"host":                 "host",
		"":                     "",
	} {
		if got := ShortName(in); got != want {
			t.Errorf("ShortName(%q) = %q, want %q", in, got, want)
		}
	}
}
