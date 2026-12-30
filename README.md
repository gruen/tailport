# tailport

A terminal UI that lists every TCP port your machine is listening on and
exposes any of them with a keypress — privately across your
[Tailscale](https://tailscale.com) tailnet by default, or to the public internet
through three independent, opt-in paths: Tailscale Funnel, your own Caddy edge,
or a Cloudflare Tunnel. A server on `localhost:3000` becomes reachable at
`http://<hostname>:3000` from your other tailnet devices, without memorizing
`tailscale serve` syntax.

Nothing leaves your tailnet by default; each public path is a deliberate,
per-port, confirmed opt-in, and they can run side by side on one port — see
[Exposing a port](#exposing-a-port).

> This is a personal tool built for one specific home tailnet — a handful of
> Linux and macOS machines. It's shared as-is in case it's useful to someone
> else; it isn't a general-purpose product and makes no promises about working
> outside that kind of setup.

## Quickstart

1. **Install it** — one command, no root, no toolchain
   ([all options below](#install)):
   ```sh
   curl -fsSL https://raw.githubusercontent.com/gruen/tailport/main/install.sh | sh
   ```
   The script installs to `~/.local/bin`; if that isn't on your `PATH`, run
   `export PATH="$HOME/.local/bin:$PATH"` (or call `~/.local/bin/tailport`
   directly) before step 3. Prefer Homebrew? `brew install gruen/tap/tailport`
   puts `tailport` on your `PATH` already.
2. **Let tailport call `tailscale serve` without root** — a one-time grant:
   ```sh
   sudo tailscale set --operator=$(whoami)
   ```
   You'll also need the `tailscale` CLI installed, authenticated, and on a
   tailnet with [MagicDNS](https://tailscale.com/kb/1081/magicdns) enabled (so
   `http://<hostname>:<port>` resolves for your other devices) — see
   [Requirements](#requirements).
3. **Run it:**
   ```sh
   tailport
   ```
   Arrow-key to a port, press `t` to serve it on your tailnet, then `c` to
   copy its URL. Press `?` for the full keybinding overlay, or run
   `tailport quickstart` for a non-interactive tour.

## Requirements

- The [`tailscale`](https://tailscale.com/download) CLI installed,
  authenticated, and connected to a tailnet with
  [MagicDNS](https://tailscale.com/kb/1081/magicdns) enabled.
- The one-time operator grant above (`sudo tailscale set --operator=$(whoami)`),
  so tailport can toggle `serve` without root.
- Linux (uses `ss` for port discovery) or macOS (uses `lsof`). Other platforms
  aren't supported.
- Prebuilt release binaries are published for Linux and macOS on both x86_64
  and arm64 (see [Install](#install)). Other OS/architecture combinations
  require building from source with `go install`.

## Install

**Supported platforms** (prebuilt binaries, one per release target):

- `linux/amd64` — Linux, x86_64
- `linux/arm64` — Linux, arm64
- `darwin/arm64` — macOS, Apple Silicon
- `darwin/amd64` — macOS, Intel

**The one-liner** is the quickest route on any of them. It needs no root and no
Go toolchain, works on any Linux (immutable distros included) and on macOS, and
installs to `~/.local/bin`:

```sh
curl -fsSL https://raw.githubusercontent.com/gruen/tailport/main/install.sh | sh
```

(Or run `./install.sh` from a clone.) The script detects your OS and
architecture, downloads the matching binary from the latest release, verifies
it against the release's published `sha256` checksum, and installs it to
`~/.local/bin/tailport`. An Intel-built shell running under Rosetta on an Apple
Silicon Mac gets the native arm64 build. Override the destination with
`TAILPORT_INSTALL_DIR`, or pin a release with `TAILPORT_VERSION` (e.g.
`TAILPORT_VERSION=0.1.1`; a leading `v` is accepted) instead of taking the
latest.

Alternatives:

**On macOS or Linux**, from the [Homebrew](https://brew.sh) tap. It builds from
source, so it works on Apple Silicon and Intel Macs alike, and on Linuxbrew:

```sh
brew install gruen/tap/tailport
```

**On Arch Linux**, from the AUR.
[`tailport`](https://aur.archlinux.org/packages/tailport) builds from source;
[`tailport-bin`](https://aur.archlinux.org/packages/tailport-bin) drops in the
prebuilt release binary and needs no Go toolchain. They conflict with each
other by design — install one:

```sh
paru -S tailport        # or: yay -S tailport
paru -S tailport-bin    # prebuilt
```

**With Go installed**, for any supported OS/arch:

```sh
go install github.com/gruen/tailport/cmd/tailport@latest
```

Re-running the script is version-aware and safe to script into a cron job or
dotfiles bootstrap:

- If the installed version already matches the target, it prints
  `already up to date` and does nothing.
- If the upgrade (or downgrade) isn't breaking, it backs up the previous binary
  to `tailport.bak` next to the install, installs the new one, and prints the
  old → new version.
- If the transition **is** breaking — a **major** version change (a `0.x` minor
  bump is *not* breaking) — the script refuses and exits non-zero, leaving the
  existing binary untouched. Review the release notes, then opt in with
  `TAILPORT_ALLOW_BREAKING=1` to install anyway (it still backs up first). This
  gate is skipped, with a note, only when the installed binary's version can't
  be determined (e.g. it predates `--version` support).

A rolling backup (`tailport.bak` next to the install) is kept whenever the
script replaces an existing binary; roll back with
`mv ~/.local/bin/tailport.bak ~/.local/bin/tailport`.

> `~/.local/bin` isn't on every system's `PATH`. If `tailport` isn't found after
> installing, add it to your shell's rc file:
> `export PATH="$HOME/.local/bin:$PATH"`.

Once installed by binary or script, `tailport update` self-updates in place (see
[Command-line reference](#command-line-reference)). Homebrew and AUR installs
update through their package manager instead.

## What you see

Run `tailport`. It scans locally listening TCP ports — it never scans the
network (on Linux it sends one mDNS query, about this machine's own name only;
see [LAN addressing](#lan-addressing)) — and shows each service as a small
record: a header line (port number, name, ★/🔒 badges) followed by one
**route** sub-row for every way that service is reachable right now:

| Route | Meaning |
| --- | --- |
| `localhost` | Loopback only — not exposed |
| `LAN` | Reachable on your local network: bound to a specific LAN IP, or bound to every interface (`0.0.0.0` / `::`) and shown at this machine's primary LAN address |
| `tailnet` | Reachable on your tailnet (already, or via `tailscale serve`) |
| `ts.net` | Funnelled to the public internet |
| `caddy` | Published to a custom public hostname |
| `cloudflare` | Tunnelled to the public internet |

A service can show several routes at once — including multiple *public* routes,
since the three public paths are independent: a port can be funnelled,
published, and tunnelled at the same time, each its own row with its own marker
and exact URL. A down favorite (nothing listening, nothing served) shows a
single `offline` row instead. Every route carries a leading marker glyph
encoding its type — see [Status markers](#status-markers). A favorited service
shows a ★ on its header.

The name next to a port is your custom label if you've set one, otherwise the
resolved process name — or `was <name>` for a favorite whose process has exited,
or `?` when the port belongs to a process owned by a different user (commonly
`root`) than the one running tailport.

Services are listed in ascending port-number order by default; press `s` to
sort by that name instead (case-insensitive, ties broken by port number) — a
session-only toggle that resets to port order on restart.

### Keybindings

| Key | Action |
| --- | --- |
| `↑`/`↓`, `j`/`k` | Move between route rows (a flat walk across every service's routes) |
| `Shift+↑`/`Shift+↓`, `J`/`K` | Jump between services (land on the target's first route) |
| `t` | Serve on your tailnet — toggle (loopback-bound ports only); on a paused row, forget it (or, if a different program is listening, serve that) |
| `p` | Funnel to the public internet — toggle, behind a confirm |
| `d` | Publish via your Caddy edge — toggle, behind a confirm |
| `e` | Edit a published port's auth in place (can't move it to a new hostname) |
| `o` | Cloudflare quick tunnel — toggle, behind a confirm (only when `cloudflared` is installed) |
| `O` | Cloudflare named tunnel, from this port's config.yaml binding — toggle, behind a confirm (help-only; not shown in the bottom bar) |
| `c` / `y` | Copy the selected **route's** URL to the clipboard (via OSC 52, so it works over SSH) |
| `i` | Copy the selected **port's** bare PID (e.g. `12345`) — refuses if it can't be resolved |
| `I` | Copy a ready-to-run `kill <pid>` command (SIGTERM) — same refusal as `i`, plus refuses on a locked port |
| `ctrl+k` | Kill the process behind the selected port, behind a confirm: `y` = SIGTERM, `!` = SIGKILL, `n`/`esc` cancels (when enabled in config: `kill.enabled`, default off — see [Killing a port's process](#killing-a-ports-process)) |
| `C` | Tear down stale forwards (served with nothing listening) permanently |
| `x` | Lock / unlock the selected port (`:22` ships locked; unlocking it needs a typed `ssh`) |
| `n` | Add a port to Favorites by number (even one nothing's listening on yet) |
| `l` | Label the selected port |
| `f` | Favorite the selected port (pin to the default view) |
| `F` | Forget the selected port (clear ★, drop from the default view) |
| `u` | Undo the last registry edit (favorite/forget/label/lock/add) |
| `ctrl+r` | Redo the last undone registry edit |
| `a` | Show every listening port — toggle |
| `s` | Sort the list by port number or name — toggle (session-only) |
| `/` | Filter by port number, process, or label (fuzzy) |
| `r` | Refresh the port list and serve status |
| `Q` | Show a QR code of the selected **route's** URL (exactly what `c` copies) so a phone can open it; `esc`/`Q`/`q` close it. Localhost, LAN and tailnet-only routes get a reachability hint; a LAN row shown by `.local` name shows two codes side by side, by name and by IP, each labeled (narrow terminals fall back to the name code with both labeled URLs under it); a too-small terminal shows the URL and the size to enlarge to |
| `h` | Show/hide the bottom-bar keybinding legend |
| `?` | Toggle the full help overlay |
| `q` / `ctrl+c` | Quit |

Every action is service-scoped **except** copy (`c`/`y`), which acts on the
exact route row you've navigated to. A copy is confirmed inline with a ✓ on that
route's line, or by a toast when the route has no URL yet (e.g. an `offline`
route or a still-starting quick tunnel).

Turning an exposure on (`t`, `p`, `d`, `o`/`O`) lands the cursor on the route it
just created — so `c` (or its alias `y`) copies that new URL immediately,
without navigating to the new sub-row first.

`i` and `I` copy a property of the **port**, not the route, so they resolve to
the port even when a route sub-row is selected, and always confirm by toast
(there's no per-route line to annotate). Both refuse — a toast naming the
port, nothing copied — when the port's PID can't be resolved (`0`): a
foreign-owned port, or a favorite that's currently down. `I` also refuses,
with its own toast, on a **locked** port (`x`) — it hands over a
ready-to-run kill command, so it carries the same lock guard as
serve/funnel/publish; `i` (the bare PID) is informational and stays
ungated even when the port is locked.

### Killing a port's process

`ctrl+k` ends the process listening on the selected port without leaving the
TUI. It is **off by default**: until you opt in it does nothing (a toast points
at the setting) and is hidden from the bottom bar.

```yaml
kill:
    # When true, ctrl+k on a port asks for a confirm, then sends SIGTERM (y)
    # or SIGKILL (!) to the process that owns it, re-checked against a fresh
    # scan first. :22, locked ports and tailport itself are always refused.
    # Default false (ctrl+k does nothing).
    enabled: false
```

The confirm names the process, PID and port —
`kill python3 (pid 1234) on :8080?  y = SIGTERM · ! = SIGKILL · n/esc = cancel`.
Guards, all enforced even when enabled:

- `:22` (SSH) is always refused, and so is a **locked** port (`x`), tailport's
  own PID, and a port whose PID can't be resolved (e.g. owned by another user).
- The PID is never trusted from the list: when you press `y`/`!` tailport
  re-scans listeners and aborts (nothing signalled) unless the same PID and
  process name still own that port.
- Signals are sent in-process (no `kill` binary). A process owned by another
  user reports "permission denied". After the signal the list refreshes.

`I` (copy a `kill <pid>` command) still works with kill disabled.

## Exposing a port

tailport has four exposure levels, in increasing reach. Every one is **opt-in
and per-port** — tailport never exposes anything on its own — and `:22` (SSH) is
hard-blocked from all three public paths.

| Level | Key | Reach | Transport |
| --- | --- | --- | --- |
| **Serve** | `t` | Your tailnet | `tailscale serve` (plain HTTP) |
| **Funnel** | `p` | Public internet | `tailscale funnel` (HTTPS via `*.ts.net`) |
| **Publish** | `d` | Public internet | Your own [Caddy edge](#publishing-to-the-public-internet-caddy-edge) — custom `https://` hostname |
| **Tunnel** | `o`/`O` | Public internet | [Cloudflare Tunnel](#tunnelling-to-the-public-internet-cloudflare-tunnel) (`cloudflared`) |

**Serve** is the default path and the reason tailport exists. Press `t` on a
loopback-bound port and it's reachable at `http://<hostname>:<port>` across your
tailnet. (An already-reachable port shows an info toast instead — there's
nothing to serve.) With MagicDNS off or `tailnet.addressing: ip`, the URL
keeps the machine name and a dim `· name needs DNS` hint is shown, because
`tailscale serve` rejects an IP address (see
[Tailnet addressing](#tailnet-addressing)). Two deliberate constraints:

- **Plain HTTP**, never HTTPS/TLS serve mode. Tailscale's WireGuard tunnel
  already encrypts traffic between tailnet peers, so app-layer TLS would just
  add certificate handling for no real confidentiality here.
- **1:1 port mapping.** A served port always keeps its own number; serve never
  remaps.

**The three public paths** (`p`, `d`, `o`/`O`) each expose a port to *anyone on the
internet*, so each:

- requires a strong y/n confirmation before going live, naming the resulting
  URL (the one exception is a Cloudflare *quick* tunnel, whose random
  `*.trycloudflare.com` hostname isn't known until it starts);
- de-escalates instantly, with no confirm, when you press the same key again —
  reducing exposure is never gated;
- is independent of the others and may coexist on the same port; and
- refuses `:22` outright.

Funnel is the one public path that maps onto a fixed public ingress port
(Tailscale allows only 443/8443/10000), so a funnelled port's public number
won't match its local one.

See the runbooks below for setup and per-key behavior:
[Publish](#publishing-to-the-public-internet-caddy-edge) and
[Tunnel](#tunnelling-to-the-public-internet-cloudflare-tunnel).

## The default view and the port registry

tailport doesn't show every listening port by default — that gets noisy fast
(sshd, mDNS, Docker, browsers holding sockets open). Instead it shows the union
of:

- ports currently served via `tailscale serve`, and
- ports in the **registry**: anything you've ever toggled on, labeled,
  favorited, locked, or added by number.

A port earns its place in the registry the moment you interact with it — serving
(`t`), adding (`n`), labeling (`l`), favoriting (`f`), or locking (`x`) all
add it — and it keeps showing up (marked inactive) even after you toggle it off,
persisting across restarts. `F` (forget) on a port with no label and no lock
reverses this: it's dropped from the registry and disappears from the default
view (unless it's currently active).

Registry edits are undoable within a session: `u` steps back one at a time,
`ctrl+r` forward. Undo covers **only** the registry — favorites, labels, locks,
adds — and never changes what's actually exposed: serve and the public paths
have their own keys and confirms, and undo won't flip them behind your back. For
the same reason it won't unlock `:22`, which needs a deliberate typed confirm.

Press `a` to bypass the registry and see every port currently listening —
useful for finding something new to serve, label, or favorite.

## Command-line reference

`tailport` with no arguments launches the TUI. It also accepts:

**Flags** (a flag value wins over the config file for that run):

| Flag | Meaning |
| --- | --- |
| `-v`, `--version` | Print version and exit |
| `-c`, `--config <path>` | Use a specific config file (default resolves under `$XDG_CONFIG_HOME`, else `~/.config`) |
| `--no-color` | Disable ANSI color output (also honors `NO_COLOR`) |
| `--markers <mode>` | Exposure-glyph style: `auto`, `emoji`, or `ascii` — see [Status markers](#status-markers) |
| `--theme <mode>` | Color scheme: `auto`, `light`, or `dark` — see [Theme](#theme-lightdark-terminals) |

**Subcommands:**

- **`tailport quickstart`** — non-interactive onboarding and the keybinding
  legend, printed to stdout. A first look, or a cheat sheet, without entering
  the TUI.
- **`tailport status`** — a headless, read-only report of how each port is
  currently exposed: tailnet `serve`, public `FUNNEL`, a Caddy-edge `PUBLISH`,
  and a Cloudflare `TUNNEL` (quick or named). An app that bound your node's
  tailnet IP itself is listed too, as `tailnet (app bound)` (JSON mode
  `tailnet`) — it is already reachable without `serve`. The three public paths are
  independent, so a port carrying several of them gets one row per path, and
  two tunnels on one port get one row each. Add `--json` for
  machine-readable output. Cloudflare tunnel rows are still reported when
  tailscaled is down (a detached tunnel stays public); the tailscale error
  goes to stderr and the exit code is non-zero. Changes nothing.
- **`tailport clean [--dry-run]`** — turn off every *dangling* serve forward
  (served, nothing listening locally) and print one line per port, `cleared
  :P`, or `nothing to clean`. `--dry-run` prints `would clear :P` and changes
  nothing. This is a permanent clear and has no grace period: running it is the
  instruction, so it ignores `auto_pause` (global and per-port) and clears a
  dangling port even where the TUI's auto-pause is set to `off`. It does not
  touch the TUI's remembered paused serves (those are not tailscale state: a
  paused port has no forward left to clear). It still never touches `:22`, a
  locked port, or a port with funnel, a Caddy publish or a Cloudflare tunnel,
  and only ever clears a plain 1:1 serve (a remap such as tailnet `15173` →
  local `5173` is left alone). It re-checks each port against a fresh listener
  scan just before unserving it (printing `skipped :P (no longer dangling)` if
  an app has started since). It takes no port arguments: `tailport clean 8080`
  exits 2. Exits non-zero if `tailscale serve status` can't be read, if publish
  or tunnel state is configured but unreadable (then nothing is cleared), or if
  any unserve fails, so it works as a `predev` step.
- **`tailport update`** — self-update to the latest release (sha256-verified).
  `--check` reports whether an update is available without installing it;
  `-y`/`--yes` skips the confirmation prompt; `--force` overrides its refusal to
  touch a package-manager-managed install. (Installed via Homebrew or the AUR?
  Update through that instead.)

## Configuration

On first run, tailport writes a registry seeded with `:22` (SSH) locked to:

```
$XDG_CONFIG_HOME/tailport/config.yaml
```

or, if `XDG_CONFIG_HOME` isn't set, `~/.config/tailport/config.yaml`. It won't
overwrite an existing file. This is the port registry described
[above](#the-default-view-and-the-port-registry) — labels, favorites, and locks
keyed by port number — and it's rewritten automatically whenever you toggle,
label, favorite/unfavorite, or lock a port from within the app. You generally
shouldn't need to hand-edit it, but the format is plain YAML:

```yaml
ports:
    22:
        locked: true
    3000:
        label: dev server
        favorite: true
    9000: {}
```

An entry can have a `label`, be marked `favorite`, and/or be `locked` (a locked
port can't be served until you unlock it; `:22` ships locked). An empty entry
(`{}`, like `9000`) means "keep this in the default view" without any of those —
the state left behind by serving a port without labeling or favoriting it.
tailport also records a `last_process` key per port automatically (the name it
last saw listening, used for the `was <name>` display); you don't set that by
hand.

### Pausing dangling forwards

A `serve:` block holds one setting, `auto_pause` (default `5s`): how long a
dangling forward (see [Troubleshooting](#troubleshooting)) may stay dangling,
continuously, before the TUI *pauses* it: removes the forward and remembers the
app behind it, so it can be restored when that app returns. It takes a Go
duration (`5s`, `2m`) or `0` / `off` to disable. A per-port
`ports.<n>.auto_pause` overrides it for that port; leave it out to inherit.

```yaml
serve:
    auto_pause: 5s # a duration (5s, 2m), or 0 / off to disable
ports:
    3000:
        auto_pause: 2m  # this port gets longer
    4000:
        auto_pause: off # never auto-pause this one
```

A value that is neither a duration, `0` nor `off` is treated as the default
(5s globally, inherit per port) and the TUI shows a one-time warning toast
naming it; it never stops tailport from starting.

### Tailnet addressing

A `tailnet:` block holds one setting, `addressing` (default `auto`): how
tailport reaches other machines on your tailnet. Today it governs the
[Caddy edge publish path](#publishing-to-the-public-internet-caddy-edge) (`d`):
how tailport reaches the edge's admin API, and how the edge reaches this
machine. It also picks the host in the tailnet URLs tailport shows, copies
(`c`/`y`) and prints in `tailport status`, as below.

```yaml
tailnet:
    # How tailport reaches other tailnet machines for Caddy edge publishing
    # (the edge's admin API, and the edge's hop back to this machine):
    # auto uses MagicDNS names when the tailnet has MagicDNS on and tailnet
    # IPs when it is off; magicdns always uses names; ip always uses IPs.
    # Names survive a tailnet rename; an IP changes if a machine is removed
    # and re-added. Default auto.
    addressing: auto
```

- **`auto`** — MagicDNS names when your tailnet has MagicDNS on (or tailscale
  doesn't say), tailnet IPs when it reports MagicDNS off. tailport reads this
  once at startup from `tailscale status`.
- **`magicdns`** — always names: the edge dials `<machine>:<port>` and tailport
  reaches the edge at `http://<caddy.hostname>:<admin_port>`. This is how
  publishing worked before this setting existed.
- **`ip`** — always tailnet IPs: the edge dials this machine's tailnet IPv4,
  and tailport dials the edge's tailnet IPv4, found by `caddy.hostname` in
  `tailscale status`.

**Tailnet URLs in IP mode** (`ip`, or `auto` with MagicDNS off). A row an app
serves straight on the node's tailnet IP (the `◑ tailnet` rows, and `tailnet
(app bound)` in `tailport status`) shows `http://<tailnet IPv4>:<port>`, which
works without any DNS. A **served** row (`tailscale serve`, `◉ tailnet`)
keeps `http://<machine name>:<port>` and shows a dim hint that the name needs
DNS (MagicDNS or a hosts-file entry); `c`/`y` copies that same name URL. It
never shows an IP for a served row, because Tailscale Serve routes on the
`Host` header and answers 404 to an IP. Localhost rows and the public
(funnel, publish, tunnel) rows are unchanged, and if tailscale can't report
this node's IPv4 the name URL is kept. With MagicDNS on (or `magicdns`) the
URLs are the machine name, exactly as before.

Only the address that gets dialed changes for publishing. Both requests still carry the
machine name in their `Host` header, because Tailscale Serve answers 404 to
an IP there and the edge's admin API admits only its own name. Routes are
still tracked by machine name, so routes published in either mode, from any
tailport machine sharing the edge, are listed and managed correctly, and
republishing a route moves it to the current mode in place. A value other than
`auto`, `magicdns` or `ip` is treated as `auto`, and the TUI shows a one-time
warning toast naming it.

### LAN addressing

A port bound to every interface (`0.0.0.0` or `::` — the default for Node, Go's
`:PORT` and Python servers) is reachable on your local network as well as on
localhost and the tailnet, so it gets a `LAN` route (`◔`) between `localhost`
and `tailnet`. A `lan:` block holds one setting, `addressing` (default `auto`),
which picks the host of LAN URLs:

```yaml
lan:
    # How the LAN route of a port bound to every interface (0.0.0.0 / ::)
    # is shown: auto uses http://<name>.local when this machine's mDNS
    # responder (avahi, Bonjour) answers for it, else the LAN IP; mdns
    # always shows the name (with a hint when nothing answers); ip always
    # shows the IP; off hides that row. A port bound to one specific LAN
    # IP keeps its row. tailport sees the bind, not your host firewall.
    # Default auto.
    addressing: auto
```

- **`auto`** — `http://<name>.local:<port>` when this machine's mDNS responder
  answers for its own name, otherwise `http://<LAN IP>:<port>` (no hint; an IP
  just works).
- **`mdns`** — always the name. When nothing answers, the row shows the name
  plus a dim hint, `· name needs mDNS (avahi or Bonjour)`.
- **`ip`** — always the IP.
- **`off`** — hides the LAN row that wide binds gain. A port bound only to a
  specific LAN IP keeps its row, since it is that port's only route.

A value other than `auto`, `mdns`, `ip` or `off` is treated as `auto`, and the
TUI shows a one-time warning toast naming it.

`tailport status` lists an app bound to one specific LAN IP as `LAN (app bound)`
(`"mode": "lan"` in `--json`), the LAN counterpart of `tailnet (app bound)`.
Like that mode, it leaves out wide-bound apps, since that would be every
merely-listening port; the TUI's full list shows their LAN routes.

The address is this machine's primary LAN IPv4: an up, multicast-capable,
non-loopback, non-point-to-point interface, ignoring `tailscale0`/`utun*`,
container and VM networks (Docker, Podman, libvirt, LXC/Incus, Kubernetes CNIs,
VirtualBox, VMware, Parallels), ZeroTier, macOS `bridge*`/`awdl0`/`llw0`, and
link-local and `100.64.0.0/10` addresses. A private address beats a public one; the interface owning the
default route breaks remaining ties, so a full-tunnel VPN cannot win. It is
re-read every few seconds. A port bound to one specific LAN IP shows the name
only when that IP is the address the name was resolved for.

How the name is found: on macOS tailport runs `scutil --get LocalHostName`
(no network traffic). On Linux it sends **one** mDNS query, a reverse lookup of
the primary LAN IP to `224.0.0.251:5353`. The TUI repeats it every five minutes,
and at once when the LAN address changes. `tailport status` sends it only when
a port is bound to exactly that IP. tailport accepts an answer only from one of
this machine's own addresses, so another device cannot supply your name. It
never probes other machines: the query asks about this machine alone, and with
`ip` or `off` it sends nothing. Without a responder (avahi, or systemd-resolved
with `MulticastDNS=yes`) nothing answers and `auto` shows the IP.

**Firewall.** tailport sees how a port is bound, not your host firewall. A `LAN`
row means the app listens on the network; a firewall such as Fedora's
firewalld, which blocks inbound LAN traffic by default, can still stop other
devices from reaching it.

### Status markers

A top-level `markers` key (or the `--markers` flag, which wins for that run
only) selects how each route sub-row's marker is drawn:

```yaml
markers: "" # "" / mono (default) | auto | emoji | ascii
```

- **unset (`""`, the default) — mono:** ○ localhost · ◔ local network ·
  ◑ on tailnet · ◉ served · ● public (funnel) · ◆ public (published) ·
  ◈ public (cloudflare tunnel) · ▲ stale (dangling forward) · ◌ paused ·
  ✕ offline.
- **`auto`** — detects a UTF-8-capable terminal (UTF-8 locale, and `TERM` isn't
  the bare Linux console or `dumb`) and switches to the moon-phase emoji ramp
  there, otherwise falls back to mono: 🌕 localhost · 🌔 local network ·
  🌓 on tailnet · 🌒 served · 🌑 public (funnel) · 🌐 public (published) ·
  ☁️ public (cloudflare tunnel) · 🌫️ stale · 💤 paused · ✕ offline.
- **`emoji`** — always the moon-phase ramp, regardless of terminal.
- **`ascii`** — always mono, regardless of terminal (same glyphs as unset).

◑ / 🌓 also marks an app that bound your node's **tailnet IP** directly (for
example `python3 -m http.server --bind 100.x.y.z`): it is already reachable on
the tailnet, so tailport shows it with a tailnet route and `t` doesn't serve it.

This setting governs the exposure markers only. Any other emoji/animation
tailport might render (e.g. its hidden Easter-egg overlay) auto-detects terminal
capability on its own, independent of `markers`.

### Theme (light/dark terminals)

tailport auto-detects your terminal's background and picks legible colors either
way. If detection guesses wrong (common over SSH/tmux/some multiplexers),
override it with a top-level `theme` key:

```yaml
theme: auto # auto (default) | light | dark
```

or the `--theme` flag, which wins over the config value. `auto` detects the
background itself; when it can't tell at all, it falls back to `dark`, so
existing dark-terminal setups see no change either way.

### Sticky service header

The single-column body scrolls by route, not by block, so the viewport's top
edge can land mid-block — a route row (e.g. a `cloudflare` sub-row) with its
service's header scrolled just out of view above it. A top-level
`sticky_header` key (default on) pins that top-clipped service's header as
the list's top row whenever this happens, so a route at the very top of the
viewport always shows which service it belongs to:

```yaml
sticky_header: true # true (default) | false
```

Set it to `false` for the plain per-route scroll (no pinned header) instead.

### Publish (Caddy edge)

*Advanced — only needed if you use the `d` publish path.*

A `caddy` block configures the optional
[publish-to-the-internet path](#publishing-to-the-public-internet-caddy-edge).
Unlike the port registry, tailport writes this block in full — with visible
defaults and explanatory comments — the first time it saves the config, so the
knobs are discoverable without reading docs:

> **Upgraded from an older tailport?** A `config.yaml` written before this
> feature landed has **no `caddy:` block yet** — that's expected, and it's why
> there's no `domain:` line to edit. It appears on the next save (any change
> that writes the file, e.g. favoriting or labeling a port), or paste the block
> below in by hand and set `domain:` there. Pressing `d` with a blank `domain`
> also captures it inline and saves it, rather than refusing.

```yaml
caddy:
    # Tailnet machine name of the Caddy edge node; tailport reaches its admin
    # API here. Use the short name, not an FQDN. Without MagicDNS (see
    # tailnet.addressing) it is looked up in `tailscale status`, not DNS.
    hostname: caddy

    # Public base domain used to build publish hostnames. Point its DNS
    # (typically a wildcard) at the public Caddy edge before publishing.
    domain: ""

    # Name of the shared Caddy JSON HTTP server under apps.http.servers.
    # Every tailport computer publishing through this same Caddy edge must
    # use the same value; this does not identify the source computer.
    server_name: tailport

    # Port of the Caddy admin API on the edge (reachable tailnet-only).
    admin_port: 2019

    # Skip the y/n confirm when re-publishing a port already published
    # earlier this session (remembered hostname + auth). First publish
    # always confirms. Default false (confirm shown).
    silent_republish: false
```

- **`hostname`** (default `caddy`) — the edge's own private tailnet identity,
  its machine name, used only so tailport can find its admin API at
  `http://<hostname>:<admin_port>`. Use the short name, **not** an FQDN — the
  edge admits only its short name, so an FQDN silently 403s. Without MagicDNS
  (see [Tailnet addressing](#tailnet-addressing)) tailport finds this name in
  `tailscale status` and dials the edge's tailnet IP, still sending the name as
  the `Host` header; if no machine on the tailnet has that name, publishing is
  refused with a message naming `caddy.hostname`. It has nothing to do with any
  published route's public hostname (e.g. `app.example.com`): private edge
  identity and public route identity are deliberately separate.
- **`domain`** (default `""`) — the public base domain publish hostnames are
  built from. Blank doesn't block publishing: pressing `d` captures the domain
  inline and saves it before continuing, and until it's set the background
  published-state poll doesn't run (zero cost until you set it).
- **`server_name`** (default `tailport`) — the shared Caddy HTTP server tailport
  manages. Every tailport computer publishing through the same edge must agree
  on this value; it selects the routes array, it does not identify the source
  computer.
- **`admin_port`** (default `2019`) — the Caddy admin API's port on the edge.
- **`auth_user`** / **`auth_hash`** — unset (no auth) until you opt into basic
  auth at a publish confirmation. `auth_hash` is always a bcrypt hash of the
  password you typed then, never the plaintext; every published route that opts
  into auth shares this one credential — it isn't per-hostname.
- **`silent_republish`** (default `false`) — skips the `d` key's y/n confirm
  when re-publishing a port already published earlier in the **same** session
  (its hostname and auth are remembered in memory only). A port's first publish
  this session always confirms regardless, and Funnel's confirm is unaffected.

None of this configures the edge itself — it only tells tailport where an
**already-deployed** edge lives. Standing up the edge (on Fly.io or any host you
run — Tailscale ACL and auth key, DNS) is a separate one-time operator task; see
[`docs/caddy-edge.md`](docs/caddy-edge.md).

### Tunnel (Cloudflare)

*Advanced — only needed if you use the `o`/`O` Cloudflare tunnel keys.*

A `cloudflared` block configures the optional
[tunnel-to-the-internet path](#tunnelling-to-the-public-internet-cloudflare-tunnel).
Like the `caddy` block, tailport writes it in full — with visible defaults and
comments — the first time it saves the config.

> **Upgraded from an older tailport?** A `config.yaml` from before this feature
> has **no `cloudflared:` block yet** — expected. It appears on the next save,
> or paste the block below in by hand.

```yaml
cloudflared:
    # Optional path to the cloudflared executable. Blank means tailport
    # looks up `cloudflared` on $PATH.
    binary: ""
```

- **`binary`** (default `""`) — path to the cloudflared executable. Blank means
  tailport looks it up on `$PATH`; the whole feature (both keys, discovery,
  polling) stays dormant unless it's found there (or at this path). A wrapper
  script works if it `exec`s cloudflared — discovery recognizes the process
  either as your configured `binary` or, after the wrapper's `exec` replaces
  it, as plain `cloudflared`.

> **`cloudflared.domain` is ignored since v0.3.3** (kata p7c5). It used to
> prefill a hostname prompt that no longer exists — `O` now reads a named
> tunnel's hostname straight from its per-port binding below, with no prompt
> at all. An old config's `domain: ...` still loads without error, but it's
> dropped the next time tailport saves the file.

**A named tunnel is bound per port**, not in the `cloudflared` block: add a
`cloudflare` entry under that port in `ports:`, naming the pre-provisioned
tunnel and the hostname you routed to it —

```yaml
ports:
    3000:
        cloudflare:
            tunnel: tp-e2e
            hostname: tunnel.gruen.work
```

— and `O` on `:3000` runs exactly that tunnel/hostname, no prompts. See
[Tunnelling to the public internet](#tunnelling-to-the-public-internet-cloudflare-tunnel)
for the one-time operator setup (`cloudflared tunnel login` / `create` /
`route dns`) that has to happen before this binding means anything. None of
that is configured here — tailport only ever *runs* an already-provisioned
named tunnel.

## Publishing to the public internet (Caddy edge)

Tailnet `serve` and Funnel aren't the only way out: tailport can publish a port
to a **custom public hostname** — `https://app.example.com`, no port in the URL,
no `*.ts.net` — through a Caddy edge node you run yourself (on Fly.io, or any
host that meets the requirements). This is a third exposure level,
architecturally independent of both `serve` and Funnel: Tailscale's role here is
private WireGuard transport from the edge to your machine, and nothing more —
Caddy owns the entire public trust plane (custom-domain DNS, `:443` ingress, TLS
termination and certificate renewal, hostname routing).

Publish and Funnel are **independent, not ranked**, and can coexist: a port can
be funnelled *and* published at once, each its own route row with its own marker
and URL. Each still requires its own strong per-service confirm before going
live, and `:22` stays hard-blocked from both.

**Setup is a separate, one-time operator task**, not something tailport does for
you: a Caddy edge deployed and reachable on your tailnet, a domain whose DNS
points at it, and a Tailscale auth key for the edge itself. See
[`docs/caddy-edge.md`](docs/caddy-edge.md) for the full runbook (written for a
Caddy/Fly first-timer) and the [`caddy.*` fields](#publish-caddy-edge)
for what tailport needs once that edge exists. MagicDNS is recommended but not
required: without it, tailport and the edge reach each other by tailnet IP
(see [Tailnet addressing](#tailnet-addressing)).

Once configured, publishing works the same shape as Funnel: select a port,
confirm the public hostname and (optionally) a shared basic-auth credential, and
confirm again against the exact `https://` URL before anything goes live.

### Publish is a toggle (`d`)

`d` behaves differently depending on the port's state:

- **Already published** — `d` unpublishes immediately. No confirm: reducing
  exposure is never gated.
- **Published earlier this session, then unpublished** — tailport remembers that
  port's hostname and auth in memory (never written to config; the edge stays
  the source of truth) for as long as the process runs. Pressing `d` again
  re-publishes with that remembered config, skipping the setup prompts — straight
  to the y/n confirm naming the exact `https://<hostname>`, unless you've set
  `silent_republish: true`, in which case it re-publishes with no confirm.
- **Never published this session** — `d` runs the full setup: hostname, optional
  basic auth, then the confirm. This always happens on a port's first publish,
  regardless of `silent_republish`.

Press **`e`** to change a published port's **auth** without unpublishing it
first: `e` runs the setup flow (prefilled with the port's current hostname) and
ends in the same y/n confirm, then updates the live route in place — the port is
never briefly unpublished in between. `e` **cannot move a still-published port to
a new hostname**: that would be a non-atomic delete-and-create that could leave
the old route dangling, so tailport refuses it with a message telling you to
unpublish (`d`) first and re-publish at the new hostname.

## Tunnelling to the public internet (Cloudflare Tunnel)

`serve`, Funnel, and Publish still aren't the only way out: tailport can tunnel
a port to the public internet through a
[Cloudflare Tunnel](https://developers.cloudflare.com/cloudflare-one/connections/connect-apps/install-and-setup/installation/),
run by the `cloudflared` CLI. This is a **third** public path, sibling to Funnel
and Publish rather than layered above either — and architecturally different
from both: cloudflared is a **long-running local process** tailport supervises
directly, not a remote edge tailport pokes (Publish) or a Tailscale-managed
ingress slot (Funnel). The `cloudflared` binary *is* the connector; a tunnel is
up only while its process stays alive.

The whole feature exists only when `cloudflared` is installed: tailport detects
it once at startup, and when it's absent neither key does anything — `o` is
dropped from the bar entirely (`O` never appears there regardless — see
below) and there's no discovery, no polling, zero cost. There are two
flavors, matching Cloudflare's two account scenarios, and (kata p7c5) each
gets its **own key** rather than a menu to pick between them:

- **Quick tunnel (`o`)** — no Cloudflare account needed. tailport runs
  `cloudflared tunnel --url http://localhost:<port>`, which hands back a random
  `https://<name>.trycloudflare.com` hostname: unauthenticated, and ephemeral —
  a new hostname every time you start one. `o` goes straight to a confirm; there
  is no setup to do first.
- **Named tunnel (`O`)** — for an authenticated account, driven entirely by a
  binding in `config.yaml` (see [Tunnel
  (Cloudflare)](#tunnel-cloudflare) above). One-time operator setup, before the
  binding means anything:
  1. `cloudflared tunnel login` (once per account; dashboard- or
     token-managed tunnels aren't supported — see below);
  2. `cloudflared tunnel create <name>` — creates the named tunnel;
  3. `cloudflared tunnel route dns <name> <hostname>` — routes a stable
     custom hostname to it;
  4. add `ports.<port>.cloudflare: {tunnel: <name>, hostname: <hostname>}`
     to `config.yaml`.

  tailport never automates any of that — it only *runs* the pre-provisioned
  tunnel `O` is bound to:
  ```
  cloudflared tunnel --config <path> --metrics 127.0.0.1:<metrics-port> --logfile <path> --no-autoupdate run --url http://localhost:<port> <name>
  ```
  (the tunnel-level flags, including `--config`, must come before `run` —
  cloudflared rejects them after it with `Incorrect Usage` and exits 0); it
  never mutates your Cloudflare account or DNS.

**Every tailport-run tunnel gets its own per-tunnel `--config`** — quick and
named alike — pointed at a tiny file tailport writes (and rewrites, on every
start) itself, next to that tunnel's log; it's never shared between tunnels.
This is not optional politeness: if a `config.yml` with `ingress:` rules
exists anywhere on cloudflared's own config search path (`~/.cloudflared`,
`~/.cloudflare-warp`, `~/cloudflare-warp`, `/etc/cloudflared`,
`/usr/local/etc/cloudflared` — notably including the file `cloudflared
service install` writes to `/etc/cloudflared/config.yml`), cloudflared
**silently ignores** tailport's `--url` and serves that config's ingress
origin instead — no error, no warning, nothing in the log (live-verified
against cloudflared 2026.9.1). Passing tailport's own `--config` makes it
authoritative regardless of what's on that search path — and, for a
**named, LOCALLY-managed tunnel** (one created with `cloudflared tunnel
create`, as above), it also **pins that tunnel's ingress to exactly the
hostname you confirmed**:
```
ingress:
  - hostname: "app.example.com"
    service: http://localhost:3000
  - service: http_status:404
```
so any *other* hostname already routed to that same tunnel gets a plain
`404`, not your service — closing the gap where `--url` alone makes
cloudflared serve the local port for **every** hostname routed to the
tunnel, wildcards included. (A **quick** tunnel's config still has nothing
to pin — its hostname isn't known until cloudflared assigns one — so it
stays the same hermetic `{}` it always was.) This pin only takes effect for
a **locally-managed** tunnel: if a tunnel's configuration is switched to
remotely-managed in the Cloudflare dashboard, Cloudflare pushes its own
ingress config to it, which overrides this local `--config` file entirely
(dashboard/token-managed tunnels are already out of scope — see above). Two
consequences either way:
- any settings in your own `config.yml` never apply to a tailport-run
  tunnel — tailport's tunnels are hermetic by design;
- a named tunnel's credentials must sit at cloudflared's default location,
  next to `cert.pem` — where `cloudflared tunnel create` writes
  `<UUID>.json`. If they aren't there, the tunnel fails to start, and
  cloudflared's own error text appears in the toast.

`~/.cloudflared/cert.pem` (written once by `cloudflared tunnel login`) is an
**account-scoped credential**: whoever holds it can create and delete
tunnels and DNS records in that account, so treat it like a secret.
tailport only ever checks that it *exists* — it never opens or reads its
contents.

tailport refuses to start a tunnel outright if its state dir
(`$XDG_STATE_HOME/tailport`, default `~/.local/state/tailport`) is a
symlink, isn't owned by you, or is group- or world-writable.

**Tunnels survive tailport exiting.** cloudflared is started detached, in its
own session, so quitting the TUI doesn't drop the tunnel — it keeps running
until you tear it down or kill it yourself. **On quit**, tailport prints a
`still public:` line for each tunnel it still owns — the public URL (or
`https://… (URL pending)` while a quick tunnel's hostname isn't assigned yet),
the local port, and the key that stops it (`o` quick, `O` named) — so an
unauthenticated quick tunnel can't quietly stay public. Nothing is printed when
no tunnel is live, and it never asks you to confirm. tailport never persists
tunnel state to disk; instead it reads the OS process table live on every poll,
so a tunnel started in a previous session is re-discovered next launch and
stays re-toggleable — with `o` if it's quick, `O` if it's named. Only
**tailport-owned** tunnels — the ones carrying a sentinel `--logfile` flag
tailport always passes — are tracked this way; a `cloudflared` process started
outside tailport is left alone entirely.

**If a tunnel stops on its own** — a named tunnel that can't authenticate,
retries running out, a crash — tailport never lets it just vanish. The next
poll (every few seconds) notices the port is gone and shows a toast naming
cloudflared's last error, when it logged one, e.g.
`Cloudflare tunnel on :3000 exited — <error>`. A routine info/debug/warning
line is never presented as if it were the reason — if nothing more useful
was logged, the toast just reads `Cloudflare tunnel on :3000 exited` with no
fabricated cause. Full console output (not just that one line) is always in
`~/.local/state/tailport/cftunnel-<port>[-<host>].console`. Tearing a tunnel
down yourself — `o` on a quick one, `O` on a named one — never triggers this
toast.

Like the other public paths, Tunnel is independent and may coexist with Funnel
and Publish on the same port, every path still requires its own per-service
confirm, and `:22` stays hard-blocked. A tunnelled service shows its own
`cloudflare` route row (marker `◈` / ☁️) with the exact public URL once known.
While a tunnel is running, cloudflared's own local metrics port
(`--metrics 127.0.0.1:<metrics-port>`) is listed as
`cloudflared metrics for :<port>` in the All-ports view and search, and it
cannot be exposed: `t`, `p`, `d`, `e`, `o` and `O` all refuse it.

### Two separate toggles: `o` (quick) and `O` (named)

Cloudflare Tunnel was one key (`o`) through a q/n mode-select-then-two-prompts
flow up to v0.3.2; kata p7c5 replaced that with two independent keys, each
doing exactly one thing, with no prompts either way:

- **`o` — quick tunnel only.** On a port not currently running a quick
  tunnel, `o` goes straight to the quick confirm — no mode prompt, even if
  you're logged in to Cloudflare. On a port already running a quick tunnel,
  `o` tears it down immediately, no confirm.
- **`O` — named tunnel only, from config.yaml.** `O` reads
  `ports.<port>.cloudflare.{tunnel, hostname}` (see [Tunnel
  (Cloudflare)](#tunnel-cloudflare) above) and goes straight to the named
  confirm, naming the exact hostname and the tunnel it will run — again, no
  prompt. On a port already running its named tunnel, `O` tears it down
  immediately, no confirm. `O` refuses (with a toast naming the fix) when the
  port has no binding, when `cloudflared tunnel login` hasn't been run yet, or
  when the bound tunnel name/hostname is invalid.
- **Where `O` is shown:** not in the bottom bar — like `ctrl+r` (redo), it's
  help-only, documented in the `?` overlay and `tailport quickstart` and the
  [keybinding table](#keybindings) above, but never takes a bar slot.
- **Cross-key behavior:** each key only ever touches its OWN mode on a given
  port. Press `o` on a port whose running tunnel is *named*, and it refuses:
  `a named tunnel is running on :<port> — press O to stop it`. Press `O` on a
  port whose running tunnel is *quick*, and it refuses the mirror way:
  `a quick tunnel is running on :<port> — press o to stop it`. Neither key
  ever tears down or starts the other's mode.

A named tunnel serves only **one local port at a time**: if two ports are
bound to the same tunnel name and you press `O` on the second while the first
is still running it, tailport refuses with a toast naming which port already
has it. **The limit:** tailport only sees tunnels *it* started this session
(or re-discovered from a prior one) — if the same named tunnel also runs
somewhere else entirely (another machine, a system service, a dashboard
connector), cloudflared just adds another connector to it, and Cloudflare may
send requests to either. tailport can't see or guard against that.

Both keys end in a y/n confirm before anything goes live, and `:22` is
hard-blocked either way. The **quick** tunnel's confirm is the one deliberate
exception to the "always name the exact public URL" rule: cloudflared assigns
the `*.trycloudflare.com` hostname only after the tunnel starts, so there's no
URL to name in advance. The confirm names the local port instead; tailport
flashes `starting Cloudflare quick tunnel for :<port>…`, and the real
`https://…` address appears in the row a few seconds later, once the next
poll picks it up. The **named** tunnel's confirm has no such gap — it names
the exact `https://<hostname>` up front (the same as Publish) plus the tunnel
it will run, e.g. `via tunnel "web" (from config.yaml)` — but that hostname is
simply the one *config.yaml* says: tailport has no way to check it's actually
routed to that tunnel. For a **locally-managed** tunnel it **does** now pin
the tunnel's ingress to exactly that hostname (see the per-tunnel `--config`
above), so if it's wrong or unrouted your service is simply unreachable at
it — the tunnel no longer falls back to serving whatever *other* hostname
happens to already be routed to it. (A tunnel switched to remotely-managed in
the Cloudflare dashboard ignores this local pin — see above; that's out of
scope.)

## How it works

- **Port discovery:** `ss -H -t -l -n -p` on Linux, `lsof -iTCP -sTCP:LISTEN -n
  -P` on macOS, run locally — tailport never scans the network (on Linux it
  sends one mDNS query about this machine's own name; see
  [LAN addressing](#lan-addressing)). A listener on
  your node's tailnet IP is either tailscaled's own `serve` proxy or an app
  that bound that address itself. If the scanner can name its owner, that
  decides it (tailscaled, or the macOS Tailscale app's network extension, is
  the proxy; anything else is the app). If it can't (tailscaled runs as root, so
  an unprivileged scan sees no owner), the serve state decides: on a served
  port it is the proxy, on an unserved port it is an app — except tailscaled's own
  PeerAPI ports, which `tailscale status` names and tailport never lists. If
  serve status can't be read, such rows are treated as the proxy and not listed.
- **Serve status:** `tailscale serve status --json`, parsed to find which ports
  currently have an active HTTP mapping.
- **Toggling on:** `tailscale serve --bg --http=<port> <port>`.
- **Toggling off:** `tailscale serve --http=<port> off` — a surgical removal of
  just that one mapping; other active mappings are left alone.
- **Registry writes:** the config file is rewritten immediately after every
  toggle, label, favorite/unfavorite, or lock/unlock — there's no
  in-memory-only state to lose if tailport is killed rather than quit normally.

tailport has no dependencies beyond the `tailscale` CLI and the OS tools above
(and, only if you use the `o`/`O` tunnel keys, `cloudflared`) — no daemon,
nothing installed or modified system-wide other than the `serve` mappings you
toggle yourself.

## Troubleshooting

### Dangling forward (`▲` / `🌫️`, "bound to tailnet, but stale")

A row marked `▲` / `🌫️` — whose description reads *"bound to tailnet, but stale —
t to unbind"* — means the `serve` mapping is up but no local process holds
the port. Two common cases:

- **The app just isn't running** (it died, or hasn't started). Start it, or
  unbind the port — `t` on the row, or `C` to clear all stale forwards
  permanently. The mapping outlives the app for a few seconds so you can restart
  it freely: after 5s of dangling the TUI pauses it, and resumes it when the
  same app returns (see [Pause, resume and `tailport clean`](#pause-resume-and-tailport-clean)).
- **The app can't start with "address already in use."** When you serve `:8025`,
  tailscaled binds your **tailnet IP** on `:8025`. If your app then tries to bind
  `0.0.0.0:8025` (all interfaces), that collides and the app fails to start — so
  the forward dangles. The mapping meant to serve the app is what's blocking it.

  The fix is to bind the app to **loopback**, which is what `serve` proxies to
  anyway:

  ```sh
  mailpit --listen 127.0.0.1:8025      # e.g. — bind 127.0.0.1, not 0.0.0.0
  ```

  This resolves the collision and keeps the app off your LAN — reachable only
  over the tailnet, through `serve`. If you genuinely need the app on
  `0.0.0.0:<port>`, unbind the port first (`t`, or `C`) — note that once
  it's on `0.0.0.0` it's already reachable on the tailnet on its own (state
  `on tailnet`), so there's nothing left to serve.

#### Pause, resume and `tailport clean`

A dangling forward is not just cosmetic. tailscaled keeps listening on your
node's tailnet IPs at that port, so any app that binds the **wildcard** address
(`0.0.0.0` / `::`, the default for Node, Go's `net.Listen(":P")` and Python's
`http.server`) fails with "address already in use". An app bound to `127.0.0.1`
is unaffected.

So the TUI **pauses** a dangling forward once it has been dangling for 5s
without a break: it removes the forward (freeing the port) and toasts `paused :P
(app stopped) — resumes when <program> in <directory> returns · t to forget`.
The row stays in the list with a paused tailnet sub-row (`◌` / `💤`). The timer
starts over if anything listens on the port again or the forward goes away.
Tune it with `serve.auto_pause`, or `ports.<n>.auto_pause` per port; `0` or
`off` disables it (see [Pausing dangling forwards](#pausing-dangling-forwards)).

**Resume.** tailport remembers *who* was behind the port: the executable path
and working directory of the listening process. When something listens on a
paused port again, the next refresh decides:

- **The same program, bound to loopback** → it is re-served automatically
  (tailnet only, as `t` does) and tailport toasts `resumed :P (same app is
  back)`.
- **The same program, bound wide (`0.0.0.0`)** → nothing is served, since a
  wide bind is already reachable on the tailnet and a forward would collide; the
  memory is dropped and a toast says so.
- **A different program, or one whose identity can't be read** → never shared
  automatically. The row reads `paused — a different program is listening (was
  <program> in <directory>)`; `t` on it serves the program that is listening and
  drops the paused memory.

The identity is read from the process that owns the socket accepting
`127.0.0.1` (the one `serve` would proxy to) — never from another listener on
the same port. If that cannot be pinned to exactly one process (two programs
both accepting `127.0.0.1`, one `ss` row listing several owning processes, or
one whose owner `ss`/`lsof` cannot attribute), nothing is paused or resumed. A
resume is checked again *immediately* before the serve is made, and again right
after; if the program behind the port is not provably the remembered one it is
rolled back and the paused memory kept. (If that rollback itself fails, tailport
never reports success: it toasts `:P may be shared with a different program —
rollback failed: <error>; press t to stop it`, and the port is then an ordinary
share: `t` stops it, and if it dangles it pauses under the original identity.) After a resume the share is an
ordinary share, exactly what pressing `t` would have left: it follows the port
like any manual serve, and if the port later goes dangling it pauses again,
remembering the identity it resumed with. A different program that takes the
port over *after* a resume is not withdrawn.

Both halves must match: interpreters such as `node`, `python3` and `java` share
one binary, so the working directory is part of the identity. An app run by
another user (identity unreadable) is never paused, so it can never be wrongly
resumed; neither is one tailport never saw listening. Known limitation: `go run`
builds to a fresh temporary executable on every run, so it never matches its
previous run. Pressing `t` on a paused row with nothing listening **forgets**
it (a toast says so). Paused serves are kept in tailport's state dir
(`$XDG_STATE_HOME/tailport/paused-serves.json`, mode 0600) so a relaunched
tailport still resumes; an entry expires 7 days after pausing, and a corrupt
file is reported once and ignored.

The paused file is only trusted if its directory and the file are yours: the
state directory must be a real directory (not a symlink) owned by you and not
group/other-writable, and the file a regular file you own, not group/other-writable;
otherwise it is ignored, with a warning, and nothing is resumed from it.
Program and directory names shown in toasts and rows are stripped of terminal
control and formatting characters.

Pause and resume only ever act on a plain 1:1 serve (`http://127.0.0.1:P` →
`P`); a remapped or hand-built serve is left alone. Neither touches `:22`, a
locked port, a port that also carries funnel, a Caddy publish or a Cloudflare
tunnel, or the case below where something *is* listening. Pausing waits until
the publish and tunnel state it depends on (only if `caddy.domain` is set or
`cloudflared` is installed) has been read successfully, and neither pausing nor
resuming happens while a dialog is open or a toggle is in flight. Resuming also
needs that public state known, and a port that carries funnel, a Caddy publish
or a Cloudflare tunnel (including one started after the pause) is never
resumed — its paused memory is kept for later. Resuming only
ever restores the *tailnet* serve you had before; it never turns on funnel,
publish or a tunnel.

For a permanent, one-shot sweep from a shell, run `tailport clean` (`--dry-run`
to preview); `C` in the TUI is the same permanent clear behind a y/n confirm.
See the [command-line reference](#command-line-reference).

### Served row shows stale, but something IS listening

`tailscale serve` always dials `http://127.0.0.1:PORT` — never anything else.
If your app is listening only on an address serve doesn't dial — `::1`
specifically (not `127.0.0.1`), a V6ONLY `[::]`, or a non-`.1` loopback
address like `127.0.0.2` — tailport's served route correctly shows stale even
though the port is genuinely listening (localhost still works from this
machine, since that's a looser check). A common cause is a dev server told
to listen on `localhost`, which can resolve to `::1` first. Bind the app to
`127.0.0.1` instead, e.g. `python3 -m http.server 8791 --bind 127.0.0.1` (not
`0.0.0.0` — on a served port that collides with serve's own tailnet listener,
see above).

## Development

Build and test locally with the standard Go toolchain:

```sh
go build ./...
go vet ./...
go test ./...
```

### CI and the macOS `lsof` path

Port discovery is OS-specific: Linux uses `ss`, macOS uses `lsof` (see
[How it works](#how-it-works)). The default CI runs on Linux, so the macOS
`lsof` code path in `internal/portscan` is compiled when cross-compiling but is
**not executed** there.

To keep pricey macOS runner minutes opt-in, the macOS-specific tests run on a
native Apple-Silicon runner only when you ask for them, via
[`darwin-tests.yml`](.github/workflows/darwin-tests.yml):

- **Include `[ci darwin]` in a commit message** and push — the macOS job runs
  `go build/vet/test` on `macos-14`, so the darwin-tagged tests in
  `internal/portscan` (the `parseLsof` fixtures and the real-`lsof` `List()`
  smoke test) actually execute.
- Or trigger it manually from the repository's **Actions** tab
  (`workflow_dispatch`).

A push **without** the `[ci darwin]` token does not start the macOS job. The
token is read from the pushed commit message, so use a branch push or manual
dispatch (it is not evaluated for pull-request events).

## License

[MIT](./LICENSE)
