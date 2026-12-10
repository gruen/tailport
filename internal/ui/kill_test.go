package ui

import (
	"strings"
	"syscall"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/gruen/tailport/internal/config"
	"github.com/gruen/tailport/internal/portscan"
)

// killRig installs fake signal/scan/own-pid seams and returns the signals
// "sent" so tests never touch a real process (kata q1cy).
type killRig struct {
	sent []syscall.Signal
	pids []int
	// scan is what the fresh re-scan at confirm time reports.
	scan []portscan.Port
}

func newKillRig(t *testing.T, scan []portscan.Port) *killRig {
	t.Helper()
	r := &killRig{scan: scan}
	oldSig, oldScan, oldOwn := killSignal, scanListeners, ownPid
	t.Cleanup(func() { killSignal, scanListeners, ownPid = oldSig, oldScan, oldOwn })
	killSignal = func(pid int, sig syscall.Signal) error {
		r.pids = append(r.pids, pid)
		r.sent = append(r.sent, sig)
		return nil
	}
	scanListeners = func() ([]portscan.Port, error) { return r.scan, nil }
	ownPid = func() int { return 999 }
	return r
}

func killModel(t *testing.T, enabled bool, port, pid int, locked bool) model {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg := config.Config{Ports: map[int]config.PortMeta{port: {Favorite: true, Locked: locked}}}
	cfg.Kill.Enabled = enabled
	m := New(cfg)
	m.allPorts = []portscan.Port{{Number: port, Process: "python3", Pid: pid, BindScope: portscan.ScopeLoopback}}
	m.active = map[int]bool{port: true}
	m.showAllPorts = true
	m.rebuildItems()
	return m
}

func ctrlK() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyCtrlK} }

func runeKey(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

// confirmKill presses key k at an open confirm and, if it returned a kill cmd,
// runs it and feeds the result back through Update.
func confirmKill(t *testing.T, m model, k tea.KeyMsg) model {
	t.Helper()
	res, cmd := m.Update(k)
	m = res.(model)
	if cmd != nil {
		if done, ok := cmd().(killDoneMsg); ok {
			res, _ = m.Update(done)
			m = res.(model)
		}
	}
	return m
}

func TestKillKeyIsCtrlK(t *testing.T) {
	if got := newKeyMap().Kill.Help().Key; got != "ctrl+k" {
		t.Errorf("Kill help key = %q, want ctrl+k", got)
	}
}

func TestKillGateDefaultOff(t *testing.T) {
	r := newKillRig(t, []portscan.Port{{Number: 8080, Process: "python3", Pid: 4242}})
	m := killModel(t, false, 8080, 4242, false)
	res, _ := m.Update(ctrlK())
	m = res.(model)
	if m.mode != entryNone {
		t.Fatalf("mode = %v with kill disabled, want entryNone (inert)", m.mode)
	}
	if !strings.Contains(m.flash, "kill.enabled") {
		t.Errorf("flash = %q, want a hint naming kill.enabled", m.flash)
	}
	if len(r.sent) != 0 {
		t.Errorf("signals sent = %v, want none", r.sent)
	}
	// Hidden from the bottom bar when off, shown when on; always in groups().
	for _, g := range m.barGroups(false) {
		for _, b := range g.bindings {
			if b.Help().Key == "ctrl+k" {
				t.Error("ctrl+k should be hidden from the bar when kill is disabled")
			}
		}
	}
	on := killModel(t, true, 8080, 4242, false)
	found := false
	for _, g := range on.barGroups(false) {
		for _, b := range g.bindings {
			found = found || b.Help().Key == "ctrl+k"
		}
	}
	if !found {
		t.Error("ctrl+k should appear on the bar when kill is enabled")
	}
}

func TestKillConfigDefaultOff(t *testing.T) {
	if config.Default().Kill.Enabled {
		t.Fatal("Default().Kill.Enabled = true, want false")
	}
}

func TestKillConfirmShowsTargetAndRequiresKey(t *testing.T) {
	r := newKillRig(t, []portscan.Port{{Number: 8080, Process: "python3", Pid: 4242}})
	m := killModel(t, true, 8080, 4242, false)
	res, cmd := m.Update(ctrlK())
	m = res.(model)
	if m.mode != entryConfirmKill || cmd != nil {
		t.Fatalf("mode = %v cmd=%v, want entryConfirmKill with no cmd", m.mode, cmd)
	}
	bottom := m.renderBottom()
	for _, want := range []string{"kill python3 (pid 4242) on :8080?", "y = SIGTERM", "! = SIGKILL", "n/esc = cancel"} {
		if !strings.Contains(bottom, want) {
			t.Errorf("confirm prompt %q missing %q", bottom, want)
		}
	}
	if len(r.sent) != 0 {
		t.Fatalf("signals before confirm = %v, want none", r.sent)
	}
	for _, k := range []tea.KeyMsg{runeKey('n'), {Type: tea.KeyEsc}, {Type: tea.KeyEnter}} {
		c := killModel(t, true, 8080, 4242, false)
		res, _ := c.Update(ctrlK())
		c = confirmKill(t, res.(model), k)
		if c.mode != entryNone {
			t.Errorf("key %v: mode = %v, want cancelled", k, c.mode)
		}
	}
	if len(r.sent) != 0 {
		t.Errorf("signals after cancels = %v, want none", r.sent)
	}
}

func TestKillSigtermAndSigkill(t *testing.T) {
	for _, tc := range []struct {
		key  rune
		want syscall.Signal
		name string
	}{{'y', syscall.SIGTERM, "SIGTERM"}, {'!', syscall.SIGKILL, "SIGKILL"}} {
		r := newKillRig(t, []portscan.Port{{Number: 8080, Process: "python3", Pid: 4242}})
		m := killModel(t, true, 8080, 4242, false)
		res, _ := m.Update(ctrlK())
		m = confirmKill(t, res.(model), runeKey(tc.key))
		if len(r.sent) != 1 || r.sent[0] != tc.want || r.pids[0] != 4242 {
			t.Fatalf("key %q: sent %v to %v, want %v to [4242]", tc.key, r.sent, r.pids, tc.want)
		}
		wantFlash := "sent " + tc.name + " to python3 (pid 4242) on :8080"
		if m.flash != wantFlash || m.flashLevel != flashInfo {
			t.Errorf("key %q: flash = %q, want %q", tc.key, m.flash, wantFlash)
		}
	}
}

func TestKillRefusals(t *testing.T) {
	t.Run("locked", func(t *testing.T) {
		r := newKillRig(t, nil)
		m := killModel(t, true, 8080, 4242, true)
		res, _ := m.Update(ctrlK())
		m = res.(model)
		if m.mode != entryNone || !strings.Contains(m.flash, "locked") || len(r.sent) != 0 {
			t.Errorf("mode=%v flash=%q sent=%v, want a locked refusal", m.mode, m.flash, r.sent)
		}
	})
	t.Run(":22 even when enabled and unlocked", func(t *testing.T) {
		r := newKillRig(t, nil)
		m := killModel(t, true, 22, 4242, false)
		res, _ := m.Update(ctrlK())
		m = res.(model)
		if m.mode != entryNone || !strings.Contains(m.flash, ":22") || len(r.sent) != 0 {
			t.Errorf("mode=%v flash=%q sent=%v, want a :22 refusal", m.mode, m.flash, r.sent)
		}
	})
	t.Run("own pid", func(t *testing.T) {
		r := newKillRig(t, nil)
		m := killModel(t, true, 8080, 999, false) // ownPid() == 999
		res, _ := m.Update(ctrlK())
		m = res.(model)
		if m.mode != entryNone || !strings.Contains(m.flash, "tailport itself") || len(r.sent) != 0 {
			t.Errorf("mode=%v flash=%q sent=%v, want an own-pid refusal", m.mode, m.flash, r.sent)
		}
	})
	t.Run("pid 1", func(t *testing.T) {
		r := newKillRig(t, nil)
		m := killModel(t, true, 8080, 1, false)
		res, _ := m.Update(ctrlK())
		m = res.(model)
		if m.mode != entryNone || !strings.Contains(m.flash, "pid 1") || len(r.sent) != 0 {
			t.Errorf("mode=%v flash=%q sent=%v, want a pid-1 refusal", m.mode, m.flash, r.sent)
		}
	})
	t.Run("no pid", func(t *testing.T) {
		r := newKillRig(t, nil)
		m := killModel(t, true, 8080, 0, false)
		res, _ := m.Update(ctrlK())
		m = res.(model)
		if m.mode != entryNone || !strings.Contains(m.flash, "no PID") || len(r.sent) != 0 {
			t.Errorf("mode=%v flash=%q sent=%v, want a no-PID refusal", m.mode, m.flash, r.sent)
		}
	})
}

func TestKillStalePidAborts(t *testing.T) {
	cases := map[string][]portscan.Port{
		"pid changed":   {{Number: 8080, Process: "python3", Pid: 5555}},
		"name changed":  {{Number: 8080, Process: "nginx", Pid: 4242}},
		"port vanished": {{Number: 9090, Process: "python3", Pid: 4242}},
	}
	for name, fresh := range cases {
		t.Run(name, func(t *testing.T) {
			r := newKillRig(t, []portscan.Port{{Number: 8080, Process: "python3", Pid: 4242}})
			m := killModel(t, true, 8080, 4242, false)
			res, _ := m.Update(ctrlK())
			m = res.(model)
			r.scan = fresh // the world changes between open-confirm and y
			m = confirmKill(t, m, runeKey('y'))
			if len(r.sent) != 0 {
				t.Fatalf("signalled %v on stale target, want nothing", r.sent)
			}
			if m.flashLevel != flashWarn || !strings.Contains(m.flash, "nothing killed") {
				t.Errorf("flash = %q, want a warn toast saying nothing killed", m.flash)
			}
		})
	}
}

func TestKillEPERMToast(t *testing.T) {
	r := newKillRig(t, []portscan.Port{{Number: 8080, Process: "python3", Pid: 4242}})
	killSignal = func(pid int, sig syscall.Signal) error { return syscall.EPERM }
	m := killModel(t, true, 8080, 4242, false)
	res, _ := m.Update(ctrlK())
	m = confirmKill(t, res.(model), runeKey('y'))
	if !strings.Contains(m.flash, "permission denied") || !strings.Contains(m.flash, "another user") {
		t.Errorf("flash = %q, want a permission-denied toast", m.flash)
	}
	_ = r
}

// TestKillCmdNeverSignalsPidAtOrBelowOne: even a target that slipped past
// requestKill and still "matches" the fresh scan is refused before kill(2),
// since -1 means every process the user owns and 0 the process group.
func TestKillCmdNeverSignalsPidAtOrBelowOne(t *testing.T) {
	for _, pid := range []int{-1, 0, 1} {
		r := newKillRig(t, []portscan.Port{{Number: 8080, Process: "python3", Pid: pid}})
		msg := killCmd(killTarget{port: 8080, pid: pid, proc: "python3"}, syscall.SIGKILL)()
		done, ok := msg.(killDoneMsg)
		if !ok || done.abort == "" || len(r.sent) != 0 {
			t.Errorf("pid %d: msg=%+v sent=%v, want an abort and no signal", pid, msg, r.sent)
		}
	}
}
