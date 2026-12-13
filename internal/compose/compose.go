// Package compose writes message drafts with the user's own AI tool and builds the links that
// finish sending by hand. Nothing here sends a message.
package compose

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// Channels a message can go out on.
const (
	ChannelLinkedIn = "linkedin"
	ChannelEmail    = "email"
)

// Preset is a known AI command-line tool. In Command, {prompt} is replaced by the prompt as one
// argument; without it the prompt is sent on stdin.
type Preset struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Command string `json:"command"`
}

// Presets are the tools offered in settings, in auto-detect order.
// ponytail: codex and gemini flags are from their docs, not tested here; the Settings test button checks them.
var Presets = []Preset{
	{"claude", "Claude Code", "claude -p"},
	{"codex", "Codex", "codex exec -"},
	{"gemini", "Gemini CLI", "gemini -p {prompt}"},
	{"agy", "Antigravity (agy)", "agy -p {prompt}"},
	{"opencode", "OpenCode", "opencode run {prompt}"},
}

// Detect returns the command of the first preset whose tool is installed, or "".
func Detect() string {
	for _, p := range Presets {
		if _, err := exec.LookPath(strings.Fields(p.Command)[0]); err == nil {
			return p.Command
		}
	}
	return ""
}

// Run executes the AI command with the prompt and returns its trimmed output.
// ponytail: the command is split on spaces, no shell quoting; add a shell-words parser if a tool needs it.
func Run(ctx context.Context, command, prompt string) (string, error) {
	parts := strings.Fields(command)
	if len(parts) == 0 {
		return "", errors.New("no AI tool configured: pick one in Settings (or `reprise config agent ...`)")
	}
	stdin := prompt
	for i, p := range parts {
		if strings.Contains(p, "{prompt}") {
			parts[i], stdin = strings.ReplaceAll(p, "{prompt}", prompt), ""
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	//nolint:gosec // G204: running the user's own configured AI tool is the point of this function
	cmd := exec.CommandContext(ctx, parts[0], parts[1:]...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s failed: %w: %s", parts[0], err, strings.TrimSpace(stderr.String()))
	}
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		return "", fmt.Errorf("%s returned an empty draft: %s", parts[0], strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Voice is the user's own writing samples plus standing instructions for every draft.
type Voice struct {
	Samples      string // past messages to imitate
	Instructions string // e.g. "search my Goldfish memory for the person first"
}

// Prompt builds the drafting prompt for one contact.
func Prompt(r *store.Row, channel string, v Voice, brief string) string {
	var person strings.Builder
	fields := []struct{ name, value string }{
		{"name", r.Name()},
		{"email", r.Email},
		{"also in To on the email, greet them too", r.AlsoTo},
		{"also copied (CC) on the email, greet them too if the context says so", r.CC},
		{"title", r.Title},
		{"company", r.Company},
		{"linkedin profile", r.LinkedInURL},
		{"connected on", r.ConnectedOn},
		{"notes", r.Notes},
		{"met at", strings.Join(r.Events, ", ")},
		{"last contacted", r.LastContacted},
	}
	for _, f := range fields {
		if f.value != "" {
			fmt.Fprintf(&person, "- %s: %s\n", f.name, f.value)
		}
	}
	var goal []string
	if brief != "" {
		goal = append(goal, "Why I'm writing (the same for everyone I'm sending this to, make it personal to them):\n"+brief)
	}
	if r.Context != "" {
		goal = append(goal, "Specific to this person:\n"+r.Context)
	}
	if len(goal) == 0 {
		goal = []string{"Pick up where we left off and keep the conversation going."}
	}
	shape := "LinkedIn DM: plain text, under 600 characters, no subject line."
	if channel == ChannelEmail {
		shape = `Email: first line "Subject: ...", a blank line, then the body.`
	}
	samples := strings.TrimSpace(v.Samples)
	if samples == "" {
		samples = "(no samples yet: keep it short, warm and plain)"
	}
	return fmt.Sprintf(`Write a message from me to someone I know, for me to review and send myself.

My own past messages. Match their voice, length, greeting and sign-off; do not copy them:
%s

The person:
%s
%s

%s
Never invent shared history that is not in the notes or in context you looked up.
%s
Output only the message, nothing else.`, samples, person.String(), strings.Join(goal, "\n"), v.Instructions, shape)
}

// Channel picks how to send: the message's own choice, the campaign default, else LinkedIn when a
// profile is known, else email.
func Channel(r *store.Row, campaignDefault string) string {
	switch {
	case r.Channel != "":
		return r.Channel
	case campaignDefault != "":
		return campaignDefault
	case r.LinkedInURL != "":
		return ChannelLinkedIn
	default:
		return ChannelEmail
	}
}

func nonEmpty(s ...string) []string {
	out := s[:0]
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out
}

// SplitSubject separates a leading "Subject: ..." line from the body.
func SplitSubject(draft string) (subject, body string) {
	first, rest, _ := strings.Cut(strings.TrimSpace(draft), "\n")
	if strings.HasPrefix(strings.ToLower(first), "subject:") {
		return strings.TrimSpace(first[len("subject:"):]), strings.TrimSpace(rest)
	}
	return "", strings.TrimSpace(draft)
}

// SendURL is where to finish sending by hand: a prefilled Gmail compose window, or the LinkedIn
// profile (the caller copies the draft to the clipboard). "" when there is nowhere safe to go.
// account picks the Gmail account to write from when the browser is signed in to several.
func SendURL(r *store.Row, account string) string {
	if r.Channel == ChannelEmail && r.Email != "" {
		subject, body := SplitSubject(r.Draft)
		q := url.Values{"view": {"cm"}, "fs": {"1"}, "to": {strings.Join(nonEmpty(r.Email, r.AlsoTo), ", ")}, "su": {subject}, "body": {body}}
		if account != "" {
			q.Set("authuser", account) // Gmail opens this account, whatever its /u/N number
		}
		if r.CC != "" {
			q.Set("cc", r.CC)
		}
		return "https://mail.google.com/mail/?" + strings.ReplaceAll(q.Encode(), "+", "%20")
	}
	u, err := url.Parse(r.LinkedInURL)
	// only ever open real LinkedIn pages, never javascript: or look-alike links from a CSV
	if err != nil || u.Scheme != "https" || strings.TrimPrefix(u.Hostname(), "www.") != "linkedin.com" {
		return ""
	}
	return r.LinkedInURL
}
