package main

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// openURL opens a link in the default browser. Failure is not fatal: the URL is printed too.
func openURL(ctx context.Context, url string) {
	args := map[string][]string{
		"darwin":  {"open", url},
		"windows": {"rundll32", "url.dll,FileProtocolHandler", url},
	}[runtime.GOOS]
	if args == nil {
		args = []string{"xdg-open", url}
	}
	//nolint:gosec // G204: a fixed opener per OS; the URL is ours (localhost) or a checked LinkedIn/Gmail link
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	if err := cmd.Start(); err != nil {
		fmt.Println("open this link:", url)
		return
	}
	go func() { _ = cmd.Wait() }() // reap the launcher; its exit status says nothing useful
}

// copyText puts text on the clipboard.
func copyText(ctx context.Context, text string) error {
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
	return fmt.Errorf("no clipboard tool found (install wl-copy or xclip); the draft is:\n\n%s", text)
}
