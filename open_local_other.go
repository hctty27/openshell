//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/hctty27/openshell/internal/apperror"
)

// OpenLocalPath opens a downloaded folder or reveals a file in the system file manager.
func (a *App) OpenLocalPath(path string) error {
	if strings.TrimSpace(path) == "" || !filepath.IsAbs(path) {
		return apperror.New("zmodemPathNotFound", nil)
	}
	clean := filepath.Clean(path)
	info, err := os.Stat(clean)
	if err != nil {
		return apperror.Wrap("zmodemPathNotFound", err, nil)
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if info.IsDir() {
			cmd = exec.Command("open", clean)
		} else {
			cmd = exec.Command("open", "-R", clean)
		}
	default:
		target := clean
		if !info.IsDir() {
			target = filepath.Dir(clean)
		}
		cmd = exec.Command("xdg-open", target)
	}
	if err := cmd.Start(); err != nil {
		return apperror.Wrap("zmodemOpenPathFailed", err, nil)
	}
	return nil
}
