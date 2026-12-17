package main

import (
	"runtime"
)

const (
	zmodemModeNative = "native"
	zmodemModeLegacy = "legacy"
)

// Windows 固定使用 Rust 原生引擎；其他平台在提供 sidecar 时同样启用。
// 旧版本保存的 zmodemTransferMode 仅作为历史数据，不再影响运行策略。
func resolveZmodemTransferMode(_ string) string {
	if runtime.GOOS == "windows" || nativeZmodemDesktopSidecarPath() != "" {
		return zmodemModeNative
	}
	return zmodemModeLegacy
}

func (a *App) currentZmodemTransferMode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.zmodemTransferMode
}

func (a *App) nativeZmodemPreferred() bool {
	return a.currentZmodemTransferMode() == zmodemModeNative
}
