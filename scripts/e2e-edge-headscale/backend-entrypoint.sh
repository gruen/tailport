#!/bin/bash
# Joins the throwaway headscale tailnet and idles; the run script drives
# everything else with `exec`.
set -euo pipefail
: "${TS_AUTHKEY:?}" "${TS_LOGIN_SERVER:?}" "${TS_HOSTNAME:?}"
mkdir -p /var/lib/tailscale /var/run/tailscale
tailscaled --state=/var/lib/tailscale/tailscaled.state --port=41641 &
for _ in $(seq 1 30); do [ -S /var/run/tailscale/tailscaled.sock ] && break; sleep 1; done
tailscale up --authkey="$TS_AUTHKEY" --login-server="$TS_LOGIN_SERVER" \
  --hostname="$TS_HOSTNAME" --accept-dns=true
echo "backend: up as $TS_HOSTNAME"
exec sleep infinity
