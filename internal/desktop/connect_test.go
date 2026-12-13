package desktop_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dan2k3k4/reprise-crm/internal/desktop"
	"github.com/dan2k3k4/reprise-crm/internal/store"
)

func TestExtensionRunsInstalledProgram(t *testing.T) {
	desktop.Version = "v1.2.3"
	raw := manifest(t, "/Applications/reprise.app/Contents/MacOS/reprise")
	var m struct {
		Version string
		Server  struct {
			Type      string
			MCPConfig struct {
				Command string
				Args    []string
			} `json:"mcp_config"`
		}
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != "1.2.3" || m.Server.Type != "binary" || m.Server.MCPConfig.Command != "/Applications/reprise.app/Contents/MacOS/reprise" ||
		len(m.Server.MCPConfig.Args) != 1 || m.Server.MCPConfig.Args[0] != "mcp" {
		t.Errorf("manifest: %s", raw)
	}
	desktop.Version = "dev"
	if !bytes.Contains(manifest(t, "/x"), []byte(`"0.0.0"`)) {
		t.Error("a dev build needs a valid version")
	}
}

func manifest(t *testing.T, exe string) []byte {
	t.Helper()
	ext, err := desktop.Extension(exe)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(ext), int64(len(ext)))
	if err != nil || len(zr.File) != 1 || zr.File[0].Name != "manifest.json" {
		t.Fatalf("zip: %v", err)
	}
	f, err := zr.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestSendNeedsDraftAndAddress(t *testing.T) {
	for name, row := range map[string]store.Row{
		"no draft":   {FirstName: "Ada", Email: "ada@example.com"},
		"no address": {FirstName: "Ada", Draft: "Hi"},
	} {
		if err := desktop.Send(t.Context(), &row, ""); !errors.As(err, new(*store.ValidationError)) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUseLoginPathKeepsCurrentPath(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", "/usr/bin:/bin")
	desktop.UseLoginPath(t.Context())
	if !strings.HasSuffix(os.Getenv("PATH"), "/usr/bin:/bin") {
		t.Errorf("PATH = %q", os.Getenv("PATH"))
	}
}

func TestConnectClaudeCodeNeedsClaude(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := desktop.ConnectClaudeCode(t.Context()); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Errorf("err = %v", err)
	}
}

func TestConnectClaudeCodeAddsFullServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as a fake claude")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/bin:/usr/bin")
	if err := desktop.ConnectClaudeCode(t.Context()); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
	if len(lines) != 2 || lines[0] != "mcp remove --scope user reprise" ||
		!strings.HasPrefix(lines[1], "mcp add --scope user reprise -- /") || !strings.HasSuffix(lines[1], " mcp --full") {
		t.Errorf("calls: %q", lines)
	}
}

func TestUseLoginPathReadsOnlyThePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows apps already get the user's PATH")
	}
	dir := t.TempDir()
	shell := filepath.Join(dir, "chatty-shell")
	// a login profile that greets you before the command runs
	script := "#!/bin/sh\necho 'Welcome back!'\nPATH=/from/login:/usr/bin:/bin\nexport PATH\nshift; shift\neval \"$1\"\n"
	if err := os.WriteFile(shell, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/usr/bin:/bin")
	desktop.UseLoginPath(t.Context())
	if got := os.Getenv("PATH"); got != "/from/login:/usr/bin:/bin:/usr/bin:/bin" {
		t.Errorf("PATH = %q", got)
	}
}

func TestUseLoginPathGivesUpOnASlowProfile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows apps already get the user's PATH")
	}
	shell := filepath.Join(t.TempDir(), "slow-shell")
	if err := os.WriteFile(shell, []byte("#!/bin/sh\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", shell)
	t.Setenv("PATH", "/usr/bin:/bin")
	start := time.Now()
	desktop.UseLoginPath(t.Context())
	if time.Since(start) > 10*time.Second || os.Getenv("PATH") != "/usr/bin:/bin" {
		t.Errorf("took %v, PATH %q", time.Since(start), os.Getenv("PATH"))
	}
}
