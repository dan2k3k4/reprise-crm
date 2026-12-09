package desktop

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Version is the app's version, set by main. Claude Desktop needs one in the extension.
var Version = "dev"

var semver = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// Extension builds a Claude Desktop extension (.mcpb) that runs this program's `reprise mcp`.
// It points at the installed program instead of carrying a copy, so updating reprise updates it too.
func Extension(exe string) ([]byte, error) {
	version := strings.TrimPrefix(Version, "v")
	if !semver.MatchString(version) {
		version = "0.0.0"
	}
	manifest, err := json.MarshalIndent(map[string]any{
		"manifest_version": "0.3",
		"name":             "reprise",
		"display_name":     "reprise",
		"version":          version,
		"description":      "Your follow-ups in reprise: find people, read the brief and your writing voice, and save drafts for you to send.",
		"author":           map[string]string{"name": "reprise", "url": "https://github.com/dan2k3k4/reprise-crm"},
		"homepage":         "https://github.com/dan2k3k4/reprise-crm",
		"license":          "MIT",
		"server": map[string]any{
			"type":        "binary",
			"entry_point": exe,
			"mcp_config":  map[string]any{"command": exe, "args": []string{"mcp"}, "env": map[string]string{}},
		},
		"tools_generated": true,
	}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("extension manifest: %w", err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("manifest.json")
	if err == nil {
		_, err = w.Write(manifest)
	}
	if err := errors.Join(err, zw.Close()); err != nil {
		return nil, fmt.Errorf("extension: %w", err)
	}
	return buf.Bytes(), nil
}

// ConnectClaudeDesktop writes the extension and opens it: Claude Desktop asks the person to
// install it, and keeps its own copy.
func ConnectClaudeDesktop(ctx context.Context) error {
	exe, err := self()
	if err != nil {
		return err
	}
	ext, err := Extension(exe)
	if err != nil {
		return err
	}
	path := filepath.Join(os.TempDir(), "reprise.mcpb")
	if err := os.WriteFile(path, ext, 0o600); err != nil {
		return fmt.Errorf("save extension: %w", err)
	}
	return OpenURL(ctx, path)
}

// ConnectClaudeCode adds reprise to Claude Code for every project, with the full set of tools.
func ConnectClaudeCode(ctx context.Context) error {
	exe, err := self()
	if err != nil {
		return err
	}
	if _, err := exec.LookPath("claude"); err != nil {
		return errors.New("Claude Code isn't installed: see https://claude.com/claude-code") //nolint:staticcheck // shown to people as is
	}
	// replace an earlier connection, which may point at an old place
	_ = exec.CommandContext(ctx, "claude", "mcp", "remove", "--scope", "user", "reprise").Run()
	//nolint:gosec // G204: fixed arguments and this program's own path
	out, err := exec.CommandContext(ctx, "claude", "mcp", "add", "--scope", "user", "reprise", "--", exe, "mcp", "--full").CombinedOutput()
	if err != nil {
		return fmt.Errorf("claude mcp add: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func self() (string, error) {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe) // Homebrew links into the app; point at the real file
	}
	if err != nil {
		return "", fmt.Errorf("find reprise itself: %w", err)
	}
	if strings.Contains(exe, "/AppTranslocation/") {
		// macOS runs a downloaded app from a temporary copy that is gone after a restart
		return "", errors.New("move Reprise to your Applications folder and open it from there first")
	}
	return exe, nil
}

// UseLoginPath gives an app opened from Finder or the Dock the PATH a terminal would have, so it
// finds tools like claude in ~/.local/bin or Homebrew.
func UseLoginPath(ctx context.Context) {
	if runtime.GOOS == "windows" {
		return // Windows apps already get the user's PATH
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	// a profile that waits for input or the network must not stop the app from opening
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// markers, because profiles may print their own text; env works the same in fish, bash and zsh
	//nolint:gosec // G204: the user's own login shell, printing PATH
	out, err := exec.CommandContext(ctx, shell, "-l", "-c", `printf '<<%s>>' "$(env | grep '^PATH=' | cut -d= -f2-)"`).Output()
	if err != nil {
		return
	}
	_, after, ok := strings.Cut(string(out), "<<")
	path, _, closed := strings.Cut(after, ">>")
	if !ok || !closed || path == "" {
		return
	}
	_ = os.Setenv("PATH", path+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// AskClaude copies a request for Claude and opens Claude Desktop, for people with no AI tool that
// reprise can run itself. They paste it, and Claude drafts through the reprise extension.
func AskClaude(ctx context.Context, request string) error {
	if err := CopyText(ctx, request); err != nil {
		return err
	}
	return OpenURL(ctx, "claude://")
}
