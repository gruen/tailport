#!/bin/sh
# Verification harness for install.sh (kata 4nas): exercises the download ->
# checksum-verify -> install path against a local file:// mock, with no
# network and no touching the real $HOME. POSIX sh so it runs under dash too;
# on Debian/Ubuntu (and GitHub's ubuntu runners) /bin/sh IS dash, which is
# the real-dash coverage this box (bash-as-sh) can't provide.
#
#   sh scripts/test-install.sh                 # from the repo root
#   INSTALL_SH_PATH=/abs/install.sh sh scripts/test-install.sh
#   KEEP_TMP=1 sh scripts/test-install.sh      # leave the workdir for inspection
#
# SC2030/SC2031: env vars (HOME, TAILPORT_*) are deliberately scoped to each
# case's ( ... ) subshell so cases don't leak state into one another -- the
# "modification is local to the subshell" is the intent, not a bug.
# shellcheck disable=SC2030,SC2031
set -eu

INSTALL_SH="${INSTALL_SH_PATH:-$(pwd)/install.sh}"
KEEP_TMP="${KEEP_TMP:-0}"
FAILED=0

pass() { echo "[PASS] $1"; }
fail() {
	echo "[FAIL] $1" >&2
	FAILED=$((FAILED + 1))
}

[ -f "$INSTALL_SH" ] || {
	echo "cannot find install.sh at $INSTALL_SH" >&2
	exit 2
}

WORKDIR="$(mktemp -d)"
# shellcheck disable=SC2317,SC2329  # invoked indirectly via the EXIT/INT/TERM trap below (newer shellcheck reports this as SC2329)
cleanup() {
	if [ "$KEEP_TMP" = "1" ]; then
		echo "KEEP_TMP=1: leaving $WORKDIR in place" >&2
	else
		rm -rf "$WORKDIR"
	fi
}
trap cleanup EXIT INT TERM

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{ print $1 }'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{ print $1 }'
	elif command -v openssl >/dev/null 2>&1; then
		openssl dgst -sha256 "$1" | awk '{ print $NF }'
	else
		echo "no sha256 tool on the test runner" >&2
		exit 2
	fi
}

# This machine's real OS/arch, so install.sh's own uname detection runs for
# real -- only the network fetch is mocked.
uos="$(uname -s)"
case "$uos" in
Linux) mgoos="linux" ;;
Darwin) mgoos="darwin" ;;
*)
	echo "unsupported OS for this harness: $uos" >&2
	exit 2
	;;
esac
uarch="$(uname -m)"
case "$uarch" in
x86_64 | amd64) mgoarch="amd64" ;;
arm64 | aarch64) mgoarch="arm64" ;;
*)
	echo "unsupported arch for this harness: $uarch" >&2
	exit 2
	;;
esac
ASSET="tailport-${mgoos}-${mgoarch}"

# build_mock <root> <latest|pinned> <version-or-empty> <printed-text> [report-version]
# Lays out a release tree matching install.sh's URL scheme, where
# TAILPORT_BASE_URL stands in for ".../<repo>/releases". The mock binary
# always echoes <printed-text> for a no-arg run (what assert_installed
# checks). If report-version is given, it ALSO responds to `--version` with
# a parseable "tailport <report-version>" line, so install.sh's version-gate
# logic can read it; if omitted, the mock has no real --version support (an
# old-build stand-in -- `--version` just falls through to <printed-text>).
build_mock() {
	root="$1"
	mode="$2"
	ver="$3"
	text="$4"
	rver="${5:-}"
	if [ "$mode" = latest ]; then
		dir="$root/latest/download"
	else
		dir="$root/download/v${ver#v}"
	fi
	mkdir -p "$dir"
	if [ -n "$rver" ]; then
		# A heredoc (rather than a single-quoted printf format string
		# containing a literal "$1") sidesteps shellcheck SC2016: "\$1" here
		# is deliberately unexpanded in build_mock's own shell and becomes
		# literal "$1" in the generated mock script, evaluated later by that
		# script's own /bin/sh.
		cat >"$dir/$ASSET" <<-EOF
		#!/bin/sh
		case "\$1" in
		--version) echo "tailport $rver" ;;
		*) echo $text ;;
		esac
		EOF
	else
		printf '#!/bin/sh\necho %s\n' "$text" >"$dir/$ASSET"
	fi
	chmod +x "$dir/$ASSET"
	printf '%s  %s\n' "$(sha256_of "$dir/$ASSET")" "$ASSET" >"$dir/$ASSET.sha256"
}

# run_install <shell> <mock-root> [extra env assignments...] -- runs install.sh
# with TAILPORT_BASE_URL pointed at the mock; returns install.sh's exit code.
# Extra args are exported env assignments (e.g. TAILPORT_INSTALL_DIR=/x).
run_install() {
	rshell="$1"
	rroot="$2"
	shift 2
	(
		for kv in "$@"; do
			# shellcheck disable=SC2163  # intentional dynamic export of KEY=VALUE
			export "$kv"
		done
		export TAILPORT_BASE_URL="file://$rroot"
		"$rshell" "$INSTALL_SH"
	)
}

echo "== static checks =="
if grep -nE '^[^#]*set[^#]*pipefail' "$INSTALL_SH" >/dev/null 2>&1; then
	fail "install.sh still sets pipefail (breaks real dash)"
else
	pass "no 'set ... pipefail'"
fi
if sh -n "$INSTALL_SH"; then pass "sh -n"; else fail "sh -n"; fi
if command -v bash >/dev/null 2>&1; then
	if bash -n "$INSTALL_SH"; then pass "bash -n"; else fail "bash -n"; fi
fi
if command -v dash >/dev/null 2>&1; then
	if dash -n "$INSTALL_SH"; then pass "dash -n (real dash)"; else fail "dash -n"; fi
else
	echo "[SKIP] dash absent: this 'sh' is bash-as-sh, which accepts 'set -o pipefail'." >&2
	echo "       Real-dash coverage comes from CI (ubuntu /bin/sh is dash)." >&2
fi
if command -v shellcheck >/dev/null 2>&1; then
	if shellcheck "$INSTALL_SH"; then pass "shellcheck clean"; else fail "shellcheck"; fi
else
	echo "[SKIP] shellcheck absent here; runs in CI (preinstalled on ubuntu runners)." >&2
fi

echo "== mocks =="
GOOD="$WORKDIR/good"
BAD="$WORKDIR/bad"
build_mock "$GOOD" latest "" tailport-fake 0.1.0
build_mock "$GOOD" pinned 9.9.9 tailport-fake-pinned 9.9.9
build_mock "$BAD" latest "" tailport-fake 0.1.0
# Corrupt the bad binary but leave its now-stale .sha256, forcing a mismatch.
printf '#!/bin/sh\necho corrupted\n' >"$BAD/latest/download/$ASSET"
pass "built good + bad + pinned mocks for $ASSET"

echo "== version-gate mocks =="
REL010="$WORKDIR/rel-0.1.0"
REL011="$WORKDIR/rel-0.1.1"
REL020="$WORKDIR/rel-0.2.0"
REL110="$WORKDIR/rel-1.1.0"
REL120="$WORKDIR/rel-1.2.0"
REL200="$WORKDIR/rel-2.0.0"
RELNOV="$WORKDIR/rel-noversion"
build_mock "$REL010" latest "" tailport-v0.1.0 0.1.0
build_mock "$REL011" latest "" tailport-v0.1.1 0.1.1
build_mock "$REL020" latest "" tailport-v0.2.0 0.2.0
build_mock "$REL110" latest "" tailport-v1.1.0 1.1.0
build_mock "$REL120" latest "" tailport-v1.2.0 1.2.0
build_mock "$REL200" latest "" tailport-v2.0.0 2.0.0
build_mock "$RELNOV" latest "" tailport-noversion
pass "built version-gate mocks: 0.1.0, 0.1.1, 0.2.0, 1.1.0, 1.2.0, 2.0.0, no-version"

assert_installed() {
	dest="$1"
	want="$2"
	if [ -x "$dest" ]; then
		pass "installed + executable: $dest"
	else
		fail "missing/not executable: $dest"
		return
	fi
	got="$("$dest" 2>&1 || true)"
	if [ "$got" = "$want" ]; then
		pass "runs and prints '$want'"
	else
		fail "output mismatch: got '$got' want '$want'"
	fi
}

# capture_install <shell> <mock-root> [extra env assignments...] -- runs
# run_install, capturing its combined stdout+stderr into $OUT and its exit
# code into $RC (globals; there's no `local` in POSIX sh, and every caller
# uses OUT/RC immediately, so this mirrors the file's existing top-level `rc`
# pattern rather than inventing a new idiom).
capture_install() {
	set +e
	OUT="$(run_install "$@" 2>&1)"
	RC=$?
	set -e
}

assert_rc_zero() {
	if [ "$RC" -eq 0 ]; then pass "$1"; else fail "$1 (rc=$RC): $OUT"; fi
}

assert_rc_nonzero() {
	if [ "$RC" -ne 0 ]; then pass "$1"; else fail "$1 (rc=0): $OUT"; fi
}

# assert_out_contains <substring> <label> -- checks $OUT (set by capture_install).
assert_out_contains() {
	case "$OUT" in
	*"$1"*) pass "$2" ;;
	*) fail "$2 -- output was: $OUT" ;;
	esac
}

# assert_no_bak <dest> -- checks that <dest>.bak was NOT created.
assert_no_bak() {
	if [ ! -e "$1.bak" ]; then
		pass "no .bak at $1.bak"
	else
		fail ".bak unexpectedly present at $1.bak"
	fi
}

# assert_bak_matches <dest> <want-sha256> <label> -- checks that <dest>.bak
# exists and holds the binary with the given hash (i.e. the pre-upgrade one).
assert_bak_matches() {
	if [ -e "$1" ] && [ "$(sha256_of "$1")" = "$2" ]; then
		pass "$3"
	else
		fail "$3 (bak missing or hash mismatch)"
	fi
}

# assert_hash_unchanged <path> <want-sha256> <label>
assert_hash_unchanged() {
	if [ "$(sha256_of "$1")" = "$2" ]; then
		pass "$3"
	else
		fail "$3 (hash changed)"
	fi
}

echo "== happy path: sh, default \$HOME/.local/bin =="
H1="$WORKDIR/home1"
mkdir -p "$H1"
if run_install sh "$GOOD" "HOME=$H1"; then pass "sh install exit 0"; else fail "sh install nonzero"; fi
assert_installed "$H1/.local/bin/tailport" tailport-fake

echo "== pipe shape: cat install.sh | sh =="
H2="$WORKDIR/home2"
mkdir -p "$H2"
if (
	export HOME="$H2" TAILPORT_BASE_URL="file://$GOOD"
	# shellcheck disable=SC2002  # the cat|sh pipe is the point: it mirrors `curl ... | sh`
	cat "$INSTALL_SH" | sh
); then
	pass "piped-to-sh install exit 0"
else
	fail "piped-to-sh install nonzero (the exact bug 4nas fixes)"
fi
assert_installed "$H2/.local/bin/tailport" tailport-fake

echo "== idempotency: re-run over the same dest =="
before="$(sha256_of "$H1/.local/bin/tailport")"
run_install sh "$GOOD" "HOME=$H1" >/dev/null 2>&1 || fail "idempotent re-run nonzero"
after="$(sha256_of "$H1/.local/bin/tailport")"
if [ "$before" = "$after" ]; then pass "re-run byte-identical"; else fail "re-run changed dest"; fi

echo "== bash direct + TAILPORT_INSTALL_DIR override =="
if command -v bash >/dev/null 2>&1; then
	H3="$WORKDIR/home3"
	DIR3="$WORKDIR/custom-dir"
	mkdir -p "$H3"
	if run_install bash "$GOOD" "HOME=$H3" "TAILPORT_INSTALL_DIR=$DIR3"; then
		pass "bash install exit 0"
	else
		fail "bash install nonzero"
	fi
	assert_installed "$DIR3/tailport" tailport-fake
else
	echo "[SKIP] bash absent" >&2
fi

echo "== TAILPORT_VERSION pinning =="
H4="$WORKDIR/home4"
mkdir -p "$H4"
if run_install sh "$GOOD" "HOME=$H4" "TAILPORT_VERSION=v9.9.9"; then
	pass "pinned install exit 0"
else
	fail "pinned install nonzero"
fi
assert_installed "$H4/.local/bin/tailport" tailport-fake-pinned

echo "== checksum mismatch aborts, creates no dest =="
H5="$WORKDIR/home5"
mkdir -p "$H5"
set +e
run_install sh "$BAD" "HOME=$H5" >/dev/null 2>&1
rc=$?
set -e
if [ "$rc" -ne 0 ]; then pass "mismatch exit nonzero ($rc)"; else fail "mismatch exit 0"; fi
if [ ! -e "$H5/.local/bin/tailport" ]; then pass "no dest created on mismatch"; else fail "dest created on mismatch"; fi
assert_no_bak "$H5/.local/bin/tailport"

echo "== mismatch does not clobber an existing good install =="
H6="$WORKDIR/home6"
mkdir -p "$H6"
run_install sh "$GOOD" "HOME=$H6" >/dev/null 2>&1 || fail "seed good install failed"
good_hash="$(sha256_of "$H6/.local/bin/tailport")"
set +e
run_install sh "$BAD" "HOME=$H6" >/dev/null 2>&1
rc=$?
set -e
if [ "$rc" -ne 0 ]; then pass "corrupt re-run exit nonzero"; else fail "corrupt re-run exit 0"; fi
after_hash="$(sha256_of "$H6/.local/bin/tailport")"
if [ "$good_hash" = "$after_hash" ]; then pass "existing install left intact"; else fail "existing install clobbered"; fi
assert_no_bak "$H6/.local/bin/tailport"

echo "== (a) fresh install: no .bak =="
HA="$WORKDIR/homeA"
mkdir -p "$HA"
capture_install sh "$REL010" "HOME=$HA"
assert_rc_zero "fresh install exit 0"
assert_installed "$HA/.local/bin/tailport" tailport-v0.1.0
assert_no_bak "$HA/.local/bin/tailport"

echo "== (b) same-version re-run: byte-identical, exit 0, 'already up to date' =="
before_b="$(sha256_of "$HA/.local/bin/tailport")"
capture_install sh "$REL010" "HOME=$HA"
assert_rc_zero "same-version re-run exit 0"
after_b="$(sha256_of "$HA/.local/bin/tailport")"
if [ "$before_b" = "$after_b" ]; then pass "same-version re-run byte-identical"; else fail "same-version re-run changed dest"; fi
assert_out_contains "already up to date" "prints 'already up to date'"
assert_no_bak "$HA/.local/bin/tailport"

echo "== (c) non-breaking patch upgrade: 0.1.0 -> 0.1.1 =="
HC1="$WORKDIR/homeC1"
mkdir -p "$HC1"
run_install sh "$REL010" "HOME=$HC1" >/dev/null 2>&1 || fail "seed 0.1.0 failed (c1)"
old_c1="$(sha256_of "$HC1/.local/bin/tailport")"
capture_install sh "$REL011" "HOME=$HC1"
assert_rc_zero "patch upgrade exit 0"
assert_installed "$HC1/.local/bin/tailport" tailport-v0.1.1
assert_bak_matches "$HC1/.local/bin/tailport.bak" "$old_c1" ".bak holds old 0.1.0 binary"
assert_out_contains "v0.1.0 -> v0.1.1" "prints old -> new (0.1.0 -> 0.1.1)"

echo "== (c) non-breaking minor upgrade: 1.1.0 -> 1.2.0 =="
HC2="$WORKDIR/homeC2"
mkdir -p "$HC2"
run_install sh "$REL110" "HOME=$HC2" >/dev/null 2>&1 || fail "seed 1.1.0 failed (c2)"
old_c2="$(sha256_of "$HC2/.local/bin/tailport")"
capture_install sh "$REL120" "HOME=$HC2"
assert_rc_zero "minor upgrade exit 0"
assert_installed "$HC2/.local/bin/tailport" tailport-v1.2.0
assert_bak_matches "$HC2/.local/bin/tailport.bak" "$old_c2" ".bak holds old 1.1.0 binary"
assert_out_contains "v1.1.0 -> v1.2.0" "prints old -> new (1.1.0 -> 1.2.0)"

echo "== (d) 0.x-minor upgrade is NON-breaking now: 0.1.0 -> 0.2.0 (mmgv) =="
HD="$WORKDIR/homeD"
mkdir -p "$HD"
run_install sh "$REL010" "HOME=$HD" >/dev/null 2>&1 || fail "seed 0.1.0 failed (d)"
old_d="$(sha256_of "$HD/.local/bin/tailport")"
capture_install sh "$REL020" "HOME=$HD"
assert_rc_zero "0.x-minor upgrade exit 0 (non-breaking under mmgv)"
assert_installed "$HD/.local/bin/tailport" tailport-v0.2.0
assert_bak_matches "$HD/.local/bin/tailport.bak" "$old_d" ".bak holds old 0.1.0 binary"
assert_out_contains "v0.1.0 -> v0.2.0" "prints old -> new (0.1.0 -> 0.2.0), no opt-in needed"

echo "== (f) major breaking upgrade refused, then allowed: 1.2.0 -> 2.0.0 =="
HF="$WORKDIR/homeF"
mkdir -p "$HF"
run_install sh "$REL120" "HOME=$HF" >/dev/null 2>&1 || fail "seed 1.2.0 failed (f)"
old_f="$(sha256_of "$HF/.local/bin/tailport")"
capture_install sh "$REL200" "HOME=$HF"
assert_rc_nonzero "major breaking refused (exit nonzero)"
assert_hash_unchanged "$HF/.local/bin/tailport" "$old_f" "dest unchanged after major refusal"
assert_no_bak "$HF/.local/bin/tailport"
capture_install sh "$REL200" "HOME=$HF" "TAILPORT_ALLOW_BREAKING=1"
assert_rc_zero "major breaking allowed with opt-in"
assert_installed "$HF/.local/bin/tailport" tailport-v2.0.0
assert_bak_matches "$HF/.local/bin/tailport.bak" "$old_f" ".bak holds pre-breaking 1.2.0 binary"

echo "== (g) breaking downgrade across a MAJOR boundary is gated: 2.0.0 -> 1.2.0 (mmgv) =="
HG1="$WORKDIR/homeG1"
mkdir -p "$HG1"
run_install sh "$REL200" "HOME=$HG1" >/dev/null 2>&1 || fail "seed 2.0.0 failed (g1)"
old_g1="$(sha256_of "$HG1/.local/bin/tailport")"
capture_install sh "$REL120" "HOME=$HG1"
assert_rc_nonzero "major breaking downgrade refused (exit nonzero)"
assert_hash_unchanged "$HG1/.local/bin/tailport" "$old_g1" "dest unchanged after breaking-downgrade refusal"
assert_no_bak "$HG1/.local/bin/tailport"

echo "== (g) non-breaking downgrade is noted: 0.1.1 -> 0.1.0 =="
HG2="$WORKDIR/homeG2"
mkdir -p "$HG2"
run_install sh "$REL011" "HOME=$HG2" >/dev/null 2>&1 || fail "seed 0.1.1 failed (g2)"
old_g2="$(sha256_of "$HG2/.local/bin/tailport")"
capture_install sh "$REL010" "HOME=$HG2"
assert_rc_zero "non-breaking downgrade exit 0"
assert_installed "$HG2/.local/bin/tailport" tailport-v0.1.0
assert_bak_matches "$HG2/.local/bin/tailport.bak" "$old_g2" ".bak holds pre-downgrade 0.1.1 binary"
assert_out_contains "v0.1.1 -> v0.1.0 (downgrade)" "downgrade explicitly noted"

echo "== (h) existing binary with no --version: graceful proceed-with-note =="
HH="$WORKDIR/homeH"
mkdir -p "$HH"
run_install sh "$RELNOV" "HOME=$HH" >/dev/null 2>&1 || fail "seed no-version binary failed (h)"
old_h="$(sha256_of "$HH/.local/bin/tailport")"
capture_install sh "$REL010" "HOME=$HH"
assert_rc_zero "install over unknown-version binary exit 0"
assert_installed "$HH/.local/bin/tailport" tailport-v0.1.0
assert_bak_matches "$HH/.local/bin/tailport.bak" "$old_h" ".bak holds pre-upgrade no-version binary"
assert_out_contains "unknown" "notes that installed version is unknown"

echo "== platform detection: asset requested per uname/sysctl (srwm) =="
# uname and sysctl are stubbed on PATH so every OS/arch combination can be
# exercised from any host; curl is real, against a file:// tree holding one
# self-identifying binary per release target.
STUB="$WORKDIR/stubbin"
mkdir -p "$STUB"
cat >"$STUB/uname" <<'EOF'
#!/bin/sh
case "$1" in
-s) echo "$FAKE_OS" ;;
-m) echo "$FAKE_ARCH" ;;
*) echo "$FAKE_OS" ;;
esac
EOF
cat >"$STUB/sysctl" <<'EOF'
#!/bin/sh
# Only sysctl.proc_translated is asked for. FAKE_TRANSLATED unset == the sysctl
# does not exist (Intel Mac / older macOS), which fails like the real one.
if [ -n "${FAKE_TRANSLATED+x}" ]; then echo "$FAKE_TRANSLATED"; else exit 1; fi
EOF
chmod +x "$STUB/uname" "$STUB/sysctl"

ALLT="$WORKDIR/all-targets"
REAL_ASSET="$ASSET"
for t in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
	ASSET="tailport-$t"
	build_mock "$ALLT" latest "" "$ASSET" 0.3.8
done
ASSET="$REAL_ASSET"

# check_platform <os> <uname -m> <want-asset> <label> [translated-value]
check_platform() {
	cp_os="$1"
	cp_arch="$2"
	cp_want="$3"
	cp_label="$4"
	cp_home="$WORKDIR/home-plat-$cp_label"
	mkdir -p "$cp_home"
	if [ "$#" -ge 5 ]; then
		capture_install sh "$ALLT" "HOME=$cp_home" "PATH=$STUB:$PATH" "FAKE_OS=$cp_os" "FAKE_ARCH=$cp_arch" "FAKE_TRANSLATED=$5"
	else
		capture_install sh "$ALLT" "HOME=$cp_home" "PATH=$STUB:$PATH" "FAKE_OS=$cp_os" "FAKE_ARCH=$cp_arch"
	fi
	assert_rc_zero "$cp_label: install exit 0"
	assert_installed "$cp_home/.local/bin/tailport" "$cp_want"
}
check_platform Linux x86_64 tailport-linux-amd64 linux-x86_64
check_platform Linux aarch64 tailport-linux-arm64 linux-aarch64
check_platform Darwin arm64 tailport-darwin-arm64 darwin-arm64
check_platform Darwin x86_64 tailport-darwin-amd64 darwin-x86_64-intel
check_platform Darwin x86_64 tailport-darwin-amd64 darwin-x86_64-translated0 0
check_platform Darwin x86_64 tailport-darwin-arm64 darwin-x86_64-rosetta 1
# proc_translated must only matter on Darwin's x86_64 branch.
check_platform Linux x86_64 tailport-linux-amd64 linux-ignores-translated 1

echo "== download failures: 404 binary vs other failures (srwm) =="
# A curl stub standing in for the network: real file:// fetches cannot produce
# an HTTP status. It copies from the fixture tree on 200 and otherwise mimics
# `curl -sSL -o OUT -w '%{http_code}' URL` without -f: the status is printed,
# nothing is written, rc stays 0. FAKE_CURL_RC makes it fail like a transport
# error (diagnostic on stderr, nonzero rc).
CSTUB="$WORKDIR/curlstub"
mkdir -p "$CSTUB"
cp "$STUB/uname" "$STUB/sysctl" "$CSTUB/"
cat >"$CSTUB/curl" <<'EOF'
#!/bin/sh
out="" url="" wfmt=""
while [ "$#" -gt 0 ]; do
	case "$1" in
	-o) out="$2"; shift ;;
	-w) wfmt="$2"; shift ;;
	-*) ;;
	*) url="$1" ;;
	esac
	shift
done
[ -n "${FAKE_CURL_LOG:-}" ] && echo "$url" >>"$FAKE_CURL_LOG"
case "$url" in
*.sha256) code="${FAKE_SHA_CODE:-200}"; rc="${FAKE_SHA_RC:-0}" ;;
*) code="${FAKE_BIN_CODE:-200}"; rc="${FAKE_BIN_RC:-0}" ;;
esac
if [ "$rc" -ne 0 ]; then
	echo "curl: ($rc) Could not resolve host: fake" >&2
	exit "$rc"
fi
if [ "$code" = 200 ]; then
	# A 200 must be backed by a real fixture file; never fake success.
	cp "${url#file://}" "$out" || exit 1
fi
[ -n "$wfmt" ] && printf '%s' "$code"
# FAKE_CURL_FAIL=1 mimics --fail in ~/.curlrc: status still printed, exit 22.
if [ "$code" != 200 ] && [ -n "${FAKE_CURL_FAIL:-}" ]; then
	echo "curl: (22) The requested URL returned error: $code" >&2
	exit 22
fi
exit 0
EOF
chmod +x "$CSTUB/curl"

# A fixture that has NO darwin/amd64 asset whatever host this runs on; the 404
# comes from the stub, which is also what GitHub returns for a missing asset.
NOAMD="$WORKDIR/no-darwin-amd64"
for t in linux-amd64 linux-arm64 darwin-arm64; do
	ASSET="tailport-$t"
	build_mock "$NOAMD" latest "" "$ASSET" 0.3.8
done
ASSET="$REAL_ASSET"

# check_dlfail <fixture> <label> <want-substring> <must-not-contain> [extra env...]
# Every request the stub sees is logged, so a case can prove how far the
# installer got.
check_dlfail() {
	df_fix="$1"
	df_label="$2"
	df_want="$3"
	df_not="$4"
	shift 4
	df_home="$WORKDIR/home-dl-$df_label"
	DF_LOG="$WORKDIR/curl-$df_label.log"
	: >"$DF_LOG"
	mkdir -p "$df_home"
	capture_install sh "$df_fix" "HOME=$df_home" "PATH=$CSTUB:$PATH" "FAKE_OS=Darwin" "FAKE_ARCH=x86_64" "FAKE_CURL_LOG=$DF_LOG" "$@"
	assert_rc_nonzero "$df_label: exits nonzero"
	assert_out_contains "$df_want" "$df_label: message"
	case "$OUT" in
	*"$df_not"*) fail "$df_label: message must not contain '$df_not' -- output was: $OUT" ;;
	*) pass "$df_label: does not claim '$df_not'" ;;
	esac
	if [ ! -e "$df_home/.local/bin/tailport" ]; then pass "$df_label: nothing installed"; else fail "$df_label: dest created"; fi
}
check_dlfail "$NOAMD" 404-latest "no tailport build for darwin/amd64 in the latest release" "checksum" FAKE_BIN_CODE=404
check_dlfail "$NOAMD" 404-pinned "no tailport build for darwin/amd64 in v0.0.1" "checksum" FAKE_BIN_CODE=404 TAILPORT_VERSION=v0.0.1
# ~/.curlrc with --fail: 404 AND exit 22 must still be the missing-build message.
check_dlfail "$NOAMD" 404-curlrc-fail "no tailport build for darwin/amd64 in the latest release" "curl exit" FAKE_BIN_CODE=404 FAKE_CURL_FAIL=1
check_dlfail "$NOAMD" bin-500 "binary download for darwin/amd64 (the latest release) failed with HTTP 500" "no tailport build" FAKE_BIN_CODE=500
check_dlfail "$NOAMD" bin-500-curlrc-fail "binary download for darwin/amd64 (the latest release) failed with HTTP 500" "curl exit" FAKE_BIN_CODE=500 FAKE_CURL_FAIL=1
check_dlfail "$NOAMD" bin-transport "binary download for darwin/amd64 (the latest release) failed (curl exit 6)" "no tailport build" FAKE_BIN_RC=6
assert_out_contains "Could not resolve host: fake" "bin-transport: curl's own diagnostic preserved"
# Checksum failures: ALLT HAS the darwin/amd64 binary, so the binary download
# succeeds and the installer really reaches the checksum fetch. Assert both
# requests happened.
assert_dl_reached_checksum() {
	if grep -q 'darwin-amd64$' "$DF_LOG" && grep -q 'darwin-amd64.sha256$' "$DF_LOG"; then
		pass "$1: binary downloaded, then checksum requested"
	else
		fail "$1: did not reach the checksum step -- stub log: $(cat "$DF_LOG")"
	fi
}
check_dlfail "$ALLT" sha-404 "checksum download for darwin/amd64 (the latest release) failed with HTTP 404" "no tailport build" FAKE_SHA_CODE=404
assert_dl_reached_checksum sha-404
check_dlfail "$ALLT" sha-404-curlrc-fail "checksum download for darwin/amd64 (the latest release) failed with HTTP 404" "curl exit" FAKE_SHA_CODE=404 FAKE_CURL_FAIL=1
assert_dl_reached_checksum sha-404-curlrc-fail
# The pinned release URL needs its own copy of the binary.
ASSET="tailport-darwin-amd64"
build_mock "$ALLT" pinned 0.0.1 "$ASSET" 0.0.1
ASSET="$REAL_ASSET"
check_dlfail "$ALLT" sha-transport "checksum download for darwin/amd64 (v0.0.1) failed (curl exit 6)" "no tailport build" FAKE_SHA_RC=6 TAILPORT_VERSION=v0.0.1
assert_dl_reached_checksum sha-transport
# And the same stub with everything 200 still installs (stub fidelity check).
HS="$WORKDIR/home-dl-ok"
mkdir -p "$HS"
capture_install sh "$ALLT" "HOME=$HS" "PATH=$CSTUB:$PATH" "FAKE_OS=Darwin" "FAKE_ARCH=x86_64"
assert_rc_zero "stub curl 200 path installs"
assert_installed "$HS/.local/bin/tailport" tailport-darwin-amd64

echo
echo "================ SUMMARY ================"
if [ "$FAILED" -eq 0 ]; then
	echo "ALL CHECKS PASSED"
	exit 0
else
	echo "$FAILED CHECK(S) FAILED"
	exit 1
fi
