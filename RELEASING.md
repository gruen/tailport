# Releasing tailport

Maintainer runbook for cutting a tailport release. Short and skimmable —
cross-reference the linked files for the authoritative behavior.

## 1. Prereqs

- `main` is green:
  ```sh
  go build ./... && go vet ./... && go test ./...
  ```
- All release-scoped kata issues are closed with verification evidence.

## 2. Pick the version (semver, pre-1.0 convention)

tailport is pre-1.0, so `install.sh` treats version bumps specially
(`is_breaking` in `install.sh`):

- **PATCH** (`0.1.x` → `0.1.y`) and **MINOR** (`0.x` → `0.y`): not breaking.
  `install.sh` upgrades existing installs automatically (mmgv — a `0.x` minor
  is a normal upgrade, not a wall).
- **MAJOR** (`X` → `Y`) only: treated as **BREAKING**. `install.sh` refuses the
  upgrade unless the user sets `TAILPORT_ALLOW_BREAKING=1`:
  ```
  tailport: refusing breaking upgrade v$installed_ver -> v$target_ver
  ...
  tailport: re-run with TAILPORT_ALLOW_BREAKING=1 to install anyway.
  ```

Pick the bump for what changed — only a major version gates the fleet behind a
manual opt-in; patch and minor both upgrade without intervention. See
README.md around lines 90-104 for the user-facing description of the same
behavior.

## 3. Tag and push

```sh
git tag -a vX.Y.Z -m "vX.Y.Z"
git push origin vX.Y.Z
```

Pushing a `v*` tag triggers `.github/workflows/build.yml`, which:

- Builds the four release matrix targets: **linux/amd64**, **linux/arm64**,
  **darwin/arm64**, **darwin/amd64**.
- Injects the version via ldflags (`-X main.version=${GITHUB_REF_NAME#v}`) —
  no source edit needed; `cmd/tailport/main.go` just declares
  `var version = "dev"` as the default.
- Emits a per-binary `.sha256` file (`sha256sum` next to each binary).
- Publishes a GitHub Release via `softprops/action-gh-release@v3` with all
  `dist/*` assets attached.

**This must land as a full release, not a draft or pre-release.**
`install.sh`'s default (unversioned) path downloads from
`.../releases/latest/download/<asset>` — that alias only follows the
latest *published* release, so a draft or pre-release is invisible to it.

## 4. Release notes

`generate_release_notes: true` (this repo, see `build.yml`'s `release` job)
is set, so GitHub auto-generates the body from commits/PRs since the previous
tag. **Expect that to give you nothing, and write the notes by hand.** It
summarizes *pull requests*, and work here lands straight on `main` — with no
PRs to draw on it emits a bare "Full Changelog" link and stops. Every release
so far has had hand-written notes attached after the fact:

```sh
gh release edit vX.Y.Z --notes-file <path> --draft=false --prerelease=false
```

The v0.1.4 and v0.1.5 release pages are the house style: a one-sentence
characterization, `## Highlights` with bold lead-ins and bare kata refs in
parens, then `## Install`. The `/release` skill
(`.claude/skills/release/SKILL.md`) drives the whole process and carries the
style guide. Lesson recorded in kata yqb0 and j68f.

## 5. Packaging

- **AUR: automated.** `build.yml`'s `aur` job, gated on `needs: release`,
  runs `scripts/aur-publish.sh` on a tag — it bumps `pkgver`, recomputes all
  six digests, regenerates both `.SRCINFO`, pushes both AUR repos, and
  bot-commits the same bump back to `main`. **So `main` gains a
  `chore(aur): bump PKGBUILDs …` commit after every release — fetch before
  you branch off it.** Dry-run it on any Arch box with
  `VERSION=X.Y.Z CHECK=1 scripts/aur-publish.sh`; the manual recipe in
  `packaging/aur/README.md` is now the fallback path. Setup and rationale:
  kata 18cr, jtpx for the package setup, hpx2 for the umbrella.
- **Homebrew: automated too.** `build.yml`'s `brew` job runs
  `scripts/brew-publish.sh`, which rewrites the formula's `url`/`sha256` and
  pushes it to the tap (`gruen/homebrew-tap`) with a deploy key — `GITHUB_TOKEN`
  is scoped to this repo and can't write there. It also bot-commits back to
  `main`, so that's a **second** post-release commit,
  `chore(brew): bump formula …`. Dry-run with
  `VERSION=X.Y.Z CHECK=1 scripts/brew-publish.sh`; `packaging/brew/README.md`
  holds the fallback. It `needs: [release, aur]` — not a real dependency, but
  both jobs push to `main` and in parallel they'd race. Setup: kata nqmn, s3wn.

Two things v0.1.6 (the first automated release) learned:

- **The AUR's web page and RPC both lie for minutes after a push.** The page
  served `0.1.5-1` while the git repo already held `0.1.6`. Verify with
  `git clone ssh://aur@aur.archlinux.org/<pkg>.git`, never the page — and
  don't report a publish failure off a stale one.
- **A packaging failure is not a release failure, and never needs a new tag.**
  The release has already published and `install.sh` users are already served.
  Both jobs are re-runnable (`gh run rerun <id> --failed`) and secrets are read
  at run time, so even a bad key is fixable in place. Fix forward against
  18cr/nqmn.

## 6. install.sh

No per-version edit required. It always resolves `latest` (or an explicit
`TAILPORT_VERSION` pin) and verifies the downloaded binary's sha256 against
the published `.sha256` before installing — see `install.sh` for the
detailed logic.

## 7. Platform coverage note

The build matrix in `build.yml` is the source of truth for what gets
published (currently linux/amd64, linux/arm64, darwin/arm64 and
darwin/amd64, pinned to the README's platform list by
`TestReadmePlatformsMatchBuildMatrix`). Combos it doesn't cover have no
release asset; those users fall back to `go install
github.com/gruen/tailport/cmd/tailport@latest` (README's Install section
already documents this).

## 8. Verify (post-publish)

- Run `install.sh` against the real release on a fleet target:
  ```sh
  curl -fsSL https://raw.githubusercontent.com/gruen/tailport/main/install.sh | sh
  ```
  Confirm it fetches the new version, the sha256 verifies, and
  `tailport --version` matches `vX.Y.Z`.
- Confirm the self-update path (`internal/selfupdate`) also sees the new
  release.
- **Prove the Homebrew formula installs from the published tarball.** The
  `brew` job in step 5 only *publishes* the formula to the tap; it never
  installs it. **First confirm `main` actually carries the new formula:** that
  job's sync-to-`main` is `continue-on-error`, and `brew-test` builds from
  `packaging/brew/tailport.rb` on `main` (it copies the repo file into a local
  tap — it does *not* pull the live `gruen/homebrew-tap`), so a
  published-but-unsynced formula would make this pass against the *previous*
  release. Check the `chore(brew): bump formula to X.Y.Z (nqmn)` commit landed
  and that formula's version reads `X.Y.Z` before dispatching. Then run the
  opt-in macOS smoke test:
  ```sh
  gh workflow run brew-test.yml --ref main
  ```
  Dispatch against `main` specifically — **not** a `[ci brew]` branch push: the
  workflow tests the *triggering ref's* checked-out formula, so a push from any
  branch not already carrying the `X.Y.Z` bump would defeat the precondition
  above and pass against the old release. `--ref main` is the only invocation
  that honors it. Confirm **all five steps** pass —
  tap-stage, `brew install --build-from-source`, `brew test` (proves the
  `-X main.version` stamp survives a tarball build), `brew audit --strict`, and
  the installed binary running from `PATH`. This is the only place
  `brew install gruen/tap/tailport` actually compiles the release tarball
  against its `go 1.26` go.mod, so it's the real proof the packaged path works;
  a failure is a formula bug to fix forward against `nqmn`/`s3wn`, never a
  release re-cut. Record the run URL + verdict on the release ticket.
- **Real-caddy edge path (opt-in `[ci caddy]`).** `caddy-integration.yml`
  exercises `internal/caddyedge`'s publish contract against a real `caddy` run
  (Host rewrite, basic auth, idempotent PATCH republish, DELETE, a real 412),
  and runs `caddy validate` on
  `packaging/caddy-edge/bootstrap-caddy.json.example` to prove it parses and
  provisions. It self-skips everywhere except when explicitly asked. Those
  assertions are already verified locally (kata `pxrx`, against caddy v2.11.4),
  so this is belt-and-suspenders for the runner-side apt-install path — dispatch
  it once around the release to confirm that too:
  ```sh
  gh workflow run caddy-integration.yml --ref main
  ```
  The job never binds `:80`/`:443` (it runs only the test's own ephemeral-port
  caddy). It does **not** cover the entrypoint's env-substitution or whether
  the derived `admin.origins` accepts tailport's Host header (`caddy validate`
  never parses `admin.origins`). The next job does.
- **Containerized edge end to end (opt-in `[ci edge]`).** `edge-e2e.yml` runs
  `scripts/e2e-edge-headscale.sh`: the real edge image and the real tailport
  binary on a throwaway headscale tailnet, publishing through the TUI with
  MagicDNS off and on (kata `4xca`/`e055`). Dispatch it once around a release
  that touches the edge, publish, or tailnet addressing:
  ```sh
  gh workflow run edge-e2e.yml --ref main
  ```
  ACME and Fly itself stay proven only by the operator deploy, kata `9kgt`.
- **LAN routes against real avahi (opt-in `[ci lan]`).** `lan-e2e.yml` runs
  `scripts/e2e-lan-mdns.sh`: a real avahi responder and the real tailport
  binary in one container, checking the `.local` name in status, the TUI and
  the QR overlay, and the IP fallback (kata `8tvd`). Dispatch it once around a
  release that touches LAN routes or `internal/lanaddr`:
  ```sh
  gh workflow run lan-e2e.yml --ref main
  ```
