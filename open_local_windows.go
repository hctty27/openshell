//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/hctty27/openshell/internal/apperror"
)

// OpenLocalPath opens a downloaded folder or highlights a downloaded file in
// Windows File Explorer.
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
	if info.IsDir() {
		cmd = exec.Command("explorer.exe", clean)
	} else {
		cmd = exec.Command("explorer.exe", "/select,"+clean)
	}
	if err := cmd.Start(); err != nil {
		return apperror.Wrap("zmodemOpenPathFailed", err, nil)
	}
	return nil
}
