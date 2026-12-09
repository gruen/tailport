// This file is the opt-in real-Caddy integration test named in kata pxrx.
// Everything else in this package is exercised only against in-process
// httptest fakes (see caddyedge_test.go); no real `caddy` binary had ever
// accepted the route JSON or bootstrap-caddy.json before this file existed.
//
// It is a NORMAL _test.go file with no build tag, so `go build ./...` and
// `go vet ./...` always see it -- but every test here calls exec.LookPath
// ("caddy") first and t.Skip()s immediately when it's absent. That means an
// ordinary `go test ./...` on a machine without caddy on PATH (this dev box,
// and most CI) NEVER starts a real caddy process or binds a real port. Only
// the opt-in .github/workflows/caddy-integration.yml job -- which installs a
// real caddy -- actually exercises the skipped assertions.
//
// Every caddy instance this file starts is inert to the host, by construction:
//   - automatic HTTPS is explicitly disabled on the test server (no ACME, no
//     attempt to bind :80/:443, no local CA installed into the system trust
//     store)
//   - the admin API and the http server both listen on 127.0.0.1, on
//     ephemeral ports discovered at runtime via freePort (never 80, 443, or a
//     fixed 2019)
//   - XDG_CONFIG_HOME / XDG_DATA_HOME are redirected into a t.TempDir() so
//     caddy never touches the invoking user's real config/data/storage
//   - caddy runs as the invoking user -- no sudo, no privilege change
//   - every process this file starts is killed and waited on via t.Cleanup
package caddyedge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// skipUnlessCaddy is the single gate every test in this file goes through.
// See the package-level (file-level) doc comment above for why this makes
// the file safe to run unconditionally as part of `go test ./...`.
func skipUnlessCaddy(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("caddy"); err != nil {
		t.Skip("caddy not found on PATH: skipping real-caddy integration test " +
			"(expected on dev machines and most CI; see " +
			".github/workflows/caddy-integration.yml, the opt-in job that " +
			"installs caddy and runs this test for real)")
	}
}

// freePort asks the OS for a free TCP port on 127.0.0.1 by binding to port 0
// and immediately releasing it, then returns the port number. There is an
// inherent, unavoidable TOCTOU race between releasing it here and caddy
// binding it moments later; that is the standard "find an ephemeral port"
// technique and acceptable for a test.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find free port: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startCaddy writes cfg to a temp file, launches `caddy run` against it with
// XDG_CONFIG_HOME/XDG_DATA_HOME redirected into the test's temp dir, and
// blocks until adminURL's admin API answers 200 on GET /config/ (or the test
// fails on timeout). It registers a t.Cleanup that kills the process and
// waits for it to exit, logging captured output if the test failed.
func startCaddy(t *testing.T, cfg any, adminURL string) {
	t.Helper()
	startCaddyProbeHost(t, cfg, adminURL, "")
}

// startCaddyProbeHost is startCaddy with an explicit Host header on the
// readiness probe (kata e055): an admin API whose admin.origins admits only an
// edge NAME refuses a probe that says Host: 127.0.0.1:<port>. "" keeps the
// URL's own host, as startCaddy does.
func startCaddyProbeHost(t *testing.T, cfg any, adminURL, probeHost string) {
	t.Helper()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "caddy.json")
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal caddy config: %v", err)
	}
	if err := os.WriteFile(cfgPath, b, 0o600); err != nil {
		t.Fatalf("write caddy config: %v", err)
	}

	xdgConfig := filepath.Join(dir, "xdg-config")
	xdgData := filepath.Join(dir, "xdg-data")
	if err := os.MkdirAll(xdgConfig, 0o700); err != nil {
		t.Fatalf("mkdir XDG_CONFIG_HOME: %v", err)
	}
	if err := os.MkdirAll(xdgData, 0o700); err != nil {
		t.Fatalf("mkdir XDG_DATA_HOME: %v", err)
	}

	// JSON is caddy's NATIVE config format -- there is no "json" config adapter
	// to name. Passing `--adapter json` errors ("unrecognized config adapter:
	// json") on modern caddy (reproduced against v2.11.4); the config loads
	// straight from --config with no adapter. Do not "helpfully" re-add it.
	cmd := exec.Command("caddy", "run", "--config", cfgPath)
	// No sudo, no user change -- runs as whoever invoked `go test`. Redirecting
	// these two vars keeps caddy's autosave config, storage (certs, OCSP
	// staples, ...), and any other state entirely inside the temp dir, never
	// touching the invoking user's real ~/.config or ~/.local/share.
	cmd.Env = append(os.Environ(),
		"XDG_CONFIG_HOME="+xdgConfig,
		"XDG_DATA_HOME="+xdgData,
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatalf("start caddy: %v", err)
	}

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-exited // reap; avoids a zombie and matches the single reader of exited
		if t.Failed() {
			t.Logf("caddy process output:\n%s", out.String())
		}
	})

	// A dedicated client with a short per-request timeout for the readiness
	// probe: plain http.Get has no timeout of its own, so a socket that
	// accepts a connection but never replies (caddy wedged mid-startup)
	// would hang the probe past the overall 10s deadline below instead of
	// failing fast and looping again. Defined once and reused so we're not
	// allocating a client (and its idle-connection pool) every 50ms.
	probeClient := &http.Client{Timeout: 2 * time.Second}

	deadline := time.Now().Add(10 * time.Second)
	for {
		probe, err := http.NewRequest(http.MethodGet, adminURL+"/config/", nil)
		if err != nil {
			t.Fatal(err)
		}
		if probeHost != "" {
			probe.Host = probeHost
		}
		resp, err := probeClient.Do(probe)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("caddy admin API at %s never became ready; output so far:\n%s", adminURL, out.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestCaddyIntegration drives a real caddy process through caddyedge's
// public API (BuildRoute via Client.Publish/Unpublish/List) and asserts the
// behavior the httptest fakes in caddyedge_test.go can only approximate:
// that real Caddy accepts the route JSON, actually proxies and rewrites
// Host, enforces http_basic, and treats a republish as an idempotent PATCH.
func TestCaddyIntegration(t *testing.T) {
	skipUnlessCaddy(t)

	adminPort := freePort(t)
	httpPort := freePort(t)
	adminAddr := fmt.Sprintf("127.0.0.1:%d", adminPort)
	adminURL := "http://" + adminAddr
	httpAddr := fmt.Sprintf("127.0.0.1:%d", httpPort)

	cfg := map[string]any{
		"admin": map[string]any{
			"listen":  adminAddr,
			"origins": []string{adminAddr},
		},
		"apps": map[string]any{
			"http": map[string]any{
				"servers": map[string]any{
					"tailport": map[string]any{
						"listen": []string{httpAddr},
						// Automatic HTTPS OFF: no ACME, no attempt at :80/:443, no
						// local CA into the system trust store. Without this,
						// Caddy would try to manage certificates for the
						// domain-shaped host matchers this test publishes
						// (myapp.example.com, secure.example.com) even though the
						// server listens on a non-standard port -- a well known
						// Caddy gotcha, and exactly what this test must not do.
						"automatic_https": map[string]any{"disable": true},
						"routes":          []any{},
					},
				},
			},
		},
	}
	startCaddy(t, cfg, adminURL)

	client := &Client{AdminURL: adminURL, ServerName: "tailport"}

	// A dummy backend that echoes the Host header it received, so a request
	// proxied through Caddy can be checked for the required rewrite.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Echo-Host", r.Host)
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, "backend saw Host=%s", r.Host)
	}))
	t.Cleanup(backend.Close)
	backendPort := backend.Listener.Addr().(*net.TCPAddr).Port

	const label = "127.0.0.1" // stands in for a MagicDNS label; dial is "<label>:<port>"
	proxyBase := "http://" + httpAddr
	wantBackendHost := fmt.Sprintf("%s:%d", label, backendPort)

	t.Run("publish and proxy rewrites Host to backend, never the public hostname", func(t *testing.T) {
		ctx := context.Background()
		if err := client.Publish(ctx, "myapp.example.com", label, backendPort, nil); err != nil {
			t.Fatalf("Publish: %v", err)
		}

		req, err := http.NewRequest(http.MethodGet, proxyBase+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "myapp.example.com" // the public hostname a real client would send
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request through caddy: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", resp.StatusCode, body)
		}
		if got := resp.Header.Get("X-Echo-Host"); got != wantBackendHost {
			t.Errorf("backend saw Host = %q, want %q (the required rewrite)", got, wantBackendHost)
		}
		if got := resp.Header.Get("X-Echo-Host"); got == "myapp.example.com" {
			t.Errorf("backend saw the PUBLIC hostname as Host -- the rewrite did not happen")
		}
	})

	t.Run("basic_auth: 401 without creds, 200 with correct creds", func(t *testing.T) {
		ctx := context.Background()
		hash, err := bcrypt.GenerateFromPassword([]byte("s3cret-test-password"), bcrypt.DefaultCost)
		if err != nil {
			t.Fatalf("bcrypt hash: %v", err)
		}
		auth := &BasicAuth{User: "tester", Hash: string(hash)}
		if err := client.Publish(ctx, "secure.example.com", label, backendPort, auth); err != nil {
			t.Fatalf("Publish with auth: %v", err)
		}

		req, _ := http.NewRequest(http.MethodGet, proxyBase+"/", nil)
		req.Host = "secure.example.com"
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("unauthenticated request: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("unauthenticated status = %d, want 401", resp.StatusCode)
		}

		req2, _ := http.NewRequest(http.MethodGet, proxyBase+"/", nil)
		req2.Host = "secure.example.com"
		req2.SetBasicAuth("tester", "s3cret-test-password")
		resp2, err := http.DefaultClient.Do(req2)
		if err != nil {
			t.Fatalf("authenticated request: %v", err)
		}
		defer resp2.Body.Close()
		if resp2.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp2.Body)
			t.Errorf("authenticated status = %d, want 200; body = %s", resp2.StatusCode, body)
		}
		if got := resp2.Header.Get("X-Echo-Host"); got != wantBackendHost {
			t.Errorf("authenticated request: backend saw Host = %q, want %q", got, wantBackendHost)
		}
	})

	t.Run("PATCH-based idempotent republish, then Unpublish/DELETE", func(t *testing.T) {
		ctx := context.Background()

		// Republish the SAME backend: must take the PATCH path (idempotent),
		// never create a second route for the same hostname.
		if err := client.Publish(ctx, "myapp.example.com", label, backendPort, nil); err != nil {
			t.Fatalf("idempotent republish: %v", err)
		}
		routes, err := client.List(ctx)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		count := 0
		for _, r := range routes {
			if r.Hostname == "myapp.example.com" {
				count++
			}
		}
		if count != 1 {
			t.Errorf("routes for myapp.example.com after republish = %d, want exactly 1 (idempotent, no duplicate)", count)
		}
		// Still proxies after the idempotent republish.
		req, _ := http.NewRequest(http.MethodGet, proxyBase+"/", nil)
		req.Host = "myapp.example.com"
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request after republish: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("status after republish = %d, want 200", resp.StatusCode)
		}

		if err := client.Unpublish(ctx, "myapp.example.com", label, backendPort); err != nil {
			t.Fatalf("Unpublish: %v", err)
		}
		// The route is now gone; a second Unpublish hitting ErrNotFound is the
		// documented, expected outcome here -- tolerated, not treated as a bug.
		if err := client.Unpublish(ctx, "myapp.example.com", label, backendPort); !errors.Is(err, ErrNotFound) {
			t.Errorf("second Unpublish = %v, want ErrNotFound", err)
		}

		// Proxying the now-unpublished hostname must stop reaching the backend.
		// NOTE: a Caddy HTTP server with routes but none matching the request's
		// Host returns an EMPTY 200 by default -- it does NOT 404 (verified
		// against real caddy v2.11.4). So asserting on the status code is wrong;
		// the real invariant is that the request no longer reaches the echo
		// backend, which stamps every response it serves with X-Echo-Host. Its
		// absence proves the route is gone and nothing proxied.
		req2, _ := http.NewRequest(http.MethodGet, proxyBase+"/", nil)
		req2.Host = "myapp.example.com"
		resp2, err := http.DefaultClient.Do(req2)
		if err != nil {
			t.Fatalf("request after unpublish: %v", err)
		}
		body2, _ := io.ReadAll(resp2.Body)
		resp2.Body.Close()
		if got := resp2.Header.Get("X-Echo-Host"); got != "" {
			t.Errorf("myapp.example.com still reached the backend after Unpublish (X-Echo-Host=%q, status=%d, body=%q)", got, resp2.StatusCode, body2)
		}
	})

	t.Run("stale If-Match PATCH gets a real 412 from Caddy, then Publish reconciles to one clean route", func(t *testing.T) {
		// This is the one subtest in the suite that induces and observes an
		// ACTUAL 412 Precondition Failed from a real Caddy admin API -- the
		// optimistic-concurrency response caddyedge_test.go's httptest fakes
		// can only approximate by hand-returning a canned 412 status. Because
		// this file is white-box (package caddyedge), it drives the same raw
		// primitives Publish's internal read-then-mutate loop uses (do,
		// mutate, idURL) directly, so the stale write is forced
		// deterministically instead of racing two goroutines and hoping one
		// loses.
		//
		// A separate hostname from the rest of this test keeps this subtest
		// independent of the routes the earlier subtests created/removed.
		ctx := context.Background()
		const hostname = "concurrent.example.com"
		id := IDFor(hostname)

		// 1. Publish once so /id/tailport-concurrent.example.com exists.
		if err := client.Publish(ctx, hostname, label, backendPort, nil); err != nil {
			t.Fatalf("initial Publish: %v", err)
		}

		// 2. GET the route directly (bypassing Publish) to capture its
		// current Etag, E1 -- the read half of the same read-then-mutate
		// dance Publish performs internally.
		_, status, e1, err := client.do(ctx, http.MethodGet, client.idURL(id), nil, "")
		if err != nil {
			t.Fatalf("GET %s: %v", id, err)
		}
		if status != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", id, status)
		}
		if e1 == "" {
			t.Fatalf("GET %s returned no Etag", id)
		}

		// 3. A VALID mutation using E1 must succeed AND genuinely change the
		// route's content, so the id's Etag is guaranteed to move off E1 no
		// matter how Caddy derives it. A byte-identical (no-op) PATCH can hash
		// to the SAME Etag, which would leave E1 still live and silently defeat
		// step 4's 412. The one field we can change WITHOUT tripping Publish's
		// different-backend ErrHostnameConflict guard in step 5 is auth: the
		// backend label:port must stay identical (Publish refuses to overwrite
		// a route whose backend differs -- see caddyedge.go), so we add
		// http_basic here and let Publish drop it again below. This is exactly
		// what a second tailport computer sharing this edge would do between
		// our GET and our next PATCH.
		bumpHash, err := bcrypt.GenerateFromPassword([]byte("etag-bump-password"), bcrypt.DefaultCost)
		if err != nil {
			t.Fatalf("bcrypt hash: %v", err)
		}
		bumpAuth := &BasicAuth{User: "tester", Hash: string(bumpHash)}
		status, body, err := client.mutate(ctx, http.MethodPatch, client.idURL(id), BuildRoute(hostname, label, backendPort, bumpAuth), e1)
		if err != nil {
			t.Fatalf("PATCH with fresh Etag E1: %v", err)
		}
		if status < 200 || status >= 300 {
			t.Fatalf("PATCH with fresh Etag E1 status = %d, want 2xx; body = %s", status, body)
		}

		// 3b. Confirm the setup is genuinely stale before depending on it: GET
		// the id again and assert its Etag actually moved off E1. The step-3
		// content change is designed to guarantee this under any Caddy Etag
		// model, but asserting it here turns a broken assumption into a clear
		// failure at its source rather than a confusing "want 412, got 2xx" at
		// step 4 -- important because this whole subtest only ever runs in CI.
		_, status, e2, err := client.do(ctx, http.MethodGet, client.idURL(id), nil, "")
		if err != nil {
			t.Fatalf("re-GET %s: %v", id, err)
		}
		if status != http.StatusOK {
			t.Fatalf("re-GET %s status = %d, want 200", id, status)
		}
		if e2 == "" || e2 == e1 {
			t.Fatalf("Etag did not move after step 3 (e1=%q, e2=%q); the stale-replay setup is not actually stale", e1, e2)
		}

		// 4. Replay a PATCH on the SAME id, still carrying the now-STALE E1.
		// The id's Etag moved to E2 in step 3, so E1 no longer matches
		// what's live. Real Caddy must reject this with 412 Precondition
		// Failed -- the exact optimistic-concurrency check Publish's retry
		// loop (caddyedge.go) relies on, here coming from a real caddy
		// process evaluating a real If-Match header instead of a fake
		// hand-coding the status.
		status, body, err = client.mutate(ctx, http.MethodPatch, client.idURL(id), BuildRoute(hostname, label, backendPort, nil), e1)
		if err != nil {
			t.Fatalf("PATCH with stale Etag E1: %v", err)
		}
		if status != http.StatusPreconditionFailed {
			t.Fatalf("PATCH with stale Etag E1 status = %d, want %d (real Caddy 412)", status, http.StatusPreconditionFailed)
		}

		// 5. Publish again through the public API. Internally this re-reads
		// the route (picking up the CURRENT Etag, never the stale E1) and its
		// PATCH must therefore succeed on the first attempt rather than
		// looping into ErrConcurrentUpdate. List must show exactly one route
		// for this hostname afterward, and it must still proxy -- proving
		// the client reconciles to a single clean route after the
		// concurrency event instead of leaving duplicate or broken state.
		if err := client.Publish(ctx, hostname, label, backendPort, nil); err != nil {
			t.Fatalf("Publish after concurrency event: %v", err)
		}
		routes, err := client.List(ctx)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		count := 0
		for _, r := range routes {
			if r.Hostname == hostname {
				count++
			}
		}
		if count != 1 {
			t.Errorf("routes for %s after concurrency event = %d, want exactly 1", hostname, count)
		}

		req, _ := http.NewRequest(http.MethodGet, proxyBase+"/", nil)
		req.Host = hostname
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request after concurrency event: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("status after concurrency event = %d, want 200", resp.StatusCode)
		}
	})
}

// TestCaddyIntegrationTailnetIPAddressing (kata e055) proves both IP-addressing
// hops against a real caddy:
//
//   - Admin hop: the admin API's admin.origins admits ONLY the edge's name
//     ("edge-box:<port>", what the edge image derives from TS_HOSTNAME). The
//     EdgeClient under IP addressing dials 127.0.0.1 (standing in for the edge
//     peer's tailnet IP) and is admitted because it sends Host: edge-box:<port>;
//     the same dial with Host: 127.0.0.1:<port> is refused 403 (the control).
//   - Backend hop: the backend is a stand-in for Tailscale Serve's Host
//     routing -- it answers 200 only for Host "<its label>:<port>" and 404s
//     anything else, including the IP Host (the 6ypk/e055 live evidence). An
//     IP-dial route reaches it with the label Host; a route whose Host is the
//     IP gets the 404 (the control). A label-dial route ("localhost", a name
//     that resolves here) coexists on the same edge, both list under their own
//     labels, and republishing it under IP addressing PATCHes it in place.
func TestCaddyIntegrationTailnetIPAddressing(t *testing.T) {
	skipUnlessCaddy(t)

	adminPort := freePort(t)
	httpPort := freePort(t)
	adminAddr := fmt.Sprintf("127.0.0.1:%d", adminPort)
	adminURL := "http://" + adminAddr
	httpAddr := fmt.Sprintf("127.0.0.1:%d", httpPort)
	const edgeName = "edge-box"
	edgeOrigin := fmt.Sprintf("%s:%d", edgeName, adminPort)

	cfg := map[string]any{
		"admin": map[string]any{
			"listen":  adminAddr,
			"origins": []string{edgeOrigin}, // the NAME only, like the edge image
		},
		"apps": map[string]any{
			"http": map[string]any{
				"servers": map[string]any{
					"tailport": map[string]any{
						"listen":          []string{httpAddr},
						"automatic_https": map[string]any{"disable": true},
						"routes":          []any{},
					},
				},
			},
		},
	}
	startCaddyProbeHost(t, cfg, adminURL, edgeOrigin)
	ctx := context.Background()

	// Admin hop.
	client, err := EdgeClient(edgeName, adminPort, "tailport", true, func(name string) (string, error) {
		if name != edgeName {
			return "", fmt.Errorf("%q is not a machine on this tailnet", name)
		}
		return "127.0.0.1", nil
	})
	if err != nil {
		t.Fatalf("EdgeClient: %v", err)
	}
	if _, err := client.List(ctx); err != nil {
		t.Fatalf("List by IP with Host %s: %v (admin.origins should admit the name)", edgeOrigin, err)
	}
	bare := &Client{AdminURL: adminURL, ServerName: "tailport"} // IP dial, IP Host
	if _, err := bare.List(ctx); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("control: List with Host %s = %v, want a 403 from admin.origins", adminAddr, err)
	}

	// Backend hop: a Serve stand-in that routes on Host.
	var backendPort int
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case fmt.Sprintf("backend-box:%d", backendPort), fmt.Sprintf("localhost:%d", backendPort):
			w.Header().Set("X-Echo-Host", r.Host)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r) // Serve 404s a Host it has no handler for (an IP, the public name)
		}
	}))
	t.Cleanup(backend.Close)
	backendPort = backend.Listener.Addr().(*net.TCPAddr).Port
	get := func(host string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, "http://"+httpAddr+"/", nil)
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request %s: %v", host, err)
		}
		resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("X-Echo-Host")
	}

	ipBackend := Backend{Label: "backend-box", Dial: "127.0.0.1", Port: backendPort}
	if err := client.PublishBackend(ctx, "ipdial.example.com", ipBackend, nil); err != nil {
		t.Fatalf("PublishBackend (IP dial): %v", err)
	}
	if code, echo := get("ipdial.example.com"); code != http.StatusOK || echo != fmt.Sprintf("backend-box:%d", backendPort) {
		t.Errorf("IP-dial route: status %d, backend saw Host %q; want 200 with backend-box:%d", code, echo, backendPort)
	}
	// Control: the same IP dial with the IP as Host (the pre-6ypk shape) 404s.
	if err := client.Publish(ctx, "iphost.example.com", "127.0.0.1", backendPort, nil); err != nil {
		t.Fatalf("Publish (IP Host control): %v", err)
	}
	if code, _ := get("iphost.example.com"); code != http.StatusNotFound {
		t.Errorf("control: a route whose Host is the IP got %d, want the stand-in's 404", code)
	}

	// A label-dial route from "another machine" on the same edge.
	if err := client.Publish(ctx, "label.example.com", "localhost", backendPort, nil); err != nil {
		t.Fatalf("Publish (label dial): %v", err)
	}
	if code, echo := get("label.example.com"); code != http.StatusOK || echo != fmt.Sprintf("localhost:%d", backendPort) {
		t.Errorf("label-dial route: status %d, Host %q", code, echo)
	}
	routes, err := client.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byHost := map[string]RouteInfo{}
	for _, r := range routes {
		byHost[r.Hostname] = r
	}
	if r := byHost["ipdial.example.com"]; r.Label != "backend-box" || r.Dial != "127.0.0.1" || r.Port != backendPort || !r.Owned {
		t.Errorf("IP-dial route lists as %+v, want label backend-box dialing 127.0.0.1", r)
	}
	if r := byHost["label.example.com"]; r.Label != "localhost" || r.Dial != "localhost" || !r.Owned {
		t.Errorf("label-dial route lists as %+v, want label localhost dialing localhost", r)
	}

	// Republish the label-dial route under IP addressing: a PATCH in place, one
	// route, still reaching the backend with its label Host.
	if err := client.PublishBackend(ctx, "label.example.com", Backend{Label: "localhost", Dial: "127.0.0.1", Port: backendPort}, nil); err != nil {
		t.Fatalf("republish label route by IP: %v", err)
	}
	routes, _ = client.List(ctx)
	n := 0
	for _, r := range routes {
		if r.Hostname == "label.example.com" {
			n++
			if r.Dial != "127.0.0.1" || r.Label != "localhost" {
				t.Errorf("after republish: %+v, want localhost dialing 127.0.0.1", r)
			}
		}
	}
	if n != 1 {
		t.Errorf("routes for label.example.com after republish = %d, want 1", n)
	}
	if code, echo := get("label.example.com"); code != http.StatusOK || echo != fmt.Sprintf("localhost:%d", backendPort) {
		t.Errorf("after republish: status %d, Host %q", code, echo)
	}

	// Unpublish by label, whatever the route dials.
	for host, label := range map[string]string{"ipdial.example.com": "backend-box", "label.example.com": "localhost", "iphost.example.com": "127.0.0.1"} {
		if err := client.Unpublish(ctx, host, label, backendPort); err != nil {
			t.Errorf("Unpublish %s: %v", host, err)
		}
	}
	if routes, _ := client.List(ctx); len(routes) != 0 {
		t.Errorf("routes left after unpublish: %+v", routes)
	}
}

// TestBootstrapConfigAcceptedByCaddy validates that
// packaging/caddy-edge/bootstrap-caddy.json.example -- the tracked template the
// edge's boot config is generated from (server_name "tailport", widened admin
// origins, empty routes) -- is accepted by a real caddy binary.
//
// It uses `caddy validate`, not `caddy run`, deliberately: validate loads and
// PROVISIONS the config end to end (checking it is well-formed and every
// referenced module is valid) but never STARTS it, so it never attempts to
// bind the bootstrap file's literal :443/:80 listeners. Binding those would
// need root and would violate this test's "never touch a real privileged
// port" contract -- and this way the exact, unmodified bytes tailport ships
// are what gets checked, not a rewritten copy.
func TestBootstrapConfigAcceptedByCaddy(t *testing.T) {
	skipUnlessCaddy(t)

	bootstrapPath, err := filepath.Abs(filepath.Join("..", "..", "packaging", "caddy-edge", "bootstrap-caddy.json.example"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bootstrapPath); err != nil {
		t.Fatalf("bootstrap config not found at %s: %v", bootstrapPath, err)
	}

	dir := t.TempDir()
	xdgConfig := filepath.Join(dir, "xdg-config")
	xdgData := filepath.Join(dir, "xdg-data")
	for _, d := range []string{xdgConfig, xdgData} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	// Native JSON -- no `--adapter json` (see startCaddy's note; it errors on modern caddy).
	cmd := exec.Command("caddy", "validate", "--config", bootstrapPath)
	cmd.Env = append(os.Environ(),
		"XDG_CONFIG_HOME="+xdgConfig,
		"XDG_DATA_HOME="+xdgData,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("caddy validate %s: %v\n%s", bootstrapPath, err, out)
	}
	t.Logf("caddy validate output:\n%s", out)
}
