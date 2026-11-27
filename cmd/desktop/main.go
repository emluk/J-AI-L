// Command desktop is the Agent Workspace desktop application (Wails).
//
// This file is the only part of the desktop that links the webview; all
// logic lives in internal/controller and is testable without it.
package main

import (
	"context"
	_ "embed"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"agentws/internal/controller"
	"agentws/internal/secrets"
	"agentws/internal/ui"
)

//go:embed appicon.png
var appIcon []byte

// wailsUI implements controller.UI on top of the Wails runtime.
type wailsUI struct{ ctx context.Context }

func (u *wailsUI) Emit(name string, data any) { runtime.EventsEmit(u.ctx, name, data) }

func (u *wailsUI) OpenDirectory(title string) (string, error) {
	return runtime.OpenDirectoryDialog(u.ctx, runtime.OpenDialogOptions{Title: title})
}

func (u *wailsUI) OpenFiles(title string) ([]string, error) {
	return runtime.OpenMultipleFilesDialog(u.ctx, runtime.OpenDialogOptions{Title: title})
}

func (u *wailsUI) SaveFile(title, name string) (string, error) {
	return runtime.SaveFileDialog(u.ctx, runtime.SaveDialogOptions{Title: title, DefaultFilename: name})
}

func (u *wailsUI) Confirm(title, message string) bool {
	res, err := runtime.MessageDialog(u.ctx, runtime.MessageDialogOptions{
		Type: runtime.QuestionDialog, Title: title, Message: message,
		Buttons: []string{"Yes", "No"}, DefaultButton: "No", CancelButton: "No",
	})
	return err == nil && (res == "Yes" || res == "Ok" || res == "OK")
}

func (u *wailsUI) OpenURL(url string) { runtime.BrowserOpenURL(u.ctx, url) }

func main() {
	shell := &wailsUI{}
	app := controller.New(shell, controller.DefaultDataDir(), secrets.Keyring{})
	host := controller.NewHost(app)
	err := wails.Run(&options.App{
		Title:       "Agent Workspace",
		Width:       1440,
		Height:      920,
		MinWidth:    900,
		MinHeight:   600,
		AssetServer: &assetserver.Options{Assets: ui.Assets()},
		OnStartup: func(ctx context.Context) {
			shell.ctx = ctx
			if err := host.Startup(ctx); err != nil {
				runtime.MessageDialog(ctx, runtime.MessageDialogOptions{Type: runtime.ErrorDialog, Title: "Startup failed", Message: err.Error()})
			}
			runtime.OnFileDrop(ctx, func(_, _ int, paths []string) { host.FilesDropped(paths) })
		},
		OnShutdown: host.Shutdown,
		// Only the controller's reviewed method set is reachable from JavaScript.
		Bind:                     []interface{}{app},
		EnableDefaultContextMenu: false,
		DragAndDrop:              &options.DragAndDrop{EnableFileDrop: true, DisableWebViewDrop: true},
		Linux:                    &linux.Options{ProgramName: "agent-workspace", Icon: appIcon, WebviewGpuPolicy: linux.WebviewGpuPolicyOnDemand},
		Windows:                  &windows.Options{WebviewIsTransparent: false},
	})
	if err != nil {
		log.Fatal(err)
	}
}
