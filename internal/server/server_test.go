package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/dan2k3k4/reprise-crm/internal/server"
	"github.com/dan2k3k4/reprise-crm/internal/store"
)

const origin = "http://localhost:8765"

var files = fstest.MapFS{
	"static/index.html":      {Data: []byte(`<head><script>theme()</script></head>`)},
	"static/app.css":         {Data: []byte(`body{}`)},
	"static/bricolage.woff2": {Data: []byte("wOF2")},
	// dist/app.js deliberately missing: the "run make web" message is tested
}

func setup(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h, err := server.New(st, files)
	if err != nil {
		t.Fatal(err)
	}
	return h, st
}

// call sends a request the way the browser app does, unless headers override it.
func call(t *testing.T, h http.Handler, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Host = "localhost:8765"
	if method == http.MethodPost {
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i] == "Host" {
			req.Host = headers[i+1]
		} else {
			req.Header.Set(headers[i], headers[i+1])
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, h, http.MethodGet, path, "")
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return v
}

func TestSecurity(t *testing.T) {
	h, _ := setup(t)
	tests := []struct {
		name    string
		method  string
		body    string
		headers []string
		want    int
	}{
		{"page loads", http.MethodGet, "", nil, http.StatusOK},
		{"DNS rebinding host", http.MethodGet, "", []string{"Host", "evil.example:8765"}, http.StatusForbidden},
		{"cross-site origin", http.MethodPost, "{}", []string{"Origin", "https://evil.example"}, http.StatusForbidden},
		{"missing origin", http.MethodPost, "{}", []string{"Origin", ""}, http.StatusForbidden},
		{"form post", http.MethodPost, "{}", []string{"Content-Type", "text/plain"}, http.StatusUnsupportedMediaType},
		{"bad JSON", http.MethodPost, "[1", nil, http.StatusBadRequest},
		{"wrong JSON type", http.MethodPost, `{"ids": "x"}`, nil, http.StatusBadRequest},
		{"too large", http.MethodPost, `{"event":"` + strings.Repeat("x", 21<<20) + `"}`, nil, http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		path := "/api/tag"
		if tt.method == http.MethodGet {
			path = "/"
		}
		if w := call(t, h, tt.method, path, tt.body, tt.headers...); w.Code != tt.want {
			t.Errorf("%s: got %d (%s), want %d", tt.name, w.Code, w.Body.String(), tt.want)
		}
	}
	w := get(t, h, "/")
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "'sha256-") || !strings.Contains(csp, "trusted-types 'none'") {
		t.Errorf("CSP = %q", csp)
	}
	for _, header := range []string{"X-Frame-Options", "Referrer-Policy", "X-Content-Type-Options"} {
		if w.Header().Get(header) == "" {
			t.Errorf("missing %s", header)
		}
	}
}

func TestStaticFiles(t *testing.T) {
	h, _ := setup(t)
	if w := get(t, h, "/app.css"); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
		t.Errorf("css: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w := get(t, h, "/bricolage.woff2"); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "font/woff2") ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "font-src 'self'") {
		t.Errorf("font: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if w := get(t, h, "/app.js"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "make web") {
		t.Errorf("missing app.js should explain how to build it: %d %s", w.Code, w.Body.String())
	}
	if _, err := server.New(nil, fstest.MapFS{}); err == nil {
		t.Error("New without index.html should fail")
	}
}

type row struct {
	ID      int64    `json:"id"`
	Name    string   `json:"first_name"`
	Events  []string `json:"events"`
	Status  string   `json:"status"`
	Draft   string   `json:"draft"`
	SendURL string   `json:"send_url"`
	Created *bool    `json:"created"`
}

type page struct {
	Total int   `json:"total"`
	Items []row `json:"items"`
}

func TestContactsFlow(t *testing.T) {
	h, _ := setup(t)
	csv := `{"csv": "name,email,linkedin_url\nAda Lovelace,ada@example.com,https://www.linkedin.com/in/ada\nAlan Turing,,\n", "event": "Paris"}`
	if w := call(t, h, http.MethodPost, "/api/import", csv); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"added":2`) {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	p := decode[page](t, get(t, h, "/api/contacts?size=1&page=2"))
	if p.Total != 2 || len(p.Items) != 1 || p.Items[0].Name != "Ada" {
		t.Errorf("page 2: %+v", p)
	}
	ada := p.Items[0]

	added := decode[row](t, call(t, h, http.MethodPost, "/api/contacts", `{"first_name": "Grace", "events": ["Vienna"]}`))
	if added.Created == nil || !*added.Created || added.Events[0] != "Vienna" {
		t.Errorf("add: %+v", added)
	}
	merged := decode[row](t, call(t, h, http.MethodPost, "/api/contacts", `{"email": "ADA@example.com"}`))
	if merged.Created == nil || *merged.Created || merged.ID != ada.ID {
		t.Errorf("same email should merge: %+v", merged)
	}

	call(t, h, http.MethodPost, "/api/tag", `{"ids": [`+itoa(added.ID)+`], "event": "Paris"}`)
	if p = decode[page](t, get(t, h, "/api/contacts?event=Paris")); p.Total != 3 {
		t.Errorf("Paris after tagging Grace: %d", p.Total)
	}
	if p = decode[page](t, get(t, h, "/api/contacts?q=turing")); p.Total != 1 {
		t.Errorf("search: %d", p.Total)
	}
	updated := decode[row](t, call(t, h, http.MethodPost, "/api/contacts/"+itoa(added.ID), `{"first_name": "Grace H"}`))
	if updated.Name != "Grace H" {
		t.Errorf("update: %+v", updated)
	}
	events := get(t, h, "/api/events").Body.String()
	if !strings.Contains(events, `"name":"Paris","count":3`) {
		t.Errorf("events: %s", events)
	}
}

func TestCampaignMessageFlow(t *testing.T) {
	h, st := setup(t)
	id, _, err := st.Add(t.Context(), store.Fields{"first_name": "Ada", "linkedin_url": "https://www.linkedin.com/in/ada"}, []string{"Paris"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/contacts/" + itoa(id)
	if w := call(t, h, http.MethodPost, "/api/campaigns", `{"name": "Xmas", "event": "Paris", "brief": "happy holidays"}`); w.Code != http.StatusOK {
		t.Fatalf("campaign: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, h, http.MethodPost, "/api/campaigns", `{"name": "Bad", "channel": "fax"}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad channel: %d", w.Code)
	}
	if !strings.Contains(get(t, h, "/api/campaigns").Body.String(), "happy holidays") {
		t.Error("campaign not listed")
	}
	saved := decode[row](t, call(t, h, http.MethodPost, path+"/message", `{"campaign": "Xmas", "draft": "Hi Ada", "channel": "linkedin", "status": "drafted"}`))
	if saved.Draft != "Hi Ada" || saved.SendURL != "https://www.linkedin.com/in/ada" {
		t.Errorf("message: %+v", saved)
	}
	if skipped := decode[row](t, call(t, h, http.MethodPost, path+"/message", `{"campaign": "Skip", "status": "skipped"}`)); skipped.Status != "skipped" {
		t.Errorf("skip: %+v", skipped)
	}
	if w := call(t, h, http.MethodPost, path+"/message", `{"status": "lost"}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad status: %d", w.Code)
	}
	if w := call(t, h, http.MethodPost, path+"/message", `{"channel": "fax"}`); w.Code != http.StatusBadRequest {
		t.Errorf("bad channel: %d", w.Code)
	}
	sent := decode[row](t, call(t, h, http.MethodPost, path+"/sent", `{"campaign": "Xmas"}`))
	if sent.Status != "sent" {
		t.Errorf("sent: %+v", sent)
	}
	if got := decode[row](t, get(t, h, path+"?campaign=Xmas")); got.Status != "sent" {
		t.Errorf("get: %+v", got)
	}
	if w := get(t, h, "/api/contacts/999"); w.Code != http.StatusNotFound {
		t.Errorf("missing contact: %d", w.Code)
	}
	if w := get(t, h, "/api/contacts/abc"); w.Code != http.StatusBadRequest {
		t.Errorf("bad id: %d", w.Code)
	}
	if w := get(t, h, "/api/contacts?page=-1"); w.Code != http.StatusBadRequest {
		t.Errorf("bad page: %d", w.Code)
	}
}

func TestDraftAndSettings(t *testing.T) {
	needsUnixTools(t)
	h, st := setup(t)
	id, _, err := st.Add(t.Context(), store.Fields{"first_name": "Ada", "email": "ada@example.com"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := call(t, h, http.MethodPost, "/api/settings", `{"agent": "cat", "samples": "Cheers", "instructions": ""}`); w.Code != http.StatusOK {
		t.Fatalf("settings: %d %s", w.Code, w.Body.String())
	}
	got := get(t, h, "/api/settings").Body.String()
	if !strings.Contains(got, `"agent":"cat"`) || !strings.Contains(got, `"presets":[`) {
		t.Errorf("settings: %s", got)
	}
	drafted := decode[row](t, call(t, h, http.MethodPost, "/api/contacts/"+itoa(id)+"/draft", `{"channel": "email"}`))
	if drafted.Status != "drafted" || !strings.Contains(drafted.Draft, "Ada") || !strings.HasPrefix(drafted.SendURL, "https://mail.google.com/") {
		t.Errorf("draft: %+v", drafted)
	}
	if w := call(t, h, http.MethodPost, "/api/settings/test", `{"agent": "echo ready"}`); w.Code != http.StatusOK {
		t.Errorf("test ok: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, h, http.MethodPost, "/api/settings/test", `{"agent": "echo nope"}`); w.Code != http.StatusInternalServerError {
		t.Errorf("test wrong answer: %d", w.Code)
	}
	if w := call(t, h, http.MethodPost, "/api/settings/test", `{"agent": "false"}`); w.Code != http.StatusBadRequest {
		t.Errorf("test failing tool: %d", w.Code)
	}
}

func TestHistoryAndRestore(t *testing.T) {
	h, st := setup(t)
	id, _, err := st.Add(t.Context(), store.Fields{"first_name": "Ada", "notes": "met at the booth"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/contacts/" + itoa(id)
	if w := call(t, h, http.MethodPost, path, `{"notes":""}`); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	changes := decode[[]store.Change](t, get(t, h, path+"/history"))
	if len(changes) != 1 || changes[0].Field != "notes" || changes[0].Old != "met at the booth" {
		t.Fatalf("history = %+v", changes)
	}
	// restoring is an ordinary save of the old value
	row := decode[map[string]any](t, call(t, h, http.MethodPost, path, `{"notes":"met at the booth"}`))
	if row["notes"] != "met at the booth" {
		t.Errorf("restored notes = %v", row["notes"])
	}
	if w := get(t, h, "/api/contacts/999/history"); w.Code != http.StatusNotFound {
		t.Errorf("history of nobody = %d, want 404", w.Code)
	}
}

func TestContactsListShowsEveryone(t *testing.T) {
	h, st := setup(t)
	ctx := t.Context()
	for _, p := range []struct{ name, event string }{{"Ada", "Paris"}, {"Ken", "LinkedIn"}} {
		if _, _, err := st.Add(ctx, store.Fields{"first_name": p.name}, []string{p.event}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.SaveCampaign(ctx, store.Campaign{Name: "Paris", Event: "Paris"}); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{
		"campaign=Paris":                  1, // the queue: the campaign's audience
		"campaign=Paris&all=1":            2, // the Contacts list: everyone
		"campaign=Paris&all=1&status=new": 1, // a status: at that point in the campaign
	} {
		if got := decode[page](t, get(t, h, "/api/contacts?"+query)).Total; got != want {
			t.Errorf("%s: %d contacts, want %d", query, got, want)
		}
	}
}

func itoa(id int64) string { return strconv.FormatInt(id, 10) }

// needsUnixTools skips tests that use cat/echo/true/false as a stand-in AI tool.
func needsUnixTools(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses Unix tools as a fake AI command")
	}
}

func TestSendAndVersion(t *testing.T) {
	h, st := setup(t)
	var handed []string
	defer server.StubSend(func(_ context.Context, r *store.Row) error {
		handed = append(handed, r.Draft)
		return nil
	})()
	id, _, err := st.Add(t.Context(), store.Fields{"first_name": "Ada", "linkedin_url": "https://www.linkedin.com/in/ada"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/contacts/" + itoa(id)
	v1 := decode[struct{ Version int64 }](t, get(t, h, "/api/version")).Version
	call(t, h, http.MethodPost, path+"/message", `{"draft": "Hi Ada"}`)
	if w := call(t, h, http.MethodPost, path+"/send", `{}`); w.Code != http.StatusOK || len(handed) != 1 || handed[0] != "Hi Ada" {
		t.Errorf("send: %d %v", w.Code, handed)
	}
	if w := call(t, h, http.MethodPost, "/api/contacts/999/send", `{}`); w.Code != http.StatusNotFound {
		t.Errorf("send to missing contact: %d", w.Code)
	}
	if v2 := decode[struct{ Version int64 }](t, get(t, h, "/api/version")).Version; v2 == v1 {
		t.Error("saving a draft should change the version")
	}
}

func TestConnect(t *testing.T) {
	h, _ := setup(t)
	var asked []string
	defer server.StubConnect(func(app string) error {
		asked = append(asked, app)
		if app == "claude-code" {
			return store.Invalid("Claude Code isn't installed")
		}
		return nil
	})()
	if w := call(t, h, http.MethodPost, "/api/connect/claude-desktop", `{}`); w.Code != http.StatusOK {
		t.Errorf("desktop: %d", w.Code)
	}
	if w := call(t, h, http.MethodPost, "/api/connect/claude-code", `{}`); w.Code != http.StatusBadRequest {
		t.Errorf("code: %d", w.Code)
	}
	if w := call(t, h, http.MethodPost, "/api/connect/other", `{}`); w.Code != http.StatusNotFound {
		t.Errorf("unknown app: %d", w.Code)
	}
	if len(asked) != 2 {
		t.Errorf("asked %v", asked)
	}
}

func TestAskClaude(t *testing.T) {
	h, st := setup(t)
	var asked string
	defer server.StubAskClaude(func(request string) error {
		asked = request
		return nil
	})()
	if _, err := st.SaveCampaign(t.Context(), store.Campaign{Name: "Paris"}); err != nil {
		t.Fatal(err)
	}
	if w := call(t, h, http.MethodPost, "/api/ask-claude", `{"campaign": "Paris"}`); w.Code != http.StatusOK ||
		!strings.Contains(asked, `campaign "Paris"`) || !strings.Contains(asked, "save_draft") {
		t.Errorf("ask: %d %q", w.Code, asked)
	}
}

func TestAutoUpdateSetting(t *testing.T) {
	h, _ := setup(t)
	if body := get(t, h, "/api/updates").Body.String(); !strings.Contains(body, `"auto":true`) {
		t.Errorf("on by default: %s", body)
	}
	call(t, h, http.MethodPost, "/api/updates", `{"auto": false}`)
	if body := get(t, h, "/api/updates").Body.String(); !strings.Contains(body, `"auto":false`) {
		t.Errorf("turned off: %s", body)
	}
}

func TestWindowServesItsOwnWebview(t *testing.T) {
	_, st := setup(t)
	h, err := server.NewForWindow(st, files)
	if err != nil {
		t.Fatal(err)
	}
	// the webview asks for wails://localhost (macOS) or http://wails.localhost (Windows)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://wails.localhost/api/contacts",
		strings.NewReader(`{"first_name": "Ada"}`))
	req.Header.Set("Origin", "wails://localhost")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Security-Policy") == "" {
		t.Errorf("window request: %d %s", w.Code, w.Body)
	}
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://wails.localhost/api/contacts", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain") // still no simple cross-site form posts
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain post: %d", w.Code)
	}
}
