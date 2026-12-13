package compose_test

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dan2k3k4/reprise-crm/internal/compose"
	"github.com/dan2k3k4/reprise-crm/internal/store"
)

func TestPromptLayersBriefContextAndVoice(t *testing.T) {
	r := &store.Row{FirstName: "Ada", Context: "send my slides", Events: []string{"Paris"}}
	p := compose.Prompt(r, compose.ChannelEmail, compose.Voice{Samples: "Cheers, Dan", Instructions: "Check Goldfish."}, "happy holidays")
	for _, part := range []string{"happy holidays", "send my slides", "Cheers, Dan", "Check Goldfish.", "met at: Paris", `"Subject: ..."`} {
		if !strings.Contains(p, part) {
			t.Errorf("prompt is missing %q", part)
		}
	}
	p = compose.Prompt(&store.Row{FirstName: "Bob"}, compose.ChannelLinkedIn, compose.Voice{}, "")
	for _, part := range []string{"keep the conversation going", "no samples yet", "under 600 characters"} {
		if !strings.Contains(p, part) {
			t.Errorf("default prompt is missing %q", part)
		}
	}
}

func TestChannel(t *testing.T) {
	tests := []struct {
		row  store.Row
		def  string
		want string
	}{
		{store.Row{Channel: "email", LinkedInURL: "x"}, "linkedin", "email"},
		{store.Row{LinkedInURL: "x"}, "email", "email"},
		{store.Row{LinkedInURL: "x"}, "", "linkedin"},
		{store.Row{Email: "a@b.c"}, "", "email"},
	}
	for _, tt := range tests {
		if got := compose.Channel(&tt.row, tt.def); got != tt.want {
			t.Errorf("Channel(%+v, %q) = %q, want %q", tt.row, tt.def, got, tt.want)
		}
	}
}

func TestSendURL(t *testing.T) {
	email := &store.Row{Channel: "email", Email: "ada@example.com", Draft: "Subject: Hi Ada\n\nGreat chat & thanks"}
	if got := compose.SendURL(email, ""); !strings.Contains(got, "su=Hi%20Ada") || !strings.Contains(got, "body=Great%20chat%20%26%20thanks") {
		t.Errorf("gmail link = %s", got)
	}
	if got := compose.SendURL(email, ""); strings.Contains(got, "cc=") {
		t.Errorf("no CC wanted: %s", got)
	}
	email.CC = "bob@example.com, cy@example.com"
	if got := compose.SendURL(email, ""); !strings.Contains(got, "cc=bob%40example.com%2C%20cy%40example.com") {
		t.Errorf("gmail link without CC: %s", got)
	}
	email.AlsoTo = "zi@example.com"
	if got := compose.SendURL(email, ""); !strings.Contains(got, "to=ada%40example.com%2C%20zi%40example.com") {
		t.Errorf("gmail link without the second To: %s", got)
	}
	if got := compose.SendURL(email, "me@work.example"); !strings.Contains(got, "authuser=me%40work.example") {
		t.Errorf("gmail link opens the default account: %s", got)
	}
	for url, ok := range map[string]bool{
		"https://www.linkedin.com/in/ada":            true,
		"https://linkedin.com/in/ada":                true,
		"https://linkedin.com.evil.example/in/ada":   false,
		"javascript:alert(1)":                        false,
		"http://www.linkedin.com/in/ada":             false,
		"https://www.linkedin.com.evil.example/in/x": false,
	} {
		got := compose.SendURL(&store.Row{Channel: "linkedin", LinkedInURL: url}, "")
		if (got != "") != ok {
			t.Errorf("SendURL(%q) = %q, want allowed=%v", url, got, ok)
		}
	}
}

func TestSplitSubject(t *testing.T) {
	if s, b := compose.SplitSubject("subject:  Hello \n\nBody"); s != "Hello" || b != "Body" {
		t.Errorf("got %q, %q", s, b)
	}
	if s, b := compose.SplitSubject("Just a body"); s != "" || b != "Just a body" {
		t.Errorf("got %q, %q", s, b)
	}
}

func TestRunStdinAndArgument(t *testing.T) {
	needsUnixTools(t)
	ctx := t.Context()
	if out, err := compose.Run(ctx, "cat", "  hello  "); err != nil || out != "hello" {
		t.Errorf("stdin: %q, %v", out, err)
	}
	if out, err := compose.Run(ctx, "echo {prompt}", "as an argument"); err != nil || out != "as an argument" {
		t.Errorf("argument: %q, %v", out, err)
	}
	for name, cmd := range map[string]string{"empty config": " ", "empty output": "true", "failure": "false", "missing": "no-such-tool-xyz"} {
		if _, err := compose.Run(ctx, cmd, "x"); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestDraftSavesWithConfiguredAgent(t *testing.T) {
	needsUnixTools(t)
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	// "cat" echoes the prompt back, so the saved draft shows what the AI tool was asked
	if err := compose.SaveSettings(ctx, st, compose.Settings{Agent: " cat ", Samples: "Cheers, Dan"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveCampaign(ctx, store.Campaign{Name: "Xmas", Brief: "happy holidays", Channel: "email"}); err != nil {
		t.Fatal(err)
	}
	id, _, err := st.Add(ctx, store.Fields{"first_name": "Ada", "email": "ada@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	row, err := compose.Draft(ctx, st, id, "Xmas", "")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "drafted" || row.Channel != "email" || !strings.Contains(row.Draft, "happy holidays") {
		t.Errorf("draft row = %+v", row)
	}
	s, err := compose.LoadSettings(ctx, st)
	if err != nil || s.Agent != "cat" || s.AgentCommand() != "cat" {
		t.Errorf("settings = %+v, %v", s, err)
	}
	if _, err := compose.Draft(ctx, st, 999, "", ""); err == nil {
		t.Error("draft for a missing contact should fail")
	}
}

func TestDetectFindsInstalledTool(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // nothing installed
	if got := compose.Detect(); got != "" {
		t.Errorf("Detect() = %q with an empty PATH", got)
	}
	if got := (&compose.Settings{}).AgentCommand(); got != "" {
		t.Errorf("AgentCommand() = %q", got)
	}
}

// needsUnixTools skips tests that use cat/echo/true/false as a stand-in AI tool.
func needsUnixTools(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix tools as a fake AI command")
	}
}
