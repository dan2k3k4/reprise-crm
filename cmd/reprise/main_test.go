package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// cli runs reprise with a fresh data folder per test and returns what it printed.
func cli(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := run(t.Context(), args, strings.NewReader("n\n"), &out)
	return out.String(), err
}

func mustCLI(t *testing.T, args ...string) string {
	t.Helper()
	out, err := cli(t, args...)
	if err != nil {
		t.Fatalf("reprise %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func TestCLIEndToEnd(t *testing.T) {
	needsUnixTools(t)
	t.Setenv("REPRISE_HOME", t.TempDir())
	csv := filepath.Join(t.TempDir(), "badges.csv")
	data := "name,email,company,conference\nAda Lovelace,ada@example.com,Engines,Paris\nAlan Turing,alan@example.com,Bletchley,Paris\n"
	if err := os.WriteFile(csv, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		args []string
		want string
	}{
		{[]string{"import", csv}, "added 2"},
		{[]string{"add", "--first-name", "Grace", "--email", "grace@example.com", "--event", "Vienna"}, "added #3"},
		{[]string{"add", "--email", "ADA@example.com"}, "merged into existing #1"},
		{[]string{"tag", "3", "--event", "Paris"}, "tagged 1 contact(s): Paris"},
		{[]string{"events"}, "3  Paris"},
		{[]string{"edit", "1", "--notes", "talked about AI"}, "notes: talked about AI"},
		{[]string{"list", "--search", "turing"}, "Alan Turing"},
		{[]string{"campaign", "Paris follow-up", "--event", "Paris", "--brief", "great meeting you"}, "3 people"},
		{[]string{"campaign"}, "Paris follow-up (3 people)"},
		{[]string{"config", "agent", "cat"}, ""},
		{[]string{"config", "instructions", "be brief"}, ""},
		{[]string{"config"}, "agent: cat"},
		{[]string{"draft", "--campaign", "Paris follow-up"}, "great meeting you"},
		{[]string{"show", "2", "--campaign", "Paris follow-up"}, "[drafted] in Paris follow-up"},
		{[]string{"version"}, "reprise dev"},
		{[]string{"help"}, "Usage: reprise"},
	}
	for _, s := range steps {
		if out := mustCLI(t, s.args...); !strings.Contains(out, s.want) {
			t.Errorf("reprise %s: output %q does not contain %q", strings.Join(s.args, " "), out, s.want)
		}
	}
}

func TestCLIErrors(t *testing.T) {
	t.Setenv("REPRISE_HOME", t.TempDir())
	mustCLI(t, "add", "--first-name", "Ada")
	samples := filepath.Join(t.TempDir(), "samples.md")
	if err := os.WriteFile(samples, []byte("Cheers, Dan"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustCLI(t, "config", "samples", "@"+samples)
	if out := mustCLI(t, "config"); !strings.Contains(out, "samples: 11 characters") {
		t.Errorf("samples from file: %q", out)
	}
	for _, args := range [][]string{
		{"nope"},
		{"show"},
		{"show", "abc"},
		{"show", "42"},
		{"import"},
		{"import", "/no/such/file.csv"},
		{"tag", "1"},
		{"draft"},
		{"send", "1"}, // no draft yet: fails before opening anything
		{"config", "colour", "blue"},
		{"config", "agent"},
		{"config", "samples", "@/no/such/file"},
		{"list", "--bogus"},
	} {
		if _, err := cli(t, args...); err == nil {
			t.Errorf("reprise %s: want an error", strings.Join(args, " "))
		}
	}
}

func TestSendNeedsSomewhereToGo(t *testing.T) {
	needsUnixTools(t)
	t.Setenv("REPRISE_HOME", t.TempDir())
	mustCLI(t, "add", "--first-name", "Ada")
	mustCLI(t, "config", "agent", "echo hello")
	mustCLI(t, "draft", "1", "--channel", "email")
	if _, err := cli(t, "send", "1"); err == nil || !strings.Contains(err.Error(), "no email address") {
		t.Errorf("send without email or LinkedIn: %v", err)
	}
}

func TestServeStopsOnCancel(t *testing.T) {
	t.Setenv("REPRISE_HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	out := &stopOnWrite{stop: cancel} // stop as soon as it says it's running, however slow the machine
	if err := run(ctx, []string{"serve", "--port", "0", "--no-open"}, strings.NewReader(""), out); err != nil {
		t.Fatalf("serve: %v", err)
	}
	if !strings.Contains(out.String(), "reprise is running") {
		t.Errorf("serve output: %q", out.String())
	}
}

type stopOnWrite struct {
	bytes.Buffer
	stop context.CancelFunc
}

func (w *stopOnWrite) Write(p []byte) (int, error) {
	defer w.stop()
	return w.Buffer.Write(p)
}

func TestParseAllowsFlagsAfterArguments(t *testing.T) {
	t.Setenv("REPRISE_HOME", t.TempDir())
	mustCLI(t, "add", "--first-name", "Ada")
	if out := mustCLI(t, "show", "1", "--campaign", "x"); !strings.Contains(out, "in x") {
		t.Errorf("flag after the id was ignored: %q", out)
	}
}

// needsUnixTools skips tests that use cat/echo/true/false as a stand-in AI tool.
func needsUnixTools(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix tools as a fake AI command")
	}
}

func TestSendPrintsWhatItCannotHandOver(t *testing.T) {
	needsUnixTools(t)
	t.Setenv("REPRISE_HOME", t.TempDir())
	mustCLI(t, "add", "--first-name", "Ada", "--linkedin-url", "https://www.linkedin.com/in/ada")
	mustCLI(t, "config", "agent", "echo Hi Ada")
	mustCLI(t, "draft", "1", "--channel", "linkedin")
	t.Setenv("PATH", t.TempDir()) // no clipboard tool and no browser opener, like a server
	out := mustCLI(t, "send", "1")
	for _, want := range []string{"copy this message:\n\nHi Ada", "open this link: https://www.linkedin.com/in/ada", "sent? [y/N]"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestMCPOverStdio(t *testing.T) {
	t.Setenv("REPRISE_HOME", t.TempDir())
	for full, want := range map[bool]int{false: 6, true: 11} {
		args := []string{"mcp"}
		if full {
			args = append(args, "--full")
		}
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() { done <- run(t.Context(), args, inR, outW) }()
		replies := bufio.NewReader(outR)
		// what Claude sends: start the session, then list the tools
		for _, msg := range []string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		} {
			if _, err := io.WriteString(inW, msg+"\n"); err != nil {
				t.Fatal(err)
			}
		}
		var tools string
		for !strings.Contains(tools, `"id":2`) {
			line, err := replies.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			tools = line
		}
		_ = inW.Close() // Claude closes the pipe: the server stops
		go func() { _, _ = io.Copy(io.Discard, outR) }()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(tools, `"inputSchema"`); got != want || !strings.Contains(tools, "save_draft") {
			t.Errorf("full=%v: %d tools in %s", full, got, tools)
		}
	}
}
