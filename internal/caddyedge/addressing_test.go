package caddyedge

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Kata e055: Caddy edge publishing without MagicDNS. A route either dials the
// backend's short label (MagicDNS addressing, the pre-e055 form) or its
// tailnet IP (IP addressing); the upstream Host is "<label>:<port>" in both,
// and every read-back keys the backend on that label.

// ipRoute builds an IP-dial route for label:port dialing ip.
func ipRoute(hostname, label, ip string, port int) Route {
	return BuildBackendRoute(hostname, Backend{Label: label, Dial: ip, Port: port}, nil)
}

func proxyOf(t *testing.T, r Route) Handler {
	t.Helper()
	for _, h := range r.Handle {
		if h.Handler == "reverse_proxy" {
			return h
		}
	}
	t.Fatalf("route has no reverse_proxy: %+v", r)
	return Handler{}
}

// TestBuildBackendRouteBothModes pins the route JSON in both addressing
// modes: MagicDNS dials the label and is byte-for-byte the pre-e055
// BuildRoute; IP dials the tailnet IP; and in BOTH the upstream Host is
// "<label>:<port>" (never the IP, never the public hostname) and the upstream
// is plain http (no transport/tls -- the scheme invariant).
func TestBuildBackendRouteBothModes(t *testing.T) {
	auth := &BasicAuth{User: "u", Hash: "$2a$10$abcdefghijklmnopqrstuv"}
	for _, tc := range []struct {
		name     string
		b        Backend
		wantDial string
	}{
		{"magicdns (no Dial)", Backend{Label: "dev-box", Port: 3000}, "dev-box:3000"},
		{"magicdns (Dial == Label)", Backend{Label: "dev-box", Dial: "dev-box", Port: 3000}, "dev-box:3000"},
		{"ip", Backend{Label: "dev-box", Dial: "100.64.0.9", Port: 3000}, "100.64.0.9:3000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, a := range []*BasicAuth{nil, auth} {
				r := BuildBackendRoute("MyApp.Example.com", tc.b, a)
				p := proxyOf(t, r)
				if len(p.Upstreams) != 1 || p.Upstreams[0].Dial != tc.wantDial {
					t.Errorf("dial = %+v, want %s", p.Upstreams, tc.wantDial)
				}
				if got := p.Headers.Request.Set["Host"]; len(got) != 1 || got[0] != "dev-box:3000" {
					t.Errorf("upstream Host = %v, want [dev-box:3000] in every mode", got)
				}
				if r.ID != "tailport-myapp.example.com" || r.Match[0].Host[0] != "myapp.example.com" {
					t.Errorf("id/match = %q/%v", r.ID, r.Match[0].Host)
				}
				js, _ := json.Marshal(r)
				if strings.Contains(string(js), "transport") || strings.Contains(string(js), "tls") || strings.Contains(string(js), "https") {
					t.Errorf("upstream must be plain http in every mode: %s", js)
				}
				if strings.Contains(string(js), `"Host":["100.`) {
					t.Errorf("the Host header must never be a tailnet IP: %s", js)
				}
			}
		})
	}
	// MagicDNS addressing is byte-for-byte the pre-e055 route.
	old, _ := json.Marshal(BuildRoute("myapp.example.com", "dev-box", 3000, auth))
	now, _ := json.Marshal(BuildBackendRoute("myapp.example.com", Backend{Label: "dev-box", Port: 3000}, auth))
	if string(old) != string(now) {
		t.Errorf("MagicDNS route changed:\n%s\n%s", old, now)
	}
	const want = `{"@id":"tailport-myapp.example.com","match":[{"host":["myapp.example.com"]}],"handle":[{"handler":"reverse_proxy","upstreams":[{"dial":"dev-box:3000"}],"headers":{"request":{"set":{"Host":["dev-box:3000"]}}}}],"terminal":true}`
	if got, _ := json.Marshal(BuildRoute("myapp.example.com", "dev-box", 3000, nil)); string(got) != want {
		t.Errorf("MagicDNS route JSON drifted:\n got %s\nwant %s", got, want)
	}
}

// TestListParsesLabelDialIPDialAndLegacy: one edge carrying every route form
// at once -- a label-dial route from one machine, an IP-dial route from
// another, and foreign routes with no usable Host op -- lists each under the
// right machine. The label comes from the Host op when it is "<label>:<same
// port>", else falls back to the dial host (an IP there can never equal a
// short machine name).
func TestListParsesLabelDialIPDialAndLegacy(t *testing.T) {
	labelDial := BuildRoute("a.example.com", "host-a", 3000, nil)
	ipDial := ipRoute("b.example.com", "host-b", "100.64.0.2", 4000)
	foreignNoHost := Route{
		ID:     "foreign",
		Match:  []Match{{Host: []string{"f.example.com"}}},
		Handle: []Handler{{Handler: "reverse_proxy", Upstreams: []Upstream{{Dial: "100.64.0.3:80"}}}},
	}
	placeholderHost := Route{
		ID:    "placeholder",
		Match: []Match{{Host: []string{"p.example.com"}}},
		Handle: []Handler{{Handler: "reverse_proxy", Upstreams: []Upstream{{Dial: "100.64.0.4:81"}},
			Headers: &ProxyHeaders{Request: HeaderOps{Set: map[string][]string{"Host": {"{upstream_hostport}"}}}}}},
	}
	portMismatch := Route{
		ID:    "mismatch",
		Match: []Match{{Host: []string{"m.example.com"}}},
		Handle: []Handler{{Handler: "reverse_proxy", Upstreams: []Upstream{{Dial: "100.64.0.5:82"}},
			Headers: &ProxyHeaders{Request: HeaderOps{Set: map[string][]string{"Host": {"host-a:9999"}}}}}},
	}
	lowerKey := Route{ // a hand-written route spelling the header name in lower case
		ID:    "tailport-l.example.com",
		Match: []Match{{Host: []string{"l.example.com"}}},
		Handle: []Handler{{Handler: "reverse_proxy", Upstreams: []Upstream{{Dial: "100.64.0.6:83"}},
			Headers: &ProxyHeaders{Request: HeaderOps{Set: map[string][]string{"host": {"host-c:83"}}}}}},
	}
	c, _ := newFake(t, labelDial, ipDial, foreignNoHost, placeholderHost, portMismatch, lowerKey)
	infos, err := c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]RouteInfo{}
	for _, i := range infos {
		got[i.Hostname] = i
	}
	for host, want := range map[string]RouteInfo{
		"a.example.com": {Hostname: "a.example.com", Label: "host-a", Port: 3000, Dial: "host-a", Owned: true},
		"b.example.com": {Hostname: "b.example.com", Label: "host-b", Port: 4000, Dial: "100.64.0.2", Owned: true},
		"f.example.com": {Hostname: "f.example.com", Label: "100.64.0.3", Port: 80, Dial: "100.64.0.3"},
		"p.example.com": {Hostname: "p.example.com", Label: "100.64.0.4", Port: 81, Dial: "100.64.0.4"},
		"m.example.com": {Hostname: "m.example.com", Label: "100.64.0.5", Port: 82, Dial: "100.64.0.5"},
		"l.example.com": {Hostname: "l.example.com", Label: "host-c", Port: 83, Dial: "100.64.0.6", Owned: true},
	} {
		if got[host] != want {
			t.Errorf("%s parsed as %+v, want %+v", host, got[host], want)
		}
	}
	// What each machine's poll keeps (r.Label == own label && r.Owned): each
	// sees exactly its own route, whichever form it dials.
	mine := func(label string) []int {
		var ports []int
		for _, r := range infos {
			if r.Label == label && r.Owned {
				ports = append(ports, r.Port)
			}
		}
		return ports
	}
	if p := mine("host-a"); len(p) != 1 || p[0] != 3000 {
		t.Errorf("host-a sees %v, want [3000]", p)
	}
	if p := mine("host-b"); len(p) != 1 || p[0] != 4000 {
		t.Errorf("host-b sees %v, want [4000]", p)
	}
}

// TestPublishBackendIPDialCreates: a first publish under IP addressing POSTs
// the IP-dial route, and List reads it back under this machine's label.
func TestPublishBackendIPDialCreates(t *testing.T) {
	c, f := newFake(t)
	b := Backend{Label: "dev-box", Dial: "100.64.0.9", Port: 3000}
	if err := c.PublishBackend(context.Background(), "myapp.example.com", b, nil); err != nil {
		t.Fatal(err)
	}
	if f.post != 1 || len(f.routes) != 1 {
		t.Fatalf("want one POST; post=%d routes=%d", f.post, len(f.routes))
	}
	p := proxyOf(t, f.routeAt(0))
	if p.Upstreams[0].Dial != "100.64.0.9:3000" || p.Headers.Request.Set["Host"][0] != "dev-box:3000" {
		t.Errorf("stored route dial=%s host=%v", p.Upstreams[0].Dial, p.Headers.Request.Set["Host"])
	}
	infos, _ := c.List(context.Background())
	if len(infos) != 1 || infos[0].Label != "dev-box" || infos[0].Port != 3000 || !infos[0].Owned {
		t.Errorf("List = %+v, want dev-box:3000 owned", infos)
	}
}

// TestPublishBackendRepublishAcrossDials: an owned route for the same
// label:port is "the same backend" whatever it dials, so a republish PATCHes
// it (never a conflict, never a second route) and rewrites the dial: label ->
// IP and IP -> label (switching addressing mode), and stale IP -> current IP
// (the docs' "a 502 after the backend's tailnet IP changed: republish" fix).
func TestPublishBackendRepublishAcrossDials(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing Route
		b        Backend
		wantDial string
	}{
		{"label to ip", BuildRoute("myapp.example.com", "dev-box", 3000, nil),
			Backend{Label: "dev-box", Dial: "100.64.0.9", Port: 3000}, "100.64.0.9:3000"},
		{"ip to label", ipRoute("myapp.example.com", "dev-box", "100.64.0.9", 3000),
			Backend{Label: "dev-box", Port: 3000}, "dev-box:3000"},
		{"stale ip to current ip", ipRoute("myapp.example.com", "dev-box", "100.64.0.77", 3000),
			Backend{Label: "dev-box", Dial: "100.64.0.9", Port: 3000}, "100.64.0.9:3000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, f := newFake(t, tc.existing)
			if err := c.PublishBackend(context.Background(), "myapp.example.com", tc.b, nil); err != nil {
				t.Fatalf("republish: %v", err)
			}
			if f.patch != 1 || f.post != 0 || len(f.routes) != 1 {
				t.Fatalf("want one PATCH in place; patch=%d post=%d routes=%d", f.patch, f.post, len(f.routes))
			}
			p := proxyOf(t, f.routeAt(0))
			if p.Upstreams[0].Dial != tc.wantDial || p.Headers.Request.Set["Host"][0] != "dev-box:3000" {
				t.Errorf("after republish dial=%s host=%v, want %s / dev-box:3000", p.Upstreams[0].Dial, p.Headers.Request.Set["Host"], tc.wantDial)
			}
		})
	}
}

// TestIPDialRouteNeverMisattributed: an owned IP-dial route belongs to the
// machine its Host names, even when another machine now dials the very same
// IP (a node removed and re-added, its old IP handed on). Publishing the same
// hostname from that other machine is a conflict naming the ORIGINAL owner;
// it must not be treated as an idempotent republish of "its" route, and
// Unpublish from it refuses rather than deleting the other machine's route.
func TestIPDialRouteNeverMisattributed(t *testing.T) {
	theirs := ipRoute("myapp.example.com", "other-box", "100.64.0.9", 3000)
	c, f := newFake(t, theirs)
	ctx := context.Background()

	err := c.PublishBackend(ctx, "myapp.example.com", Backend{Label: "dev-box", Dial: "100.64.0.9", Port: 3000}, nil)
	if !errors.Is(err, ErrHostnameConflict) || !strings.Contains(err.Error(), "other-box:3000") {
		t.Fatalf("err = %v, want ErrHostnameConflict naming other-box:3000", err)
	}
	if err := c.Unpublish(ctx, "myapp.example.com", "dev-box", 3000); !errors.Is(err, ErrHostnameConflict) {
		t.Fatalf("Unpublish from the wrong machine = %v, want ErrHostnameConflict", err)
	}
	info, err := c.InspectConflict(ctx, "myapp.example.com", "dev-box", 3000)
	if err != nil || info.Kind != OwnedDiffBackend || info.Label != "other-box" || info.Port != 3000 {
		t.Fatalf("InspectConflict = %+v, %v; want OwnedDiffBackend naming other-box:3000", info, err)
	}
	if f.mutations != 0 {
		t.Errorf("nothing may be mutated; got %d mutations", f.mutations)
	}
	// The rightful owner unpublishes it by label, whatever it dials.
	if err := c.Unpublish(ctx, "myapp.example.com", "other-box", 3000); err != nil {
		t.Fatalf("owner Unpublish: %v", err)
	}
	if len(f.routes) != 0 {
		t.Errorf("route should be gone")
	}
}

// TestInspectConflictIPDialAlreadyOurs (vsx4 #2 under IP addressing): our @id
// holds an IP-dial route that already names our label:port, so the conflict
// has cleared -- None, and the caller's retry PATCHes it.
func TestInspectConflictIPDialAlreadyOurs(t *testing.T) {
	c, _ := newFake(t, ipRoute("myapp.example.com", "dev-box", "100.64.0.9", 3000))
	info, err := c.InspectConflict(context.Background(), "myapp.example.com", "dev-box", 3000)
	if err != nil || info.Kind != None {
		t.Fatalf("InspectConflict = %+v, %v; want None", info, err)
	}
}

// TestPurgeConflictIPDialOwnedIdentity: purge identity is the Host-named
// backend for an IP-dial route too. Approved as other-box:9090, it is deleted
// while that still holds (even if it switched to label dialing meanwhile --
// same backend), but a re-point to a different machine on the SAME IP is a
// change → ErrConflictChanged, nothing deleted.
func TestPurgeConflictIPDialOwnedIdentity(t *testing.T) {
	const host = "app.example.com"
	ctx := context.Background()

	t.Run("unchanged or same backend re-dialed: deleted", func(t *testing.T) {
		for _, now := range []Route{
			ipRoute(host, "other-box", "100.64.0.2", 9090),
			BuildRoute(host, "other-box", 9090, nil), // switched to label dialing
		} {
			c, f := newFake(t, ipRoute(host, "other-box", "100.64.0.2", 9090))
			info, err := c.InspectConflict(ctx, host, "dev-box", 8080)
			if err != nil || info.Kind != OwnedDiffBackend || info.Label != "other-box" {
				t.Fatalf("classify = %+v, %v", info, err)
			}
			raw, _ := json.Marshal(now)
			f.mu.Lock()
			f.routes[0] = raw
			f.mu.Unlock()
			if _, err := c.PurgeConflict(ctx, host, ExpectFromConflict(info)); err != nil {
				t.Fatalf("PurgeConflict: %v", err)
			}
			if len(f.routes) != 0 {
				t.Errorf("route should be purged")
			}
		}
	})

	t.Run("different machine on the same IP: changed", func(t *testing.T) {
		c, f := newFake(t, ipRoute(host, "other-box", "100.64.0.2", 9090))
		info, _ := c.InspectConflict(ctx, host, "dev-box", 8080)
		swapped, _ := json.Marshal(ipRoute(host, "third-box", "100.64.0.2", 9090))
		f.mu.Lock()
		f.routes[0] = swapped
		f.mu.Unlock()
		if _, err := c.PurgeConflict(ctx, host, ExpectFromConflict(info)); !errors.Is(err, ErrConflictChanged) {
			t.Fatalf("err = %v, want ErrConflictChanged", err)
		}
		if f.mutations != 0 {
			t.Errorf("nothing may be deleted; got %d mutations", f.mutations)
		}
	})
}

// TestRestoreIPDialRoundTrip: the purge-undo restores an IP-dial capture byte
// for byte (raw bytes, never re-serialized), and VerifyRestore sees it.
func TestRestoreIPDialRoundTrip(t *testing.T) {
	const host = "app.example.com"
	ctx := context.Background()
	c, _ := newFake(t, ipRoute(host, "other-box", "100.64.0.2", 9090))
	info, _ := c.InspectConflict(ctx, host, "dev-box", 8080)
	captured, err := c.PurgeConflict(ctx, host, ExpectFromConflict(info))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.RestoreRoute(ctx, host, captured.Raw); err != nil {
		t.Fatal(err)
	}
	if st, err := c.VerifyRestore(ctx, host, captured.Raw); err != nil || st != Restored {
		t.Fatalf("VerifyRestore = %v, %v; want Restored", st, err)
	}
	infos, _ := c.List(ctx)
	if len(infos) != 1 || infos[0].Label != "other-box" || infos[0].Dial != "100.64.0.2" {
		t.Errorf("restored route lists as %+v", infos)
	}
}

// --- admin hop ---------------------------------------------------------------

// recordingAdmin is a routes-endpoint fake that records the Host header and
// the local address each request arrived on.
type recordingAdmin struct {
	mu    sync.Mutex
	hosts []string
	addrs []string
}

func (a *recordingAdmin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.hosts = append(a.hosts, r.Host)
	if la, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		a.addrs = append(a.addrs, la.String())
	}
	a.mu.Unlock()
	w.Header().Set("Etag", `"x"`)
	_, _ = w.Write([]byte("[]"))
}

// TestEdgeClientIPAddressing: under IP addressing the admin request DIALS the
// edge peer's tailnet IP (here the loopback the fake listens on) and carries
// Host: <caddy.hostname>:<admin_port>, so the edge's name-derived
// admin.origins still admits it. Under MagicDNS addressing the client is the
// pre-e055 one: AdminURL by name, no Host override.
func TestEdgeClientIPAddressing(t *testing.T) {
	rec := &recordingAdmin{}
	srv := httptest.NewServer(rec)
	defer srv.Close()
	_, portStr, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)

	var looked []string
	c, err := EdgeClient("caddy-on-fly", port, "tailport", true, func(name string) (string, error) {
		looked = append(looked, name)
		return "127.0.0.1", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(looked) != 1 || looked[0] != "caddy-on-fly" {
		t.Errorf("peer lookup = %v, want [caddy-on-fly]", looked)
	}
	if c.AdminURL != "http://127.0.0.1:"+portStr || c.AdminHost != "caddy-on-fly:"+portStr {
		t.Errorf("AdminURL=%q AdminHost=%q", c.AdminURL, c.AdminHost)
	}
	if _, err := c.List(context.Background()); err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(rec.hosts) != 1 || rec.hosts[0] != "caddy-on-fly:"+portStr {
		t.Errorf("admin request Host = %v, want caddy-on-fly:%s (never the IP)", rec.hosts, portStr)
	}
	if len(rec.addrs) != 1 || rec.addrs[0] != "127.0.0.1:"+portStr {
		t.Errorf("admin request arrived on %v, want the looked-up IP 127.0.0.1:%s", rec.addrs, portStr)
	}

	// MagicDNS addressing: by name, no lookup, no Host override.
	c2, err := EdgeClient("caddy", 2019, "tailport", false, func(string) (string, error) {
		t.Error("MagicDNS addressing must not look the edge up")
		return "", nil
	})
	if err != nil || c2.AdminURL != "http://caddy:2019" || c2.AdminHost != "" || c2.ServerName != "tailport" {
		t.Errorf("MagicDNS client = %+v, %v; want the pre-e055 http://caddy:2019", c2, err)
	}
}

// failTransport fails the test if any request is attempted through it.
type failTransport struct{ t *testing.T }

func (f failTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.t.Errorf("unexpected network request to %s (Host %s)", r.URL, r.Host)
	return nil, errors.New("no network expected")
}

// TestEdgeClientNoPeerRefuses: under IP addressing, a caddy.hostname with no
// matching tailnet peer is a clear ErrEdgeNotOnTailnet naming caddy.hostname,
// and the returned client fails every call with it WITHOUT any network request
// (no fall-through to a DNS lookup of the name).
func TestEdgeClientNoPeerRefuses(t *testing.T) {
	c, err := EdgeClient("caddy", 2019, "tailport", true, func(name string) (string, error) {
		return "", errors.New(strconv.Quote(name) + " is not a machine on this tailnet")
	})
	if !errors.Is(err, ErrEdgeNotOnTailnet) {
		t.Fatalf("err = %v, want ErrEdgeNotOnTailnet", err)
	}
	for _, want := range []string{`caddy.hostname "caddy" is not a machine on this tailnet`, "tailscale status"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q should contain %q", err, want)
		}
	}
	if errors.Is(err, ErrUnreachable) {
		t.Errorf("a lookup refusal is not a transport failure: %v", err)
	}
	c.HTTPClient = &http.Client{Transport: failTransport{t}}
	ctx := context.Background()
	if _, err := c.List(ctx); !errors.Is(err, ErrEdgeNotOnTailnet) {
		t.Errorf("List = %v, want ErrEdgeNotOnTailnet", err)
	}
	if err := c.Publish(ctx, "a.example.com", "dev-box", 3000, nil); !errors.Is(err, ErrEdgeNotOnTailnet) {
		t.Errorf("Publish = %v, want ErrEdgeNotOnTailnet", err)
	}
	if err := c.Unpublish(ctx, "a.example.com", "dev-box", 3000); !errors.Is(err, ErrEdgeNotOnTailnet) {
		t.Errorf("Unpublish = %v, want ErrEdgeNotOnTailnet", err)
	}

	// A nil lookup (no status at all) refuses the same way.
	if _, err := EdgeClient("caddy", 2019, "tailport", true, nil); !errors.Is(err, ErrEdgeNotOnTailnet) || !strings.Contains(err.Error(), `"caddy"`) {
		t.Errorf("nil lookup err = %v", err)
	}
}
