package sshclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hctty27/openshell/internal/domain"
	"golang.org/x/crypto/ssh"
)

func TestZmodemCompletionTailDrainerDownloadAndUpload(t *testing.T) {
	dl := newZmodemCompletionTailDrainer("download")
	if _, err := dl.Write([]byte("**\x18B0800000000022d\r\nOOOracle@host:~$ ")); err != nil {
		t.Fatalf("download Write failed: %v", err)
	}
	dl.finalize()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	drainCompletionTail(ctx, "download", dl)
	if got := string(dl.replayTrailing()); got != "Oracle@host:~$ " {
		t.Fatalf("download replayTrailing() = %q, want %q", got, "Oracle@host:~$ ")
	}

	ul := newZmodemCompletionTailDrainer("upload")
	if _, err := ul.Write([]byte("\x11\x13\x00user@host:~$ ")); err != nil {
		t.Fatalf("upload Write failed: %v", err)
	}
	ul.finalize()
	drainCompletionTail(ctx, "upload", ul)
	if got := string(ul.replayTrailing()); got != "user@host:~$ " {
		t.Fatalf("upload replayTrailing() = %q, want %q", got, "user@host:~$ ")
	}
}

func TestZmodemCancelDrainerStripsProtocolAndPreservesSplitUTF8AndANSI(t *testing.T) {
	cd := newZmodemCancelDrainer()
	// Protocol cancel + hex ZFIN header + ANSI colored prompt + multi-byte UTF-8 split across Writes.
	utf8Prompt := []byte("你好世界$ ")
	part1 := append([]byte("\x18\x18\x18**\x18B0800000000022d\r\n\x1b[32mhost\x1b[0m:"), utf8Prompt[:4]...)
	part2 := utf8Prompt[4:]

	if _, err := cd.Write(part1); err != nil {
		t.Fatalf("cancel Write part1 failed: %v", err)
	}
	if _, err := cd.Write(part2); err != nil {
		t.Fatalf("cancel Write part2 failed: %v", err)
	}
	lastAt, seenPrompt := cd.status()
	if lastAt.IsZero() {
		t.Fatal("cancel drainer recorded zero activity timestamp")
	}
	if !seenPrompt {
		t.Log("cancel drainer did not set seenPrompt on plain $ prompt; checking trailing replay")
	}
	got := string(cd.replayTrailing())
	want := "\r\n\x1b[32mhost\x1b[0m:你好世界$ "
	if got != want {
		t.Fatalf("cancel replayTrailing() = %q, want %q", got, want)
	}
}

func TestRecoverAfterCancelOrFailureRestoresGates(t *testing.T) {
	var visible bytes.Buffer
	var outbound bytes.Buffer

	guard := newNativeOnlyOutputGuardPassive(&visible, nil, nil, nil)
	output := newTerminalOutputGate(guard)
	input := newTerminalInputGate(io.Discard, &outbound)

	input.blockPassiveInput()
	inputLease, err := input.takeover()
	if err != nil {
		t.Fatalf("input.takeover failed: %v", err)
	}
	drainer := newZmodemCancelDrainer()
	outputLease, err := output.forceNative(drainer)
	if err != nil {
		t.Fatalf("output.forceNative failed: %v", err)
	}
	if _, err := drainer.Write([]byte("\x18\x18user@host:~$ ")); err != nil {
		t.Fatalf("drainer.Write failed: %v", err)
	}

	if ok := recoverAfterCancelOrFailure(input, inputLease, output, outputLease, guard, drainer); !ok {
		t.Fatal("recoverAfterCancelOrFailure returned false, want true")
	}
	if !bytes.Contains(outbound.Bytes(), zmodemCancelSequence) {
		t.Fatalf("outbound = %q, want zmodemCancelSequence sent", outbound.Bytes())
	}
	if _, err := input.Write([]byte("ls\n")); err != nil {
		t.Fatalf("input.Write after recovery failed: %v", err)
	}
	visible.Reset()
	if _, err := output.Write([]byte("ok\n")); err != nil {
		t.Fatalf("output.Write after recovery failed: %v", err)
	}
	if got := visible.String(); got != "ok\n" {
		t.Fatalf("visible output after recovery = %q, want %q", got, "ok\n")
	}
}

func TestRunProtocolTransferMultiFileUploadAndDownloadRecovery(t *testing.T) {
	t.Run("multi-file upload passes manifest via send-list", func(t *testing.T) {
		dir := t.TempDir()
		f1 := filepath.Join(dir, "alpha.txt")
		f2 := filepath.Join(dir, "beta.txt")
		if err := os.WriteFile(f1, []byte("a"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f2, []byte("b"), 0o600); err != nil {
			t.Fatal(err)
		}

		var visible bytes.Buffer
		var outbound bytes.Buffer
		var seenAction, seenManifest string

		var input *terminalInputGate
		guard := newNativeOnlyOutputGuardPassive(
			&visible,
			nil,
			func() { input.blockPassiveInput() },
			func(byte) {},
		)
		output := newTerminalOutputGate(guard)
		input = newTerminalInputGate(io.Discard, &outbound)

		c := &nativeTerminalCoordinator{
			input:  input,
			output: output,
			runner: func(ctx context.Context, action, target string, inbound io.ReadCloser, out io.Writer) error {
				seenAction = action
				raw, err := os.ReadFile(target)
				if err != nil {
					return err
				}
				seenManifest = string(raw)
				buf := make([]byte, 256)
				_, _ = inbound.Read(buf)
				_, _ = out.Write([]byte("ZFIN"))
				_ = inbound.Close()
				return nil
			},
		}

		// Simulate passive ZRINIT detection triggering guard capture.
		if _, err := output.Write(nativeZmodemHeaderFixture(1)); err != nil {
			t.Fatalf("passive header Write failed: %v", err)
		}

		restored, err := c.runProtocolTransfer(context.Background(), "upload", []string{f1, f2}, "rename", ".oszm-", guard)
		if err != nil {
			t.Fatalf("runProtocolTransfer upload failed: %v", err)
		}
		if !restored {
			t.Fatal("runProtocolTransfer upload did not restore terminal")
		}
		if seenAction != "send-list" {
			t.Fatalf("runner action = %q, want send-list", seenAction)
		}
		if !strings.Contains(seenManifest, f1) || !strings.Contains(seenManifest, f2) {
			t.Fatalf("manifest = %q, want %q and %q", seenManifest, f1, f2)
		}
		if _, err := input.Write([]byte("pwd\r")); err != nil {
			t.Fatalf("input.Write after upload failed: %v", err)
		}
	})

	t.Run("download forwards env hints and sweeps temp files on failure", func(t *testing.T) {
		dlDir := t.TempDir()
		tempPrefix := ".openshell-test-part-"
		tempFile := filepath.Join(dlDir, tempPrefix+"broken.bin.part")

		var visible bytes.Buffer
		var outbound bytes.Buffer
		var seenConflict, seenTempPrefix, seenAction string

		var input *terminalInputGate
		guard := newNativeOnlyOutputGuardPassive(
			&visible,
			nil,
			func() { input.blockPassiveInput() },
			func(byte) {},
		)
		output := newTerminalOutputGate(guard)
		input = newTerminalInputGate(io.Discard, &outbound)

		c := &nativeTerminalCoordinator{
			input:  input,
			output: output,
			runner: func(ctx context.Context, action, target string, inbound io.ReadCloser, out io.Writer) error {
				seenAction = action
				seenConflict = nativeZmodemConflictPolicy(ctx)
				seenTempPrefix = nativeZmodemTempPrefix(ctx)
				buf := make([]byte, 256)
				_, _ = inbound.Read(buf)
				if err := os.WriteFile(tempFile, []byte("partial"), 0o600); err != nil {
					return err
				}
				// Simulate remote post-cancel prompt arriving after sidecar failure.
				go func() {
					_, _ = output.Write([]byte("\x18\x18recovered$ "))
				}()
				return errors.New("simulated abort")
			},
		}

		if _, err := output.Write(nativeZmodemHeaderFixture(0)); err != nil {
			t.Fatalf("passive header Write failed: %v", err)
		}

		restored, err := c.runProtocolTransfer(context.Background(), "download", []string{dlDir}, "rename", tempPrefix, guard)
		if err == nil {
			t.Fatal("expected runProtocolTransfer failure")
		}
		if !restored {
			t.Fatal("runProtocolTransfer did not restore terminal after failure")
		}
		if seenAction != "receive" || seenConflict != "rename" || seenTempPrefix != tempPrefix {
			t.Fatalf("sidecar args/ctx = (%q, %q, %q), want (receive, rename, %q)", seenAction, seenConflict, seenTempPrefix, tempPrefix)
		}
		if _, statErr := os.Stat(tempFile); !os.IsNotExist(statErr) {
			t.Fatalf("temp file %q was not swept after failure", tempFile)
		}
		if _, writeErr := input.Write([]byte("echo ok\r")); writeErr != nil {
			t.Fatalf("input.Write after failure recovery failed: %v", writeErr)
		}
	})
}

func setupPassiveTestConnection(t *testing.T, m *Manager, refTab string) (*connection, *bytes.Buffer) {
	t.Helper()
	m.mu.Lock()
	c := m.connections[refTab]
	m.mu.Unlock()
	if c == nil {
		t.Fatalf("missing connection for tab %q", refTab)
	}
	var visible bytes.Buffer
	guard := newNativeOnlyOutputGuardPassive(
		&visible,
		nil,
		func() { c.inputGate.blockPassiveInput() },
		func(byte) {},
	)
	m.mu.Lock()
	c.outputGuard = guard
	c.outputGate = newTerminalOutputGate(guard)
	m.mu.Unlock()
	return c, &visible
}

func TestQueueZmodemUploadBehaviorsAndValidation(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "upload1.txt")
	if err := os.WriteFile(f1, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("writes rz when idle and stores queued paths", func(t *testing.T) {
		m, ref, stdin, _ := nativeAutoTestManager(t, true, true)
		setupPassiveTestConnection(t, m, ref.TabID)
		selID, err := m.QueueZmodemUpload(ref, []string{f1})
		if err != nil {
			t.Fatalf("QueueZmodemUpload failed: %v", err)
		}
		if selID != 0 {
			t.Fatalf("QueueZmodemUpload while idle returned selectionID %d, want 0", selID)
		}
		if got := stdin.String(); got != "rz\r" {
			t.Fatalf("stdin = %q, want %q", got, "rz\r")
		}
	})

	t.Run("attaches immediately to waiting ZRINIT selection", func(t *testing.T) {
		m, ref, stdin, events := nativeAutoTestManager(t, true, true)
		conn, _ := setupPassiveTestConnection(t, m, ref.TabID)
		if _, err := conn.outputGate.Write(nativeZmodemHeaderFixture(1)); err != nil {
			t.Fatalf("passive header Write failed: %v", err)
		}
		m.handleNativePassiveFrame(ref, conn, 1)
		select {
		case <-events:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for auto-intent event")
		}

		selID, err := m.QueueZmodemUpload(ref, []string{f1})
		if err != nil {
			t.Fatalf("QueueZmodemUpload with waiting ZRINIT failed: %v", err)
		}
		if selID == 0 {
			t.Fatal("expected non-zero selectionID when ZRINIT is waiting")
		}
		if got := stdin.String(); got != "" {
			t.Fatalf("stdin = %q, want no rz typed when ZRINIT already waiting", got)
		}
	})

	t.Run("rejects duplicates, >100 files, and JumpServer asset menu", func(t *testing.T) {
		m, ref, _, _ := nativeAutoTestManager(t, true, true)
		conn, _ := setupPassiveTestConnection(t, m, ref.TabID)
		if _, err := m.QueueZmodemUpload(ref, []string{f1, f1}); err == nil {
			t.Fatal("expected duplicate paths rejection")
		}
		many := make([]string, 101)
		for i := range many {
			p := filepath.Join(dir, "many-"+string(rune('a'+i%26))+"-"+string(rune('0'+i/26))+".txt")
			_ = os.WriteFile(p, []byte("x"), 0o600)
			many[i] = p
		}
		if _, err := m.QueueZmodemUpload(ref, many); err == nil {
			t.Fatal("expected >100 files rejection")
		}

		conn.readiness.observe([]byte("\r\nOpt> "))
		if _, err := m.QueueZmodemUpload(ref, []string{f1}); err == nil {
			t.Fatal("expected JumpServer asset menu rejection")
		}
	})
}

func TestResetNativeZmodemTerminalUnpoisonsAndEmitsEvent(t *testing.T) {
	executable, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	emitted := make(chan string, 4)
	m := NewManager(nil, func(name string, payload any) {
		emitted <- name
	})
	ref := domain.ConnectionRef{TabID: "reset-tab", SessionID: "ssh", Generation: 1}
	var outbound bytes.Buffer
	var visible bytes.Buffer
	var conn *connection
	guard := newNativeOnlyOutputGuardPassive(
		&visible,
		nil,
		func() { conn.inputGate.blockPassiveInput() },
		func(byte) {},
	)
	conn = &connection{
		ref:                    ref,
		session:                domain.Session{ID: ref.SessionID, Name: "Linux"},
		client:                 &ssh.Client{},
		terminal:               &ssh.Session{},
		stdin:                  &outbound,
		inputGate:              newTerminalInputGate(&outbound, &outbound),
		outputGuard:            guard,
		outputGate:             newTerminalOutputGate(guard),
		history:                NewHistory(1024),
		nativeTerminalPoisoned: true,
	}
	m.mu.Lock()
	m.connections[ref.TabID] = conn
	m.mu.Unlock()
	m.ConfigureNativeZmodemAuto(executable)

	conn.inputGate.blockPassiveInput()
	if _, err := conn.outputGate.forceNative(io.Discard); err != nil {
		t.Fatalf("forceNative failed: %v", err)
	}

	if err := m.ResetNativeZmodemTerminal(ref); err != nil {
		t.Fatalf("ResetNativeZmodemTerminal failed: %v", err)
	}
	m.mu.Lock()
	poisoned := conn.nativeTerminalPoisoned
	m.mu.Unlock()
	if poisoned {
		t.Fatal("nativeTerminalPoisoned still true after reset")
	}
	if _, err := conn.inputGate.Write([]byte("echo ok\r")); err != nil {
		t.Fatalf("inputGate still blocked after reset: %v", err)
	}
	if _, err := conn.outputGate.Write([]byte("prompt$ ")); err != nil {
		t.Fatalf("outputGate write failed after reset: %v", err)
	}
	if got := visible.String(); got != "prompt$ " {
		t.Fatalf("visible = %q, want %q", got, "prompt$ ")
	}
	if !bytes.Contains(outbound.Bytes(), zmodemCancelSequence) {
		t.Fatalf("outbound missing zmodemCancelSequence: %q", outbound.Bytes())
	}

	select {
	case name := <-emitted:
		if name != "ssh:native-zmodem-recovered" {
			t.Fatalf("event name = %q, want ssh:native-zmodem-recovered", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ssh:native-zmodem-recovered event")
	}
}
