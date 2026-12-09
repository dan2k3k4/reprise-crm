package main

import (
	"context"
	"fmt"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/dan2k3k4/reprise-crm/internal/desktop"
	"github.com/dan2k3k4/reprise-crm/internal/server"
	"github.com/dan2k3k4/reprise-crm/internal/update"
	"github.com/dan2k3k4/reprise-crm/web"
)

// cmdWindow opens reprise as a desktop app: the same web app in a native window, with no port open.
func cmdWindow(ctx context.Context, a *app, _ []string) error {
	desktop.UseLoginPath(ctx) // opened from Finder, the PATH is too short to find claude and friends
	handler, err := server.NewForWindow(a.st, web.Files)
	if err != nil {
		return err
	}
	win := application.New(application.Options{
		Name:        "reprise",
		Description: "Follow up with the people you meet.",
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
	install := update.Keep(ctx, version, func() bool {
		v, err := a.st.Setting(context.WithoutCancel(ctx), update.Setting)
		return err == nil && v != "off"
	})
	if err := win.Run(); err != nil {
		return fmt.Errorf("window: %w", err)
	}
	return install() // the next start is the new version
}
