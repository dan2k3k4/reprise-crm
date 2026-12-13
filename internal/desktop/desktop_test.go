package desktop_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dan2k3k4/reprise-crm/internal/desktop"
	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// fakeTools puts stand-ins for the browser opener and the clipboard on PATH. They write down what
// they were handed; handedOver reads it back once the background opener has run.
func fakeTools(t *testing.T) (handedOver func() string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts as stand-ins")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	for name, script := range map[string]string{
		"open": `echo "open $1" >> ` + log, "xdg-open": `echo "open $1" >> ` + log,
		"pbcopy": `echo "copy $(cat)" >> ` + log, "wl-copy": `echo "copy $(cat)" >> ` + log,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return func() string {
		for range 100 { // the opener runs in the background
			if b, err := os.ReadFile(log); err == nil && strings.Contains(string(b), "open ") {
				return string(b)
			}
			time.Sleep(20 * time.Millisecond)
		}
		b, _ := os.ReadFile(log)
		return string(b)
	}
}

func TestSendCopiesLinkedInAndOpensTheProfile(t *testing.T) {
	handedOver := fakeTools(t)
	r := store.Row{FirstName: "Ada", LinkedInURL: "https://www.linkedin.com/in/ada", Channel: "linkedin", Draft: "Hi Ada"}
	if err := desktop.Send(t.Context(), &r, ""); err != nil {
		t.Fatal(err)
	}
	if got := handedOver(); !strings.Contains(got, "copy Hi Ada") || !strings.Contains(got, "open https://www.linkedin.com/in/ada") {
		t.Errorf("handed over:\n%s", got)
	}
}

func TestSendOpensGmailWithoutCopying(t *testing.T) {
	handedOver := fakeTools(t)
	r := store.Row{FirstName: "Ada", Email: "ada@example.com", Channel: "email", Draft: "Subject: Hi\n\nHello"}
	if err := desktop.Send(t.Context(), &r, ""); err != nil {
		t.Fatal(err)
	}
	if got := handedOver(); strings.Contains(got, "copy") || !strings.Contains(got, "open https://mail.google.com/") {
		t.Errorf("handed over:\n%s", got)
	}
}

func TestAskClaudeCopiesTheRequestAndOpensClaude(t *testing.T) {
	handedOver := fakeTools(t)
	if err := desktop.AskClaude(t.Context(), "draft my follow-ups"); err != nil {
		t.Fatal(err)
	}
	if got := handedOver(); !strings.Contains(got, "copy draft my follow-ups") || !strings.Contains(got, "open claude://") {
		t.Errorf("handed over:\n%s", got)
	}
}

func TestConnectClaudeDesktopOpensTheExtension(t *testing.T) {
	handedOver := fakeTools(t)
	if err := desktop.ConnectClaudeDesktop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := handedOver(); !strings.Contains(got, "reprise.mcpb") {
		t.Errorf("handed over:\n%s", got)
	}
}

func TestNoClipboardTool(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("macOS and Windows always have a clipboard tool")
	}
	t.Setenv("PATH", t.TempDir())
	if err := desktop.CopyText(t.Context(), "x"); err == nil {
		t.Error("expected an error with no clipboard tool")
	}
}
