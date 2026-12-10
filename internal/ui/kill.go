package ui

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/gruen/tailport/internal/portscan"
)

// In-app kill (kata q1cy): ctrl+k opens an entryConfirmKill prompt naming the
// process, PID and port; y sends SIGTERM, ! sends SIGKILL. The whole feature is
// gated on config kill.enabled (default off). The PID shown in the prompt is
// NEVER signalled directly: killCmd re-scans listeners when the owner confirms
// and aborts unless the same PID (and process name) still owns the port, so a
// recycled PID can't make us signal an unrelated process.

// Seams so tests never signal a real process.
var (
	killSignal = func(pid int, sig syscall.Signal) error { return syscall.Kill(pid, sig) }
	ownPid     = os.Getpid
)

// killTarget is the process the entryConfirmKill prompt is asking about.
type killTarget struct {
	port int
	pid  int
	proc string
}

// killDoneMsg reports the outcome of a confirmed kill.
type killDoneMsg struct {
	target killTarget
	sig    syscall.Signal
	err    error  // signal delivery failed
	abort  string // non-empty: aborted before signalling, with this reason
}

func sigName(s syscall.Signal) string {
	if s == syscall.SIGKILL {
		return "SIGKILL"
	}
	return "SIGTERM"
}

// name is the display name for a target ("python3", or "process" when the
// scanner couldn't name it).
func (t killTarget) name() string {
	if t.proc == "" {
		return "process"
	}
	return t.proc
}

// requestKill handles ctrl+k: applies the gate and every guard, then opens the
// confirm. Guard order puts :22 and the lock before the PID check so the toast
// explains the real reason (:22 is locked and usually foreign-owned too).
func (m *model) requestKill() tea.Cmd {
	if !m.cfg.Kill.Enabled {
		return m.setFlash("kill is disabled — set kill.enabled: true in your tailport config to use ctrl+k", flashWarn)
	}
	sel, ok := m.list.SelectedItem().(portItem)
	if !ok {
		return nil
	}
	n := sel.port.Number
	switch {
	case n == 22:
		return m.setFlash(":22 (SSH) can't be killed from tailport", flashWarn)
	case m.cfg.Ports[n].Locked:
		return m.setFlash(fmt.Sprintf(":%d is locked — press x to unlock before killing its process", n), flashWarn)
	case sel.port.Pid <= 0:
		return m.setFlash(fmt.Sprintf("no PID for :%d — can't tell which process owns it (another user's?)", n), flashWarn)
	case sel.port.Pid == 1:
		// init/launchd (or a container's PID 1): never a sane target.
		return m.setFlash(fmt.Sprintf(":%d is owned by pid 1 (init) — refusing to kill it", n), flashWarn)
	case sel.port.Pid == ownPid():
		return m.setFlash(fmt.Sprintf(":%d is tailport itself — refusing to kill it", n), flashWarn)
	}
	m.kill = killTarget{port: n, pid: sel.port.Pid, proc: sel.port.Process}
	m.mode = entryConfirmKill
	return nil
}

// killCmd re-validates the target against a FRESH scan, then signals it. It
// runs off the UI goroutine because the scan shells out.
func killCmd(t killTarget, sig syscall.Signal) tea.Cmd {
	return func() tea.Msg {
		done := killDoneMsg{target: t, sig: sig}
		ports, err := scanListeners()
		if err != nil {
			done.abort = fmt.Sprintf("couldn't re-scan :%d (%v) — nothing killed", t.port, err)
			return done
		}
		var cur *portscan.Port
		for i := range ports {
			if ports[i].Number == t.port {
				cur = &ports[i]
				break
			}
		}
		switch {
		case cur == nil:
			done.abort = fmt.Sprintf(":%d is no longer listening — nothing killed", t.port)
		case cur.Pid != t.pid:
			done.abort = fmt.Sprintf(":%d changed owner (pid %d is no longer the listener) — nothing killed", t.port, t.pid)
		case t.proc != "" && cur.Process != t.proc:
			done.abort = fmt.Sprintf(":%d pid %d is now %q, not %q — nothing killed", t.port, t.pid, cur.Process, t.proc)
		// Re-checked here so no path reaches kill(2) with pid <= 1: -1
		// would signal every process this user owns, 0 the process group.
		case t.pid <= 1 || t.pid == ownPid() || t.port == 22:
			done.abort = fmt.Sprintf(":%d refused — nothing killed", t.port)
		default:
			done.err = killSignal(t.pid, sig)
		}
		return done
	}
}

// killResultFlash renders the toast for a killDoneMsg.
func killResultFlash(d killDoneMsg) (string, flashLevel) {
	t := d.target
	switch {
	case d.abort != "":
		return d.abort, flashWarn
	case errors.Is(d.err, syscall.EPERM):
		return fmt.Sprintf("can't kill %s (pid %d) on :%d — permission denied (process owned by another user)", t.name(), t.pid, t.port), flashWarn
	case errors.Is(d.err, syscall.ESRCH):
		return fmt.Sprintf("%s (pid %d) on :%d already exited", t.name(), t.pid, t.port), flashWarn
	case d.err != nil:
		return fmt.Sprintf("kill %s (pid %d) failed: %v", t.name(), t.pid, d.err), flashWarn
	}
	return fmt.Sprintf("sent %s to %s (pid %d) on :%d", sigName(d.sig), t.name(), t.pid, t.port), flashInfo
}
