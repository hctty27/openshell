package sshclient

import (
	"encoding/base64"
	"github.com/hctty27/openshell/internal/apperror"
	"github.com/hctty27/openshell/internal/domain"
	"golang.org/x/crypto/ssh"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type History struct {
	mu    sync.Mutex
	b     []byte
	limit int
	start int // Index of the oldest byte after the buffer fills.
}

func NewHistory(limit int) *History { return &History{limit: limit} }
func (h *History) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(p)
	if n == 0 || h.limit <= 0 {
		return n, nil
	}
	if n >= h.limit {
		h.b = h.b[:0]
		h.start = 0
		p = p[n-h.limit:]
	}
	// Grow on demand so quiet sessions only reserve the space they use.
	if added := min(len(p), h.limit-len(h.b)); added > 0 {
		required := len(h.b) + added
		if required > cap(h.b) {
			capacity := min(h.limit, max(required, 2*cap(h.b)))
			buffer := make([]byte, len(h.b), capacity)
			copy(buffer, h.b)
			h.b = buffer
		}
		h.b = append(h.b, p[:added]...)
		p = p[added:]
	}
	if len(p) > 0 {
		written := copy(h.b[h.start:], p)
		copy(h.b, p[written:])
		h.start = (h.start + len(p)) % h.limit
	}
	return n, nil
}

func (h *History) snapshot() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.start == 0 {
		return string(h.b)
	}
	return string(h.b[h.start:]) + string(h.b[:h.start])
}

func (h *History) Text(lines, bytes int) string {
	text := h.snapshot()
	for len(text) > 0 && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	text = strings.ToValidUTF8(text, "�")
	parts := strings.Split(text, "\n")
	if len(parts) > lines {
		text = strings.Join(parts[len(parts)-lines:], "\n")
	}
	if len(text) > bytes {
		text = text[len(text)-bytes:]
		for len(text) > 0 && !utf8.RuneStart(text[0]) {
			text = text[1:]
		}
	}
	return text
}

const terminalOutputChunkSize = 32 * 1024
const terminalOutputFlushDelay = 8 * time.Millisecond
// Bound data already sent to Wails but not yet parsed by xterm.js.
const terminalOutputWindowBytes = 512 * 1024

type outputReceipt struct {
	sequence uint64
	size     int
}

type terminalWriter struct {
	m             *Manager
	c             *connection
	mu            sync.Mutex
	ready         *sync.Cond
	buffer        []byte
	timer         *time.Timer
	closed        bool
	unacknowledged []outputReceipt
	inflightBytes int
}

func (w *terminalWriter) emitLocked(p []byte) {
	if w.ready == nil {
		w.ready = sync.NewCond(&w.mu)
	}
	// Cond.Wait releases w.mu while the UI processes earlier output.
	// Blocking this writer propagates backpressure to the SSH channel.
	for !w.closed && w.inflightBytes+len(p) > terminalOutputWindowBytes {
		w.ready.Wait()
	}
	w.c.sequence++
	w.inflightBytes += len(p)
	w.unacknowledged = append(w.unacknowledged, outputReceipt{sequence: w.c.sequence, size: len(p)})
	w.m.emit("ssh:output", map[string]any{
		"ref": w.c.ref, "sequence": w.c.sequence,
		"data": base64.StdEncoding.EncodeToString(p),
	})
}

// Acknowledge releases all chunks processed through the supplied sequence.
func (w *terminalWriter) Acknowledge(sequence uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	index := 0
	for index < len(w.unacknowledged) && w.unacknowledged[index].sequence <= sequence {
		w.inflightBytes -= w.unacknowledged[index].size
		index++
	}
	if index == 0 {
		return
	}
	w.unacknowledged = w.unacknowledged[index:]
	if w.ready != nil {
		w.ready.Broadcast()
	}
}

func (w *terminalWriter) flushLocked() {
	if len(w.buffer) == 0 {
		return
	}
	w.emitLocked(w.buffer)
	w.buffer = w.buffer[:0]
}

func (w *terminalWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, io.ErrClosedPipe
	}
	w.c.history.Write(p)
	w.c.readiness.observe(p)
	w.m.mu.Lock()
	controller := w.c.aiController
	w.m.mu.Unlock()
	if controller != nil { controller.Observe(p) }
	w.buffer = append(w.buffer, p...)
	for len(w.buffer) >= terminalOutputChunkSize {
		// Consume the chunk before emitLocked can wait and release w.mu.
		// Close may otherwise flush or clear w.buffer while this write is paused.
		chunk := append([]byte(nil), w.buffer[:terminalOutputChunkSize]...)
		w.buffer = w.buffer[terminalOutputChunkSize:]
		w.emitLocked(chunk)
	}
	if len(w.buffer) > 0 && w.timer == nil {
		w.timer = time.AfterFunc(terminalOutputFlushDelay, func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.timer = nil
			if !w.closed {
				w.flushLocked()
			}
		})
	}
	return len(p), nil
}

func (w *terminalWriter) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.ready != nil {
		w.ready.Broadcast()
	}
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.flushLocked()
}

// OpenTerminal connects the interactive SSH PTY directly to a native-only
// output gate. No compatibility transfer filter runs in this session.
func (m *Manager) OpenTerminal(ref domain.ConnectionRef, cols, rows int) error {
	if cols < 1 || rows < 1 { return apperror.New("invalidTerminalDimensions", nil) }
	session, err := m.OpenSession(ref)
	if err != nil { return err }
	m.mu.Lock()
	conn := m.connections[ref.TabID]
	if conn == nil || conn.ref != ref || conn.terminal != nil {
		m.mu.Unlock()
		_ = session.Close()
		return apperror.New("terminalMissingOrAlreadyOpen", nil)
	}
	conn.terminal = session
	// Passive protocol-stream takeover is enabled whenever the native sidecar
	// is configured.
	passiveEnabled := m.nativeAutoSidecar != ""
	m.mu.Unlock()
	rollback := func(cause error) error {
		_ = session.Close()
		m.mu.Lock()
		if current := m.connections[ref.TabID]; current == conn {
			current.terminal = nil
			current.stdin = nil
			current.writer = nil
			current.inputGate = nil
			current.outputGate = nil
			current.outputGuard = nil
		}
		m.mu.Unlock()
		return cause
	}
	remoteInput, err := session.StdinPipe()
	if err != nil { return rollback(err) }
	if err = session.RequestPty("xterm-256color", rows, cols,
		ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}); err != nil {
		return rollback(err)
	}
	inputGate := newTerminalInputGate(remoteInput, remoteInput)
	writer := &terminalWriter{m: m, c: conn}
	onUnsupported := func() {
		// Called outside the scanner mutex. Revoke any pending passive
		// selection immediately on a prebuffer overflow or unclaimable frame.
		// The generation check suppresses stale SSH notifications.
		m.failNativePassiveGuard(ref, conn)
	}
	guard := newNativeOnlyOutputGuard(writer, onUnsupported)
	if passiveEnabled {
		guard = newNativeOnlyOutputGuardPassive(writer, onUnsupported,
			inputGate.blockPassiveInput, func(frame byte) {
				// Never reenter manager or output-gate locks from their own Write.
				go m.handleNativePassiveFrame(ref, conn, frame)
			})
	}
	gate := newTerminalOutputGate(guard)
	session.Stdout, session.Stderr = gate, gate
	if err = session.Shell(); err != nil {
		gate.close()
		inputGate.close()
		writer.Close()
		return rollback(err)
	}
	m.mu.Lock()
	if current := m.connections[ref.TabID]; current != conn || current.ref != ref {
		m.mu.Unlock()
		gate.close()
		inputGate.close()
		writer.Close()
		_ = session.Close()
		return io.ErrClosedPipe
	}
	conn.stdin = inputGate
	conn.inputGate = inputGate
	conn.outputGate = gate
	conn.outputGuard = guard
	conn.writer = writer
	conn.passiveZmodem = passiveEnabled
	m.mu.Unlock()
	go func() {
		_ = session.Wait()
		m.CancelExperimentalNativeTerminalTransfer(ref)
		gate.close()
		inputGate.close()
		writer.Close()
		m.emit("ssh:terminal-ended", ref)
		_ = m.Disconnect(ref)
	}()
	return nil
}

func (m *Manager) Write(ref domain.ConnectionRef, data string) error {
	p, e := base64.StdEncoding.DecodeString(data)
	if e != nil || len(p) > 1024*1024 {
		return apperror.New("invalidTerminalInput", nil)
	}
	m.mu.Lock()
	c := m.connections[ref.TabID]
	m.mu.Unlock()
	if c == nil { return io.ErrClosedPipe }
	// Serialize manual input with AI takeover. Recheck after taking stdinMu,
	// so pending manual writes cannot cross the ownership transition.
	c.stdinMu.Lock()
	defer c.stdinMu.Unlock()
	m.mu.Lock()
	if current := m.connections[ref.TabID]; current != c || c.ref != ref || c.stdin == nil {
		m.mu.Unlock()
		return io.ErrClosedPipe
	}
	if c.aiController != nil {
		m.mu.Unlock()
		return errAITerminalBusy
	}
	if c.nativeTerminalTransfer != nil || c.nativeTerminalPoisoned || c.nativeZmodemSelection {
		m.mu.Unlock()
		return errNativeTerminalInputBusy
	}
	if len(c.pendingUploadPaths) > 0 && containsByteAny(p, '\r', '\n', 0x03) {
		c.pendingUploadPaths = nil
		c.pendingUploadExpiry = time.Time{}
	}
	stdin := c.stdin
	m.mu.Unlock()

	// Mark the terminal busy before writing. The remote process can return a
	// prompt before stdin.Write completes; recording input afterward can
	// overwrite that prompt and leave the REPL permanently marked busy.
	c.readiness.userInput(p)

	n, err := stdin.Write(p)
	if err != nil { return err }
	if n != len(p) { return io.ErrShortWrite }
	return nil
}

func containsByteAny(data []byte, targets ...byte) bool {
	for _, b := range data {
		for _, target := range targets {
			if b == target {
				return true
			}
		}
	}
	return false
}
func (m *Manager) Resize(ref domain.ConnectionRef, cols, rows int) error {
	if cols < 1 || cols > 1000 || rows < 1 || rows > 1000 {
		return apperror.New("invalidTerminalDimensions", nil)
	}
	m.mu.Lock()
	c := m.connections[ref.TabID]
	if c == nil || c.ref != ref || c.terminal == nil {
		m.mu.Unlock()
		return io.ErrClosedPipe
	}
	s := c.terminal
	m.mu.Unlock()
	if err := s.WindowChange(rows, cols); err != nil { return err }
	return nil
}
func (m *Manager) History(ref domain.ConnectionRef) string {
	m.mu.Lock()
	c := m.connections[ref.TabID]
	if c == nil || c.ref != ref {
		m.mu.Unlock()
		return ""
	}
	h := c.history
	m.mu.Unlock()
	return h.Text(200, 32768)
}

// AcknowledgeOutput is a no-op for stale or disconnected terminal generations.
func (m *Manager) AcknowledgeOutput(ref domain.ConnectionRef, sequence uint64) {
	m.mu.Lock()
	c := m.connections[ref.TabID]
	var writer *terminalWriter
	if c != nil && c.ref == ref {
		writer = c.writer
	}
	m.mu.Unlock()
	if writer != nil {
		writer.Acknowledge(sequence)
	}
}
