package sshclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hctty27/openshell/internal/apperror"
	"github.com/hctty27/openshell/internal/domain"
)

const nativeZmodemMaxBatchFiles = 100

func nativeZmodemValidateUploadFiles(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, apperror.New("zmodemChooseLocalTarget", nil)
	}
	if len(paths) > nativeZmodemMaxBatchFiles {
		return nil, apperror.New("zmodemTooManyFiles", map[string]any{"max": nativeZmodemMaxBatchFiles})
	}
	validated := make([]string, 0, len(paths))
	names := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		if raw == "" || strings.ContainsAny(raw, "\r\n") {
			return nil, apperror.New("zmodemChooseLocalTarget", nil)
		}
		abs, err := nativeZmodemLocalPath("upload", raw)
		if err != nil {
			return nil, err
		}
		base := filepath.Base(abs)
		key := strings.ToLower(base)
		if _, dup := names[key]; dup {
			return nil, apperror.New("zmodemDuplicateFileName", map[string]any{"name": base})
		}
		names[key] = struct{}{}
		validated = append(validated, abs)
	}
	return validated, nil
}

func writeNativeZmodemManifest(paths []string) (string, error) {
	var buf bytes.Buffer
	for _, p := range paths {
		buf.WriteString(p)
		buf.WriteByte(0)
	}
	f, err := os.CreateTemp("", "openshell-zmodem-manifest-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func sweepZmodemTempFiles(dir, prefix string) {
	if dir == "" || prefix == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".part") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func (c *nativeTerminalCoordinator) runProtocolTransfer(
	parent context.Context,
	direction string,
	localPaths []string,
	conflictPolicy string,
	tempPrefix string,
	guard *nativeOnlyOutputGuard,
) (restored bool, resultErr error) {
	if parent == nil || c == nil || c.input == nil || c.output == nil ||
		c.runner == nil || guard == nil {
		return false, apperror.New("zmodemMissingContext", nil)
	}
	if err := parent.Err(); err != nil {
		return false, err
	}

	var runnerAction, runnerTarget string
	var expected byte
	switch direction {
	case "upload":
		validated, err := nativeZmodemValidateUploadFiles(localPaths)
		if err != nil {
			return false, err
		}
		expected = '1'
		if len(validated) == 1 {
			runnerAction, runnerTarget = "send", validated[0]
		} else {
			manifest, err := writeNativeZmodemManifest(validated)
			if err != nil {
				return false, err
			}
			defer os.Remove(manifest)
			runnerAction, runnerTarget = "send-list", manifest
		}
	case "download":
		if len(localPaths) != 1 {
			return false, apperror.New("zmodemChooseLocalTarget", nil)
		}
		dir, err := nativeZmodemLocalPath("download", localPaths[0])
		if err != nil {
			return false, err
		}
		if conflictPolicy == "" {
			conflictPolicy = "rename"
		}
		if tempPrefix == "" {
			rawID := strings.ReplaceAll(domain.NewID(), "-", "")
			if len(rawID) > 8 {
				rawID = rawID[:8]
			}
			tempPrefix = ".openshell-zmodem-" + rawID + "-"
		}
		defer sweepZmodemTempFiles(dir, tempPrefix)
		expected = '0'
		runnerAction, runnerTarget = "receive", dir
	default:
		return false, apperror.New("zmodemUnsupportedDirection", nil)
	}

	ctx, cancel, activity := newNativeZmodemIdleContext(parent, nativeZmodemTransferIdleTimeout)
	defer cancel()
	inputLease, err := c.input.takeover()
	if err != nil {
		return false, err
	}

	completionDrainer := newZmodemCompletionTailDrainer(direction)
	reader, writer := io.Pipe()
	sink := &nativeTerminalInboundSink{
		pipe:     writer,
		ready:    make(chan struct{}),
		fail:     make(chan error, 1),
		expected: expected,
		meter:    nativeZmodemIOMeterFromContext(parent),
		activity: activity,
		handoff:  completionDrainer,
	}
	outbound := &nativeTerminalOutboundBarrier{
		ctx: ctx, ready: sink.ready, input: c.input, lease: inputLease,
		meter: sink.meter, activity: activity,
	}
	runnerCtx := ctx
	if runnerAction == "receive" {
		runnerCtx = WithNativeZmodemConflictPolicy(
			WithNativeZmodemTempPrefix(ctx, tempPrefix),
			conflictPolicy,
		)
	}

	sidecarDone := make(chan error, 1)
	go func() {
		result := c.runner(runnerCtx, runnerAction, runnerTarget,
			&nativeTerminalInboundReader{reader: reader, sink: sink}, outbound)
		sink.finish(reader)
		sidecarDone <- result
	}()
	stopSidecar := func() {
		cancel()
		sink.finish(reader)
		select {
		case <-sidecarDone:
		case <-time.After(nativeZmodemShutdownTimeout):
		}
	}

	protocolStarted := time.Now()
	outputLease, err := c.output.takeoverCaptured(sink, guard)
	if err != nil {
		stopSidecar()
		if outputLease != 0 {
			recoverAfterCancelOrFailure(c.input, inputLease, c.output, outputLease, guard, nil)
		} else {
			_ = c.input.restore(inputLease)
		}
		return false, apperror.Wrap("zmodemHandshakeFailedReconnect", err, nil)
	}

	var processErr error
	var aborted bool
	select {
	case processErr = <-sidecarDone:
	case processErr = <-sink.fail:
		aborted = true
	case <-ctx.Done():
		aborted = true
	}

	if aborted {
		stopSidecar()
		recovered := recoverAfterCancelOrFailure(c.input, inputLease, c.output, outputLease, guard, nil)
		if cause := nativeZmodemContextError(ctx); cause != nil {
			if recovered {
				return true, cause
			}
			if errors.Is(cause, context.Canceled) {
				return false, apperror.Wrap("zmodemAbortedReconnect", cause, nil)
			}
			return false, apperror.Wrap("zmodemFailedReconnect", cause, nil)
		}
		if recovered {
			return true, processErr
		}
		return false, apperror.Wrap("zmodemForwardFailedReconnect", processErr, nil)
	}

	sink.finish(reader)
	observeNativeZmodemStage(parent, "protocol", protocolStarted)

	if cause := nativeZmodemContextError(ctx); cause != nil {
		recovered := recoverAfterCancelOrFailure(c.input, inputLease, c.output, outputLease, guard, nil)
		if recovered {
			return true, cause
		}
		return false, apperror.Wrap("zmodemFailedReconnect", cause, nil)
	}

	if processErr != nil || !sink.seenHeader() {
		recovered := recoverAfterCancelOrFailure(c.input, inputLease, c.output, outputLease, guard, nil)
		if !sink.seenHeader() {
			if recovered {
				if processErr != nil {
					return true, processErr
				}
				return true, apperror.New("zmodemNoStartFrameReconnect", nil)
			}
			return false, apperror.New("zmodemNoStartFrameReconnect", nil)
		}
		if recovered {
			return true, processErr
		}
		return false, apperror.Wrap("zmodemFailedReconnect", processErr, nil)
	}

	// Clean protocol completion: switch gate to completionDrainer (any bytes
	// between pipe close and switchNative already went into completionDrainer
	// via sink.handoff), wait briefly for OO / prompt, and restore terminal.
	if err := c.output.switchNative(outputLease, completionDrainer); err != nil {
		return false, apperror.Wrap("zmodemOutputIsolationFailed", err, nil)
	}
	drainCompletionTail(parent, direction, completionDrainer)
	if err := c.output.restoreFromProtocol(outputLease, completionDrainer.replayTrailing, guard); err != nil {
		return false, apperror.Wrap("zmodemRestoreOutputFailed", err, nil)
	}
	if err := c.input.restoreProtocol(inputLease); err != nil {
		return false, apperror.Wrap("zmodemRestoreInputFailed", err, nil)
	}
	return true, nil
}

// cancelPassivePickerProtocol aborts a remote-initiated handshake cleanly via
// ZMODEM CAN + tail drain and restores the terminal without requiring a Bash hook.
func (c *nativeTerminalCoordinator) cancelPassivePickerProtocol(guard *nativeOnlyOutputGuard) bool {
	if c == nil || c.input == nil || c.output == nil || guard == nil {
		return false
	}
	inputLease, err := c.input.takeover()
	if err != nil {
		return false
	}
	drainer := newZmodemCancelDrainer()
	outputLease, err := c.output.takeoverCaptured(drainer, guard)
	if err != nil {
		if outputLease != 0 {
			_ = c.output.quarantineNative(outputLease)
		} else {
			_ = c.input.restore(inputLease)
		}
		return false
	}
	return recoverAfterCancelOrFailure(c.input, inputLease, c.output, outputLease, guard, drainer)
}

// runPassive connects an already-running remote rz/sz process to the Rust
// engine. It must never write a second rz/sz shell command into the PTY.
//
// Unlike the explicitly fenced path, no per-command remote exit token exists.
// Consequently this method NEVER restores the SSH input/output leases. Even a
// successful protocol completion leaves the terminal unusable until reconnect.
func (c *nativeTerminalCoordinator) runPassive(
	parent context.Context, direction, localPath string,
	guard *nativeOnlyOutputGuard,
) error {
	if parent == nil || c == nil || c.input == nil || c.output == nil ||
		c.runner == nil || guard == nil {
		return apperror.New("zmodemMissingContext", nil)
	}
	if err := parent.Err(); err != nil { return err }
	action := ""
	expected := byte('0')
	switch direction {
	case "upload":
		action, expected = "send", '1'
	case "download":
		action, expected = "receive", '0'
	default:
		return apperror.New("zmodemUnsupportedDirection", nil)
	}
	path, err := nativeZmodemLocalPath(direction, localPath)
	if err != nil { return err }
	stage := ""
	publishTo := path
	if action == "receive" {
		stage, err = os.MkdirTemp(path, ".openshell-zmodem-passive-")
		if err != nil { return err }
		defer os.RemoveAll(stage)
		path = stage
	}
	ctx, cancel, activity := newNativeZmodemIdleContext(parent, nativeZmodemTransferIdleTimeout)
	defer cancel()
	inputLease, err := c.input.takeover()
	if err != nil { return err }
	reader, writer := io.Pipe()
	sink := &nativeTerminalInboundSink{
		pipe: writer, ready: make(chan struct{}), fail: make(chan error, 1),
		expected: expected, meter: nativeZmodemIOMeterFromContext(parent), activity: activity,
	}
	outbound := &nativeTerminalOutboundBarrier{
		ctx: ctx, ready: sink.ready, input: c.input, lease: inputLease,
		meter: sink.meter, activity: activity,
	}
	sidecarDone := make(chan error, 1)
	go func() {
		result := c.runner(ctx, action, path,
			&nativeTerminalInboundReader{reader: reader, sink: sink}, outbound)
		// Close the dedicated pipe before announcing Rust completion, so
		// an in-flight SSH output Write cannot deadlock the gate transition.
		sink.finish(reader)
		sidecarDone <- result
	}()
	stopSidecar := func() {
		cancel()
		sink.finish(reader)
		select {
		case <-sidecarDone:
		case <-time.After(nativeZmodemShutdownTimeout):
		}
	}
	protocolStarted := time.Now()
	// The output gate orders all captured bytes before fresh SSH output
	// while Rust is already reading its dedicated pipe.
	outputLease, err := c.output.takeoverCaptured(sink, guard)
	if err != nil {
		// The gate may have already switched to the Rust pipe before the
		// initial buffered Write failed. Keep it quarantined on this path.
		if outputLease != 0 { _ = c.output.quarantineNative(outputLease) }
		stopSidecar()
		return apperror.Wrap("zmodemHandshakeFailedReconnect", err, nil)
	}
	var processErr error
	abort, cancelled := false, false
	select {
	case processErr = <-sidecarDone:
	case processErr = <-sink.fail:
		// A broken SSH-to-Rust pipe is a real failure, regardless of how
		// the Rust process exits after cancellation.
		abort = true
	case <-ctx.Done():
		// Only ZMODEM CAN may be sent; user Ctrl+C is never forwarded.
		_, _ = c.input.writeNative(inputLease, zmodemCancelSequence)
		abort, cancelled = true, true
	}
	// Preserve the output lease but detach the Rust pipe before closing it.
	// Follow-up PTY output must not reach xterm or a closed pipe while the
	// remote Shell's command-completion boundary remains unverified.
	quarantineErr := c.output.quarantineNative(outputLease)
	if abort {
		stopSidecar()
	} else {
		sink.finish(reader)
	}
	if cancelled {
		return apperror.Wrap("zmodemAbortedReconnect", nativeZmodemContextError(ctx), nil)
	}
	if quarantineErr != nil {
		return apperror.Wrap("zmodemOutputIsolationFailed", quarantineErr, nil)
	}
	observeNativeZmodemStage(parent, "protocol", protocolStarted)
	if processErr != nil {
		if cause := nativeZmodemContextError(ctx); cause != nil {
			return apperror.Wrap("zmodemFailedReconnect", cause, nil)
		}
		return apperror.Wrap("zmodemFailedReconnect", processErr, nil)
	}
	if !sink.seenHeader() {
		return apperror.New("zmodemNoStartFrameReconnect", nil)
	}
	if stage != "" {
		if err := nativeZmodemPublish(stage, publishTo); err != nil {
			return apperror.Wrap("zmodemSaveFailedReconnect", err, nil)
		}
	}
	// Receiving a complete ZFIN is protocol-level success, not shell exit
	// proof. The manager permanently poisons this PTY before returning.
	return nil
}

