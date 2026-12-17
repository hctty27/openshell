package sshclient

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hctty27/openshell/internal/domain"
	"golang.org/x/crypto/ssh"
)

func TestNativeAutoCommandTrackerPreservesUnrecognizedTerminalInput(t *testing.T) {
	cases := []struct {
		name string
		chunks []string
		ready bool
		wire string
		direction string
		remote string
	}{
		{"upload", []string{"r", "z", "\r"}, true, "rz\x15", "upload", ""},
		{"leading space upload", []string{" rz\r"}, true, " rz\x15", "upload", ""},
		{"leading space download", []string{"  sz log.bin\r"}, true, "  sz log.bin\x15", "download", "log.bin"},
		{"empty-line Ctrl-U then upload", []string{"\x15", "rz\r"}, true, "\x15rz\x15", "upload", ""},
		{"download", []string{"sz /tmp/report.bin\r"}, true, "sz /tmp/report.bin\x15", "download", "/tmp/report.bin"},
		{"missing prompt fails closed", []string{"rz\r"}, false, "rz\x15", "reject-unavailable", ""},
		{"unknown prompt ordinary command unchanged", []string{"redis-cli\r"}, false, "redis-cli\r", "", ""},
		{"overwrite short option", []string{"rz -y\r"}, true, "rz -y\x15", "upload-overwrite", ""},
		{"overwrite long option", []string{"rz --overwrite\r"}, true, "rz --overwrite\x15", "upload-overwrite", ""},
		{"overwrite quiet first", []string{"rz -q -y\r"}, true, "rz -q -y\x15", "upload-overwrite", ""},
		{"overwrite quiet last", []string{"rz -y -q\r"}, true, "rz -y -q\x15", "upload-overwrite", ""},
		{"overwrite with long option and quiet", []string{"rz --overwrite -q\r"}, true, "rz --overwrite -q\x15", "upload-overwrite", ""},
		{"duplicate overwrite rejected", []string{"rz -y --overwrite\r"}, true, "rz -y --overwrite\x15", "reject-unsupported", ""},
		{"unsupported upload option", []string{"rz -a\r"}, true, "rz -a\x15", "reject-unsupported", ""},
		{"overwrite after option terminator rejected", []string{"rz -- -y\r"}, true, "rz -- -y\x15", "reject-unsupported", ""},
		{"relative path", []string{"sz report.bin\r"}, true, "sz report.bin\x15", "download", "report.bin"},
		{"unsupported shell chain blocked", []string{"sz /tmp/a;rm -rf /\r"}, true, "sz /tmp/a;rm -rf /\x15", "reject-unsupported", ""},
		{"quoted spaces", []string{"sz '/tmp/a b'\r"}, true, "sz '/tmp/a b'\x15", "download", "/tmp/a b"},
		{"empty line", []string{"\r"}, true, "\r", "", ""},
		{"unsupported sz switch is not a second file", []string{"sz -y x\r"}, true, "sz -y x\x15", "reject-unsupported", ""},
		{"multi download rejected before remote command", []string{"sz -q -- one.bin 'two files.bin'\r"}, true, "sz -q -- one.bin 'two files.bin'\x15", "reject-multi", ""},
		{"unicode download", []string{"sz '中文 文件.bin'\r"}, true, "sz '中文 文件.bin'\x15", "download", "中文 文件.bin"},
		{"escaped space", []string{"sz name\\ with\\ spaces.bin\r"}, true, "sz name\\ with\\ spaces.bin\x15", "download", "name with spaces.bin"},
		{"upload quiet", []string{"rz -q\r"}, true, "rz -q\x15", "upload", ""},
		{"overwrite split input", []string{"r", "z", " ", "-", "y", "\r"}, true, "rz -y\x15", "upload-overwrite", ""},
		{"shell expansion blocked", []string{"sz \"$HOME/a.bin\"\r"}, true, "sz \"$HOME/a.bin\"\x15", "reject-unsupported", ""},
		{"glob blocked", []string{"sz *.bin\r"}, true, "sz *.bin\x15", "reject-unsupported", ""},
		{"home expansion blocked", []string{"sz ~/file.bin\r"}, true, "sz ~/file.bin\x15", "reject-unsupported", ""},
		{"history editing", []string{"r", "\x1b[A", "z\r"}, true, "r\x1b[Az\r", "", ""},
		{"backspace editing not a transfer", []string{"r", "\x7f", "z\r"}, true, "r\x7fz\r", "", ""},
		{"fix typo with delete", []string{"rzz", "\x7f", "\r"}, true, "rzz\x7f\x15", "upload", ""},
		{"fix typo with backspace", []string{"rzz", "\b", "\r"}, true, "rzz\b\x15", "upload", ""},
		{"edit overwrite flag", []string{"rz -yx", "\x7f", "\r"}, true, "rz -yx\x7f\x15", "upload-overwrite", ""},
		{"edit UTF-8 path", []string{"sz '中文错", "\x7f", "文.bin'\r"}, true, "sz '中文错\x7f文.bin'\x15", "download", "中文文.bin"},
		{"Ctrl-U clears the typed line", []string{"rz -y", "\x15", "sz one.bin\r"}, true, "rz -y\x15sz one.bin\x15", "download", "one.bin"},
		{"CRLF is one entered command", []string{"rz\r\n"}, true, "rz\x15", "upload", ""},
		{"multiline with later ZMODEM", []string{"echo hello\rsz a.bin\r"}, true, "\x15", "reject-multiline", ""},
		{"multiline with prior partial ZMODEM", []string{"rz", "\rwhoami\r"}, true, "rz\x15", "reject-multiline", ""},
		{"multiline paste rejected", []string{"rz\rwhoami\r"}, true, "\x15", "reject-multiline", ""},
		{"newline", []string{"rz\n"}, true, "rz\x15", "upload", ""},
		{"compound and-list", []string{"true && rz\r"}, true, "true && rz\x15", "reject-compound", ""},
		{"compound cd then upload", []string{"cd /tmp && rz -y\r"}, true, "cd /tmp && rz -y\x15", "reject-compound", ""},
		{"compound sequence", []string{"ls; sz a.bin\r"}, true, "ls; sz a.bin\x15", "reject-compound", ""},
		{"compound or-list", []string{"false || sz a\r"}, true, "false || sz a\x15", "reject-compound", ""},
		{"subshell", []string{"(cd /tmp; rz)\r"}, true, "(cd /tmp; rz)\x15", "reject-compound", ""},
		{"pipeline", []string{"cat x | sz -\r"}, true, "cat x | sz -\x15", "reject-compound", ""},
		{"sudo wrapper", []string{"sudo rz\r"}, true, "sudo rz\x15", "reject-compound", ""},
		{"env assignment and wrapper", []string{"LANG=C exec sz f\r"}, true, "LANG=C exec sz f\x15", "reject-compound", ""},
		{"full path", []string{"/usr/bin/rz\r"}, true, "/usr/bin/rz\x15", "reject-compound", ""},
		{"compound without transfer unchanged", []string{"cd /tmp && ls\r"}, true, "cd /tmp && ls\r", "", ""},
		{"rz as an argument unchanged", []string{"grep rz notes.txt\r"}, true, "grep rz notes.txt\r", "", ""},
		{"ordinary command unchanged", []string{"echo hello\r"}, true, "echo hello\r", "", ""},
		{"long input", []string{strings.Repeat("r", nativeAutoCommandMaxLength+10)+"\r"}, true, strings.Repeat("r", nativeAutoCommandMaxLength+10)+"\r", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var tracker nativeAutoInputTracker
			var actual bytes.Buffer
			var direction, remote string
			for _, part := range tc.chunks {
				wire, d, p := tracker.prepare([]byte(part), tc.ready, true)
				actual.Write(wire)
				if d != "" { direction, remote = d, p }
			}
			if actual.String() != tc.wire || direction != tc.direction || remote != tc.remote {
				t.Fatalf("got %q, %q, %q; expected %q, %q, %q", actual.String(), direction, remote, tc.wire, tc.direction, tc.remote)
			}
		})
	}
}

func nativeAutoTestManager(t *testing.T, ready bool, enabled bool) (*Manager, domain.ConnectionRef, *bytes.Buffer, chan map[string]any) {
	t.Helper()
	events := make(chan map[string]any, 4)
	m := NewManager(nil, func(name string, payload any) {
		if name == "ssh:native-zmodem-auto-intent" { events <- payload.(map[string]any) }
	})
	ref := domain.ConnectionRef{TabID: "auto", SessionID: "ssh", Generation: 1}
	input := &bytes.Buffer{}
	c := &connection{
		ref: ref, session: domain.Session{ID: ref.SessionID, Name: "Linux"},
		client: &ssh.Client{}, terminal: &ssh.Session{}, stdin: input,
		inputGate: newTerminalInputGate(input, input), outputGate: newTerminalOutputGate(input),
		history: NewHistory(1024),
	}
	if ready {
		c.readiness.observe([]byte("root@host:~# "))
		c.readiness.mu.Lock()
		c.readiness.lastOutput = time.Now().Add(-time.Second)
		c.readiness.mu.Unlock()
	}
	m.connections[ref.TabID] = c
	if enabled {
		executable, err := filepath.Abs(os.Args[0])
		if err != nil { t.Fatal(err) }
		m.ConfigureNativeZmodemAuto(executable)
	}
	return m, ref, input, events
}

func nativeAutoType(t *testing.T, m *Manager, ref domain.ConnectionRef, data string) {
	t.Helper()
	if err := m.Write(ref, base64.StdEncoding.EncodeToString([]byte(data))); err != nil {
		t.Fatalf("Write %q: %v", data, err)
	}
}

func TestNativeAutoCommandPassesTypedCommandsStraightToPty(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ready   bool
		enabled bool
		cmd     string
	}{
		{"ready upload", true, true, "rz\r"},
		{"unknown shell upload", false, true, "rz\r"},
		{"disabled upload", true, false, "rz\r"},
		{"overwrite flag", true, true, "rz -y\r"},
		{"download with args", true, true, "sz -q report.bin\r"},
		{"multiline", true, true, "rz\rwhoami\r"},
		{"compound", true, true, "cd /tmp && rz -y\r"},
		{"tmux alternate screen", false, true, "rz\r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, ref, input, events := nativeAutoTestManager(t, tc.ready, tc.enabled)
			nativeAutoType(t, m, ref, tc.cmd)
			if got := input.String(); got != tc.cmd {
				t.Fatalf("terminal input was modified: got %q, want %q", got, tc.cmd)
			}
			if len(events) != 0 {
				t.Fatalf("typing alone triggered an intent before remote ZMODEM header: %d", len(events))
			}
		})
	}
}

func TestNativeAutoCommandRejectsStaleGeneration(t *testing.T) {
	m, ref, input, events := nativeAutoTestManager(t, true, true)
	stale := ref
	stale.Generation++
	if err := m.Write(stale, base64.StdEncoding.EncodeToString([]byte("rz\r"))); err == nil {
		t.Fatal("stale terminal command was accepted")
	}
	if input.Len() != 0 || len(events) != 0 {
		t.Fatal("stale intent reached an active terminal")
	}
}

func TestNativeAutoCommandPickerBlocksTypingUntilReleased(t *testing.T) {
	m, ref, input, events := nativeAutoTestManager(t, true, true)
	c := m.connections[ref.TabID]
	guard := newNativeOnlyOutputGuardPassive(&bytes.Buffer{}, func() {},
		c.inputGate.blockPassiveInput, func(frame byte) { go m.handleNativePassiveFrame(ref, c, frame) })
	c.outputGuard = guard
	c.outputGate = newTerminalOutputGate(guard)

	if _, err := c.outputGate.Write(nativeZmodemHeaderFixture(1)); err != nil {
		t.Fatal(err)
	}
	var id uint64
	select {
	case intent := <-events:
		if intent["direction"] != "upload" {
			t.Fatalf("unexpected intent: %v", intent)
		}
		id = intent["selectionId"].(uint64)
	case <-time.After(2 * time.Second):
		t.Fatal("native picker did not open")
	}

	key := base64.StdEncoding.EncodeToString([]byte("pwd\r"))
	if err := m.Write(ref, key); !errors.Is(err, errNativeTerminalInputBusy) {
		t.Fatalf("picker did not reserve user input: %v", err)
	}
	if _, err := m.AcquireAITerminal(ref); err == nil {
		t.Fatal("terminal AI acquired the SSH session during file selection")
	}
	stale := ref
	stale.Generation++
	if m.ReleaseNativeZmodemSelection(stale, id) {
		t.Fatal("stale generation released a picker")
	}
	if m.ReleaseNativeZmodemSelection(ref, id+1) {
		t.Fatal("stale selection ID released a live picker")
	}
	if err := m.Write(ref, key); !errors.Is(err, errNativeTerminalInputBusy) {
		t.Fatalf("stale picker cancellation released live SSH input: %v", err)
	}
	if !m.ReleaseNativeZmodemSelection(ref, id) {
		t.Fatal("current picker could not be released")
	}
	if err := m.Write(ref, key); err != nil {
		t.Fatalf("selection cancellation did not restore typing: %v", err)
	}
	if !strings.HasSuffix(input.String(), "pwd\r") {
		t.Fatalf("unexpected output after picker cancellation: %q", input.String())
	}
}

func TestNativeZmodemPickerCancellationAllowsImmediateSecondTransfer(t *testing.T) {
	for _, frame := range []byte{1, 0} {
		t.Run(string('0'+rune(frame)), func(t *testing.T) {
			m, ref, _, events := nativeAutoTestManager(t, true, true)
			c := m.connections[ref.TabID]
			guard := newNativeOnlyOutputGuardPassive(&bytes.Buffer{}, func() {},
				c.inputGate.blockPassiveInput, func(f byte) { go m.handleNativePassiveFrame(ref, c, f) })
			c.outputGuard = guard
			c.outputGate = newTerminalOutputGate(guard)

			if _, err := c.outputGate.Write(nativeZmodemHeaderFixture(frame)); err != nil {
				t.Fatal(err)
			}
			var first map[string]any
			select {
			case first = <-events:
			case <-time.After(2 * time.Second):
				t.Fatal("first picker missing")
			}
			firstID, ok := first["selectionId"].(uint64)
			if !ok || firstID == 0 {
				t.Fatalf("missing first picker generation: %v", first)
			}
			if m.ReleaseNativeZmodemSelection(ref, firstID+1) {
				t.Fatal("stale picker release unexpectedly succeeded")
			}
			if !m.ReleaseNativeZmodemSelection(ref, firstID) {
				t.Fatal("first picker cancellation was rejected")
			}

			if _, err := c.outputGate.Write(nativeZmodemHeaderFixture(frame)); err != nil {
				t.Fatal(err)
			}
			select {
			case second := <-events:
				secondID, ok := second["selectionId"].(uint64)
				if !ok || secondID <= firstID {
					t.Fatalf("second picker used stale selection generation: first=%v second=%v", first, second)
				}
				if second["direction"] != first["direction"] {
					t.Fatalf("second transfer changed direction: %v -> %v", first, second)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("second ZMODEM frame did not open a picker after cancellation")
			}
		})
	}
}

func TestNativeAutoCommandDoesNotInterceptMySQLPrompt(t *testing.T) {
	m, ref, input, events := nativeAutoTestManager(t, false, true)
	c := m.connections[ref.TabID]
	c.readiness.observe([]byte("Welcome to the MySQL monitor\r\nmysql> "))
	c.readiness.mu.Lock()
	c.readiness.lastOutput = time.Now().Add(-time.Second)
	c.readiness.mu.Unlock()
	if c.readiness.readyProgram() != "mysql" {
		t.Fatal("fixture was not recognized as MySQL")
	}
	nativeAutoType(t, m, ref, "rz\r")
	if input.String() != "rz\r" || len(events) != 0 {
		t.Fatalf("MySQL command was incorrectly treated as shell ZMODEM: %q", input.String())
	}
}

func TestNativeAutoCommandManualNewlineClearsQueuedUploadPaths(t *testing.T) {
	m, ref, input, _ := nativeAutoTestManager(t, true, true)
	c := m.connections[ref.TabID]
	c.outputGuard = newNativeOnlyOutputGuardPassive(&bytes.Buffer{}, func() {}, c.inputGate.blockPassiveInput, func(byte) {})
	localFile := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(localFile, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	id, err := m.QueueZmodemUpload(ref, []string{localFile})
	if err != nil || id != 0 {
		t.Fatalf("QueueZmodemUpload: id=%d err=%v", id, err)
	}
	if got := input.String(); got != "rz\r" {
		t.Fatalf("QueueZmodemUpload wrote %q; want rz\\r", got)
	}
	nativeAutoType(t, m, ref, "ls\r")
	m.mu.Lock()
	remaining := len(c.pendingUploadPaths)
	m.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("pendingUploadPaths not cleared on manual command enter: %d", remaining)
	}
}
