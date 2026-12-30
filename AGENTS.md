<!-- BEGIN KATA (managed by `kata init --with-agents`) -->
## kata issue tracker

This project uses [kata](https://github.com/kenn-io/kata) as its shared issue
ledger. Run `kata quickstart` at the start of each session for the full agent
contract. The short version:

- Search before creating: `kata search "<keywords>" --agent`.
- Prefer updating existing issues over duplicates (`kata comment`, `kata label add`, `kata edit`).
- Default to `--agent` for ordinary reads and mutations; use `--json` only when a script needs structured data.
- Close only verified work: `kata close <ref> --done --message "<scope + verification>" --commit <sha>`.
- If work is incomplete, label `needs-review` and comment what remains rather than closing.
- Never `kata delete` or `kata purge` without explicit user authorization.
<!-- END KATA -->

## Project rules

### Design constraints (do not relax without asking)

- Tailnet-first. `tailscale serve` (tailnet-only exposure) is the default
  path. `tailscale funnel` (public internet exposure) IS supported, but only
  as a deliberate, per-service opt-in via the `p` key (kata vzj4 swapped this
  to `P`, on the theory that capital guards the more-permanent exposure; kata
  58ws REVERSED that call at the owner's request — funnel is back on the
  bare `p`, and Publish moved to `d`, see below) behind a strong y/n
  confirm that names the port and shows the resulting public URL. `:22` (SSH)
  is hard-blocked from funnel. Never funnel implicitly, in bulk, or without
  that confirm. (Implemented under kata yt69: the `P` key, `entryConfirmFunnel`
  gate, and `tsserve.FunnelOn/FunnelOff/FunnelStatus`; re-lettered `P` -> `p`
  under kata 58ws.)
- Publish-via-edge is a SECOND public path (the `d` key, kata v1z5; swapped
  from `P` to `p` under vzj4, then moved from `p` to `d` under kata 58ws,
  which also reversed vzj4's swap for Funnel), **independent of Funnel —
  not layered or ranked above it, and no longer mutually exclusive with
  it: kata th05 relaxed that rule (an owner-approved reversal)**. A local
  port may now carry Funnel AND Publish at once, each its own navigable
  route sub-row: the `d` path no longer refuses a funnelled port, nor does
  the `p` path refuse a Caddy-published one — there's no more "remove the
  other exposure first."
  There is no implicit precedence between them, and multiple public paths on
  one port are now a legitimate, expected state, not drift — never silently
  collapsed to one marker. It carries the same funnel-grade guardrails:
  per-service opt-in, a strong y/n confirm naming the exact `https://<hostname>`
  URL, `:22` hard-blocked, ungated de-escalation (an immediate unpublish, no
  confirm), and unpublish never touches serve state. The `d` key is a TOGGLE
  (kata prp1): pressed again on a port published earlier THIS session
  (remembered hostname + auth, session-only, never persisted), it re-publishes
  with that remembered config, skipping the host/auth setup prompts — still
  behind the same y/n confirm naming the exact hostname, UNLESS the owner has
  opted into `caddy.silent_republish` (config, default OFF), an
  owner-approved, documented exception to the always-confirm rule that skips
  even that confirm. This exception is scoped strictly to RE-publishing an
  ALREADY-consented hostname within the SAME session — a port's FIRST publish
  always confirms regardless of this setting, and Funnel's confirm is
  completely unaffected. A dedicated `e` key opens the same setup flow (also
  always confirming) to edit a port's publish config: it changes the AUTH of an
  already-published port in place, but REFUSES to move a still-published port to
  a new hostname (that would be a non-atomic delete-and-create that could leave
  the old route dangling — the user unpublishes first, kata sw2y); it never
  de-escalates. That refuse is BEST-EFFORT: it keys off the poll cache, which can
  be stale/empty, so a rename can still slip through in that narrow window (a
  pre-existing property of the cache-based model, not a regression; roborev
  44n7) — the authoritative fix (a live-route scan / atomic replace at publish
  time) is tracked in srx1 for v0.2.1. In this path **Tailscale
  supplies private tailnet transport only; Caddy owns the entire public trust
  plane** (custom-domain DNS, public `:443` ingress, TLS termination and
  renewal, hostname routing). Basic auth at the edge is a single SHARED
  credential stored as a bcrypt hash, never plaintext. Published state is read
  live from the edge's `@id`-tagged routes on a separate poll, never persisted
  per-port — Caddy is the source of truth, the same philosophy as serve/funnel
  state being read live. (Implemented under kata v1z5: `internal/caddyedge`,
  the `caddy:` config block, and the `p` key / `entryConfirmPublish` gate /
  published-state poll in `internal/ui`. The `p` toggle, the `e` edit key, the
  session-only `lastPublish` memory, and `caddy.silent_republish` were added
  under kata prp1. Re-lettered `p` -> `d` under kata 58ws, which also swapped
  Funnel back to the bare `p` — see that bullet above for the reversal.)
  Deploying or debugging the edge itself: the runbook is `docs/caddy-edge.md`;
  the image, entrypoint and templates are in `packaging/caddy-edge/`.
- Cloudflare Tunnel is a THIRD public path (kata nc1j; re-lettered from `t`
  under kata 7nss, which moved serve onto `t`; SPLIT into two keys under kata
  p7c5 -- `o` (quick only) and `O` (named only), replacing the old single `o`
  toggle's q/n-mode-select-then-two-text-prompts flow, which the owner found
  confusing), **independent of both Funnel and Publish — never layered or ranked above
  either, and no longer mutually exclusive with them: kata th05 relaxed that
  rule (an owner-approved reversal)**. A local port may now carry all three
  public paths at once, each its own navigable route sub-row: `t` no longer
  refuses an already-funnelled or already-published port, and `p`/`d` no
  longer refuse an already-tunnelled one — there's no more "remove the other
  exposure first." Coexistence across the three public paths is a
  legitimate, expected state, never silently collapsed to one marker or
  flagged as drift for simply being plural. `:22` is hard-blocked, same as
  Funnel/Publish, and each of the three still requires its own strong
  per-service y/n confirm before going live. Two flavours, matching
  Cloudflare's two account scenarios, each its OWN key (kata p7c5): a QUICK
  tunnel (`o`) needs no account and
  gets a random, ephemeral `*.trycloudflare.com` hostname assigned only
  after cloudflared actually starts — so its confirm CANNOT name the exact
  public URL in advance, a DOCUMENTED, DELIBERATE deviation from the
  always-name-the-URL rule the other public paths follow, forced by
  cloudflared's own design (there is no way to reserve or predict the
  hostname before starting); a NAMED tunnel (`O`) requires the operator to have
  already run `cloudflared tunnel login`, created the tunnel, and routed its
  hostname (`cloudflared tunnel route dns`) — a separate, one-time operator
  task, exactly like standing up the Caddy edge — and then added a
  `ports.<port>.cloudflare: {tunnel, hostname}` binding to config.yaml
  (`config.CloudflareBinding`, kata p7c5): `O` reads that binding and goes
  straight to its confirm, no prompt either way, and the config file IS its
  only memory (there is no session-only re-raise for EITHER key any more --
  the old `lastTunnel` map is gone). tailport only ever RUNS a
  named tunnel (`cloudflared tunnel --config PATH --metrics 127.0.0.1:MP
  --logfile PATH --no-autoupdate run --url http://localhost:PORT <name>`);
  tunnel-level flags, `--config` included, must come before `run` —
  cloudflared rejects them after it (`Incorrect Usage`, exit 0; see
  `TestNamedArgvAcceptedByRealCloudflared` and its `--config`-after-`run`
  negative control). It never mutates the user's Cloudflare account or DNS.
  **Every tailport-run tunnel — quick and named alike — gets its own
  PER-TUNNEL `--config`** (`cftunnel-<port>[-<host>].yml`, mode 0600,
  living beside that tunnel's log, never shared between tunnels — S4,
  audit finding 4; a previous version of this bullet described ONE file
  shared by every tunnel, `cftunnel-config.yml`, which S4 replaced) and
  rewritten with `O_TRUNC` on EVERY Start so a hand-edit can never take
  effect (`tunnelConfigPath`/`writeTunnelConfig`/`tunnelConfigContent` in
  `internal/cftunnel/cftunnel.go`; see `TestNamedTunnelConfigContent`/
  `TestQuickTunnelConfigContent`). This exists for two reasons: it closes a
  live-verified footgun with no error and no warning (if ANY `config.yml`
  with `ingress:` rules exists anywhere on cloudflared's own config search
  path — `~/.cloudflared`, `~/.cloudflare-warp`, `~/cloudflare-warp`,
  `/etc/cloudflared`, `/usr/local/etc/cloudflared` — including the file
  `cloudflared service install` writes to `/etc/cloudflared/config.yml` —
  cloudflared SILENTLY IGNORES `--url` and serves that config's ingress
  origin instead of tailport's, verified against cloudflared 2026.9.1, kata
  nc1j), AND, for a NAMED tunnel, it PINS that tunnel's ingress to EXACTLY
  the confirmed hostname (`ingress: [{hostname: H, service:
  http://localhost:PORT}, {service: http_status:404}]`) rather than relying
  on `--url` alone, which makes cloudflared serve the local port for
  **every** hostname routed to the tunnel, wildcards included — so the
  confirm's promise ("this hostname reaches this port") used to be only as
  good as the operator having routed nothing else to it. **This pin only
  holds for a LOCALLY-managed tunnel** (N2, doc-accuracy follow-up) — one
  created with `cloudflared tunnel create`, the only kind tailport supports;
  a tunnel switched to remotely-managed in the Cloudflare dashboard has its
  ingress pushed BY Cloudflare instead, which overrides this local
  `--config` regardless of its content. That is a documented limitation, not
  something a unit test can pin (there is no local artifact to assert
  against a dashboard's remote push), so it deliberately carries no pinning
  test. `Start` rejects a
  named `Spec` whose `Hostname` fails `ValidHostname` before ever writing
  this file. A QUICK tunnel's config stays the same hermetic `{}` both
  modes always had — its hostname isn't known until cloudflared assigns
  one. Two consequences a user-facing doc must state plainly: settings in
  the user's own `config.yml` never apply to a tailport-run tunnel, and a
  named tunnel's credentials must sit at cloudflared's default location
  next to `cert.pem` (where `cloudflared tunnel create` writes
  `<UUID>.json`) or the tunnel fails to start, with cloudflared's own error
  text surfaced in the toast. **Token- and
  dashboard-managed tunnels are out of scope**: tailport
  never passes `--token`, and the child's environment is scrubbed of EVERY
  `TUNNEL_*` variable EXCEPT a small allowlist of connection/logging-only
  settings (`TUNNEL_TRANSPORT_PROTOCOL`, `TUNNEL_EDGE_IP_VERSION`,
  `TUNNEL_EDGE_BIND_ADDRESS`, `TUNNEL_REGION`, `TUNNEL_POST_QUANTUM`,
  `TUNNEL_LOGLEVEL`, `TUNNEL_TRANSPORT_LOGLEVEL`, `TUNNEL_PROTO_LOGLEVEL`,
  `TUNNEL_RETRIES`, `TUNNEL_GRACE_PERIOD` — see `tunnelEnvAllowlist` /
  `scrubTunnelEnv` in `internal/cftunnel/cftunnel.go`) before it's spawned —
  this, not just tailport's own argv, is how "never mutates the account" is
  enforced against an ambient `TUNNEL_TOKEN` (which takes precedence over the
  tunnel name) or `TUNNEL_NAME` (which means "create, route, and run"). This
  is a default-DENY allowlist, not the narrower denylist an earlier version
  of tailport shipped: a pre-release security audit (S1) verified that an
  inherited `TUNNEL_CRED_FILE` makes cloudflared run a COMPLETELY DIFFERENT
  tunnel than the one the positional name says — a tunnel named `foo` ran
  some *other* tunnelID entirely, taken from the credentials file — so an
  operator who merely had a production tunnel's credentials exported in
  their shell would silently join THAT tunnel as a connector. **A previous
  version of this bullet claimed `TUNNEL_ORIGIN_CERT`/`TUNNEL_CRED_*` were
  deliberately kept because "a credential mismatch fails closed" — that
  claim was FALSE and has been corrected; both are scrubbed now.**
  Consequently, a named tunnel's credentials must sit at cloudflared's
  DEFAULT location next to `cert.pem` (see `LoggedIn` in
  `internal/cftunnel/cftunnel.go`, which now checks only that default
  location too, for the same reason) — `TUNNEL_ORIGIN_CERT` no longer
  reaches the child, so an override in tailport's own environment would not
  matter to it anyway. Because
  cloudflared's own `--logfile` is a structured JSON log that can hold
  nothing useful for a fatal startup error — those print to stderr alone —
  tailport also captures the child's raw stdout+stderr to a sibling,
  truncated-on-every-start `.console` file
  (`$XDG_STATE_HOME/tailport/cftunnel-<port>[-<host>].console`), which is
  where a toast's error text and `internal/cftunnel.ConsoleTail` actually read
  from -- `ConsoleTail`'s last-resort fallback deliberately SKIPS a leveled
  `<timestamp> DBG|INF|WRN ...` console line (a live SIGKILL test showed a
  routine "INF Registered tunnel connection" line being presented as if it
  were the reason a tunnel exited; see `TestConsoleTail`'s INF/WRN-only
  cases, kata nc1j) — it still returns a BARE, unleveled line, since
  cloudflared's real fatal errors (e.g. an empty origin cert) have no
  timestamp or level at all, and returns `""` if nothing qualifies, in which
  case the toast shows just the bare exit fact with no fabricated cause.
  Unlike
  Publish (a stateless client of a remote edge) or Funnel (a
  Tailscale-managed ingress slot), cloudflared is a LONG-RUNNING LOCAL
  PROCESS tailport supervises directly — and by design TUNNELS SURVIVE
  TAILPORT EXITING: cloudflared is spawned DETACHED (its own session), and
  the OS process table is the live source of truth, polled fresh every
  cycle and NEVER persisted, so a tunnel from a prior session is
  re-discovered and re-toggleable on the next launch. Only tailport-OWNED
  tunnels (carrying a sentinel `--logfile` flag tailport always passes, AND
  whose OWNER UID equals `os.Getuid()`, AND — for a named tunnel — whose
  hostname/name recovered from that sentinel both pass `ValidHostname`/
  `ValidTunnelName` — a pre-release security audit's finding 2 confirmed the
  UID check was missing, so a same-named sentinel started by a different
  user was previously trusted as owned) are tracked this way; a foreign
  `cloudflared` process is surfaced as drift, never signalled or touched.
  ("Owner UID" — the `/proc/<pid>` directory owner on Linux, the `ps -o
  uid=` column on macOS, per `procInfo` in `internal/cftunnel/discover.go` —
  is effectively the process's EFFECTIVE uid, not its real uid; a previous
  version of this bullet said "real UID", which was corrected as a doc-
  accuracy follow-up.) Every string tailport did not itself construct and
  might display — `internal/cftunnel.ConsoleTail`'s output and a recovered
  tunnel name — is passed through `sanitizeDisplay`, which strips C0/C1
  control bytes, DEL, and every Unicode FORMAT character (category Cf, e.g.
  U+202E RIGHT-TO-LEFT OVERRIDE, U+200B ZERO WIDTH SPACE — N4) so a hostile
  console line or sentinel can never smuggle a raw ESC/OSC escape sequence
  or a bidi/zero-width spoof into a toast; `ValidTunnelName` rejects Cf
  outright at input time too, so a user-typed name can't carry one either.
  `ConsolePath` also always resolves
  under tailport's OWN state dir, never whatever directory a recovered
  `--logfile` value happens to carry. **File hygiene in the state dir** (S3,
  audit findings 3/7, verified): the dir itself is created — and an
  existing, self-owned one tightened — to `0700` (cloudflared's own
  `--logfile` create call, and an old tailport version's dir create call,
  were both world-readable). **`ensureStateDir` now REFUSES outright — Start
  never proceeds — unless, after that tightening attempt, the dir is both
  owned by `os.Getuid()` and carries no group/other write bit** (N1,
  pre-release security-review follow-up: a previous version silently
  proceeded regardless of ownership or mode, verified —
  `ensureStateDir("/tmp")` used to return `nil`); a state dir that is itself
  a SYMLINK is refused the same way (`os.Lstat`'s `IsDir()` is false for a
  symlink, even though `os.MkdirAll` would otherwise follow it as a no-op).
  The `.log` file is pre-created by tailport at
  `0600` before cloudflared ever touches it (which cloudflared then KEEPS
  when it opens the existing file to append); and the `.log`/`.console`/
  `--config` files are all opened with `O_NOFOLLOW`, so a symlink planted at
  any of those paths makes `Start` fail outright instead of writing through
  it. The whole feature is gated on `cloudflared`
  being installed — detected once at startup — so an absent binary means
  NEITHER key does anything: an absent binary drops `o` from the bar
  entirely, and `O` was never on the bar in the first place (see below) --
  either way, no discovery, no polling. Both `o` and `O` refuse to do
  anything (via the same `cfAvailable` gate) when cloudflared isn't
  installed.
  A NAMED tunnel serves only ONE local port at a time — tailport's
  owned-only same-tunnel guard (`tunnelNameInUse` in `internal/ui/cftunnel.go`)
  refuses to start the same pre-provisioned tunnel name for a
  second port while tailport already has it running for a different one,
  naming which port to free first. This checks only tailport's own
  currently-discovered owned tunnels, never a foreign/process-table scan, so
  it can't see the same tunnel running elsewhere entirely (another machine, a
  system service, a dashboard connector) — Cloudflare may then send requests
  to either connector, and tailport has no way to detect or prevent that.
  Underneath that UI-level guard, `internal/cftunnel.Client.Start` itself
  (S5, audit finding 6) ALSO refuses to spawn a second owned tunnel — quick
  or named, any tunnel identity — for a LOCAL PORT that already has one
  running, re-`Discover()`ing right before it would spawn; a `Discover`
  error is not fatal to `Start` (best-effort, not authoritative -- `Stop`'s
  re-validate-before-signal remains that). This is defense in depth for
  `Start` being callable directly, outside the UI's own cached state.
  Because cloudflared is a supervised process rather than a remote control
  plane tailport polls for state, a tunnel that stops on ITS OWN — a named
  tunnel that can't authenticate, retries exhausted, a crash — must never
  just vanish from the UI either: the tunnel-state poll's own `tea.Cmd`
  (never `Update`, matching the process-supervision model above) snapshots
  which owned ports were running immediately before it runs, and diffs that
  against the fresh `Discover()` result. A port that disappears this way
  raises a toast naming `ConsoleTail`'s tail of its `.console` output, when
  it found something worth showing, e.g. "Cloudflare tunnel on :PORT exited
  — <last error line>" (or just "Cloudflare tunnel on :PORT exited", with no
  fabricated cause, if the tail held nothing but routine leveled console
  noise), UNLESS the user tore it down themselves -- `o` on a quick tunnel,
  `O` on a named one (tracked
  session-only while the teardown is settling, so a draining process a poll
  transiently re-adds can't produce a false "exited" toast for an
  intentional stop). A pid that's still alive but no longer recognizable as
  tailport's own gets a distinct "still running but tailport can no longer
  identify it" warning instead of an "exited" one, since it may still be
  serving traffic.
  (Implemented under kata nc1j: `internal/cftunnel`, the `cloudflared:`
  config block, and the `o` key / `requestTunnel` gate / tunnel-state poll
  in `internal/ui`. Split into `o`/`O` under kata p7c5: `requestTunnelNamed`
  in `internal/ui/cftunnel.go`, and `config.CloudflareBinding` /
  `PortMeta.Cloudflare` in `internal/config/config.go`.)
- Serve (tailnet) is plain HTTP only (`--http=PORT`). No HTTPS/TLS serve
  mode — deliberate, see project history: Tailscale's WireGuard tunnel
  already encrypts peer-to-peer traffic, so app-layer TLS added no real
  confidentiality here, and it would have pulled in cert/HTTPS complexity
  for no benefit. Funnel is necessarily different: its public ingress is
  always HTTPS/TLS (Tailscale terminates TLS with the node's `ts.net` cert;
  there is no plain-HTTP funnel). The local proxy target stays plain
  `http://127.0.0.1:PORT` either way.
- 1:1 port mapping for serve (tailnet) — the exposed tailnet port always
  equals the local port; no remapping. Funnel is exempt because Tailscale
  restricts funnel ingress to ports `443`, `8443`, and `10000` only: the
  local target port is unrestricted, but the public port is one of those
  three (auto-assigned 443 → 8443 → 10000, max three concurrent funnels
  per node). Serve mappings stay strictly 1:1.
- Fleet targets: `linux/amd64` (host-a, host-b) and `darwin/arm64` (mac-a,
  mac-b, mac-c). Keep `.github/workflows/build.yml` and `install.sh` in
  sync with this list if it changes.
- Release-artifact targets (broader than the fleet): `build.yml` also
  builds `linux/arm64` purely so the AUR `tailport-bin` package can offer
  an `aarch64` binary (jtpx). It is a distribution artifact, not a deployed
  fleet node. `install.sh` has no fleet list: it serves every built target
  through its `uname` mapping, so a new matrix target needs no install.sh edit
  (beyond any arch-detection quirk like Rosetta).
- `darwin/amd64` (Intel Mac) is likewise an owner-approved distribution
  target (2026-12-01, kata srwm), built so the `install.sh` one-liner and
  `tailport update` work on Intel Macs. Not a fleet node. The README's
  platform list is pinned to `build.yml`'s matrix by
  `TestReadmePlatformsMatchBuildMatrix`.
- Zero non-Go RUNTIME dependencies in the shipped binary. It shells out
  to `tailscale`, and to `ss` (Linux) / `lsof` (macOS) for port discovery
  — nothing else *required*. Don't add a dependency on `yq`, `gum`, `fzf`,
  etc.; config parsing uses `gopkg.in/yaml.v3` natively for this reason.
  This rule is about runtime/PATH binaries, NOT Go module dependencies:
  pure-Go module deps are fine (e.g. `golang.org/x/crypto/bcrypt`, added
  under kata v1z5 to hash the shared publish credential) — they compile into
  the single static binary and add nothing to what must be on the host's PATH.
  Carve-out (vnq7): an OPTIONAL, best-effort clipboard helper
  (`pbcopy` / `wl-copy` / `xclip` / `xsel`) may be shelled out to for the
  `c` copy-URL action, but it is never required to build or run — the
  primary clipboard path is OSC 52 (pure Go, no external binary), and a
  missing helper is silently skipped.
  Carve-out (nc1j): `cloudflared` is a SECOND optional, opt-in third-party
  binary, required only if you use the `o`/`O` Cloudflare Tunnel keys (see
  the Cloudflare Tunnel design-constraints bullet above and
  `internal/cftunnel`). Unlike the clipboard helper's fire-and-forget
  shell-out, cloudflared is a **supervised local daemon** — the first
  long-running process tailport itself spawns and supervises, distinct
  from the remote Caddy edge tailport only ever talks to over HTTP. Like
  the clipboard carve-out, it is never required to build or run tailport:
  absence just disables both keys (no key, no discovery, no polling) and
  costs nothing.
- Auto-PAUSE and auto-RESUME of DANGLING serve forwards (kata 9p43, reworked
  into pause/resume by kata p2r5) are an owner-approved exception to "tailport
  mutates serve state only on a keypress": the TUI changes serve state with no
  keypress in exactly two ways, and `tailport clean` clears from a shell.
  - **Auto-pause is a de-escalation** (it only ever removes tailnet exposure).
    Scope, exactly: only a plain 1:1 serve (a single "/" proxy to
    `127.0.0.1:P`/`localhost:P`, P == the served port; never a remap, file/text
    handler, extra paths or TCP forwarding); ON by default with a 5s grace,
    configurable via `serve.auto_pause` and per-port `ports.<n>.auto_pause`
    (duration, or `0`/`off`); the port must be dangling (served AND nothing
    listening locally) CONTINUOUSLY for the whole grace, and the timer resets
    when something listens or the serve goes away; it needs a KNOWN last-seen
    identity (executable path + working directory) of the app that was
    listening, and an unreadable identity means never paused; never `:22`,
    never a locked port, never a port also carrying funnel, Caddy publish or a
    Cloudflare tunnel; no pause until every REQUIRED public-state source
    (Caddy if `caddy.domain` is set, cloudflared if installed) has been read
    successfully, nor while any modal flow, pending op or teardown is active;
    never the No127 state (something IS listening, so there is no bind
    collision). Every pause toasts and is remembered in the state dir
    (`paused-serves.json`, 0600, atomic, 7-day expiry), not in config.yaml.
  - **Auto-resume is an automatic RE-SERVE**, so it is bounded tightly: it
    restores only the user's own explicit prior intent (a serve they had), on
    the tailnet only, never funnel, publish or a tunnel, and only when the
    listener's identity (executable path AND working directory) matches the
    paused entry AND it is loopback-bound (accepts 127.0.0.1). The identity is
    read ONLY from `portscan.Port.Pid127`, the single owning pid of the bind
    rows that accept 127.0.0.1, counting EVERY owner an `ss` row lists (0 =
    ambiguous/unattributed = no capture, no resume); the aggregated `Pid` is never used. The decision is re-verified in
    a guarded cmd immediately before (and once after) `tsserve.On`, resume obeys
    the same public-state/funnel/publish/tunnel guards pause does, and the
    paused file is trusted only if its dir and file pass ownership/mode/symlink
    validation (`cftunnel.ValidateStateDir`/`ValidateOwnedFile`). If the
    post-`On` check fails and the rollback also fails, resume reports an
    error (never success) and the port is treated as an ordinary active share:
    `lastIdent` is set to the original paused identity and the paused entry is
    forgotten, so there is never an active-plus-paused state.
    Once a resume succeeds the share is an ORDINARY share, exactly what `t`
    would have left (owner decision 2026-11-08): there is NO ongoing revocation;
    it follows the port like any manual serve and pauses again if the port goes
    dangling, with the verified identity it resumed under (installed in
    `lastIdent` before the paused entry is forgotten). A match bound
    wide is NOT served (already tailnet-reachable; a forward would collide) and
    its memory is dropped; a different or unreadable program is never
    auto-shared (the row says so; `t` serves it). Resume goes through the same
    serve-on path as `t`, honors the lock and :22 guards, and waits while any
    dialog or op is active. Every resume toasts.
  - The one eligibility rule lives in `internal/stale`, shared by the TUI
    (`trackDangling`, driven only by refreshes that pass the 4hcg generation
    guard, so a dropped stale refresh neither pauses nor resumes) and
    `tailport clean` (no grace and no identity requirement; it ignores
    `auto_pause`, does not touch paused memory, because running it is itself
    the instruction). The `C` key keeps its own unfiltered, confirmed
    semantics. Do not widen this (other states, other mutations, shorter
    implicit defaults, resuming onto a public path) without asking.

### Tailnet-IP listeners (kata nvv6)

A listener on the node's own tailnet IP is either tailscaled's `serve` proxy or
an app that bound that address itself. `internal/portscan` decides by OWNER:
tailscaled (or the macOS Tailscale app's network-extension process) is the
proxy and is dropped; any other visible owner is the app's own tailnet bind
(`ScopeTailnet`); an UNATTRIBUTED row (tailscaled runs as root, so an
unprivileged `ss` shows no owner) is only FLAGGED (`Port.UnattribTailnet`) and
contributes nothing to the aggregate until `portscan.ResolveTailnetRows` is
given the serve set: served means tailscaled's (dropped, so a dangling forward
still reads as not listening), unserved means an app (kept) unless the port is one of tailscaled's own
PeerAPI ports (`tsserve.PeerAPIPorts`, folded into the served set the callers pass), serve status
unreadable means dropped. EVERY consumer of `portscan.List` that has serve
state (the TUI `refresh()`, `statusreport.Gather`, `tailport clean`) must call
the resolver right after reading it; a new one must too, or dangling-forward
detection and the tailnet-bound listing drift.

### Docs stay honest (a claim is a test)

A user-facing behavioral claim is only as trustworthy as the test that pins it.
This applies to every prose surface that promises behavior: `README.md`, the
Homebrew caveats (`packaging/brew/tailport.rb`), `docs/*`, and the in-app help
overlay / `tailport quickstart`. A claim with no test is drift waiting to
happen — roborev has caught the same class repeatedly (a README that said "all
routes shown" while the scanner kept only the widest bind, `2f14`/`t12m`; a
design doc that said `host:port` while the code forced `http://`; brew caveats
that promised "still lists ports without tailscale" when `refresh()` blanks the
list, `xzgh`/`yn46`). Treat doc-drift as a first-class concern **at every phase**:

- **Designing** a feature: enumerate which docs/claims it creates or changes —
  a new key, a changed guarantee, a caveat. That list is part of the design.
- **Implementing** it: update those docs in the SAME change, and add or adjust a
  test that pins each behavioral claim, so the claim fails loudly if the
  behavior later diverges. Reference the claim in the test (or vice versa).
- **Checking / reviewing**: verify the docs match the built behavior. A claim
  with no pinning test, or prose that has outrun the code, is a finding — fix
  the doc or add the test; don't ship the gap. roborev is the post-hoc net
  (it caught `yn46` only after it shipped to the tap), never a substitute for
  pinning the claim before merge.

Automate the STRUCTURED, deterministic surfaces so drift fails in CI, not review:
the README keybinding table is checked against the app's canonical key registry
(`keyMap.groups()`) by `TestReadmeKeybindingsMatchKeymap` in the push/PR suite
(`.github/workflows/ci.yml`), so a key added, renamed, or removed without
updating the README fails before merge. Extend that pattern to any other
structured doc↔code surface, but do NOT try to regex-verify prose behavioral
claims — a brittle prose-parser becomes its own drift. Prose claims are covered
by the per-claim pinning test above plus review; keep the drift surface small by
single-sourcing where possible (the help overlay and `quickstart` already share
one source — don't restate the same behavior in README + design doc + help
unless one is generated from the other).

### Verification bar

- A kata issue does not close on "it compiles." Run `go build ./...`,
  `go vet ./...`, and `go test ./...` at minimum. Where the change is
  user-visible (TUI behavior, a CLI flag, an actual `tailscale serve`
  interaction), exercise it for real — e.g. a detached `tmux` session
  driving the compiled binary with `send-keys`/`capture-pane`, or a
  throwaway `go run` harness against live `tailscaled` — and cite what
  you actually observed in the close message, not just that it built.
- Changes to the publish round trip need the containerized edge harness:
  `internal/caddyedge`, the `d`/`e` flow, tailnet reading in
  `internal/tsserve`, `tailnet.addressing`, or `packaging/caddy-edge`. Run
  `scripts/e2e-edge-headscale.sh` locally (podman or docker), or push with
  `[ci edge]` / dispatch `edge-e2e.yml`, and cite its PASS lines or the run URL
  (kata 4xca). It needs no tailnet, Fly app or domain, so "no live edge to
  test against" is not a reason to skip the round trip. Protocol, inspection
  commands and gotchas: `scripts/e2e-edge-headscale/README.md`.
- Changes to LAN routes need the avahi harness: `internal/lanaddr`,
  `lan.addressing`, the LAN route, status's LAN rows or the LAN QR overlay.
  Run `scripts/e2e-lan-mdns.sh` (podman or docker), or push with `[ci lan]` /
  dispatch `lan-e2e.yml`, and cite its PASS lines or the run URL (kata 8tvd).
  It runs a real avahi in a container, so never install or start avahi on the
  host to test this. Protocol and gotchas: `scripts/e2e-lan-mdns/README.md`.
- Clean up containers on a dev box by name, only what you created (the
  harness's own `clean` mode does this). Never run `volume prune`,
  `system prune` or `image prune`: they delete other projects' data, and one
  did on 2026-12-09 (kata z1kt).
- If something can't be verified in the current environment (e.g. a
  GitHub Actions run with no pushed remote, or an `aarch64` build with no
  ARM host), say so explicitly. The macOS `lsof` path
  (`internal/portscan`) can now be exercised on a native runner via the
  opt-in `[ci darwin]` job (`.github/workflows/darwin-tests.yml`), so
  "no Mac available" is no longer a blanket caveat — its parser is also
  unit-tested with fixtures. Either leave the issue open with
  `needs-review` and a comment describing exactly what's blocked, or close
  it with an honest caveat in the message — never claim untested code
  paths as verified.

### Green before push (enforced, not left to trust)

Tests must pass before anything reaches `origin/main` — for EVERY agent and
human that works here, not just whoever remembers to check, and not via one
assistant's private memory or a single tool's settings. It is a repo mechanism:

- A tracked hook, `.githooks/pre-push`, runs `gofmt -l`, `go build ./...`,
  `go vet ./...`, and `go test ./... -count=1`, and BLOCKS the push on any
  failure. The `-count=1` is deliberate: a stale test cache once masked a real
  failure that reached `main` (kata cp2c).
- Enable it once per clone — this is step zero for any agent or human working
  here: `git config core.hooksPath .githooks`. A checkout without this is not
  set up; do it before your first push.
- The hook runs in your LOCAL environment, so it is the first line, not the
  last. CI (`.github/workflows/ci.yml`) is authoritative: it runs the same
  suite plus `go test -race ./internal/ui/` on the Go version pinned in
  `go.mod`. Some failures are environment-divergent — e.g. a bottom-bar layout
  test that only fails when `cloudflared` is absent (CI's state, not most dev
  boxes'; kata cp2c). So after pushing, WATCH the run to green
  (`gh run watch <id>`) before calling the work done or cutting a release; never
  report success off a local pass alone.
- `git push --no-verify` (skipping the hook) is for a genuine emergency only and
  needs the same explicit, per-action authorization as force-push (see below).
- `.githooks/post-commit` hands every commit to roborev for automatic review
  when roborev is installed (a no-op otherwise), and `.githooks/post-rewrite`
  remaps those reviews after a rebase or amend. It has to live in `.githooks/`:
  `core.hooksPath` makes git ignore `.git/hooks/`, which silently disabled
  roborev's own installed hook from 2026-09-18 until kata nrnp. Don't
  "re-install" roborev's hook into `.git/hooks/` — it won't fire there.

### Workflow

- Use kata for all real feature/bug work in this repo. Search before
  creating, claim before starting, close only with evidence.
- File new work through the `/ticket` skill
  (`.claude/skills/ticket/SKILL.md`). It searches the ledger first, folds
  into an existing issue when one already owns the scope, pushes back when
  a request is unclear or collides with the design constraints above, and
  files at priority 2 by default (kata's scale is `0..4`, 0 = highest).
  It fires on `/ticket <request>` and also on its own when someone
  describes work they want tracked. It deliberately does not close,
  delete, or purge — filing work and finishing it are different jobs.
- Cut releases through the `/release` skill
  (`.claude/skills/release/SKILL.md`). It takes everything on main since
  the last tag, holds the release gate ("bump patch after all < p3 done",
  per j68f), writes the notes by hand, tags behind one explicit confirm,
  then verifies against the *published* artifact before closing the release
  ticket with that evidence. `RELEASING.md` stays the authoritative runbook
  for the mechanics. Packaging is not its job: on a tag, CI publishes the AUR
  packages (18cr) and the Homebrew formula (nqmn) and bot-commits both bumps
  back to `main`, so **main moves after a release** — expect two extra
  commits and don't mistake them for drift. Both publishers are scripts
  (`scripts/aur-publish.sh`, `scripts/brew-publish.sh`) with a `CHECK=1` mode
  that asserts re-running them for a published version is a no-op; that is how
  they're tested without cutting a throwaway release.
- `kata purge` is denied outright in `.claude/settings.json`: it is
  irreversible ("remove an issue + all its rows"), and no agent should
  reach for it autonomously. Purge by hand if you truly mean it.
  `kata delete` is left alone deliberately — it is a *soft* delete,
  reversible via `kata restore`, and already gated behind `--force` plus
  an exact `--confirm "DELETE <short_id>"` string.
- Signal that work has started by claiming the issue: `kata claim <ref>`
  (optionally with `--comment "<what I'm starting>"`). Ownership is the
  "actively being worked" signal — kata has no in-progress status, so an
  owned issue means someone is on it. Before claiming, check it isn't
  already owned (`kata show <ref>` / `kata list --unowned`) to avoid
  colliding with another agent; only `--force` a reclaim deliberately.
- Parallel feature work happens in git worktrees, one subagent per
  feature branch. Each subagent claims its kata issue before starting,
  then rebases (not merge-commit) into `main` once that issue is closed
  with verification.
- Match the subagent's model to the task. Default to **sonnet** for
  implementation work. Use **opus** for planning and design — the hard
  reasoning, subtle-correctness, and architectural-tradeoff work (e.g.
  the design constraints above). Use **haiku** for cheap, mechanical
  work (rote edits, formatting, boilerplate, log/output grep). Don't
  default everything to the top tier; reserve opus for a compelling
  reason.
- No force-push, no `git reset --hard`, no skipping hooks, without
  explicit user authorization for that specific action.
