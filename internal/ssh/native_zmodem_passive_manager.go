package sshclient

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/hctty27/openshell/internal/apperror"
	"github.com/hctty27/openshell/internal/domain"
)

// failNativePassiveGuard is invoked when the stdout scanner detects an
// unclaimable or overflowed ZMODEM stream. It invalidates a pending picker
// immediately, instead of leaving its lease alive until the timer.
func (m *Manager) failNativePassiveGuard(ref domain.ConnectionRef, expected *connection) {
	m.mu.Lock()
	c := m.connections[ref.TabID]
	if c == nil || c != expected || c.ref != ref {
		m.mu.Unlock()
		return
	}
	c.nativeTerminalPoisoned = true
	selectionID := uint64(0)
	var guard *nativeOnlyOutputGuard
	if c.nativeZmodemSelection && c.nativeZmodemSelectionPassive {
		selectionID = c.nativeZmodemSelectionID
		c.nativeZmodemSelection = false
		c.nativeZmodemSelectionPassive = false
		guard = c.outputGuard
	}
	m.mu.Unlock()
	if guard != nil {
		guard.discardCapture()
	}
	message := apperror.New("zmodemUnclaimedProtocol", nil).Error()
	if selectionID != 0 {
		message = apperror.New("zmodemHandshakeOverflow", nil).Error()
	}
	m.emit("ssh:native-zmodem-unsupported", map[string]any{
		"ref": ref, "error": message,
	})
	if selectionID != 0 {
		// The frontend must mark stdin unsafe before the picker disappears.
		m.emit("ssh:native-zmodem-selection", map[string]any{
			"ref": ref, "selectionId": selectionID, "active": false,
		})
	}
}

const nativePassiveSelectionTimeout = 5 * time.Minute

// expireNativePassiveSelection aborts an unanswered selection after timeout
// and recovers the terminal cleanly using ZMODEM CAN.
func (m *Manager) expireNativePassiveSelection(
	ref domain.ConnectionRef, expected *connection, selectionID uint64,
) bool {
	m.mu.Lock()
	c := m.connections[ref.TabID]
	if c == nil || c != expected || c.ref != ref ||
		!c.nativeZmodemSelection || !c.nativeZmodemSelectionPassive ||
		selectionID == 0 || c.nativeZmodemSelectionID != selectionID ||
		c.nativeTerminalTransfer != nil {
		m.mu.Unlock()
		return false
	}
	m.mu.Unlock()

	if !m.ReleaseNativeZmodemSelection(ref, selectionID) {
		return false
	}
	m.emit("ssh:native-zmodem-command-error", map[string]any{
		"ref":   ref,
		"error": apperror.New("zmodemSelectionTimeout", nil).Error(),
	})
	return true
}

// handleNativePassiveFrame runs outside the SSH output Write callback. The
// passive guard already quarantined the terminal and synchronously blocked
// user input before notifying this manager.
func (m *Manager) handleNativePassiveFrame(
	ref domain.ConnectionRef, expected *connection, frame byte,
) {
	m.mu.Lock()
	sidecar := m.nativeAutoSidecar
	m.mu.Unlock()
	status := m.NativeZmodemExperimentalReadiness(ref, sidecar, true)

	m.mu.Lock()
	c := m.connections[ref.TabID]
	valid := !m.closed && c != nil && c == expected && c.ref == ref &&
		c.outputGuard != nil && c.outputGate != nil && c.inputGate != nil &&
		c.nativeTerminalTransfer == nil && !c.nativeZmodemSelection &&
		!c.nativeTerminalPoisoned && !c.readiness.isAssetMenu() && status.Ready
	if valid {
		_, _, buffered := c.outputGuard.pendingCapture()
		valid = buffered && (frame == 0 || frame == 1)
	}
	var queuedPaths []string
	if valid {
		c.nativeZmodemSelection = true
		c.nativeZmodemSelectionPassive = true
		c.nativeZmodemPassiveFrame = frame
		c.nativeZmodemSelectionID++
		if frame == 1 && len(c.pendingUploadPaths) > 0 && time.Now().Before(c.pendingUploadExpiry) {
			queuedPaths = append([]string(nil), c.pendingUploadPaths...)
			c.pendingUploadPaths = nil
			c.pendingUploadExpiry = time.Time{}
		}
	}
	if c != nil && c == expected && c.ref == ref && !valid {
		c.nativeTerminalPoisoned = true
	}
	var selectionID uint64
	sessionName := ""
	if valid {
		selectionID = c.nativeZmodemSelectionID
		sessionName = c.session.Name
	}
	var rejectedGuard *nativeOnlyOutputGuard
	if !valid && c != nil && c == expected && c.ref == ref {
		rejectedGuard = c.outputGuard
	}
	m.mu.Unlock()
	if rejectedGuard != nil {
		rejectedGuard.discardCapture()
	}

	if valid {
		time.AfterFunc(nativePassiveSelectionTimeout, func() {
			m.expireNativePassiveSelection(ref, expected, selectionID)
		})
	}
	if !valid {
		m.emit("ssh:native-zmodem-unsupported", map[string]any{
			"ref": ref, "error": apperror.New("zmodemUnclaimedProtocol", nil).Error(),
		})
		return
	}
	direction := "download" // remote sz sent ZRQINIT (0)
	if frame == 1 {
		direction = "upload" // remote rz sent ZRINIT (1)
	}
	payload := map[string]any{
		"ref":         ref,
		"selectionId": selectionID,
		"direction":   direction,
		"passive":     true,
		"remotePath":  "",
		"sessionName": sessionName,
	}
	if len(queuedPaths) > 0 {
		payload["queuedPaths"] = queuedPaths
	}
	m.emit("ssh:native-zmodem-auto-intent", payload)
}

// PassiveZmodemSelection returns the confirmed direction for an exact
// selection lease, never trusting a direction supplied only by the UI.
func (m *Manager) PassiveZmodemSelection(ref domain.ConnectionRef, id uint64) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.connections[ref.TabID]
	if c == nil || c.ref != ref || !c.nativeZmodemSelection ||
		!c.nativeZmodemSelectionPassive || id == 0 || c.nativeZmodemSelectionID != id {
		return "", apperror.New("zmodemSelectionExpired", nil)
	}
	if c.nativeZmodemPassiveFrame == 0 {
		return "download", nil
	}
	if c.nativeZmodemPassiveFrame == 1 {
		return "upload", nil
	}
	return "", apperror.New("zmodemUnknownHandshake", nil)
}

// QueueZmodemUpload validates local files and initiates an upload in the current
// terminal (either attaching to an already-waiting remote rz ZRINIT handshake or
// sending `rz\r` to the shell with queued paths ready for auto-start).
func (m *Manager) QueueZmodemUpload(ref domain.ConnectionRef, localPaths []string) (uint64, error) {
	validated, err := nativeZmodemValidateUploadFiles(localPaths)
	if err != nil {
		return 0, err
	}
	m.mu.Lock()
	sidecar := m.nativeAutoSidecar
	c := m.connections[ref.TabID]
	m.mu.Unlock()
	if c == nil || c.ref != ref {
		return 0, apperror.New("zmodemTerminalGone", nil)
	}

	c.stdinMu.Lock()
	defer c.stdinMu.Unlock()

	m.mu.Lock()
	if current := m.connections[ref.TabID]; m.closed || current == nil || current != c || c.ref != ref ||
		c.terminal == nil || c.stdin == nil || c.outputGuard == nil || c.outputGate == nil || c.inputGate == nil {
		m.mu.Unlock()
		return 0, apperror.New("zmodemTerminalGone", nil)
	}
	if c.nativeTerminalPoisoned {
		m.mu.Unlock()
		return 0, apperror.New("zmodemNeedsReconnect", nil)
	}
	if c.readiness.isAssetMenu() {
		m.mu.Unlock()
		return 0, apperror.New("zmodemJumpServerUnsupported", nil)
	}
	if c.aiController != nil || c.nativeTerminalTransfer != nil {
		m.mu.Unlock()
		return 0, apperror.New("zmodemTerminalBusy", nil)
	}
	if c.nativeZmodemSelection {
		if c.nativeZmodemSelectionPassive && c.nativeZmodemPassiveFrame == 1 {
			id := c.nativeZmodemSelectionID
			m.mu.Unlock()
			return id, nil
		}
		m.mu.Unlock()
		return 0, apperror.New("zmodemTerminalBusy", nil)
	}
	c.pendingUploadPaths = validated
	c.pendingUploadExpiry = time.Now().Add(15 * time.Second)
	stdin := c.stdin
	m.mu.Unlock()

	if status := m.NativeZmodemExperimentalReadiness(ref, sidecar, true); !status.Ready {
		m.mu.Lock()
		if current := m.connections[ref.TabID]; current == c && c.ref == ref {
			c.pendingUploadPaths = nil
			c.pendingUploadExpiry = time.Time{}
		}
		m.mu.Unlock()
		return 0, errors.New(status.Message)
	}

	cmd := []byte("rz\r")
	c.readiness.userInput(cmd)
	n, writeErr := stdin.Write(cmd)
	if writeErr != nil || n != len(cmd) {
		m.mu.Lock()
		if current := m.connections[ref.TabID]; current == c && c.ref == ref {
			c.pendingUploadPaths = nil
			c.pendingUploadExpiry = time.Time{}
		}
		m.mu.Unlock()
		if writeErr == nil {
			writeErr = io.ErrShortWrite
		}
		return 0, writeErr
	}
	return 0, nil
}

// RunPassiveNativeZmodemTransfer consumes a remote-triggered ZMODEM session.
func (m *Manager) RunPassiveNativeZmodemTransfer(
	parent context.Context, ref domain.ConnectionRef, selectionID uint64,
	sidecar, direction, localPath string, progress func(uint64, uint64),
) error {
	_, err := m.RunPassiveNativeZmodemTransferWithResult(parent, ref, selectionID,
		sidecar, direction, localPath, progress)
	return err
}

// RunPassiveNativeZmodemTransferWithResult runs a single-path passive transfer
// using the unified protocol-level recovery engine.
func (m *Manager) RunPassiveNativeZmodemTransferWithResult(
	parent context.Context, ref domain.ConnectionRef, selectionID uint64,
	sidecar, direction, localPath string, progress func(uint64, uint64),
) (terminalSafe bool, resultErr error) {
	return m.RunZmodemTransfer(parent, ref, selectionID, sidecar, direction, []string{localPath}, "rename", progress)
}

// RunZmodemTransfer runs a multi-file upload or directory download against a
// remote-initiated ZMODEM handshake and restores the terminal via protocol
// completion/cancellation recovery without requiring shell hooks.
func (m *Manager) RunZmodemTransfer(
	parent context.Context,
	ref domain.ConnectionRef,
	selectionID uint64,
	sidecar, direction string,
	localPaths []string,
	conflictPolicy string,
	progress func(uint64, uint64),
) (terminalSafe bool, resultErr error) {
	if parent == nil {
		return false, apperror.New("zmodemMissingContext", nil)
	}
	if err := parent.Err(); err != nil {
		return false, err
	}
	if sidecar == "" {
		return false, apperror.New("zmodemSidecarMissing", nil)
	}
	if info, err := os.Lstat(sidecar); err != nil || !info.Mode().IsRegular() ||
		info.Mode()&os.ModeSymlink != 0 {
		return false, apperror.New("zmodemSidecarInvalid", nil)
	}
	if direction != "upload" && direction != "download" {
		return false, apperror.New("zmodemUnsupportedDirection", nil)
	}
	if direction == "upload" {
		if _, err := nativeZmodemValidateUploadFiles(localPaths); err != nil {
			return false, err
		}
	} else {
		if len(localPaths) != 1 {
			return false, apperror.New("zmodemChooseLocalTarget", nil)
		}
		if _, err := nativeZmodemLocalPath("download", localPaths[0]); err != nil {
			return false, err
		}
	}

	m.mu.Lock()
	c := m.connections[ref.TabID]
	valid := !m.closed && c != nil && c.ref == ref && c.terminal != nil &&
		c.outputGuard != nil && c.outputGate != nil && c.inputGate != nil &&
		c.nativeZmodemSelection && c.nativeZmodemSelectionPassive &&
		c.nativeZmodemSelectionID == selectionID && selectionID != 0 &&
		c.nativeTerminalTransfer == nil && c.aiController == nil && !c.nativeTerminalPoisoned
	if valid {
		valid = (direction == "upload" && c.nativeZmodemPassiveFrame == 1) ||
			(direction == "download" && c.nativeZmodemPassiveFrame == 0)
	}
	if valid {
		frame, _, pending := c.outputGuard.pendingCapture()
		valid = pending && frame == c.nativeZmodemPassiveFrame
	}
	if !valid {
		m.mu.Unlock()
		return false, apperror.New("zmodemDirectionMismatch", nil)
	}
	ctx, cancel := context.WithCancel(parent)
	task := &nativeTerminalTransferTask{ref: ref, cancel: cancel}
	c.nativeTerminalTransfer = task
	c.nativeZmodemSelection = false
	c.nativeZmodemSelectionPassive = false
	c.nativeTerminalPoisoned = true
	input, output, guard := c.inputGate, c.outputGate, c.outputGuard
	m.mu.Unlock()
	defer cancel()

	m.emit("ssh:native-zmodem-selection", map[string]any{
		"ref": ref, "selectionId": selectionID, "active": false,
	})
	notifyNativeZmodemAccepted(ctx)
	coordinator := &nativeTerminalCoordinator{
		input: input, output: output,
		runner: nativeTerminalExecutableRunnerWithProgress(sidecar, progress),
	}
	var err error
	terminalSafe, err = coordinator.runProtocolTransfer(ctx, direction, localPaths, conflictPolicy, "", guard)

	m.mu.Lock()
	if current := m.connections[ref.TabID]; current == c && c.ref == ref &&
		c.nativeTerminalTransfer == task {
		c.nativeTerminalTransfer = nil
		if terminalSafe {
			c.nativeTerminalPoisoned = false
		}
	} else {
		terminalSafe = false
	}
	m.mu.Unlock()
	if err != nil {
		if terminalSafe {
			return true, err
		}
		return false, apperror.Wrap("zmodemFailedReconnect", err, nil)
	}
	return terminalSafe, nil
}

// ResetNativeZmodemTerminal forces protocol cancellation and recovers the PTY
// after a wedged or unclaimed ZMODEM state without dropping the SSH connection.
func (m *Manager) ResetNativeZmodemTerminal(ref domain.ConnectionRef) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return apperror.New("zmodemSSHManagerClosed", nil)
	}
	c := m.connections[ref.TabID]
	if c == nil || c.ref != ref || c.terminal == nil || c.inputGate == nil || c.outputGate == nil {
		m.mu.Unlock()
		return apperror.New("zmodemTerminalGone", nil)
	}
	if c.nativeTerminalTransfer != nil {
		c.nativeTerminalTransfer.cancel()
	}
	selectionID := uint64(0)
	if c.nativeZmodemSelection {
		selectionID = c.nativeZmodemSelectionID
		c.nativeZmodemSelection = false
		c.nativeZmodemSelectionPassive = false
	}
	c.pendingUploadPaths = nil
	c.pendingUploadExpiry = time.Time{}
	input, output, guard := c.inputGate, c.outputGate, c.outputGuard
	m.mu.Unlock()

	if selectionID != 0 {
		m.emit("ssh:native-zmodem-selection", map[string]any{
			"ref": ref, "selectionId": selectionID, "active": false,
		})
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		busy := c.nativeTerminalTransfer != nil
		m.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	inputLease, err := input.forceTakeover()
	if err != nil {
		return err
	}
	drainer := newZmodemCancelDrainer()
	var outputLease uint64
	if guard != nil {
		if _, _, pending := guard.pendingCapture(); pending {
			outputLease, err = output.takeoverCaptured(drainer, guard)
		}
	}
	if outputLease == 0 {
		outputLease, err = output.forceNative(drainer)
	}
	if err != nil || outputLease == 0 {
		_ = input.restore(inputLease)
		if err == nil {
			err = apperror.New("zmodemOutputIsolationFailed", nil)
		}
		return err
	}

	restored := recoverAfterCancelOrFailure(input, inputLease, output, outputLease, guard, drainer)
	if !restored {
		return apperror.New("zmodemAbortedExitUnknown", nil)
	}

	m.mu.Lock()
	if current := m.connections[ref.TabID]; current == c && c.ref == ref && c.nativeTerminalTransfer == nil {
		c.nativeTerminalPoisoned = false
	}
	m.mu.Unlock()
	m.emit("ssh:native-zmodem-recovered", map[string]any{"ref": ref})
	return nil
}
