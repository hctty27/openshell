package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/hctty27/openshell/internal/apperror"
	"github.com/hctty27/openshell/internal/domain"
	sshclient "github.com/hctty27/openshell/internal/ssh"
)

// Each native transfer receives an increasing generation within the app process.
// Event listeners can discard late start/end callbacks from older tasks.
var nativeZmodemTransferSequence atomic.Uint64

func nativeZmodemDesktopSidecarPath() string {
	if explicit := os.Getenv("OPENSHELL_NATIVE_ZMODEM_SIDECAR"); explicit != "" {
		return explicit
	}
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(filepath.Dir(executable), "zmodem", "native", "zmodem-sidecar.exe")
	}
	candidate := filepath.Join(filepath.Dir(executable), "zmodem", "native", "zmodem-sidecar")
	if info, statErr := os.Stat(candidate); statErr == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
		return candidate
	}
	return ""
}

// Readiness never authorizes a transfer; the actual start rechecks the live SSH generation.
func (a *App) NativeZmodemInteractiveReadiness(ref domain.ConnectionRef) sshclient.NativeZmodemExperimentReadiness {
	if !a.nativeZmodemPreferred() {
		return sshclient.NativeZmodemExperimentReadiness{
			Code: "disabled", Message: apperror.New("zmodemDisabledOnPlatform", nil).Error(),
		}
	}
	return a.ssh.NativeZmodemExperimentalReadiness(ref, nativeZmodemDesktopSidecarPath(), true)
}

// One SSH PTY lease, one sidecar process, one file and one UI task.
// The old batch event name is temporarily retained for frontend event compatibility.
func (a *App) StartNativeZmodemInteractiveTransfer(
	ref domain.ConnectionRef, direction, localPath, remotePath string,
) (err error) {
	if direction != "upload" && direction != "upload-overwrite" && direction != "download" {
		return apperror.New("zmodemUnsupportedDirection", nil)
	}
	isUpload := direction != "download"
	displayDirection := "download"
	if isUpload { displayDirection = "upload" }
	if localPath == "" || strings.ContainsAny(localPath, "\r\n") {
		return apperror.New("zmodemChooseLocalTarget", nil)
	}
	if direction == "download" && (remotePath == "" || strings.ContainsAny(remotePath, "\r\n")) {
		return apperror.New("zmodemSingleRemoteFile", nil)
	}
	if status := a.NativeZmodemInteractiveReadiness(ref); !status.Ready {
		return errors.New(status.Message)
	}
	if direction == "download" {
		if err := nativeZmodemCheckLocalDirectory(localPath); err != nil { return err }
	}

	id := domain.NewID()
	sequence := nativeZmodemTransferSequence.Add(1)
	name := filepath.Base(localPath)
	file := map[string]any{"name": name}
	if isUpload {
		if info, statErr := os.Stat(localPath); statErr == nil && info.Mode().IsRegular() {
			file["total"] = info.Size()
		}
	} else {
		name = filepath.Base(remotePath)
		file["name"] = name
	}

	started := false
	var declined atomic.Int32
	defer func() {
		if !started {
			// The manager rejected this task before obtaining SSH ownership.
			// The caller receives the error without any spurious task events.
			return
		}
		payload := map[string]any{"ref": ref, "id": id, "sequence": sequence, "direction": displayDirection, "active": false}
		terminalSafe := a.NativeZmodemInteractiveReadiness(ref).Ready
		payload["terminalSafe"] = terminalSafe
		if err == nil && declined.Load() > 0 {
			// Also return it, so the caller shows a notification and not
			// only a row in the transfer center.
			err = apperror.New("zmodemRemoteDeclined", nil)
		}
		if err != nil {
			payload["error"] = err.Error()
			// An interrupted but unverified SSH session is a failure that
			// needs reconnection, not a completed user cancellation.
			payload["cancelled"] = terminalSafe && errors.Is(err, context.Canceled)
		}
		a.emit("ssh:native-zmodem-batch", payload)
	}()

	ctx := sshclient.WithNativeZmodemFileObserver(a.ctx, func(event sshclient.NativeZmodemFileProgress) {
		if event.Kind == "declined" {
			declined.Add(1)
		}
		if event.Index != 0 {
			return // Never surface a second file for a single-file transfer.
		}
		a.emit("ssh:native-zmodem-file", map[string]any{
			"ref": ref, "batchId": id, "kind": event.Kind,
			"index": 0, "name": event.Name,
			"total": event.Total, "processed": event.Processed,
		})
	})
	ctx = sshclient.WithNativeZmodemAcceptedObserver(ctx, func() {
		started = true
		a.emit("ssh:native-zmodem-batch", map[string]any{
			"ref": ref, "id": id, "sequence": sequence, "direction": displayDirection, "active": true,
			"overwrite": direction == "upload-overwrite",
			"files": []map[string]any{file},
		})
	})
	return a.ssh.RunExperimentalNativeTerminalTransferWithProgress(
		ctx, ref, nativeZmodemDesktopSidecarPath(), direction, localPath, remotePath,
		func(processed, total uint64) {
			a.emit("ssh:native-zmodem-progress", map[string]any{
				"ref": ref, "batchId": id, "direction": displayDirection,
				"processed": processed, "total": total,
			})
		},
	)
}

// StartZmodemTransfer consumes a remote-initiated ZMODEM protocol session and
// transfers one or many files using protocol-level recovery and configured conflict policy.
func (a *App) StartZmodemTransfer(
	ref domain.ConnectionRef, selectionID uint64, direction string, localPaths []string,
) (err error) {
	if !a.nativeZmodemPreferred() {
		return apperror.New("zmodemDisabledOnPlatform", nil)
	}
	if len(localPaths) == 0 {
		return apperror.New("zmodemChooseLocalTarget", nil)
	}
	for _, p := range localPaths {
		if p == "" || strings.ContainsAny(p, "\r\n") {
			return apperror.New("zmodemChooseLocalTarget", nil)
		}
	}
	expected, err := a.ssh.PassiveZmodemSelection(ref, selectionID)
	if err != nil {
		return err
	}
	if expected != direction {
		return apperror.New("zmodemDirectionMismatch", nil)
	}

	var localDir string
	filesPayload := make([]map[string]any, 0, len(localPaths))
	if direction == "download" {
		if len(localPaths) != 1 {
			return apperror.New("zmodemChooseLocalTarget", nil)
		}
		if err := nativeZmodemCheckLocalDirectory(localPaths[0]); err != nil {
			return err
		}
		localDir = filepath.Clean(localPaths[0])
	} else {
		for _, p := range localPaths {
			file := map[string]any{"name": filepath.Base(p)}
			if info, statErr := os.Stat(p); statErr == nil && info.Mode().IsRegular() {
				file["total"] = info.Size()
			}
			filesPayload = append(filesPayload, file)
		}
	}

	id := domain.NewID()
	sequence := nativeZmodemTransferSequence.Add(1)
	started := false
	terminalSafe := false
	var declinedCount atomic.Int32
	var completedCount atomic.Int32
	var skippedCount atomic.Int32
	var pathMu sync.Mutex
	lastSavedPath := ""

	defer func() {
		if !started {
			return
		}
		declined := declinedCount.Load()
		completed := completedCount.Load()
		skipped := skippedCount.Load()
		pathMu.Lock()
		saved := lastSavedPath
		pathMu.Unlock()

		payload := map[string]any{
			"ref":           ref,
			"id":            id,
			"sequence":      sequence,
			"direction":     direction,
			"active":        false,
			"terminalSafe":  terminalSafe,
			"declinedCount": declined,
			"skippedCount":  skipped,
		}
		if localDir != "" {
			payload["localDir"] = localDir
		}
		if saved != "" {
			payload["lastSavedPath"] = saved
		}
		transferred := err == nil
		if err == nil && direction == "upload" && completed == 0 && declined > 0 {
			err = apperror.New("zmodemRemoteDeclined", nil)
		}
		if err != nil {
			payload["error"] = err.Error()
			payload["cancelled"] = terminalSafe && errors.Is(err, context.Canceled)
		}
		a.emit("ssh:native-zmodem-batch", payload)
		if transferred && !terminalSafe {
			a.emit("ssh:native-zmodem-unsupported", map[string]any{
				"ref":   ref,
				"error": apperror.New("zmodemCompletedShellUnverified", nil).Error(),
			})
		}
	}()

	ctx := sshclient.WithNativeZmodemFileObserver(a.ctx, func(event sshclient.NativeZmodemFileProgress) {
		switch event.Kind {
		case "declined":
			declinedCount.Add(1)
		case "completed":
			completedCount.Add(1)
		case "skipped":
			skippedCount.Add(1)
		}
		if event.Index < 0 {
			return
		}
		ev := map[string]any{
			"ref":       ref,
			"batchId":   id,
			"kind":      event.Kind,
			"index":     event.Index,
			"name":      event.Name,
			"total":     event.Total,
			"processed": event.Processed,
		}
		if event.Kind == "saved" && localDir != "" && event.Name != "" {
			savedPath := filepath.Join(localDir, event.Name)
			pathMu.Lock()
			lastSavedPath = savedPath
			pathMu.Unlock()
			ev["savedPath"] = savedPath
		}
		a.emit("ssh:native-zmodem-file", ev)
	})
	ctx = sshclient.WithNativeZmodemAcceptedObserver(ctx, func() {
		started = true
		payload := map[string]any{
			"ref":       ref,
			"id":        id,
			"sequence":  sequence,
			"direction": direction,
			"active":    true,
			"files":     filesPayload,
		}
		if localDir != "" {
			payload["localDir"] = localDir
		}
		a.emit("ssh:native-zmodem-batch", payload)
	})

	terminalSafe, err = a.ssh.RunZmodemTransfer(
		ctx, ref, selectionID, nativeZmodemDesktopSidecarPath(), direction, localPaths, a.zmodemConflictPolicy(),
		func(processed, total uint64) {
			a.emit("ssh:native-zmodem-progress", map[string]any{
				"ref":       ref,
				"batchId":   id,
				"direction": direction,
				"processed": processed,
				"total":     total,
			})
		},
	)
	return err
}

// StartNativeZmodemPassiveTransfer consumes a single-path remote-initiated ZMODEM
// session via StartZmodemTransfer.
func (a *App) StartNativeZmodemPassiveTransfer(
	ref domain.ConnectionRef, selectionID uint64, direction, localPath string,
) error {
	return a.StartZmodemTransfer(ref, selectionID, direction, []string{localPath})
}

// TriggerZmodemUpload queues files for ZMODEM upload on the active terminal.
func (a *App) TriggerZmodemUpload(ref domain.ConnectionRef, localPaths []string) error {
	if !a.nativeZmodemPreferred() {
		return apperror.New("zmodemDisabledOnPlatform", nil)
	}
	selectionID, err := a.ssh.QueueZmodemUpload(ref, localPaths)
	if err != nil {
		return err
	}
	if ref.SessionID != "" && len(localPaths) > 0 {
		_ = a.SaveTransferLocalDir(ref.SessionID, filepath.Dir(localPaths[0]))
	}
	if selectionID > 0 {
		pathsCopy := append([]string(nil), localPaths...)
		go func() {
			if startErr := a.StartZmodemTransfer(ref, selectionID, "upload", pathsCopy); startErr != nil {
				_ = a.ssh.ReleaseNativeZmodemSelection(ref, selectionID)
				a.emit("ssh:native-zmodem-command-error", map[string]any{
					"ref":   ref,
					"error": startErr.Error(),
				})
			}
		}()
	}
	return nil
}

// ResetNativeZmodemTerminal recovers a wedged ZMODEM terminal without reconnecting SSH.
func (a *App) ResetNativeZmodemTerminal(ref domain.ConnectionRef) error {
	return a.ssh.ResetNativeZmodemTerminal(ref)
}

// CancelNativeZmodemSelection closes only a pending picker reservation.
// A task already admitted to the native coordinator is never interrupted.
func (a *App) CancelNativeZmodemSelection(ref domain.ConnectionRef, selectionID uint64) error {
	if !a.ssh.ReleaseNativeZmodemSelection(ref, selectionID) {
		return apperror.New("zmodemSelectionExpired", nil)
	}
	return nil
}

// CheckNativeZmodemLocalDirectory runs when the user confirms a download
// folder in the picker, before any SSH ownership is taken: an unwritable
// folder is reported in the picker instead of failing after takeover.
func (a *App) CheckNativeZmodemLocalDirectory(path string) error {
	return nativeZmodemCheckLocalDirectory(path)
}

func nativeZmodemCheckLocalDirectory(path string) error {
	if path == "" || strings.ContainsAny(path, "\r\n") {
		return apperror.New("zmodemChooseLocalTarget", nil)
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return apperror.Wrap("zmodemLocalDirectoryNotWritable", err, map[string]any{"path": path})
	}
	probe, err := os.CreateTemp(path, ".openshell-zmodem-check-*")
	if err != nil {
		return apperror.Wrap("zmodemLocalDirectoryNotWritable", err, map[string]any{"path": path})
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return nil
}

// CheckNativeZmodemRemote runs before the file picker opens. It checks in the
// remote shell that an sz source is an existing, readable regular file, or
// that the rz target directory is writable, so the user is not asked to pick
// a file for a transfer that cannot work.
func (a *App) CheckNativeZmodemRemote(ref domain.ConnectionRef, selectionID uint64, direction, remotePath string) error {
	if !a.nativeZmodemPreferred() {
		return apperror.New("zmodemDisabledOnPlatform", nil)
	}
	return a.ssh.CheckNativeZmodemRemote(a.ctx, ref, selectionID, direction, remotePath)
}

func (a *App) CancelNativeZmodemInteractiveTransfer(ref domain.ConnectionRef) error {
	if !a.ssh.CancelExperimentalNativeTerminalTransfer(ref) {
		return apperror.New("zmodemNothingToCancel", nil)
	}
	return nil
}

func (a *App) zmodemDialogInitialDir(sessionID string) string {
	if sessionID != "" {
		if dir, err := a.GetTransferLocalDir(sessionID); err == nil && dir != "" {
			return dir
		}
	}
	if dir, err := a.GetTransferDefaultLocalDir(); err == nil && dir != "" {
		return dir
	}
	return ""
}

func (a *App) NativeZmodemChooseUploadFile() (string, error) {
	if !a.nativeZmodemPreferred() {
		return "", apperror.New("zmodemDisabledOnPlatform", nil)
	}
	if a.pickNativeZmodemFile == nil {
		return "", apperror.New("fileDialogUnavailable", nil)
	}
	return a.pickNativeZmodemFile()
}

// NativeZmodemChooseUploadFiles opens the native OS multi-file picker, remembering the per-session directory.
func (a *App) NativeZmodemChooseUploadFiles(sessionID, sessionName string) ([]string, error) {
	if !a.nativeZmodemPreferred() {
		return nil, apperror.New("zmodemDisabledOnPlatform", nil)
	}
	if a.pickNativeZmodemFiles == nil {
		return nil, apperror.New("fileDialogUnavailable", nil)
	}
	title := a.dialogTitle("Select files to send via ZMODEM", "选择要通过 ZMODEM 发送的文件")
	if trimmed := strings.TrimSpace(sessionName); trimmed != "" {
		title += " - " + trimmed
	}
	paths, err := a.pickNativeZmodemFiles(a.zmodemDialogInitialDir(sessionID), title)
	if err != nil {
		return nil, err
	}
	cleaned := make([]string, 0, len(paths))
	for _, p := range paths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return nil, nil
	}
	if sessionID != "" {
		_ = a.SaveTransferLocalDir(sessionID, filepath.Dir(cleaned[0]))
	}
	return cleaned, nil
}

// NativeZmodemChooseDownloadDir opens the native OS folder picker, verifies writability, and remembers the session directory.
func (a *App) NativeZmodemChooseDownloadDir(sessionID, sessionName string) (string, error) {
	if !a.nativeZmodemPreferred() {
		return "", apperror.New("zmodemDisabledOnPlatform", nil)
	}
	if a.pickZmodemDownloadDir == nil {
		return "", apperror.New("fileDialogUnavailable", nil)
	}
	title := a.dialogTitle("Select folder to save ZMODEM files", "选择 ZMODEM 文件保存目录")
	if trimmed := strings.TrimSpace(sessionName); trimmed != "" {
		title += " - " + trimmed
	}
	dir, err := a.pickZmodemDownloadDir(a.zmodemDialogInitialDir(sessionID), title)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(dir) == "" {
		return "", nil
	}
	if err := nativeZmodemCheckLocalDirectory(dir); err != nil {
		return "", err
	}
	if sessionID != "" {
		_ = a.SaveTransferLocalDir(sessionID, dir)
	}
	return dir, nil
}
