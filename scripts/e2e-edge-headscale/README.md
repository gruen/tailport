# Edge end-to-end harness (headscale)

`scripts/e2e-edge-headscale.sh` tests the Caddy-edge publish path end to end
in containers. It needs no tailnet, Fly app or domain (kata 4xca). Each run
boots three containers on a throwaway [headscale](https://headscale.net)
tailnet:

- the real `packaging/caddy-edge` image;
- a backend running the real tailport binary in tmux;
- headscale itself, as the control server.

The script then publishes through the TUI, once with MagicDNS off and once
with it on (kata e055). What that proves, and what it doesn't, is listed in
[packaging/caddy-edge/README.md](../../packaging/caddy-edge/README.md#what-is-and-isnt-proven).

## When to run it

Run it before closing any change that touches the publish round trip:

- `internal/caddyedge`;
- the `d`/`e` publish flow in `internal/ui`;
- tailnet reading in `internal/tsserve`;
- `tailnet.addressing`;
- `statusreport`'s publish rows;
- anything under `packaging/caddy-edge` (Dockerfile, `entrypoint.sh`, the
  bootstrap template).

Cite the PASS lines, or the CI run URL, in the kata close message
(AGENTS.md, Verification bar). Dispatch it once around a release that
includes such changes (RELEASING.md).

## Running it

```sh
scripts/e2e-edge-headscale.sh          # MagicDNS off, then on (fresh stack each)
scripts/e2e-edge-headscale.sh off      # one mode
scripts/e2e-edge-headscale.sh on
```

It prints one `PASS`/`FAIL` line per check and exits non-zero on any
failure. A mode takes a few minutes the first time (image builds), and about
a minute after that.

In CI the opt-in workflow `.github/workflows/edge-e2e.yml` runs the same
script under docker. Trigger it with `[ci edge]` in a pushed commit message,
or by hand:

```sh
gh workflow run edge-e2e.yml --ref main
```

**Needs:**

- podman or docker;
- `/dev/net/tun`, because tailscaled runs in kernel mode with `NET_ADMIN`;
- Go, `python3` and `curl` on the host;
- internet access: base images, Go modules, and Tailscale's public DERP map;
- free host ports `127.0.0.1:18080` (headscale) and `127.0.0.1:18443` (the
  edge's HTTPS). Both are bound to loopback only.

**Knobs:**

- `TPE2E_RUNTIME=podman|docker` forces a runtime. By default it uses podman
  when installed, else docker.
- `TPE2E_SUBNET` sets the bridge-mode subnet. The default is `172.29.199.0/24`.
- `TPE2E_KEEP=1` leaves the last mode's stack running (see below).

## What's here

| File | Role |
|---|---|
| `headscale.yaml.tmpl` | headscale config. The script fills in `dns.magic_dns` and `server_url`. Keeps each node's own resolver (`override_local_dns: false`), so MagicDNS is the only way a tailnet name could resolve. |
| `bootstrap-caddy.e2e.json` | Replaces the edge's `bootstrap-caddy.json.example` at runtime (bind mount). Identical except for a `tls` policy that issues certificates from Caddy's internal CA, since ACME can't work here. |
| `backend.Containerfile` | The backend image: `tailscale/tailscale:stable` plus bash, tmux, curl and a `caddy` binary. Caddy only serves the stand-in app (`caddy respond`). The tailport binary is bind-mounted, not baked in. |
| `backend-entrypoint.sh` | Starts tailscaled, runs `tailscale up --login-server`, then idles. The script drives everything else with `exec`. |

The edge runs from `packaging/caddy-edge` as shipped. It joins headscale
through `entrypoint.sh`'s optional `TS_LOGIN_SERVER`.

## Topology

```
host 127.0.0.1:18080 ──► tpe2e-headscale   control server, dns.magic_dns off|on
                              ▲ login + netmap
             ┌────────────────┴─────────────────┐
     tpe2e-edge  (tailnet "caddy")       tpe2e-backend  (tailnet "appbox")
     tailscaled + Caddy, real image      tailscaled + tailport in tmux
     admin :2019 via tailscale serve     app on 127.0.0.1:18999,
                                         tailscale serve --http=18999
host 127.0.0.1:18443 ──► edge :443       the "public" side: curl --resolve
```

**Networking.** The two modes differ in how the containers reach headscale
and each other:

- **Rootless podman (pasta).** Rootless podman can't create a bridge network
  unless the host already has the `bridge`/`veth` kernel modules loaded
  (`netavark: create bridge: Netlink error: Operation not supported`).
  Instead, headscale publishes on host loopback, and the nodes reach it at
  `169.254.1.3` through `--network pasta:--map-host-loopback,169.254.1.3`.
  Tailnet traffic between the nodes relays over Tailscale's public DERP
  servers.
- **Docker or rootful podman (bridge).** A user-defined network `tpe2e` on a
  fixed subnet, with headscale at `.10`. It uses a fixed address rather than
  the container name; see the gotchas below.

## Inspecting a kept stack

```sh
TPE2E_KEEP=1 scripts/e2e-edge-headscale.sh off
```

When the run ends, the stack is still up. The app is running and served on
the tailnet, but the test's own publish has already been removed by `d`.
Substitute `docker` for `podman` if that's your runtime.

```sh
# What tailscaled reports (MagicDNSEnabled, the machine's DNS name)
podman exec tpe2e-backend tailscale status --json | python3 -c \
  'import json,sys; s=json.load(sys.stdin); print(s["CurrentTailnet"], s["Self"]["DNSName"])'

# Names don't resolve with MagicDNS off
podman exec tpe2e-edge getent hosts appbox || echo "no resolve"

# How tailscale serve matches Host: label or FQDN -> 200, the bare IP -> 404.
# The edge image has no curl; use busybox wget.
IP=$(podman exec tpe2e-backend tailscale ip -4)
for h in appbox:18999 appbox.tail.test:18999 "$IP:18999"; do
  podman exec tpe2e-edge wget -S -qO- --header "Host: $h" "http://$IP:18999/" 2>&1 | grep HTTP/
done

# The edge's routes. Use 127.0.0.1, not localhost: the admin API listens on
# IPv4, and localhost can resolve to ::1.
podman exec tpe2e-edge wget -qO- http://127.0.0.1:2019/config/apps/http/servers/tailport/routes

# Drive the TUI yourself (publish: a, /18999 Enter, d, hostname, n, y)
podman exec -it tpe2e-backend tmux new -s me tailport

# The public side, once something is published
curl -sk --resolve e2e-app.pub.test:18443:127.0.0.1 https://e2e-app.pub.test:18443/

# headscale (distroless: no shell, run the binary directly)
podman exec tpe2e-headscale headscale nodes list
```

## Cleanup

```sh
scripts/e2e-edge-headscale.sh clean            # tpe2e-* containers (+ their volumes), network, work dirs
scripts/e2e-edge-headscale.sh clean --images   # also the two images it builds (tpe2e-edge, tpe2e-backend)
```

The upstream base images (`headscale/headscale`, `tailscale/tailscale`,
`caddy`) are left in the runtime's cache. Never clean up with
`volume prune`, `system prune` or `image prune`. They act on everything
unreferenced on the machine, not just this harness. A `podman volume prune`
here once deleted 13 unrelated volumes (kata z1kt).

## Gotchas found while building it

- **`tailscale ping` exits 1 over DERP.** It prints a pong and then fails with
  "direct connection not established". The readiness check uses
  `--until-direct=false`.
- **Flipping `dns.magic_dns` didn't reach connected nodes.** Editing headscale
  (v0.29.8) and restarting it, even followed by `tailscale down`/`up` on each
  node, left the nodes reporting `MagicDNSEnabled=false`. Not diagnosed. Each
  mode boots a fresh stack instead.
- **MagicDNS off still rewrites `/etc/resolv.conf`.** With no nameservers
  configured, tailscaled writes `search tail.test` and nothing else. The node
  loses the runtime's embedded DNS, so bridge mode reaches headscale by a
  fixed IP and not by container name. It also guarantees that no tailnet name
  resolves, which is the condition under test.
- **Tailnet names must not match container names.** The containers are named
  `tpe2e-*` and the tailnet machines `caddy` and `appbox`. If a container
  were named `caddy`, the runtime's DNS could resolve it and hide a
  MagicDNS-off failure.
- **The container's OS hostname is random** (e.g. `d0a6f52f6c35`) and differs
  from its tailnet name. That is how this harness caught kata zva9: tailnet
  URLs built from `os.Hostname()`. The `tailport status` check pins the fix.
- **headscale isn't Tailscale's control plane.** It reports a MagicDNS-off
  tailnet the same way to the client: machine names kept under
  `base_domain`, and `MagicDNSEnabled=false`. Behavior that only Tailscale's
  hosted service has is still unproven here.
