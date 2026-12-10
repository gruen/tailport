# Backend node for scripts/e2e-edge-headscale.sh (kata 4xca/e055): a tailnet
# machine that runs the real tailport binary (bind-mounted at /usr/local/bin/
# tailport by the run script) in tmux, plus a stand-in app on 127.0.0.1.
FROM docker.io/library/caddy:2-alpine AS caddy
FROM docker.io/tailscale/tailscale:stable
RUN apk add --no-cache bash tmux curl
COPY --from=caddy /usr/bin/caddy /usr/local/bin/caddy
COPY backend-entrypoint.sh /backend-entrypoint.sh
RUN chmod +x /backend-entrypoint.sh
ENTRYPOINT ["/backend-entrypoint.sh"]
