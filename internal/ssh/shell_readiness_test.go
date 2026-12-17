package sshclient

import (
	"strings"
	"testing"
	"time"

	"github.com/hctty27/openshell/internal/domain"
	"golang.org/x/crypto/ssh"
)

func TestShellReadinessIntegrationEventsAreNotReplayed(t *testing.T) {
	var state terminalShellReadiness
	state.observe([]byte("\x1b]133;"))
	state.observe([]byte("B\x07"))
	if err := state.checkReady(); err != nil { t.Fatal(err) }

	state.userInput([]byte("pwd"))
	// Old marker is still in the lookbehind; it must not authorize input.
	state.observe([]byte("pwd\r\n"))
	if err := state.checkReady(); err == nil {
		t.Fatal("stale OSC 133 marker authorized typing into a busy shell")
	}
	state.observe([]byte("\x1b]133;C\x07"))
	if err := state.checkReady(); err == nil { t.Fatal("command started should be busy") }
	state.observe([]byte("\x1b]133;B\x07"))
	if err := state.checkReady(); err != nil { t.Fatal(err) }
}

func TestShellReadinessConservativePromptFallback(t *testing.T) {
	var state terminalShellReadiness
	state.observe([]byte("Last login: today\r\nroot@hk:~# "))
	state.mu.Lock()
	state.lastOutput = time.Now().Add(-time.Second)
	state.mu.Unlock()
	if err := state.checkReady(); err != nil { t.Fatal(err) }

	state.userInput([]byte("top\r"))
	if err := state.checkReady(); err == nil { t.Fatal("manual input did not invalidate prompt") }

	state.observe([]byte("top output\r\n"))
	if err := state.checkReady(); err == nil { t.Fatal("process output was mistaken for a prompt") }
	state.observe([]byte("\r\nroot@hk:~# "))
	state.mu.Lock()
	state.lastOutput = time.Now().Add(-time.Second)
	state.mu.Unlock()
	if err := state.checkReady(); err != nil { t.Fatal(err) }
}

func TestShellReadinessRejectsAmbiguousOutputAndAlternateBuffer(t *testing.T) {
	var state terminalShellReadiness
	state.observe([]byte("root@hk:~# output\r\n# "))
	state.mu.Lock()
	state.lastOutput = time.Now().Add(-time.Second)
	state.mu.Unlock()
	if err := state.checkReady(); err == nil { t.Fatal("bare # must not be considered reliable") }

	state.observe([]byte("\x1b]133;B\x07"))
	state.observe([]byte("\x1b[?1049h"))
	if err := state.checkReady(); err == nil || !strings.Contains(err.Error(), "aiTerminalFullscreen") {
		t.Fatalf("alternate buffer must block AI takeover, got %v", err)
	}
	state.observe([]byte("\x1b[?1049l\x1b]133;B\x07"))
	if err := state.checkReady(); err != nil { t.Fatal(err) }
}

func TestShellReadinessRecognizesSplitColoredPromptAndLaunchEcho(t *testing.T) {
	var state terminalShellReadiness
	state.observe([]byte("\x1b[32mroot@hk:~# \x1b["))
	state.observe([]byte("0m"))
	if _, ready := state.nativeZmodemInputState(); !ready {
		t.Fatal("split color sequence obscured the shell prompt")
	}

	state.observe([]byte("\r\n\x1b[32mroot@hk:~# \x1b[0mredis-"))
	state.observe([]byte("cli\r\n\x1b[36mredis> \x1b[0m"))
	if !state.programReady("redis") {
		t.Fatal("split launch echo or colored Redis prompt was missed")
	}
}

type aiReadyFilter struct{}

func (aiReadyFilter) Close() {}
func (aiReadyFilter) SetTerminalColumns(int32) {}
func (aiReadyFilter) IsTransferringFiles() bool { return false }
func (aiReadyFilter) StopTransferringFiles(bool) {}

func TestAcquireAITerminalRejectsUnknownStateWithoutWriting(t *testing.T) {
	m := NewManager(nil,nil)
	ref := domain.ConnectionRef{TabID:"test", SessionID:"session", Generation:1}
	input := &aiCaptureInput{}
	c := &connection{ref:ref,terminal:&ssh.Session{},stdin:input,inputGate:newTerminalInputGate(input,input)}
	m.connections[ref.TabID] = c

	if _,err:=m.AcquireAITerminal(ref);err==nil {
		t.Fatal("uncertain shell state must reject AI takeover")
	}
	if got:=input.String();got!="" {
		t.Fatalf("readiness check wrote to terminal: %q",got)
	}
	c.readiness.observe([]byte("\x1b]133;B\x07"))
	lease,err:=m.AcquireAITerminal(ref)
	if err!=nil { t.Fatal(err) }
	lease.Release()
}

func TestJumpServerMenuCannotBeUsedAsAIShell(t *testing.T) {
	var state terminalShellReadiness
	state.observe([]byte("欢迎使用JumpServer开源堡垒机系统\r\nOpt> "))
	if !state.isJumpServer() { t.Fatal("JumpServer welcome/menu not detected") }
	if err := state.checkReady(); err == nil || !strings.Contains(err.Error(), "aiTerminalJumpServerMenu") {
		t.Fatalf("expected asset menu rejection, got %v", err)
	}

	// A previous shell marker must never authorize the KoKo asset menu.
	state.observe([]byte("\x1b]133;B\x07"))
	state.observe([]byte("\r\nOpt> "))
	if err := state.checkReady(); err == nil || !strings.Contains(err.Error(), "aiTerminalJumpServerMenu") {
		t.Fatalf("stale shell marker allowed JumpServer menu: %v", err)
	}
	state.observe([]byte("\r\nroot@asset:~# "))
	state.mu.Lock()
	state.lastOutput = time.Now().Add(-time.Second)
	state.mu.Unlock()
	if err := state.checkReady(); err != nil { t.Fatalf("asset shell did not become ready: %v", err) }
	if !state.isJumpServer() { t.Fatal("bastion identity must survive asset changes") }
}


func TestShellReadinessNativeZmodemPromptState(t *testing.T) {
	var state terminalShellReadiness
	candidate, ready := state.nativeZmodemInputState()
	if !candidate || ready { t.Fatalf("unknown shell state candidate=%v ready=%v", candidate, ready) }
	state.observe([]byte("[root@localhost hc]# "))
	candidate, ready = state.nativeZmodemInputState()
	if !candidate || !ready { t.Fatalf("fresh prompt candidate=%v ready=%v", candidate, ready) }
	if err := state.checkReady(); err == nil {
		t.Fatal("AI shell readiness must still enforce the 250 ms settling delay")
	}
	state.userInput([]byte("r"))
	candidate, ready = state.nativeZmodemInputState()
	if !candidate || ready { t.Fatalf("input in progress candidate=%v ready=%v", candidate, ready) }
	state.observe([]byte("\x1b[?1049h"))
	candidate, ready = state.nativeZmodemInputState()
	if candidate || ready { t.Fatalf("alternate buffer candidate=%v ready=%v", candidate, ready) }
}

func BenchmarkShellReadinessObserve(b *testing.B) {
	const line = "2026-12-01T15:00:00Z INFO database request completed"
	for _, sample := range []struct {
		name   string
		output string
	}{
		{"plainLog", strings.Repeat(line+"\r\n", 600)},
		{"coloredLog", strings.Repeat("\x1b[32m"+line+"\x1b[0m\r\n", 500)},
		{"prompt", "\r\nroot@hk:~# "},
	} {
		b.Run(sample.name, func(b *testing.B) {
			var state terminalShellReadiness
			output := []byte(sample.output)
			state.observe(output)
			b.SetBytes(int64(len(output)))
			b.ReportAllocs()
			for b.Loop() {
				state.observe(output)
			}
		})
	}
}

func TestShellReadinessModernPromptsAndControlStripping(t *testing.T) {
	accepted := []struct {
		name  string
		bytes []byte
	}{
		{"zsh percent", []byte("alice@prod-1 ~ % ")},
		{"conda bash", []byte("(base) root@hk:~# ")},
		{"venv prompt", []byte("(.venv) ubuntu@web:/srv$ ")},
		{"alpine ash", []byte("alpine:/app# ")},
		{"fish shell", []byte("ubuntu@web ~/app> ")},
		{"oh-my-zsh", []byte("➜  ~ ")},
		{"starship 1-line", []byte("~/app on main ❯ ")},
		{"starship 2-line", []byte("~/app on main\r\n❯ ")},
		{"tput sgr0 and tmux DCS", []byte("\x1bPtmux;\x1b\x1b]0;title\x07\x1b\\root@hk:~# \x1b(B")},
	}
	for _, tc := range accepted {
		t.Run("accept/"+tc.name, func(t *testing.T) {
			var state terminalShellReadiness
			state.observe(tc.bytes)
			state.mu.Lock()
			state.lastOutput = time.Now().Add(-time.Second)
			state.mu.Unlock()
			if err := state.checkReady(); err != nil {
				t.Fatalf("%s unexpectedly rejected: %v", tc.name, err)
			}
		})
	}

	// MySQL observed must prevent Fish prompt collision and bare prompts stay rejected.
	for _, tc := range []struct {
		name  string
		setup func(*terminalShellReadiness)
		bytes []byte
	}{
		{"bare hash", nil, []byte("some log output\r\n# ")},
		{"bare dollar", nil, []byte("output\r\n$ ")},
		{"starship marker after log line", nil, []byte("INFO done processing\r\n❯ ")},
		{"jumpserver asset menu", nil, []byte("Opt> ")},
	} {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			var state terminalShellReadiness
			if tc.setup != nil { tc.setup(&state) }
			state.observe(tc.bytes)
			state.mu.Lock()
			state.lastOutput = time.Now().Add(-time.Second)
			state.mu.Unlock()
			if err := state.checkReady(); err == nil {
				t.Fatalf("%s unexpectedly accepted", tc.name)
			}
		})
	}

	// Verify modern prompts recognize echoed REPL launches too.
	for _, line := range []string{
		"alpine:~# redis-cli",
		"(base) root@hk:~# python3 -q",
		"~/app ❯ psql",
		"➜  ~ redis-cli -c",
	} {
		if got := replLaunchFromShellEcho(line); got == "" {
			t.Fatalf("failed to detect REPL launch in %q", line)
		}
	}
}
