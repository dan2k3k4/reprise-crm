package main

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/dan2k3k4/reprise-crm/internal/desktop"
	"github.com/dan2k3k4/reprise-crm/internal/server"
	"github.com/dan2k3k4/reprise-crm/internal/update"
	"github.com/dan2k3k4/reprise-crm/web"
)

// appIcon is the window and taskbar icon on Linux and Windows; macOS uses the one in Reprise.app.
//
//go:embed appicon.png
var appIcon []byte

// cmdWindow opens reprise as a desktop app: the same web app in a native window, with no port open.
func cmdWindow(ctx context.Context, a *app, _ []string) error {
	desktop.UseLoginPath(ctx) // opened from Finder, the PATH is too short to find claude and friends
	handler, err := server.NewForWindow(a.st, web.Files)
	if err != nil {
		return err
	}
	install := sync.OnceValue(update.Keep(ctx, version, func() bool {
		v, err := a.st.Setting(context.WithoutCancel(ctx), update.Setting)
		return err == nil && v != "off"
	}))
	win := application.New(application.Options{
		// on macOS quitting ends the process inside Run, so install the update here: the next start is new
		PostShutdown: func() {
			if err := install(); err != nil {
				fmt.Fprintln(os.Stderr, "reprise:", err)
			}
		},
		Name:        "reprise",
		Description: "Follow up with the people you meet.",
		Icon:        appIcon,
		Assets:      application.AssetOptions{Handler: handler, DisableLogging: true},
		Mac:         application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		Windows:     application.WindowsOptions{},
	})
	win.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "reprise", URL: "/", Width: 1360, Height: 900, MinWidth: 420, MinHeight: 500,
	})
	go func() {
		<-ctx.Done()
		win.Quit()
	}()
	if err := win.Run(); err != nil {
		return fmt.Errorf("window: %w", err)
	}
	return install() // where Run returns; does nothing if PostShutdown already installed it
}
