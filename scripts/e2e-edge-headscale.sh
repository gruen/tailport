#!/usr/bin/env bash
# e2e-edge-headscale.sh -- hermetic end-to-end test of the Caddy-edge publish
# path (kata 4xca) with MagicDNS OFF and ON (kata e055), with no real tailnet,
# no Fly app and no public DNS.
#
#   scripts/e2e-edge-headscale.sh [off|on|both]   (default: both)
#   scripts/e2e-edge-headscale.sh clean [--images]
#
# The protocol (when to run it, inspecting a kept stack, gotchas) is in
# scripts/e2e-edge-headscale/README.md.
#
# What runs, all in containers (podman or docker):
#   tpe2e-headscale  a throwaway headscale control server, dns.magic_dns set
#                    per mode (scripts/e2e-edge-headscale/headscale.yaml.tmpl)
#   tpe2e-edge       the REAL packaging/caddy-edge image, unmodified except for
#                    a test bootstrap that issues certs from Caddy's internal CA
#                    (no ACME); tailnet name "caddy"
#   tpe2e-backend    a tailnet machine "appbox" running the REAL tailport binary
#                    (built here, CGO off) in tmux, plus a stand-in app on
#                    127.0.0.1:18999 shared with `tailscale serve`
#
# Per mode it drives the TUI exactly as a person would (a, /18999, d,
# hostname, n, y) and asserts:
#   1. tailscaled reports MagicDNSEnabled as configured, and with it off,
#      the edge cannot resolve the backend's name;
#   2. `tailport status` shows the serve row under the tailnet machine name;
#   3. the edge route dials the backend's tailnet IP (off) or its name (on),
#      always with Host: appbox:18999 so `tailscale serve` matches it;
#   4. a public HTTPS request through the edge returns the app's body;
#   5. `d` on the published row removes the edge route again.
#
# Isolation: only containers named tpe2e-* are created and removed (with
# their anonymous volumes); headscale's state lives in a mktemp dir. Ports
# 18080 (headscale) and 18443 (edge HTTPS) are bound on 127.0.0.1 only.
# TPE2E_KEEP=1 leaves the last mode's stack running for poking at; `clean`
# removes it (and `clean --images` the two images this script builds).
#
# Networking: rootless podman (pasta) cannot build a shared bridge without the
# host's bridge module, so in that case every node reaches headscale through
# host loopback (pasta --map-host-loopback) and peers relay over Tailscale's
# public DERP servers. With docker or rootful podman the containers share a
# user-defined network (TPE2E_SUBNET, default 172.29.199.0/24) instead.
# Either way it needs internet access: images, and the public DERP map.
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
DIR="$ROOT/scripts/e2e-edge-headscale"
MODES=${1:-both}
case "$MODES" in
  both) MODES="off on" ;;
  off | on | clean) ;;
  *) echo "usage: $0 [off|on|both] | clean [--images]" >&2; exit 2 ;;
esac

if [ -n "${TPE2E_RUNTIME:-}" ]; then RT=$TPE2E_RUNTIME
elif command -v podman >/dev/null 2>&1; then RT=podman
else RT=docker; fi
NET_MODE=bridge
if [ "$RT" = podman ] && [ "$(podman info --format '{{.Host.Security.Rootless}}')" = true ]; then
  NET_MODE=pasta
fi

HS_PORT=18080
EDGE_PORT=18443
APP_PORT=18999
LABEL=e2e-app
DOMAIN=pub.test
PUBLIC="$LABEL.$DOMAIN"

if [ "$NET_MODE" = pasta ]; then
  LOOP=169.254.1.3
  NODE_NET=(--network "pasta:--map-host-loopback,$LOOP")
  LOGIN="http://$LOOP:$HS_PORT"
  HS_NET=(-p "127.0.0.1:$HS_PORT:8080")
else
  # A fixed address, not the container name: with MagicDNS off tailscaled
  # rewrites the node's resolv.conf, which drops the runtime's embedded DNS.
  SUBNET=${TPE2E_SUBNET:-172.29.199.0/24}
  HS_IP=${SUBNET%.*}.10
  NODE_NET=(--network tpe2e)
  LOGIN="http://$HS_IP:8080"
  HS_NET=(--network tpe2e --ip "$HS_IP" -p "127.0.0.1:$HS_PORT:8080")
fi
TUN=(--device /dev/net/tun --cap-add NET_ADMIN --cap-add NET_RAW)

# teardown removes exactly what this script creates, by name: the three
# tpe2e-* containers with their anonymous volumes, and the tpe2e network.
# Never a `volume prune` / `system prune`: on a shared machine those delete
# other projects' data (one wiped 13 unrelated volumes on 2026-12-09, z1kt).
teardown() {
  "$RT" rm -f -v tpe2e-backend tpe2e-edge tpe2e-headscale >/dev/null 2>&1 || true
  "$RT" network rm tpe2e >/dev/null 2>&1 || true
}

if [ "$MODES" = clean ]; then
  teardown
  if [ "${2:-}" = --images ]; then
    # Only the two images this script builds; the upstream base images
    # (headscale, tailscale, caddy) are left for the runtime's own cache.
    "$RT" rmi tpe2e-edge tpe2e-backend >/dev/null 2>&1 || true
  fi
  rm -rf "${TMPDIR:-/tmp}"/tpe2e.*
  echo "e2e-edge-headscale: removed tpe2e-* containers, network and work dirs${2:+ and images}"
  exit 0
fi

WORK=$(mktemp -d "${TMPDIR:-/tmp}/tpe2e.XXXXXX")
FAILS=0
pass() { printf 'PASS  %s\n' "$*"; }
fail() { printf 'FAIL  %s\n' "$*"; FAILS=$((FAILS + 1)); }
say() { printf '\n== %s\n' "$*"; }

on_exit() {
  if [ "${TPE2E_KEEP:-}" = 1 ]; then
    # The kept containers bind-mount headscale's state and the tailport
    # binary from $WORK, so it has to outlive the script. `clean` removes it.
    echo "TPE2E_KEEP=1: stack left running (work dir $WORK)."
    echo "Inspect it per scripts/e2e-edge-headscale/README.md; remove it with: $0 clean"
    return
  fi
  teardown
  rm -rf "$WORK"
}
trap on_exit EXIT

# wait_for <seconds> <description> <command...>: poll until the command
# succeeds, never a bare sleep for something with variable latency.
wait_for() {
  local secs=$1 what=$2; shift 2
  for _ in $(seq 1 "$secs"); do
    if "$@" >/dev/null 2>&1; then return 0; fi
    sleep 1
  done
  echo "timed out after ${secs}s waiting for: $what" >&2
  return 1
}
bx() { "$RT" exec tpe2e-backend "$@"; }
ex() { "$RT" exec tpe2e-edge "$@"; }
pane() { bx tmux capture-pane -p -t tp; }
pane_has() { pane | grep -qF -- "$1"; }
ts_json() { "$RT" exec "$1" tailscale status --json; }
routes() { ex wget -qO- "http://127.0.0.1:2019/config/apps/http/servers/tailport/routes"; }

say "building tailport (CGO off) and images with $RT ($NET_MODE networking)"
(cd "$ROOT" && CGO_ENABLED=0 go build -o "$WORK/tailport" ./cmd/tailport)
"$RT" build -q -t tpe2e-edge "$ROOT/packaging/caddy-edge" >/dev/null
"$RT" build -q -t tpe2e-backend -f "$DIR/backend.Containerfile" "$DIR" >/dev/null

run_mode() {
  local mode=$1 magic=false
  [ "$mode" = on ] && magic=true
  say "MagicDNS $mode"
  teardown
  if [ "$NET_MODE" = bridge ]; then "$RT" network create --subnet "$SUBNET" tpe2e >/dev/null; fi

  mkdir -p "$WORK/$mode/conf" "$WORK/$mode/data"
  sed -e "s/__MAGIC_DNS__/$magic/" -e "s|^server_url: .*|server_url: $LOGIN|" \
    "$DIR/headscale.yaml.tmpl" >"$WORK/$mode/conf/config.yaml"
  "$RT" run -d --name tpe2e-headscale "${HS_NET[@]}" \
    -v "$WORK/$mode/conf:/etc/headscale:ro" -v "$WORK/$mode/data:/var/lib/headscale" \
    docker.io/headscale/headscale:stable serve >/dev/null
  wait_for 30 "headscale health" curl -fs "http://127.0.0.1:$HS_PORT/health"
  "$RT" exec tpe2e-headscale headscale users create e2e >/dev/null
  local uid key
  uid=$("$RT" exec tpe2e-headscale headscale users list -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)[0]["id"])')
  key=$("$RT" exec tpe2e-headscale headscale preauthkeys create -u "$uid" --reusable -e 1h -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)["key"])')

  "$RT" run -d --name tpe2e-edge "${NODE_NET[@]}" "${TUN[@]}" -p "127.0.0.1:$EDGE_PORT:443" \
    -e TS_AUTHKEY="$key" -e TS_LOGIN_SERVER="$LOGIN" -e TS_HOSTNAME=caddy \
    -v "$DIR/bootstrap-caddy.e2e.json:/etc/caddy/bootstrap-caddy.json.example:ro" \
    tpe2e-edge >/dev/null
  "$RT" run -d --name tpe2e-backend "${NODE_NET[@]}" "${TUN[@]}" \
    -e TS_AUTHKEY="$key" -e TS_LOGIN_SERVER="$LOGIN" -e TS_HOSTNAME=appbox \
    -v "$WORK/tailport:/usr/local/bin/tailport:ro" \
    tpe2e-backend >/dev/null

  peer_online() {
    ts_json tpe2e-backend | python3 -c 'import json,sys; s=json.load(sys.stdin); sys.exit(0 if any(p["HostName"]=="caddy" and p.get("Online") for p in (s.get("Peer") or {}).values()) else 1)'
  }
  wait_for 60 "backend sees caddy online" peer_online
  wait_for 60 "edge admin API up" routes
  wait_for 30 "tailnet path backend -> edge" bx tailscale ping --until-direct=false -c 1 caddy

  # 1. what tailscaled reports, and whether names resolve
  local st self_ip got_magic
  st=$(ts_json tpe2e-backend)
  got_magic=$(python3 -c 'import json,sys; print(str(json.loads(sys.argv[1])["CurrentTailnet"]["MagicDNSEnabled"]).lower())' "$st")
  self_ip=$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["Self"]["TailscaleIPs"][0])' "$st")
  if [ "$got_magic" = "$magic" ]; then pass "tailscaled reports MagicDNSEnabled=$got_magic"; else fail "MagicDNSEnabled=$got_magic, want $magic"; fi
  if [ "$mode" = off ]; then
    if ex getent hosts appbox >/dev/null 2>&1; then fail "edge resolves 'appbox' with MagicDNS off (test is not isolating DNS)"
    else pass "edge cannot resolve 'appbox' (no MagicDNS)"; fi
  fi

  # the stand-in app, served on the tailnet like any port tailport finds
  bx sh -c "caddy respond --listen 127.0.0.1:$APP_PORT --body 'tpe2e ok' >/tmp/app.log 2>&1 &"
  wait_for 15 "app listening" bx curl -fs "http://127.0.0.1:$APP_PORT/"
  bx tailscale serve --bg --http="$APP_PORT" "$APP_PORT" >/dev/null
  bx sh -c "mkdir -p /root/.config/tailport && printf 'caddy:\n  hostname: caddy\n  domain: $DOMAIN\n' >/root/.config/tailport/config.yaml"

  # 2. the serve row's URL uses the tailnet machine name, not the OS hostname
  local status_json
  status_json=$(bx tailport status --json)
  if python3 -c 'import json,sys; rows=json.loads(sys.argv[1])["ports"]; sys.exit(0 if any(r.get("url")==sys.argv[2] for r in rows) else 1)' "$status_json" "http://appbox:$APP_PORT"; then
    pass "tailport status shows http://appbox:$APP_PORT"
  else
    fail "tailport status serve URL is not http://appbox:$APP_PORT: $status_json"
  fi

  # 3. publish through the real TUI
  bx tmux new-session -d -s tp -x 160 -y 40 tailport
  wait_for 20 "TUI up" pane_has "listening on"
  bx tmux send-keys -t tp a
  bx tmux send-keys -t tp / "$APP_PORT" Enter
  wait_for 10 "port $APP_PORT focused" pane_has ":$APP_PORT"
  bx tmux send-keys -t tp d
  wait_for 10 "hostname prompt" pane_has "public hostname"
  bx tmux send-keys -t tp C-u
  bx tmux send-keys -t tp -l "$LABEL"
  bx tmux send-keys -t tp Enter
  wait_for 10 "auth prompt" pane_has "basic auth"
  bx tmux send-keys -t tp n
  wait_for 10 "publish confirm" pane_has "https://$PUBLIC"
  bx tmux send-keys -t tp y
  if wait_for 30 "published row" sh -c "'$RT' exec tpe2e-backend tmux capture-pane -p -t tp | grep -q '◆.*https://$PUBLIC'"; then
    pass "TUI publish shows https://$PUBLIC"
  else
    fail "TUI never showed the published row"; pane >&2
  fi

  local want_dial="appbox:$APP_PORT"
  [ "$mode" = off ] && want_dial="$self_ip:$APP_PORT"
  local route
  route=$(routes | python3 -c 'import json,sys
for r in json.load(sys.stdin) or []:
  for x in r.get("handle", []):
    if x.get("handler") == "reverse_proxy":
      print(r.get("@id"), x["upstreams"][0]["dial"], (x.get("headers", {}).get("request", {}).get("set", {}).get("Host") or [""])[0])')
  if [ "$route" = "tailport-$PUBLIC $want_dial appbox:$APP_PORT" ]; then
    pass "edge route dials $want_dial with Host appbox:$APP_PORT"
  else
    fail "edge route is '$route', want 'tailport-$PUBLIC $want_dial appbox:$APP_PORT'"
  fi

  # 4. the public side
  local body
  body=$(curl -sk --max-time 20 --resolve "$PUBLIC:$EDGE_PORT:127.0.0.1" "https://$PUBLIC:$EDGE_PORT/" || true)
  if [ "$body" = "tpe2e ok" ]; then pass "public https://$PUBLIC -> tpe2e ok"; else fail "public request returned '$body'"; fi

  # 5. unpublish (`d` on the focused published row)
  bx tmux send-keys -t tp d
  if wait_for 20 "route removed" sh -c "'$RT' exec tpe2e-edge wget -qO- http://127.0.0.1:2019/config/apps/http/servers/tailport/routes | grep -qx '\[\]'"; then
    pass "d removed the edge route"
  else
    fail "edge route still present after d: $(routes)"
  fi
  bx tmux kill-session -t tp >/dev/null 2>&1 || true
}

for m in $MODES; do run_mode "$m"; done

echo
if [ "$FAILS" -eq 0 ]; then echo "e2e-edge-headscale: all checks passed ($MODES)"; else echo "e2e-edge-headscale: $FAILS check(s) FAILED"; exit 1; fi
