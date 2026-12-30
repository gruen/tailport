package ui

import (
	"strings"
	"testing"

	"github.com/gruen/tailport/internal/config"
	"github.com/gruen/tailport/internal/portscan"
)

// Kata 8tvd: LAN routes for wildcard binds, lan.addressing.

func kinds(rs []route) []routeKind {
	var k []routeKind
	for _, r := range rs {
		k = append(k, r.kind)
	}
	return k
}

func TestRoutesForLAN(t *testing.T) {
	const ip, name = "192.168.1.224", "lysander.local"
	wild := func(l lanInfo) serviceState {
		return serviceState{port: 8080, bindScope: portscan.ScopeWildcard, listening: true, host: "host", lan: l}
	}
	cases := []struct {
		name     string
		s        serviceState
		kinds    []routeKind
		lanURL   string
		wantHint bool
	}{
		{"wildcard auto, no responder: IP", wild(lanInfo{mode: config.LANAuto, ip: ip, name: name}),
			[]routeKind{routeLocalhost, routeLAN, routeTailnet}, "http://" + ip + ":8080", false},
		{"wildcard auto, responder: name", wild(lanInfo{mode: config.LANAuto, ip: ip, name: name, answered: true}),
			[]routeKind{routeLocalhost, routeLAN, routeTailnet}, "http://" + name + ":8080", false},
		{"wildcard unset mode reads as auto", wild(lanInfo{ip: ip, name: name, answered: true}),
			[]routeKind{routeLocalhost, routeLAN, routeTailnet}, "http://" + name + ":8080", false},
		{"wildcard ip", wild(lanInfo{mode: config.LANIP, ip: ip, name: name, answered: true}),
			[]routeKind{routeLocalhost, routeLAN, routeTailnet}, "http://" + ip + ":8080", false},
		{"wildcard mdns, no responder: name + hint", wild(lanInfo{mode: config.LANMDNS, ip: ip, name: name}),
			[]routeKind{routeLocalhost, routeLAN, routeTailnet}, "http://" + name + ":8080", true},
		{"wildcard mdns, responder: name, no hint", wild(lanInfo{mode: config.LANMDNS, ip: ip, name: name, answered: true}),
			[]routeKind{routeLocalhost, routeLAN, routeTailnet}, "http://" + name + ":8080", false},
		{"wildcard off: row hidden", wild(lanInfo{mode: config.LANOff, ip: ip, name: name, answered: true}),
			[]routeKind{routeLocalhost, routeTailnet}, "", false},
		{"wildcard, no LAN address: no row", wild(lanInfo{mode: config.LANAuto}),
			[]routeKind{routeLocalhost, routeTailnet}, "", false},
		{"LAN bind == resolved IP: name", serviceState{port: 8080, bindScope: portscan.ScopeLAN, bindHost: ip, listening: true,
			lan: lanInfo{mode: config.LANAuto, ip: ip, name: name, answered: true}},
			[]routeKind{routeLAN}, "http://" + name + ":8080", false},
		{"LAN bind on another IP: keeps IP", serviceState{port: 8080, bindScope: portscan.ScopeLAN, bindHost: "192.168.1.99", listening: true,
			lan: lanInfo{mode: config.LANMDNS, ip: ip, name: name, answered: true}},
			[]routeKind{routeLAN}, "http://192.168.1.99:8080", false},
		{"LAN bind keeps its row under off", serviceState{port: 8080, bindScope: portscan.ScopeLAN, bindHost: ip, listening: true,
			lan: lanInfo{mode: config.LANOff, ip: ip, name: name, answered: true}},
			[]routeKind{routeLAN}, "http://" + ip + ":8080", false},
		{"LAN bind, nothing resolved: IP", serviceState{port: 8080, bindScope: portscan.ScopeLAN, bindHost: ip, listening: true},
			[]routeKind{routeLAN}, "http://" + ip + ":8080", false},
		{"loopback bind gets no LAN row", serviceState{port: 8080, bindScope: portscan.ScopeLoopback, listening: true, host: "host",
			lan: lanInfo{mode: config.LANAuto, ip: ip}},
			[]routeKind{routeLocalhost}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rs := routesFor(tc.s)
			if got := kinds(rs); len(got) != len(tc.kinds) {
				t.Fatalf("kinds = %v, want %v", got, tc.kinds)
			} else {
				for i := range got {
					if got[i] != tc.kinds[i] {
						t.Fatalf("kinds = %v, want %v", got, tc.kinds)
					}
				}
			}
			for _, r := range rs {
				if r.kind == routeLAN && (r.url != tc.lanURL || r.needsMDNS != tc.wantHint) {
					t.Errorf("LAN route = %q hint=%v, want %q hint=%v", r.url, r.needsMDNS, tc.lanURL, tc.wantHint)
				}
			}
		})
	}
}

func TestNeedsMDNSHintRendersAndFits(t *testing.T) {
	r := route{kind: routeLAN, url: "http://lysander.local:8080", needsMDNS: true}
	mk := func(w int) []string {
		return blockLines(t, blockInput{port: 8080, name: "web", routes: []route{r}, selectedRoute: -1, copiedRoute: -1, width: w})
	}
	if wide := mk(120)[1]; !strings.Contains(wide, needsMDNSHint) {
		t.Errorf("wide: %q", wide)
	}
	if short := mk(64)[1]; !strings.Contains(short, needsMDNSHintShort) || strings.Contains(short, needsMDNSHint) {
		t.Errorf("narrow: %q", short)
	}
	for _, w := range []int{30, 44, 80} {
		for _, l := range mk(w) {
			if len([]rune(l)) > w {
				t.Errorf("width %d: %q overflows", w, l)
			}
		}
	}
}

// lanMsg lands in the cache and rebuilds rows; an unchanged keep does not.
func TestLanMsgUpdatesModel(t *testing.T) {
	m := New(config.Config{})
	m = mustUpdate(t, m, lanMsg{ip: "192.168.1.224", name: "x.local", answered: true})
	if m.lanIP != "192.168.1.224" || m.lanName != "x.local" || !m.lanAnswered {
		t.Fatalf("%+v", m.lanInfo())
	}
	m = mustUpdate(t, m, lanMsg{ip: "192.168.1.224", keep: true})
	if m.lanName != "x.local" || !m.lanAnswered {
		t.Fatalf("keep dropped the cache: %+v", m.lanInfo())
	}
	m = mustUpdate(t, m, lanMsg{ip: ""})
	if m.lanIP != "" || m.lanName != "" {
		t.Fatalf("lost address not cleared: %+v", m.lanInfo())
	}
}
