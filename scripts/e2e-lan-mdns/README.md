# LAN mDNS harness (avahi)

`scripts/e2e-lan-mdns.sh` checks tailport's LAN routes (kata 8tvd) against a
**real** avahi mDNS responder. Everything runs in one throwaway container,
`tpe2e-mdns`: nothing is installed or started on the host, and no mDNS packet
reaches your real LAN.

The unit tests in `internal/lanaddr` check tailport's own code against a fake
responder: the query it sends, reading the reply, rejecting a reply from
another device, the timeout. This harness proves the one thing a fake can't,
that a real responder answers the query tailport sends. If it didn't, Linux
machines would quietly show the LAN IP instead of the `.local` name, and
nothing would visibly break.

## When to run it

Before closing any change to:

- `internal/lanaddr` (the interface picker, the mDNS query);
- `lan.addressing` or the LAN route in `internal/ui/route.go`;
- the LAN rows in `internal/statusreport`;
- the LAN two-code QR overlay in `internal/ui/qr.go`.

Cite the PASS lines, or the CI run URL, in the kata close message
(AGENTS.md, Verification bar). Dispatch it once around a release that
includes such changes (RELEASING.md).

## Running it

```sh
scripts/e2e-lan-mdns.sh
```

It prints one `PASS`/`FAIL` line per check and exits non-zero on any failure.
The first run builds the image (a few seconds on a warm cache); after that a
run takes about 20 seconds.

In CI the opt-in workflow `.github/workflows/lan-e2e.yml` runs the same
script under docker. Trigger it with `[ci lan]` in a pushed commit message, or
by hand:

```sh
gh workflow run lan-e2e.yml --ref main
```

**Needs:** podman or docker; Go on the host; internet access the first time
(the `alpine:3` base image and its packages).

**Knobs:**

- `TPE2E_RUNTIME=podman|docker` forces a runtime. By default it uses podman
  when installed, else docker.
- `TPE2E_KEEP=1` leaves the container running for poking at:
  `podman exec -it tpe2e-mdns tmux attach -t tp`. Checks 4 and 5 stop avahi,
  so restart it first if you need it:
  `podman exec -d tpe2e-mdns avahi-daemon --no-drop-root --no-chroot --no-rlimits`.

## What it checks

| # | Check | Proves |
|---|---|---|
| 1 | `tailport status --json` lists the app bound to the LAN IP at `http://tpmdns.local:PORT` | the real PTR query got avahi's answer; the name comes from avahi (`host-name=tpmdns`), never the OS hostname (`tpe2e-osname`) |
| 2 | the TUI shows both apps' LAN routes by that name | the TUI's background lookup (not just `status`) |
| 3 | `Q` on the `0.0.0.0` app's LAN route shows `by name (mDNS)` and the IP URL | the two-code overlay in the answered state (the unit tests cover the rendering) |
| 4 | avahi stopped: `auto` shows the IP | the timeout fallback |
| 5 | avahi stopped, `lan.addressing: mdns`: the OS-hostname guess plus the needs-mDNS note | the no-responder hint in `status` |

## Files

| File | Role |
|---|---|
| `Containerfile` | `alpine:3` plus avahi, iproute2 (`ss`, which tailport scans with), tmux and python3. The tailport binary is bind-mounted, not baked in. |
| `avahi-daemon.conf` | avahi with D-Bus off (no system bus in the container), IPv4 only, and `host-name=tpmdns`. |

## Isolation

- **Rootless podman** runs the container on pasta with UDP, TCP and ICMP
  forwarding off (`--network pasta:--no-udp,--no-tcp,--no-icmp`). The
  container gets a copy of the host's LAN interface and address, which is
  what the interface picker needs, but no packet can leave it. Checked on
  2026-12-30: a listener joined to `224.0.0.251` on the host's real interface
  received a control packet sent from the host and nothing from the
  container.
- **Docker** (CI) uses the default bridge. Multicast on a docker bridge isn't
  forwarded off the host.

Only the container `tpe2e-mdns` and the image `tpe2e-mdns` are ever created or
removed:

```sh
scripts/e2e-lan-mdns.sh clean            # the container and work dirs
scripts/e2e-lan-mdns.sh clean --images   # also the image
```

Never clean up with `volume prune`, `system prune` or `image prune` (kata
z1kt).

## Gotchas found while building it

- **Rootless podman can't make a dummy interface** (`RTNETLINK answers: Not
  supported`): the `dummy` module isn't loaded and a user namespace can't load
  it. That's why the harness uses pasta with forwarding off instead of
  `--network none` plus a dummy interface.
- **Avahi ignores same-host conflicts.** Responses from the host's own
  addresses on port 5353 never count as a name conflict, so one container
  can't reproduce a `-2` rename. tailport reports whatever name avahi's
  reverse record holds, so a rename would show up there; this harness doesn't
  prove it.
- **No tailscale in the container.** `tailport status` exits non-zero
  ("reading tailscale serve status") but still prints its LAN rows, which is
  all the harness reads.
- **Not covered:** multicast across a real LAN between two machines, and
  systemd-resolved as the responder (`MulticastDNS=yes`).
