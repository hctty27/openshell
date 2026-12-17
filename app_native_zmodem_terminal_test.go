package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hctty27/openshell/internal/apperror"
	"github.com/hctty27/openshell/internal/domain"
)

func TestNativeZmodemInteractiveDesktopUsesFixedPlatformPolicy(t *testing.T) {
	t.Setenv("OPENSHELL_NATIVE_ZMODEM_SIDECAR", "")
	a, err := newApp(filepath.Join(t.TempDir(), "state.db"), &vault{m: map[string]string{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.shutdown(context.Background())

	wantEnabled := runtime.GOOS == "windows"
	if got := a.nativeZmodemPreferred(); got != wantEnabled {
		t.Fatalf("native transfer enabled=%v; want %v on %s", got, wantEnabled, runtime.GOOS)
	}
	if err := a.SavePreference("zmodemTransferMode", "legacy"); err == nil {
		t.Fatal("obsolete compatibility preference should be rejected")
	}
	if got := a.nativeZmodemPreferred(); got != wantEnabled {
		t.Fatalf("obsolete preference changed fixed platform policy to %v", got)
	}

	ref := domain.ConnectionRef{TabID: "tab", SessionID: "test", Generation: 1}
	status := a.NativeZmodemInteractiveReadiness(ref)
	if !wantEnabled {
		if status.Ready || status.Code != "disabled" {
			t.Fatalf("native transfer unexpectedly enabled outside supported platform: %+v", status)
		}
		if err := a.StartNativeZmodemInteractiveTransfer(ref, "upload", "source", ""); err == nil {
			t.Fatal("unsupported platform accepted a native transfer")
		}
		if err := a.CancelNativeZmodemInteractiveTransfer(ref); err == nil {
			t.Fatal("unsupported platform allowed native cancellation")
		}
		if _, err := a.NativeZmodemChooseUploadFile(); err == nil {
			t.Fatal("unsupported platform exposed the native file chooser")
		}
		if _, err := a.NativeZmodemChooseUploadFiles("s", "n"); err == nil {
			t.Fatal("unsupported platform exposed multi-file upload chooser")
		}
		if _, err := a.NativeZmodemChooseDownloadDir("s", "n"); err == nil {
			t.Fatal("unsupported platform exposed download dir chooser")
		}
		if err := a.StartZmodemTransfer(ref, 1, "upload", []string{"/tmp/x"}); err == nil {
			t.Fatal("unsupported platform accepted StartZmodemTransfer")
		}
		if err := a.TriggerZmodemUpload(ref, []string{"/tmp/x"}); err == nil {
			t.Fatal("unsupported platform accepted TriggerZmodemUpload")
		}
		if err := a.ResetNativeZmodemTerminal(ref); err == nil {
			t.Fatal("unsupported platform accepted ResetNativeZmodemTerminal")
		}
	} else if status.Code == "disabled" {
		t.Fatalf("Windows native transfer was disabled: %+v", status)
	}
}

func TestNativeZmodemInteractiveDesktopRequiresExactActiveTerminal(t *testing.T) {
	executable, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENSHELL_NATIVE_ZMODEM_SIDECAR", executable)
	a, err := newApp(filepath.Join(t.TempDir(), "state.db"), &vault{m: map[string]string{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.shutdown(context.Background())
	if !a.nativeZmodemPreferred() {
		t.Fatal("explicit native sidecar did not enable the native test path")
	}
	ref := domain.ConnectionRef{TabID: "missing", SessionID: "missing", Generation: 1}
	status := a.NativeZmodemInteractiveReadiness(ref)
	if status.Ready || status.Code != "no_connection" {
		t.Fatalf("missing SSH terminal unexpectedly ready: %+v", status)
	}
	if err := a.StartNativeZmodemInteractiveTransfer(ref, "download", t.TempDir(), "/tmp/missing"); err == nil {
		t.Fatal("missing SSH terminal accepted a transfer")
	}
	if err := a.CancelNativeZmodemInteractiveTransfer(ref); err == nil {
		t.Fatal("no active native transfer to cancel")
	}

	const fake = "chosen-native-test.txt"
	a.pickNativeZmodemFile = func() (string, error) { return fake, nil }
	path, err := a.NativeZmodemChooseUploadFile()
	if err != nil || path != fake {
		t.Fatalf("native file chooser returned %q: %v", path, err)
	}
}

func TestZmodemPreferencesRoundTripAndValidation(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.db")
	a, err := newApp(statePath, &vault{m: map[string]string{}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	st, err := a.State()
	if err != nil {
		t.Fatal(err)
	}
	if st.ZmodemDownloadMode != "ask" || st.ZmodemConflictPolicy != "rename" ||
		st.ZmodemAutoClose || st.TerminalDropAction != "zmodem" {
		t.Fatalf("unexpected ZMODEM defaults: %+v", st)
	}
	if got := a.zmodemConflictPolicy(); got != "rename" {
		t.Fatalf("zmodemConflictPolicy() = %q, want rename", got)
	}

	for _, tc := range []struct {
		key   string
		value string
	}{
		{"zmodemDownloadMode", "auto"},
		{"zmodemConflictPolicy", "overwrite"},
		{"zmodemAutoClose", "true"},
		{"terminalDropAction", "sftp"},
	} {
		if err := a.SavePreference(tc.key, tc.value); err != nil {
			t.Fatalf("SavePreference(%q, %q) failed: %v", tc.key, tc.value, err)
		}
	}
	if got := a.zmodemConflictPolicy(); got != "overwrite" {
		t.Fatalf("zmodemConflictPolicy() after update = %q, want overwrite", got)
	}

	if err := a.SavePreference("zmodemConflictPolicy", "skip"); err != nil {
		t.Fatalf("SavePreference skip failed: %v", err)
	}
	a.shutdown(context.Background())

	a, err = newApp(statePath, &vault{m: map[string]string{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.shutdown(context.Background())

	st, err = a.State()
	if err != nil {
		t.Fatal(err)
	}
	if st.ZmodemDownloadMode != "auto" || st.ZmodemConflictPolicy != "skip" ||
		!st.ZmodemAutoClose || st.TerminalDropAction != "sftp" {
		t.Fatalf("ZMODEM preferences did not persist across restart: %+v", st)
	}

	for _, bad := range []struct {
		key   string
		value string
	}{
		{"zmodemDownloadMode", "prompt"},
		{"zmodemConflictPolicy", "backup"},
		{"zmodemAutoClose", "yes"},
		{"terminalDropAction", "copy"},
	} {
		if err := a.SavePreference(bad.key, bad.value); err == nil {
			t.Fatalf("expected error for invalid preference %s=%s", bad.key, bad.value)
		}
	}
}

func TestZmodemNativeDialogsAndSessionDirMemory(t *testing.T) {
	executable, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENSHELL_NATIVE_ZMODEM_SIDECAR", executable)

	a, err := newApp(filepath.Join(t.TempDir(), "state.db"), &vault{m: map[string]string{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.shutdown(context.Background())

	first, err := a.SaveSession(SaveSessionRequest{Session: domain.Session{
		Name: "Prod-Web", Host: "10.0.0.1", Port: 22, Username: "ops", AuthType: "password",
	}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.SaveSession(SaveSessionRequest{Session: domain.Session{
		Name: "Stage-DB", Host: "10.0.0.2", Port: 22, Username: "ops", AuthType: "password",
	}})
	if err != nil {
		t.Fatal(err)
	}

	defaultDir := t.TempDir()
	uploadDir := t.TempDir()
	downloadDir := t.TempDir()
	if err := a.SetTransferDefaultLocalDir(defaultDir); err != nil {
		t.Fatal(err)
	}

	fileA := filepath.Join(uploadDir, "a.bin")
	fileB := filepath.Join(uploadDir, "b.bin")
	if err := os.WriteFile(fileA, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}

	var seenDir, seenTitle string
	a.pickNativeZmodemFiles = func(dir, title string) ([]string, error) {
		seenDir, seenTitle = dir, title
		return []string{fileA, fileB}, nil
	}
	picked, err := a.NativeZmodemChooseUploadFiles(first.ID, first.Name)
	if err != nil {
		t.Fatalf("NativeZmodemChooseUploadFiles failed: %v", err)
	}
	if len(picked) != 2 || seenDir != defaultDir || !strings.Contains(seenTitle, first.Name) {
		t.Fatalf("upload picker got (%v, dir=%q, title=%q)", picked, seenDir, seenTitle)
	}
	if got, err := a.GetTransferLocalDir(first.ID); err != nil || got != uploadDir {
		t.Fatalf("first session local dir = %q (err=%v), want %q", got, err, uploadDir)
	}
	if got, err := a.GetTransferLocalDir(second.ID); err != nil || got != defaultDir {
		t.Fatalf("second session local dir = %q (err=%v), want %q", got, err, defaultDir)
	}

	// Cancel selection returns nil and preserves saved dir.
	a.pickNativeZmodemFiles = func(dir, title string) ([]string, error) { return nil, nil }
	canceled, err := a.NativeZmodemChooseUploadFiles(first.ID, first.Name)
	if err != nil || len(canceled) != 0 {
		t.Fatalf("canceled upload picker = (%v, %v), want empty nil", canceled, err)
	}
	if got, _ := a.GetTransferLocalDir(first.ID); got != uploadDir {
		t.Fatalf("canceled picker altered session dir to %q", got)
	}

	// Download picker starts from remembered uploadDir and updates to downloadDir.
	a.pickZmodemDownloadDir = func(dir, title string) (string, error) {
		seenDir, seenTitle = dir, title
		return downloadDir, nil
	}
	chosenDir, err := a.NativeZmodemChooseDownloadDir(first.ID, first.Name)
	if err != nil {
		t.Fatalf("NativeZmodemChooseDownloadDir failed: %v", err)
	}
	if chosenDir != downloadDir || seenDir != uploadDir || !strings.Contains(seenTitle, first.Name) {
		t.Fatalf("download picker got (%q, init=%q, title=%q)", chosenDir, seenDir, seenTitle)
	}
	if got, _ := a.GetTransferLocalDir(first.ID); got != downloadDir {
		t.Fatalf("first session dir after download pick = %q, want %q", got, downloadDir)
	}

	// Cancel download picker returns empty string without error.
	a.pickZmodemDownloadDir = func(dir, title string) (string, error) { return "", nil }
	if empty, err := a.NativeZmodemChooseDownloadDir(first.ID, first.Name); err != nil || empty != "" {
		t.Fatalf("canceled download picker = (%q, %v), want empty", empty, err)
	}

	// Regular file path chosen as download folder is rejected.
	a.pickZmodemDownloadDir = func(dir, title string) (string, error) { return fileA, nil }
	if _, err := a.NativeZmodemChooseDownloadDir(first.ID, first.Name); err == nil {
		t.Fatal("expected rejection when download folder is a regular file")
	}

	// Nonexistent download folder is rejected on all platforms.
	missingDir := filepath.Join(t.TempDir(), "missing-subdir")
	a.pickZmodemDownloadDir = func(dir, title string) (string, error) { return missingDir, nil }
	if _, err := a.NativeZmodemChooseDownloadDir(first.ID, first.Name); err == nil {
		t.Fatal("expected rejection for nonexistent download folder")
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		readOnlyDir := filepath.Join(t.TempDir(), "ro")
		if err := os.Mkdir(readOnlyDir, 0o500); err != nil {
			t.Fatal(err)
		}
		a.pickZmodemDownloadDir = func(dir, title string) (string, error) { return readOnlyDir, nil }
		if _, err := a.NativeZmodemChooseDownloadDir(first.ID, first.Name); err == nil {
			t.Fatal("expected rejection for unwritable download folder")
		}
	}
}

func TestOpenLocalPathValidation(t *testing.T) {
	a, err := newApp(filepath.Join(t.TempDir(), "state.db"), &vault{m: map[string]string{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.shutdown(context.Background())

	missing := filepath.Join(t.TempDir(), "does-not-exist.txt")
	for _, p := range []string{"", "   ", "relative/path.txt", missing} {
		err := a.OpenLocalPath(p)
		if err == nil {
			t.Fatalf("OpenLocalPath(%q) succeeded, want error", p)
		}
		var appErr *apperror.Error
		if !errors.As(err, &appErr) || appErr.Code != "zmodemPathNotFound" {
			t.Fatalf("OpenLocalPath(%q) err = %v, want code zmodemPathNotFound", p, err)
		}
	}
}

func TestZmodemTransferEntrypointsValidation(t *testing.T) {
	executable, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENSHELL_NATIVE_ZMODEM_SIDECAR", executable)

	a, err := newApp(filepath.Join(t.TempDir(), "state.db"), &vault{m: map[string]string{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.shutdown(context.Background())

	dirA := t.TempDir()
	dirB := t.TempDir()
	fileA := filepath.Join(dirA, "sample.txt")
	if err := os.WriteFile(fileA, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	ref := domain.ConnectionRef{TabID: "missing", SessionID: "missing", Generation: 1}
	if err := a.ResetNativeZmodemTerminal(ref); err == nil {
		t.Fatal("ResetNativeZmodemTerminal succeeded on missing connection")
	}
	if err := a.TriggerZmodemUpload(ref, nil); err == nil {
		t.Fatal("TriggerZmodemUpload accepted empty paths")
	}
	if err := a.TriggerZmodemUpload(ref, []string{"relative.txt"}); err == nil {
		t.Fatal("TriggerZmodemUpload accepted relative path")
	}
	if err := a.TriggerZmodemUpload(ref, []string{fileA}); err == nil {
		t.Fatal("TriggerZmodemUpload succeeded on missing connection")
	}
	if err := a.StartZmodemTransfer(ref, 0, "upload", []string{fileA}); err == nil {
		t.Fatal("StartZmodemTransfer accepted zero selectionID")
	}
	if err := a.StartZmodemTransfer(ref, 1, "bad", []string{fileA}); err == nil {
		t.Fatal("StartZmodemTransfer accepted invalid direction")
	}
	if err := a.StartZmodemTransfer(ref, 1, "download", []string{dirA, dirB}); err == nil {
		t.Fatal("StartZmodemTransfer accepted multiple download folders")
	}
	if err := a.StartZmodemTransfer(ref, 1, "upload", nil); err == nil {
		t.Fatal("StartZmodemTransfer accepted empty upload list")
	}
}
