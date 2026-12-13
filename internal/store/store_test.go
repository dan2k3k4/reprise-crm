package store_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dan2k3k4/reprise-crm/internal/store"

	_ "modernc.org/sqlite"
)

func open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func add(t *testing.T, st *store.Store, f store.Fields, events ...string) (int64, bool) {
	t.Helper()
	id, created, err := st.Add(t.Context(), f, events)
	if err != nil {
		t.Fatal(err)
	}
	return id, created
}

func names(t *testing.T, st *store.Store, f store.Filter) []string {
	t.Helper()
	rows, _, err := st.Query(t.Context(), f)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(rows))
	for i := range rows {
		out = append(out, rows[i].Name())
	}
	slices.Sort(out)
	return out
}

func TestAddMergesByEmailOrLinkedIn(t *testing.T) {
	st := open(t)
	ada, created := add(t, st, store.Fields{
		"first_name": "Ada", "last_name": "Lovelace", "email": "ada@example.com",
		"linkedin_url": "https://www.linkedin.com/in/Ada/?trk=x",
	}, "Paris")
	if !created {
		t.Fatal("first add should create")
	}
	// same email in another case: merge, fill blanks only, add the new tag
	id, created := add(t, st, store.Fields{"email": "ADA@example.com", "first_name": "Other", "company": "Engines"}, "Vienna")
	if created || id != ada {
		t.Fatalf("expected merge into %d, got %d created=%v", ada, id, created)
	}
	// LinkedIn URL in another shape: merge too
	if id, created = add(t, st, store.Fields{"first_name": "A", "linkedin_url": "http://linkedin.com/in/ada"}); created || id != ada {
		t.Fatal("expected merge by LinkedIn URL")
	}
	r, err := st.Get(t.Context(), ada, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.FirstName != "Ada" || r.Company != "Engines" || r.LinkedInURL != "https://www.linkedin.com/in/ada" {
		t.Errorf("merge overwrote or missed fields: %+v", r)
	}
	if !slices.Equal(r.Events, []string{"Paris", "Vienna"}) {
		t.Errorf("events = %v", r.Events)
	}
}

func TestAddNeedsNameOrEmail(t *testing.T) {
	_, _, err := open(t).Add(t.Context(), store.Fields{"company": "Acme"}, nil)
	if _, ok := errors.AsType[*store.ValidationError](err); !ok {
		t.Fatalf("want ValidationError, got %v", err)
	}
}

func TestUpdateTagsAndEvents(t *testing.T) {
	st := open(t)
	ctx := t.Context()
	a, _ := add(t, st, store.Fields{"first_name": "Ada"}, "Paris")
	b, _ := add(t, st, store.Fields{"first_name": "Bob"})
	if err := st.Update(ctx, b, store.Fields{"notes": "  likes Go  ", "unknown": "ignored"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Update(ctx, 999, store.Fields{"notes": "x"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("update missing contact: %v", err)
	}
	if err := st.Update(ctx, b, store.Fields{}); err != nil {
		t.Errorf("empty update: %v", err)
	}
	if err := st.Tag(ctx, []int64{a, b}, "Vienna", false); err != nil {
		t.Fatal(err)
	}
	if err := st.Tag(ctx, []int64{a}, "Paris", true); err != nil {
		t.Fatal(err)
	}
	if err := st.Tag(ctx, []int64{a}, " ", false); err == nil {
		t.Error("tagging with an empty event should fail")
	}
	if err := st.SetEvents(ctx, b, []string{"Berlin", "", "Vienna"}); err != nil {
		t.Fatal(err)
	}
	events, err := st.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, e := range events {
		counts[e.Name] = e.Count
	}
	if want := map[string]int{"Vienna": 2, "Berlin": 1}; !maps(counts, want) {
		t.Errorf("events = %v, want %v", counts, want)
	}
	if got := names(t, st, store.Filter{Search: "LIKES go"}); !slices.Equal(got, []string{"Bob"}) {
		t.Errorf("search = %v", got)
	}
}

func maps(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestQueryAudienceSearchAndPages(t *testing.T) {
	st := open(t)
	ctx := t.Context()
	add(t, st, store.Fields{"first_name": "Ada", "company": "100% Engines"}, "Paris")
	add(t, st, store.Fields{"first_name": "Alan", "connected_on": "2026-03-14"})
	add(t, st, store.Fields{"first_name": "Old", "connected_on": "2019-06-01"})

	for _, c := range []store.Campaign{
		{Name: "Paris follow-up", Event: "Paris", Brief: "great meeting you"},
		{Name: "Xmas", Since: "2026-01-01", Channel: "email"},
	} {
		if _, err := st.SaveCampaign(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name string
		f    store.Filter
		want []string
	}{
		{"event audience", store.Filter{Campaign: "Paris follow-up"}, []string{"Ada"}},
		{"since audience counts import date", store.Filter{Campaign: "Xmas"}, []string{"Ada", "Alan"}},
		{"no campaign", store.Filter{}, []string{"Ada", "Alan", "Old"}},
		{"percent is literal", store.Filter{Search: "100%"}, []string{"Ada"}},
		{"underscore is literal", store.Filter{Search: "_"}, []string{}},
		{"status", store.Filter{Status: "sent"}, []string{}},
	}
	for _, tt := range tests {
		if got := names(t, st, tt.f); !slices.Equal(got, tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
	rows, total, err := st.Query(ctx, store.Filter{Limit: 2, Offset: 2})
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(rows) != 1 || rows[0].FirstName != "Ada" {
		t.Errorf("page 2 of 2: total=%d rows=%v", total, rows)
	}
	camps, err := st.Campaigns(ctx)
	if err != nil || len(camps) != 2 || camps[0].Name != "Xmas" {
		t.Errorf("campaigns = %v, %v", camps, err)
	}
}

func TestSaveCampaignValidates(t *testing.T) {
	st := open(t)
	for _, c := range []store.Campaign{{Name: " "}, {Name: "x", Since: "Dec 5"}} {
		if _, err := st.SaveCampaign(t.Context(), c); err == nil {
			t.Errorf("SaveCampaign(%+v) should fail", c)
		}
	}
	got, err := st.Campaign(t.Context(), "missing")
	if err != nil || got.Name != "missing" || got.Brief != "" {
		t.Errorf("missing campaign = %+v, %v", got, err)
	}
}

func TestMessagesPerCampaign(t *testing.T) {
	st := open(t)
	ctx := t.Context()
	id, _ := add(t, st, store.Fields{"first_name": "Ada"})
	draft, channel := "Hi Ada", "email"
	if _, err := st.SaveMessage(ctx, id, "Paris", store.Message{Draft: &draft, Channel: &channel}); err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	sent, err := st.MarkSent(ctx, id, "Paris", day)
	if err != nil {
		t.Fatal(err)
	}
	if sent.Status != "sent" || sent.SentAt != "2026-12-08" || sent.Draft != draft || sent.Channel != channel {
		t.Errorf("sent row = %+v", sent)
	}
	xmas, err := st.Get(ctx, id, "Xmas")
	if err != nil {
		t.Fatal(err)
	}
	if xmas.Status != "new" || xmas.Draft != "" || xmas.LastContacted != "2026-12-08" {
		t.Errorf("other campaign should be untouched but know the last contact: %+v", xmas)
	}
	if _, err := st.SaveMessage(ctx, 999, "", store.Message{}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("message for missing contact: %v", err)
	}
}

func TestSettings(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	if v, err := st.Setting(ctx, "agent"); err != nil || v != "" {
		t.Fatalf("unset = %q, %v", v, err)
	}
	for _, v := range []string{"claude -p", "codex exec -"} {
		if err := st.SetSetting(ctx, "agent", v); err != nil {
			t.Fatal(err)
		}
	}
	if v, _ := st.Setting(ctx, "agent"); v != "codex exec -" {
		t.Errorf("agent = %q", v)
	}
}

func TestCleanLinkedIn(t *testing.T) {
	for _, tt := range [][2]string{
		{"https://www.linkedin.com/in/DavenportJW/", "https://www.linkedin.com/in/davenportjw"},
		{"linkedin.com/in/ada?trk=public", "https://www.linkedin.com/in/ada"},
		{" https://example.com/ada ", "https://example.com/ada"}, // not LinkedIn: trimmed only
	} {
		in, want := tt[0], tt[1]
		if got := store.CleanLinkedIn(in); got != want {
			t.Errorf("CleanLinkedIn(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestVersionSeesOtherProcesses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.db")
	app, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = app.Close() }()
	before, err := app.Version(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel() // a poll the window gave up on still gets an answer, and leaves the connection working
	if same, err := app.Version(cancelled); err != nil || same != before {
		t.Errorf("cancelled poll: %d %v", same, err)
	}
	if same, _ := app.Version(t.Context()); same != before {
		t.Errorf("no change, but version moved %d -> %d", before, same)
	}
	other, err := store.Open(t.Context(), path) // stands in for `reprise mcp` in another process
	if err != nil {
		t.Fatal(err)
	}
	add(t, other, store.Fields{"first_name": "Ada"})
	_ = other.Close()
	if after, _ := app.Version(t.Context()); after == before {
		t.Error("a write from another connection should change the version")
	}
}

func TestHistoryKeepsWhatAChangeReplaced(t *testing.T) {
	st := open(t)
	ctx := t.Context()
	id, _ := add(t, st, store.Fields{"first_name": "Ada", "linkedin_url": "https://www.linkedin.com/in/ada"})
	for _, f := range []store.Fields{
		{"linkedin_url": ""},      // an accident
		{"first_name": "Ad"},      // typing, saved as you go:
		{"first_name": "Adaline"}, // one change, not two
		{"first_name": "Adaline"}, // no change at all
	} {
		if err := st.Update(ctx, id, f); err != nil {
			t.Fatal(err)
		}
	}
	changes, err := st.History(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(changes))
	for _, c := range changes {
		got = append(got, c.Field+"="+c.Old)
	}
	want := []string{"first_name=Ada", "linkedin_url=https://www.linkedin.com/in/ada"}
	if !slices.Equal(got, want) {
		t.Fatalf("history = %v, want %v (newest first)", got, want)
	}
	if changes[0].At == "" {
		t.Error("a change has no time")
	}
}

func TestOpenAddsCCToOlderDatabases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE contacts (id INTEGER PRIMARY KEY,
	first_name TEXT NOT NULL DEFAULT '', last_name TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '', company TEXT NOT NULL DEFAULT '', linkedin_url TEXT NOT NULL DEFAULT '',
	connected_on TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT '', context TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP);
	INSERT INTO contacts (first_name, email) VALUES ('Ada', 'ada@example.com')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Update(t.Context(), 1, store.Fields{"cc": "bob@example.com"}); err != nil {
		t.Fatal(err)
	}
	c, err := st.Get(t.Context(), 1, "")
	if err != nil || c.CC != "bob@example.com" {
		t.Fatalf("cc = %q, %v", c.CC, err)
	}
}
