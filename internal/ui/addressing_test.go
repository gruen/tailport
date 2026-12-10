package ui

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/gruen/tailport/internal/caddyedge"
	"github.com/gruen/tailport/internal/config"
	"github.com/gruen/tailport/internal/portscan"
	"github.com/gruen/tailport/internal/tsserve"
)

// Kata e055: Caddy edge publishing under tailnet.addressing.

// e055Tailnet is a status snapshot for this test machine (dev-box) on a
// tailnet whose edge is "caddy" at 100.64.0.2.
func e055Tailnet(magicDNS bool) tsserve.Tailnet {
	return tsserve.Tailnet{
		FQDN: "dev-box.tailnet.ts.net", MagicDNS: magicDNS, MagicDNSKnown: true, SelfIPv4: "100.64.0.9",
		Peers: []tsserve.TailnetPeer{{Name: "caddy", Domain: "tailnet.ts.net", IPv4: "100.64.0.2"}},
	}
}

// TestFqdnMsgResolvesAddressingOnce: the session's effective addressing is
// resolved once, from tailnet.addressing plus the MagicDNS flag in the same
// status read that carries the FQDN, and later status reads don't move it.
func TestFqdnMsgResolvesAddressingOnce(t *testing.T) {
	for _, tc := range []struct {
		knob     string
		magicDNS bool
		want     config.Addressing
	}{
		{"auto", true, config.AddressingMagicDNS},
		{"auto", false, config.AddressingIP},
		{"", false, config.AddressingIP},
		{"bogus", false, config.AddressingIP}, // an unknown value is auto
		{"magicdns", false, config.AddressingMagicDNS},
		{"ip", true, config.AddressingIP},
	} {
		m := New(config.Config{Tailnet: config.TailnetConfig{Addressing: tc.knob}})
		m = mustUpdate(t, m, fqdnMsg{fqdn: "dev-box.tailnet.ts.net", tailnet: e055Tailnet(tc.magicDNS)})
		if m.addressing != tc.want || m.useIPs() != (tc.want == config.AddressingIP) {
			t.Errorf("knob %q, MagicDNS %v: addressing = %q, want %q", tc.knob, tc.magicDNS, m.addressing, tc.want)
		}
		if m.tailnet.SelfIPv4 != "100.64.0.9" {
			t.Errorf("tailnet snapshot not kept: %+v", m.tailnet)
		}
		// Once per session: a later read reporting the opposite changes nothing.
		m = mustUpdate(t, m, fqdnMsg{fqdn: "dev-box.tailnet.ts.net", tailnet: e055Tailnet(!tc.magicDNS)})
		if m.addressing != tc.want {
			t.Errorf("knob %q: addressing moved to %q on a second status read", tc.knob, m.addressing)
		}
	}
	// No MagicDNS flag reported at all (older tailscaled): auto keeps names.
	m := New(config.Config{})
	m = mustUpdate(t, m, fqdnMsg{fqdn: "dev-box.tailnet.ts.net"})
	if m.useIPs() {
		t.Error("an unreported MagicDNS flag must keep MagicDNS names")
	}
}

// TestCaddyClientUnderAddressing: the TUI's edge client is the pre-e055 one by
// name under MagicDNS, and under IP addressing dials the edge peer's tailnet
// IP with Host: <caddy.hostname>:<admin_port>.
func TestCaddyClientUnderAddressing(t *testing.T) {
	m := newPublishModel(t, nil)
	m.tailnet = e055Tailnet(true)
	m.addressing = config.AddressingMagicDNS
	if c := m.caddyClient(); c.AdminURL != "http://caddy:2019" || c.AdminHost != "" || c.ServerName != "tailport" {
		t.Errorf("MagicDNS client = %+v", c)
	}
	m.addressing = config.AddressingIP
	if c := m.caddyClient(); c.AdminURL != "http://100.64.0.2:2019" || c.AdminHost != "caddy:2019" {
		t.Errorf("IP client = AdminURL %q AdminHost %q, want http://100.64.0.2:2019 / caddy:2019", c.AdminURL, c.AdminHost)
	}
}

// runForPublishDone executes cmd (and any batch it returns) until it yields a
// publishDoneMsg.
func runForPublishDone(t *testing.T, cmd tea.Cmd) publishDoneMsg {
	t.Helper()
	if cmd == nil {
		t.Fatal("no cmd to run")
	}
	switch msg := cmd().(type) {
	case publishDoneMsg:
		return msg
	case tea.BatchMsg:
		for _, c := range msg {
			if c == nil {
				continue
			}
			if d, ok := c().(publishDoneMsg); ok {
				return d
			}
		}
	}
	t.Fatal("cmd produced no publishDoneMsg")
	return publishDoneMsg{}
}

// TestPublishDialsByAddressing walks the real `d` flow to the edge in both
// modes: under MagicDNS the route dials dev-box:8080 exactly as before; under
// IP addressing it dials this machine's tailnet IPv4; in both the upstream
// Host is dev-box:8080 and the live route reads back as this machine's.
func TestPublishDialsByAddressing(t *testing.T) {
	for _, tc := range []struct {
		addressing config.Addressing
		wantDial   string
		wantCarry  string // pendingPublish.dial: "" = dial the label
	}{
		{config.AddressingMagicDNS, "dev-box:8080", ""},
		{"", "dev-box:8080", ""}, // unresolved yet: names
		{config.AddressingIP, "100.64.0.9:8080", "100.64.0.9"},
	} {
		fc := newFakeCaddy()
		srv := httptest.NewServer(fc)
		m := newPublishModel(t, srv)
		m.tailnet = e055Tailnet(tc.addressing != config.AddressingIP)
		m.addressing = tc.addressing

		m = mustUpdate(t, m, rkey("d"))
		m = mustUpdate(t, m, enterKey)  // accept the prefilled host
		m = mustUpdate(t, m, rkey("n")) // no auth
		res, cmd := m.Update(rkey("y"))
		m = res.(model)
		if m.pendingPublish.dial != tc.wantCarry {
			t.Errorf("%q: pendingPublish carries dial %q", tc.addressing, m.pendingPublish.dial)
		}
		if done := runForPublishDone(t, cmd); done.err != nil {
			t.Fatalf("%q: publish failed: %v", tc.addressing, done.err)
		}
		if len(fc.mutations) != 1 {
			t.Fatalf("%q: want one route written, got %d", tc.addressing, len(fc.mutations))
		}
		rt := fc.mutations[0]
		if got := routeDial(rt); got != tc.wantDial {
			t.Errorf("%q: dial = %q, want %q", tc.addressing, got, tc.wantDial)
		}
		for _, h := range rt.Handle {
			if h.Handler == "reverse_proxy" {
				if got := h.Headers.Request.Set["Host"]; len(got) != 1 || got[0] != "dev-box:8080" {
					t.Errorf("%q: upstream Host = %v, want [dev-box:8080]", tc.addressing, got)
				}
			}
		}
		// The poll reads it back as THIS machine's publish.
		poll := m.pollPublishedCmd()
		pm, ok := poll().(publishPollMsg)
		if !ok || pm.err != nil || pm.published[8080].hostname != "web.example.com" {
			t.Errorf("%q: poll = %+v, want :8080 published as web.example.com", tc.addressing, pm)
		}
		srv.Close()
	}
}

// TestPublishRefusesWithoutEdgePeer: under IP addressing, a caddy.hostname
// that names no machine in the status snapshot is refused up front with a
// message naming caddy.hostname -- never a DNS error from deep in the flow.
// On a fresh setup (blank domain) the hostname prompt still opens first,
// because it is the fix; the check runs once the hostname is final.
func TestPublishRefusesWithoutEdgePeer(t *testing.T) {
	m := newPublishModel(t, nil) // no client override: the real lookup runs
	m.tailnet = e055Tailnet(false)
	m.tailnet.Peers = nil
	m.addressing = config.AddressingIP

	m.requestPublish(8080)
	if m.mode != entryNone || m.flashLevel != flashError {
		t.Fatalf("mode=%v level=%v, want a refusal", m.mode, m.flashLevel)
	}
	for _, want := range []string{`caddy.hostname "caddy"`, "is not a machine on this tailnet", "tailscale status"} {
		if !strings.Contains(m.flash, want) {
			t.Errorf("refusal %q should contain %q", m.flash, want)
		}
	}

	// Fresh setup: the hostname prompt opens (no refusal on the old value)...
	m2 := newPublishModel(t, nil)
	m2.tailnet = e055Tailnet(false)
	m2.addressing = config.AddressingIP
	m2.cfg.Caddy.Domain = ""
	m2.cfg.Caddy.Hostname = "wrong-name"
	m2.requestPublish(8080)
	if m2.mode != entryPublishHostname {
		t.Fatalf("fresh setup: mode=%v flash=%q, want the hostname prompt", m2.mode, m2.flash)
	}
	// ...and a name that IS on the tailnet gets through to the domain step and
	// the host dialog.
	m2.publishInput.SetValue("caddy")
	m2 = mustUpdate(t, m2, enterKey)
	m2.publishInput.SetValue("example.com")
	m2 = mustUpdate(t, m2, enterKey)
	if m2.mode != entryPublishHost {
		t.Fatalf("after a valid edge name + domain: mode=%v flash=%q, want the host dialog", m2.mode, m2.flash)
	}

	// The same flow with a name that is NOT on the tailnet is refused at the
	// host dialog, naming it.
	m3 := newPublishModel(t, nil)
	m3.tailnet = e055Tailnet(false)
	m3.addressing = config.AddressingIP
	m3.cfg.Caddy.Domain = ""
	m3.requestPublish(8080)
	m3.publishInput.SetValue("not-here")
	m3 = mustUpdate(t, m3, enterKey)
	m3.publishInput.SetValue("example.com")
	m3 = mustUpdate(t, m3, enterKey)
	if m3.mode != entryNone || !strings.Contains(m3.flash, `caddy.hostname "not-here"`) {
		t.Errorf("unknown edge name: mode=%v flash=%q, want a refusal naming it", m3.mode, m3.flash)
	}

	// MagicDNS addressing never consults the snapshot: same config proceeds.
	m4 := newPublishModel(t, nil)
	m4.tailnet = e055Tailnet(true)
	m4.tailnet.Peers = nil
	m4.addressing = config.AddressingMagicDNS
	m4.requestPublish(8080)
	if m4.mode != entryPublishHost {
		t.Errorf("MagicDNS addressing: mode=%v flash=%q, want the host dialog", m4.mode, m4.flash)
	}
}

// TestPublishRefusesWithoutSelfIPv4: under IP addressing the edge dials this
// machine's tailnet IPv4; with none, publishing is refused rather than
// building a route with an empty dial.
func TestPublishRefusesWithoutSelfIPv4(t *testing.T) {
	m := newPublishModel(t, nil)
	m.tailnet = e055Tailnet(false)
	m.tailnet.SelfIPv4 = ""
	m.addressing = config.AddressingIP
	m.requestPublish(8080)
	if m.mode != entryNone || !strings.Contains(m.flash, "no tailnet IPv4") {
		t.Errorf("mode=%v flash=%q, want a refusal about the missing tailnet IPv4", m.mode, m.flash)
	}
}

// TestInvalidAddressingWarnsOnce: an unknown tailnet.addressing value is shown
// once as a warning toast (it is already being treated as auto).
func TestInvalidAddressingWarnsOnce(t *testing.T) {
	m, _ := acModel(config.Config{Tailnet: config.TailnetConfig{Addressing: "dns-please"}})
	m, _ = acRefresh(t, m, nil, nil, nil)
	if !strings.Contains(m.flash, `tailnet.addressing "dns-please"`) || !strings.Contains(m.flash, "using auto") || m.flashLevel != flashWarn {
		t.Fatalf("expected a warn toast naming the bad value, got %q (%v)", m.flash, m.flashLevel)
	}
	m.flash = ""
	m, _ = acRefresh(t, m, nil, nil, nil)
	if m.flash != "" {
		t.Fatal("the warning must be one-shot")
	}
}

// TestUnpublishUnderIPAddressing: `d` on a port published by an IP-dial route
// de-escalates it (the route is found and owned by label), with no confirm.
func TestUnpublishUnderIPAddressing(t *testing.T) {
	fc := newFakeCaddy()
	rt := caddyedge.BuildBackendRoute("web.example.com", caddyedge.Backend{Label: "dev-box", Dial: "100.64.0.9", Port: 8080}, nil)
	fc.routes[rt.ID] = rt
	srv := httptest.NewServer(fc)
	defer srv.Close()
	m := newPublishModel(t, srv)
	m.tailnet = e055Tailnet(false)
	m.addressing = config.AddressingIP
	pm, ok := m.pollPublishedCmd()().(publishPollMsg)
	if !ok || pm.err != nil {
		t.Fatalf("poll: %+v", pm)
	}
	m = mustUpdate(t, m, pm)
	if _, ok := m.published[8080]; !ok {
		t.Fatalf("an IP-dial route of ours must read as published; published=%+v", m.published)
	}
	cmd := m.requestPublish(8080)
	done := runForPublishDone(t, cmd)
	if done.err != nil || !done.unpublish || len(fc.deletes) != 1 || fc.deletes[0] != rt.ID {
		t.Errorf("unpublish: err=%v unpublish=%v deletes=%v", done.err, done.unpublish, fc.deletes)
	}
}

// TestEditRepublishRepairsStaleIP pins docs/caddy-edge.md's 502 fix: after
// this machine's tailnet IP changed, `e` on the published port with the same
// hostname updates the live route IN PLACE to dial the current IP (one route,
// same @id, Host still dev-box:8080) rather than conflicting with it.
func TestEditRepublishRepairsStaleIP(t *testing.T) {
	fc := newFakeCaddy()
	stale := caddyedge.BuildBackendRoute("web.example.com", caddyedge.Backend{Label: "dev-box", Dial: "100.64.0.77", Port: 8080}, nil)
	fc.routes[stale.ID] = stale
	srv := httptest.NewServer(fc)
	defer srv.Close()
	m := newPublishModel(t, srv)
	m.tailnet = e055Tailnet(false) // SelfIPv4 is now 100.64.0.9
	m.addressing = config.AddressingIP
	pm, _ := m.pollPublishedCmd()().(publishPollMsg)
	m = mustUpdate(t, m, pm)

	m = mustUpdate(t, m, rkey("e"))
	if m.mode != entryPublishHost || m.publishInput.Value() != "web" {
		t.Fatalf("e: mode=%v prefill=%q flash=%q, want the host dialog prefilled with web", m.mode, m.publishInput.Value(), m.flash)
	}
	m = mustUpdate(t, m, enterKey)
	m = mustUpdate(t, m, rkey("n"))
	_, cmd := m.Update(rkey("y"))
	if done := runForPublishDone(t, cmd); done.err != nil {
		t.Fatalf("republish: %v", done.err)
	}
	if len(fc.routes) != 1 {
		t.Fatalf("want the one route updated in place, have %d", len(fc.routes))
	}
	if got := routeDial(fc.routes[stale.ID]); got != "100.64.0.9:8080" {
		t.Errorf("after e: dial = %q, want the current IP 100.64.0.9:8080", got)
	}
}

// TestIPDialTakeoverNamesOwnerAndKeepsDial: an owned IP-dial route of ANOTHER
// machine that sits on the very IP this machine now dials (a node removed and
// re-added) is classified by its Host-named owner -- the purge confirm names
// ANOTHER machine's other-box:9090, never "your" route or an IP -- and the
// confirmed take-over republishes OUR backend with the dial the original
// attempt used (this machine's tailnet IP) and Host dev-box:8080.
func TestIPDialTakeoverNamesOwnerAndKeepsDial(t *testing.T) {
	const host = "app.example.com"
	id := caddyedge.IDFor(host)
	m, fc := reachConflictLadder(t, host, false, func(fc *fakeCaddy) {
		fc.routes[id] = caddyedge.BuildBackendRoute(host, caddyedge.Backend{Label: "other-box", Dial: "100.64.0.9", Port: 9090}, nil)
	})
	m.tailnet = e055Tailnet(false)
	m.addressing = config.AddressingIP
	m.pendingPublish.dial = "100.64.0.9" // what confirmPublish carries under IP addressing
	if m.mode != entryConfirmPurgeOwned {
		t.Fatalf("owned conflict should open entryConfirmPurgeOwned; mode=%v flash=%q", m.mode, m.flash)
	}
	prompt := stripANSI(m.renderBottom())
	if !strings.Contains(prompt, "ANOTHER machine") || !strings.Contains(prompt, "other-box:9090") || strings.Contains(prompt, "100.64.0.9") {
		t.Errorf("purge prompt = %q, want ANOTHER machine's other-box:9090 and no IP", prompt)
	}
	res, cmd := m.Update(rkey("y"))
	m = res.(model)
	pdm, ok := cmd().(purgeDoneMsg)
	if !ok || pdm.err != nil {
		t.Fatalf("purge = %#v", pdm)
	}
	res, cmd = m.Update(pdm)
	m = res.(model)
	if done := resumePublishDone(t, cmd); done.err != nil {
		t.Fatalf("take-over publish: %v", done.err)
	}
	rt := fc.routes[id]
	if got := routeDial(rt); got != "100.64.0.9:8080" {
		t.Errorf("take-over dial = %q, want 100.64.0.9:8080", got)
	}
	for _, h := range rt.Handle {
		if h.Handler == "reverse_proxy" && h.Headers.Request.Set["Host"][0] != "dev-box:8080" {
			t.Errorf("take-over Host = %v, want dev-box:8080", h.Headers.Request.Set["Host"])
		}
	}
}

// TestFqdnMsgUsesTailnetMachineName (kata zva9): the OS hostname New() starts
// with is replaced by the tailnet machine name once the FQDN arrives, so a
// node joined with `tailscale up --hostname=appbox` (OS hostname anything
// else) shows and copies http://appbox:<port>, not an unreachable name.
func TestFqdnMsgUsesTailnetMachineName(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := New(config.Config{})
	m.host = "d0a6f52f6c35" // the OS hostname of a container, say
	m = mustUpdate(t, m, refreshMsg{
		ports:  []portscan.Port{{Number: 18999, Process: "caddy", BindScope: portscan.ScopeLoopback}},
		active: map[int]bool{18999: true}, funnel: map[int]int{},
	})
	m.showAllPorts = true
	m.rebuildItems()
	m = mustUpdate(t, m, fqdnMsg{fqdn: "appbox.tail.test", tailnet: tsserve.Tailnet{FQDN: "appbox.tail.test", MagicDNS: true, MagicDNSKnown: true}})
	if m.host != "appbox" {
		t.Fatalf("m.host = %q, want the tailnet machine name appbox", m.host)
	}
	var urls []string
	for _, it := range m.list.Items() {
		if p, ok := it.(portItem); ok && p.port.Number == 18999 {
			for _, r := range p.routes() {
				urls = append(urls, r.url)
			}
		}
	}
	if !slices.Contains(urls, "http://appbox:18999") {
		t.Errorf("route URLs = %v, want http://appbox:18999", urls)
	}
	for _, u := range urls {
		if strings.Contains(u, "d0a6f52f6c35") {
			t.Errorf("route URL %q still uses the OS hostname", u)
		}
	}
}
