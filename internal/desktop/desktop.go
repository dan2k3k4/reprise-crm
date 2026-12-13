// Package desktop opens links and uses the clipboard on macOS, Windows and Linux.
package desktop

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/dan2k3k4/reprise-crm/internal/compose"
	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// OpenURL opens a link in the default browser.
func OpenURL(ctx context.Context, url string) error {
	args := map[string][]string{
		"darwin":  {"open", url},
		"windows": {"rundll32", "url.dll,FileProtocolHandler", url},
	}[runtime.GOOS]
	if args == nil {
		args = []string{"xdg-open", url}
	}
	// the opener outlives the request that asked for it
	//nolint:gosec // G204: a fixed opener per OS; the URL is ours (localhost) or a checked LinkedIn/Gmail link
	cmd := exec.CommandContext(context.WithoutCancel(ctx), args[0], args[1:]...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open %s: %w", url, err)
	}
	go func() { _ = cmd.Wait() }() // reap the launcher; its exit status says nothing useful
	return nil
}

// CopyText puts text on the clipboard.
func CopyText(ctx context.Context, text string) error {
	candidates := map[string][][]string{
		"darwin":  {{"pbcopy"}},
		"windows": {{"clip"}},
	}[runtime.GOOS]
	if candidates == nil {
		candidates = [][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}}
	}
	for _, c := range candidates {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		//nolint:gosec // G204: fixed clipboard tools from the list above
		cmd := exec.CommandContext(ctx, c[0], c[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("copy to clipboard: %w", err)
		}
		return nil
	}
	return errors.New("no clipboard tool found (install wl-copy or xclip)")
}

// Send hands a draft over for the person to send: for LinkedIn it copies the draft and opens
// their profile, for email it opens a Gmail window with the draft filled in. It sends nothing.
func Send(ctx context.Context, r *store.Row, account string) error {
	if r.Draft == "" {
		return store.Invalid("no draft yet for " + r.Name())
	}
	target := compose.SendURL(r, account)
	if target == "" {
		return store.Invalid("no email address or LinkedIn profile URL for " + r.Name())
	}
	if r.Channel != compose.ChannelEmail {
		if err := CopyText(ctx, r.Draft); err != nil {
			return err
		}
	}
	return OpenURL(ctx, target)
}
