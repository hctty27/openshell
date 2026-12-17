//go:build windows || bindings

package main

import (
	"embed"
	"os"
	"path/filepath"
	"github.com/hctty27/openshell/internal/branding"
	"github.com/wailsapp/wails/v3/pkg/application"
  "github.com/wailsapp/wails/v3/pkg/events"
  "context"
	"log"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
    // Prefer checked-in release helper binaries next to the application.
    if executable, err := os.Executable(); err == nil {
        helperDir := filepath.Join(filepath.Dir(executable), "zmodem")
        hasFile := func(name string) bool {
            info, err := os.Stat(filepath.Join(helperDir, name))
            return err == nil && info.Mode().IsRegular()
        }
        launchers := hasFile("rz.exe") && hasFile("sz.exe")
        rust := hasFile(filepath.Join("native", "zmodem-sidecar.exe"))
        if launchers && rust {
            _ = os.Setenv("PATH", helperDir+string(os.PathListSeparator)+os.Getenv("PATH"))
        }
    }
    cacheRoot, err := os.UserCacheDir()
    if err != nil { log.Fatal("无法获取 OpenShell 缓存目录：", err) }
    webviewDataDir := sharedWebviewUserDataPath(cacheRoot)
    if err := os.MkdirAll(webviewDataDir, 0o700); err != nil {
      log.Fatal("无法创建 WebView2 用户数据目录：", err)
    }

    service, err := NewApp()
    if err != nil { log.Fatal("无法初始化应用：", err) }
    ctx, cancel := context.WithCancel(context.Background())
    service.startup(ctx)
    desktop := application.New(application.Options{
      Name: branding.Name,
      Windows: application.WindowsOptions{
        // Share one WebView2 profile across versioned portable EXEs and the installer build.
        WebviewUserDataPath: webviewDataDir,
      },
      Services: []application.Service{application.NewService(service)},
      Assets: application.AssetOptions{Handler: application.BundledAssetFileServer(assets)},
      ShouldQuit: func() bool { return !service.beforeClose(ctx) },
      OnShutdown: func() { cancel(); service.shutdown(ctx) },
    })
    service.emit = func(name string, payload any) { desktop.Event.Emit(name, payload) }
    service.quit = desktop.Quit
    service.pickBackupRead = func() (string, error) {
      return desktop.Dialog.OpenFile().SetTitle(service.dialogTitle("Import OpenShell session backup", "导入 OpenShell 会话备份")).
        AddFilter("OpenShell backup (*.json)", "*.json").PromptForSingleSelection()
    }
    service.pickBackupWrite = func() (string, error) {
      return desktop.Dialog.SaveFile().
        SetFilename("openshell-sessions.json").AddFilter("OpenShell backup (*.json)", "*.json").PromptForSingleSelection()
    }
    service.pickImport = func() (string, error) {
      return desktop.Dialog.OpenFile().SetTitle(service.dialogTitle("Import Xshell sessions", "导入 Xshell 会话")).
        AddFilter("Xshell sessions (*.xts;*.xsh)", "*.xts;*.xsh").PromptForSingleSelection()
    }
    service.pickKey = func() (string, error) {
      return desktop.Dialog.OpenFile().SetTitle(service.dialogTitle("Choose SSH private key", "选择 SSH 私钥")).PromptForSingleSelection()
    }
    service.pickNativeZmodemFile = func() (string, error) {
      return desktop.Dialog.OpenFile().SetTitle(service.dialogTitle("Select file for experimental native ZMODEM upload", "选择原生 ZMODEM 上传文件")).PromptForSingleSelection()
    }
    service.pickAIUploadFile = func() (string, error) {
      return desktop.Dialog.OpenFile().SetTitle(service.dialogTitle("Select one local file for AI upload", "选择 AI 上传的单个本地文件")).PromptForSingleSelection()
    }
    service.pickDirectory = func() (string, error) {
      return desktop.Dialog.OpenFile().SetTitle(service.dialogTitle("Select local folder", "选择本地文件夹")).
        CanChooseDirectories(true).CanChooseFiles(false).PromptForSingleSelection()
    }
    window := desktop.Window.NewWithOptions(application.WebviewWindowOptions{
      Name: "main", Title: branding.Name, Width: 1440, Height: 900,
      MinWidth: 1000, MinHeight: 640, Frameless: true, EnableFileDrop: true,
      BackgroundColour: application.NewRGB(11,16,23),
      Windows: application.WindowsWindow{
        NonClientRegionSupport: true,
        // Composition hosting keeps Windows IME candidate windows correctly anchored after Alt+Tab.
        WebView2CompositionHosting: true,
      },
    })
    service.pickNativeZmodemFiles = func(dir, title string) ([]string, error) {
      d := desktop.Dialog.OpenFile().AttachToWindow(window).SetTitle(title)
      if dir != "" {
        d.SetDirectory(dir)
      }
      return d.PromptForMultipleSelection()
    }
    service.pickZmodemDownloadDir = func(dir, title string) (string, error) {
      d := desktop.Dialog.OpenFile().AttachToWindow(window).SetTitle(title).
        CanChooseDirectories(true).CanChooseFiles(false).CanCreateDirectories(true)
      if dir != "" {
        d.SetDirectory(dir)
      }
      return d.PromptForSingleSelection()
    }
    // A WindowClosing hook must cancel the native close before WebView2 is destroyed.
    // ShouldQuit alone runs too late for the frontend to display its confirmation.
    window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
      if service.beforeClose(ctx) {
        event.Cancel()
      }
    })
    // The native HWND is created during Run, so install hit testing after runtime initialization on the UI thread.
    window.OnWindowEvent(events.Common.WindowRuntimeReady, func(event *application.WindowEvent) {
      application.InvokeSync(func() {
        if err := installCornerOnlyResize(window.NativeWindow()); err != nil {
          log.Printf("无法启用窗口仅四角缩放：%v", err)
        }
      })
    })
    window.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
      details := event.Context().DropTargetDetails()
      if details == nil { return }
      desktop.Event.Emit("app:files-dropped", map[string]any{
        "x": details.X, "y": details.Y, "paths": event.Context().DroppedFiles(),
      })
    })
    if err := desktop.Run(); err != nil { log.Fatal(err) }
}
