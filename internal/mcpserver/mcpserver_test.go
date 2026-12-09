package mcpserver_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dan2k3k4/reprise-crm/internal/mcpserver"
	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// connect starts the server in memory and returns a client session, as Claude would see it.
func connect(t *testing.T, full bool) (*mcp.ClientSession, *store.Store) {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	serverT, clientT := mcp.NewInMemoryTransports()
	if _, err := mcpserver.New(st, "test", full).Connect(t.Context(), serverT, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, st
}

// call runs a tool and returns its JSON output, or the error text when the tool failed.
func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		text, _ := res.Content[0].(*mcp.TextContent)
		return text.Text, false
	}
	out, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), true
}

func mustCall(t *testing.T, cs *mcp.ClientSession, name string, args any) string {
	t.Helper()
	out, ok := call(t, cs, name, args)
	if !ok {
		t.Fatalf("%s failed: %s", name, out)
	}
	return out
}

func TestDesktopToolsDraftWithoutReplacingEdits(t *testing.T) {
	cs, st := connect(t, false)
	ctx := t.Context()
	if tools, err := cs.ListTools(ctx, nil); err != nil || len(tools.Tools) != 6 {
		t.Fatalf("Claude Desktop gets the six read and draft tools only: %v", err)
	}
	id, _, err := st.Add(ctx, store.Fields{"first_name": "Ada", "email": "ada@example.com", "context": "send my slides"}, []string{"Paris"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveCampaign(ctx, store.Campaign{Name: "Paris follow-up", Event: "Paris", Brief: "great meeting you"}); err != nil {
		t.Fatal(err)
	}
	if out := mustCall(t, cs, "list_campaigns", nil); !strings.Contains(out, "Paris follow-up") {
		t.Errorf("campaigns: %s", out)
	}
	if out := mustCall(t, cs, "list_events", nil); !strings.Contains(out, `"count":1`) {
		t.Errorf("events: %s", out)
	}
	if out := mustCall(t, cs, "find_contacts", map[string]any{"campaign": "Paris follow-up", "status": "new"}); !strings.Contains(out, `"name":"Ada"`) {
		t.Errorf("find: %s", out)
	}
	draft := map[string]any{"id": id, "campaign": "Paris follow-up"}
	if out := mustCall(t, cs, "prepare_draft", draft); !strings.Contains(out, "great meeting you") || !strings.Contains(out, "send my slides") {
		t.Errorf("prepare: %s", out)
	}
	draft["draft"] = "Subject: Hi\n\nHi Ada, here are the slides."
	if out := mustCall(t, cs, "save_draft", draft); !strings.Contains(out, `"status":"drafted"`) {
		t.Errorf("save: %s", out)
	}
	if out, ok := call(t, cs, "save_draft", draft); ok || !strings.Contains(out, "already has a draft") {
		t.Errorf("second save must not replace the draft: %s", out)
	}
	draft["replace"] = true
	mustCall(t, cs, "save_draft", draft)
	mustCall(t, cs, "add_note", map[string]any{"id": id, "note": "likes Go"})
	row, err := st.Get(ctx, id, "Paris follow-up")
	if err != nil || row.Channel != "email" || !strings.Contains(row.Notes, "likes Go") {
		t.Errorf("stored: %+v %v", row, err)
	}
	for name, args := range map[string]any{
		"save_draft":    map[string]any{"id": id, "draft": " "},
		"add_note":      map[string]any{"id": 999, "note": "x"},
		"prepare_draft": map[string]any{"id": 999},
	} {
		if out, ok := call(t, cs, name, args); ok {
			t.Errorf("%s should fail: %s", name, out)
		}
	}
	for name, args := range map[string]any{ // typos would save drafts nobody sees
		"save_draft":    map[string]any{"id": id, "campaign": "Paris follow up", "draft": "Hi"},
		"prepare_draft": map[string]any{"id": id, "campaign": "Paris follow-up", "channel": "gmail"},
	} {
		if out, ok := call(t, cs, name, args); ok {
			t.Errorf("%s should fail: %s", name, out)
		}
	}
}

func TestFullToolsManageContactsAndCampaigns(t *testing.T) {
	cs, st := connect(t, true)
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(tools.Tools) != 11 {
		t.Fatalf("full tool list: %d %v", len(tools.Tools), err)
	}
	csv := filepath.Join(t.TempDir(), "people.csv")
	writeFile(t, csv, "name,email\nAda Lovelace,ada@example.com\n")
	if out := mustCall(t, cs, "import_csv", map[string]any{"path": csv, "event": "Paris"}); !strings.Contains(out, `"added":1`) {
		t.Errorf("import: %s", out)
	}
	out := mustCall(t, cs, "add_contact", map[string]any{"first_name": "Alan", "email": "alan@example.com", "events": []string{"Vienna"}})
	if !strings.Contains(out, `"created":true`) {
		t.Errorf("add: %s", out)
	}
	mustCall(t, cs, "update_contact", map[string]any{"id": 2, "company": "Bletchley"})
	mustCall(t, cs, "tag_contacts", map[string]any{"ids": []int{1, 2}, "event": "Summit"})
	mustCall(t, cs, "save_campaign", map[string]any{"name": "Xmas", "brief": "happy holidays", "since": "2026-01-01"})
	mustCall(t, cs, "save_campaign", map[string]any{"name": "Xmas", "channel": "email"}) // keeps the brief
	if out, ok := call(t, cs, "save_campaign", map[string]any{"name": "Bad", "channel": "fax"}); ok {
		t.Errorf("bad channel accepted: %s", out)
	}
	if out, ok := call(t, cs, "import_csv", map[string]any{"path": "/no/such.csv"}); ok {
		t.Errorf("missing file accepted: %s", out)
	}
	c, err := st.Campaign(t.Context(), "Xmas")
	if err != nil || c.Brief != "happy holidays" || c.Channel != "email" {
		t.Errorf("campaign: %+v %v", c, err)
	}
	alan, err := st.Get(t.Context(), 2, "")
	if err != nil || alan.Company != "Bletchley" || len(alan.Events) != 2 {
		t.Errorf("alan: %+v %v", alan, err)
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
