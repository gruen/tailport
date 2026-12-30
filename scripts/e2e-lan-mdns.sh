#!/usr/bin/env bash
# e2e-lan-mdns.sh -- checks tailport's LAN routes (kata 8tvd) against a REAL
# avahi mDNS responder, in one throwaway container, with nothing installed or
# started on the host.
#
#   scripts/e2e-lan-mdns.sh
#   scripts/e2e-lan-mdns.sh clean [--images]
#
# The protocol (when to run it, what it proves, gotchas) is in
# scripts/e2e-lan-mdns/README.md.
#
# The container (tpe2e-mdns) runs avahi as host-name "tpmdns" while its OS
# hostname is "tpe2e-osname", two stand-in apps (one bound to 0.0.0.0, one to
# the container's LAN IP), and the REAL tailport binary (built here, CGO off,
# like the release). It asserts:
#   1. `tailport status --json` lists the LAN-IP-bound app at
#      http://tpmdns.local:PORT: tailport's PTR query got avahi's answer;
#   2. the TUI shows both apps' LAN routes by that name;
#   3. Q on the 0.0.0.0 app's LAN route draws both codes, captioned
#      "by name (mDNS)" (a responder answered) and "by IP";
#   4. with avahi stopped, `auto` falls back to the IP;
#   5. with avahi stopped, `mdns` shows the OS-hostname guess plus the note.
#
# Isolation: with rootless podman the container uses pasta with UDP, TCP and
# ICMP forwarding OFF, so its mDNS traffic never reaches the host's real LAN.
# With docker (CI) it sits on the default bridge, which doesn't forward
# multicast off the host. Only the container named tpe2e-mdns and the image
# tpe2e-mdns are ever created or removed. TPE2E_KEEP=1 leaves the container
# running; `clean` removes it (and `clean --images` the image).
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
DIR="$ROOT/scripts/e2e-lan-mdns"
CMD=${1:-run}
case "$CMD" in
  run | clean) ;;
  *) echo "usage: $0 | clean [--images]" >&2; exit 2 ;;
esac

if [ -n "${TPE2E_RUNTIME:-}" ]; then RT=$TPE2E_RUNTIME
elif command -v podman >/dev/null 2>&1; then RT=podman
else RT=docker; fi
NET=()
if [ "$RT" = podman ]; then
  NET=(--network 'pasta:--no-udp,--no-tcp,--no-icmp')
fi

NAME=tpmdns.local
OSNAME=tpe2e-osname
WIDE=48201
NARROW=48203

# teardown removes exactly what this script creates, by name. Never a
# `volume prune` / `system prune` (kata z1kt).
teardown() { "$RT" rm -f -v tpe2e-mdns >/dev/null 2>&1 || true; }

if [ "$CMD" = clean ]; then
  teardown
  rm -rf "${TMPDIR:-/tmp}"/tpe2e-mdns.*
  if [ "${2:-}" = --images ]; then "$RT" rmi tpe2e-mdns >/dev/null 2>&1 || true; fi
  echo "e2e-lan-mdns: cleaned"
  exit 0
fi

FAILS=0
pass() { printf 'PASS  %s\n' "$*"; }
fail() { printf 'FAIL  %s\n' "$*"; FAILS=$((FAILS + 1)); }
cx() { "$RT" exec tpe2e-mdns "$@"; }
pane() { cx tmux capture-pane -p -t tp 2>/dev/null || true; }

# wait_for SECONDS WHAT CMD...: poll CMD until it succeeds.
wait_for() {
  local secs=$1 what=$2; shift 2
  local end=$((SECONDS + secs))
  until "$@" >/dev/null 2>&1; do
    if [ "$SECONDS" -ge "$end" ]; then echo "timed out waiting for $what" >&2; return 1; fi
    sleep 0.5
  done
}

WORK=$(mktemp -d "${TMPDIR:-/tmp}/tpe2e-mdns.XXXXXX")
cleanup() {
  if [ "${TPE2E_KEEP:-}" = 1 ]; then
    echo "TPE2E_KEEP=1: container tpe2e-mdns left running (work dir $WORK)."
    echo "  e.g. $RT exec -it tpe2e-mdns tmux attach -t tp   |   $0 clean"
  else
    teardown
    rm -rf "$WORK"
  fi
}
trap cleanup EXIT

echo "== building tailport (CGO off) and the tpe2e-mdns image ($RT)"
(cd "$ROOT" && CGO_ENABLED=0 go build -o "$WORK/tailport" ./cmd/tailport)
"$RT" build -q -t tpe2e-mdns -f "$DIR/Containerfile" "$DIR" >/dev/null

teardown
"$RT" run -d --name tpe2e-mdns --hostname "$OSNAME" "${NET[@]}" \
  -v "$WORK/tailport:/usr/local/bin/tailport:ro" tpe2e-mdns sleep infinity >/dev/null

LANIP=$(cx sh -c "ip -4 -o addr show scope global | awk '{print \$4}' | cut -d/ -f1 | head -n1")
if [ -z "$LANIP" ]; then fail "container has no global IPv4 address"; exit 1; fi
echo "== container LAN address $LANIP, OS hostname $(cx hostname)"

"$RT" exec -d tpe2e-mdns sh -c 'avahi-daemon --no-drop-root --no-chroot --no-rlimits >/tmp/avahi.log 2>&1' >/dev/null
if wait_for 30 "avahi startup" cx grep -q "Server startup complete" /tmp/avahi.log; then
  pass "avahi up: $(cx grep -o 'Host name is [^.]*\.local' /tmp/avahi.log | tail -n1)"
else
  fail "avahi never finished starting"; cx cat /tmp/avahi.log >&2 || true; exit 1
fi

"$RT" exec -d tpe2e-mdns python3 -m http.server "$WIDE" --bind 0.0.0.0 >/dev/null
"$RT" exec -d tpe2e-mdns python3 -m http.server "$NARROW" --bind "$LANIP" >/dev/null
wait_for 15 "stand-in apps" sh -c "'$RT' exec tpe2e-mdns ss -Hltn | grep -q ':$WIDE ' && '$RT' exec tpe2e-mdns ss -Hltn | grep -q ':$NARROW '"

# status_url CONFIGDIR PORT: the URL `tailport status --json` reports for PORT.
# No tailscale in the container, so status exits non-zero; its rows still print.
status_url() {
  cx sh -c "XDG_CONFIG_HOME=$1 tailport status --json 2>/dev/null" | python3 -c '
import json, sys
d = json.load(sys.stdin)
rows = d.get("ports") or []
print(" ".join(r["url"] for r in rows if r.get("port") == int(sys.argv[1]) and r.get("mode") == "lan"))' "$2" || true
}

# 1. status: tailport's PTR query against real avahi
got=$(status_url /tmp/cfg-auto "$NARROW")
if [ "$got" = "http://$NAME:$NARROW" ]; then pass "status (auto): LAN row http://$NAME:$NARROW, avahi's name, not the OS hostname"
else fail "status (auto) LAN row is '$got', want http://$NAME:$NARROW"; fi

# 2. the TUI, by name
cx tmux new-session -d -s tp -x 120 -y 40 "XDG_CONFIG_HOME=/tmp/cfg-auto tailport"
wait_for 20 "TUI up" sh -c "'$RT' exec tpe2e-mdns tmux capture-pane -p -t tp | grep -q 'listening on'" || true
cx tmux send-keys -t tp a
cx tmux send-keys -t tp /
cx tmux send-keys -t tp -l 4820
cx tmux send-keys -t tp Enter
if wait_for 20 "LAN rows by name" sh -c "'$RT' exec tpe2e-mdns tmux capture-pane -p -t tp | grep -q 'LAN .*http://$NAME:$WIDE' && '$RT' exec tpe2e-mdns tmux capture-pane -p -t tp | grep -q 'LAN .*http://$NAME:$NARROW'"; then
  pass "TUI (auto): $(pane | grep -o "LAN .*http://$NAME:$WIDE" | tr -s ' ') and :$NARROW by name"
else
  fail "TUI never showed both LAN rows by name"; pane >&2
fi

# 3. Q on the 0.0.0.0 app's LAN route: route 0 is localhost, so j lands on LAN.
cx tmux send-keys -t tp j
sleep 0.5
cx tmux send-keys -t tp Q
if wait_for 10 "two-code QR overlay" sh -c "'$RT' exec tpe2e-mdns tmux capture-pane -p -t tp | grep -q 'by name (mDNS)' && '$RT' exec tpe2e-mdns tmux capture-pane -p -t tp | grep -q 'http://$LANIP:$WIDE'"; then
  pass "Q: both codes, captioned 'by name (mDNS)' and 'by IP' ($(pane | grep -o 'scan from a device on the same network'))"
else
  fail "Q overlay missing its name/IP captions"; pane >&2
fi
cx tmux kill-session -t tp >/dev/null 2>&1 || true

# 4. no responder: auto falls back to the IP
cx pkill avahi-daemon || true
wait_for 10 "avahi stopped" sh -c "! '$RT' exec tpe2e-mdns pgrep avahi-daemon"
got=$(status_url /tmp/cfg-auto2 "$NARROW")
if [ "$got" = "http://$LANIP:$NARROW" ]; then pass "status (auto, avahi stopped): falls back to http://$LANIP:$NARROW"
else fail "status (auto, avahi stopped) is '$got', want http://$LANIP:$NARROW"; fi

# 5. no responder, mdns forced: the OS-hostname guess plus the note
cx sh -c 'mkdir -p /tmp/cfg-mdns/tailport && printf "lan:\n  addressing: mdns\n" > /tmp/cfg-mdns/tailport/config.yaml'
table=$(cx sh -c "XDG_CONFIG_HOME=/tmp/cfg-mdns tailport status 2>/dev/null" || true)
if grep -q "http://$OSNAME.local:$NARROW" <<<"$table" && grep -q "needs mDNS" <<<"$table"; then
  pass "status (mdns, avahi stopped): http://$OSNAME.local:$NARROW plus the needs-mDNS note"
else
  fail "status (mdns, avahi stopped) table: $table"
fi

echo
if [ "$FAILS" -eq 0 ]; then echo "e2e-lan-mdns: all checks passed"; else echo "e2e-lan-mdns: $FAILS check(s) FAILED"; exit 1; fi
