package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/dan2k3k4/reprise-crm/internal/compose"
	"github.com/dan2k3k4/reprise-crm/internal/desktop"
	"github.com/dan2k3k4/reprise-crm/internal/importer"
	"github.com/dan2k3k4/reprise-crm/internal/store"
	"github.com/dan2k3k4/reprise-crm/internal/update"
)

// rowJSON is a row plus where to finish sending it.
type rowJSON struct {
	store.Row
	SendURL string `json:"send_url"`
	Created *bool  `json:"created,omitempty"` // set when adding: false means merged into an existing contact
}

func withURL(r store.Row, account string) rowJSON {
	return rowJSON{Row: r, SendURL: compose.SendURL(&r, account)}
}

// gmailAccount is the account Gmail links open in; "" (Gmail's default account) if unset.
func (s *Server) gmailAccount(ctx context.Context) string {
	v, _ := s.st.Setting(ctx, "gmail_account") // on error: Gmail's default account
	return v
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return fmt.Errorf("decode request: %w", err)
	}
	return nil
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return 0, store.Invalid("contact id must be a number")
	}
	return id, nil
}

func queryInt(r *http.Request, key string, fallback int) (int, error) {
	v := r.URL.Query().Get(key)
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, store.Invalid(key + " must be a positive number")
	}
	return n, nil
}

type page struct {
	Total int       `json:"total"`
	Items []rowJSON `json:"items"`
}

func (s *Server) listContacts(r *http.Request) (any, error) {
	size, err := queryInt(r, "size", 50)
	if err != nil {
		return nil, err
	}
	num, err := queryInt(r, "page", 1)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	f := store.Filter{
		Campaign: q.Get("campaign"), Event: q.Get("event"), Status: q.Get("status"), Search: q.Get("q"),
		Limit: size, Offset: max(num-1, 0) * size,
		// all=1 (the Contacts list): everyone, unless a status asks who is at that point in the campaign
		AnyAudience: q.Get("all") == "1" && q.Get("status") == "",
	}
	rows, total, err := s.st.Query(r.Context(), f)
	if err != nil {
		return nil, err
	}
	out, account := page{Total: total, Items: make([]rowJSON, 0, len(rows))}, s.gmailAccount(r.Context())
	for i := range rows {
		out.Items = append(out.Items, withURL(rows[i], account))
	}
	return out, nil
}

func (s *Server) getContact(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	row, err := s.st.Get(r.Context(), id, r.URL.Query().Get("campaign"))
	if err != nil {
		return nil, err
	}
	return withURL(row, s.gmailAccount(r.Context())), nil
}

func (s *Server) history(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	if _, err := s.st.Get(r.Context(), id, ""); err != nil {
		return nil, err // 404 for someone who doesn't exist
	}
	changes, err := s.st.History(r.Context(), id)
	if err != nil {
		return nil, err
	}
	return changes, nil
}

// contactInput is a contact form: its fields, plus the campaign the page is showing.
type contactInput struct {
	fields   store.Fields
	events   []string
	campaign string
}

func (c *contactInput) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("contact: %w", err)
	}
	c.fields = store.Fields{}
	for _, name := range store.ContactFields {
		if v, ok := raw[name]; ok {
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return fmt.Errorf("contact field %s: %w", name, err)
			}
			c.fields[name] = s
		}
	}
	if v, ok := raw["events"]; ok {
		if err := json.Unmarshal(v, &c.events); err != nil {
			return fmt.Errorf("contact events: %w", err)
		}
	}
	if v, ok := raw["campaign"]; ok {
		if err := json.Unmarshal(v, &c.campaign); err != nil {
			return fmt.Errorf("contact campaign: %w", err)
		}
	}
	return nil
}

func (s *Server) addContact(r *http.Request) (any, error) {
	var in contactInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	id, created, err := s.st.Add(r.Context(), in.fields, in.events)
	if err != nil {
		return nil, err
	}
	row, err := s.st.Get(r.Context(), id, in.campaign)
	if err != nil {
		return nil, err
	}
	out := withURL(row, s.gmailAccount(r.Context()))
	out.Created = &created
	return out, nil
}

func (s *Server) updateContact(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in contactInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.st.Update(r.Context(), id, in.fields); err != nil {
		return nil, err
	}
	row, err := s.st.Get(r.Context(), id, in.campaign)
	if err != nil {
		return nil, err
	}
	return withURL(row, s.gmailAccount(r.Context())), nil
}

type messageInput struct {
	Campaign string `json:"campaign"`
	store.Message
}

var statuses = map[string]bool{"new": true, "drafted": true, "sent": true, "skipped": true}

func (s *Server) saveMessage(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in messageInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Status != nil && !statuses[*in.Status] {
		return nil, store.Invalid("status must be new, drafted, sent or skipped")
	}
	if in.Channel != nil && *in.Channel != compose.ChannelLinkedIn && *in.Channel != compose.ChannelEmail {
		return nil, store.Invalid("channel must be linkedin or email")
	}
	row, err := s.st.SaveMessage(r.Context(), id, in.Campaign, in.Message)
	if err != nil {
		return nil, err
	}
	return withURL(row, s.gmailAccount(r.Context())), nil
}

type draftInput struct {
	Campaign string `json:"campaign"`
	Channel  string `json:"channel"`
}

func (s *Server) draft(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in draftInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	row, err := compose.Draft(r.Context(), s.st, id, in.Campaign, in.Channel)
	if err != nil {
		return nil, err
	}
	return withURL(row, s.gmailAccount(r.Context())), nil
}

func (s *Server) markSent(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in draftInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	row, err := s.st.MarkSent(r.Context(), id, in.Campaign, s.now())
	if err != nil {
		return nil, err
	}
	return withURL(row, s.gmailAccount(r.Context())), nil
}

// handOver copies or opens the message for the person to send; tests replace it.
var handOver = desktop.Send

// send hands a saved draft over: the server builds the link from the contact, so the page never
// chooses what gets opened, and it works the same in a browser tab and the desktop window.
func (s *Server) send(r *http.Request) (any, error) {
	id, err := pathID(r)
	if err != nil {
		return nil, err
	}
	var in draftInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	row, err := s.st.Get(r.Context(), id, in.Campaign)
	if err != nil {
		return nil, err
	}
	if err := handOver(r.Context(), &row, s.gmailAccount(r.Context())); err != nil {
		return nil, err
	}
	return withURL(row, s.gmailAccount(r.Context())), nil
}

// connectors add reprise to Claude; tests replace them.
var connectors = map[string]func(context.Context) error{
	"claude-desktop": desktop.ConnectClaudeDesktop,
	"claude-code":    desktop.ConnectClaudeCode,
}

func (*Server) connect(r *http.Request) (any, error) {
	connect, ok := connectors[r.PathValue("app")]
	if !ok {
		return nil, store.ErrNotFound
	}
	if err := connect(r.Context()); err != nil {
		return nil, err
	}
	return okBody{true}, nil
}

// askClaude hands a drafting request to Claude Desktop; tests replace it.
var askClaude = desktop.AskClaude

type askInput struct {
	Campaign string `json:"campaign"`
}

type askBody struct {
	Request string `json:"request"`
}

// ask is "Draft all" without an AI tool reprise can run: Claude Desktop does the drafting.
func (s *Server) ask(r *http.Request) (any, error) {
	var in askInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	camp, err := s.st.Campaign(r.Context(), in.Campaign)
	if err != nil {
		return nil, err
	}
	request := fmt.Sprintf("Using the reprise tools, draft a follow-up for everyone still new in my reprise campaign %q: "+
		"for each person call prepare_draft, write the message exactly as its prompt asks, and save it with save_draft.", camp.Name)
	return askBody{request}, askClaude(r.Context(), request)
}

type updatesBody struct {
	Version string `json:"version"`
	Auto    bool   `json:"auto"`
	Ready   string `json:"ready"` // downloaded, installs when the app quits
}

func (s *Server) updates(r *http.Request) (any, error) {
	v, err := s.st.Setting(r.Context(), update.Setting)
	return updatesBody{Version: desktop.Version, Auto: v != "off", Ready: update.Ready()}, err
}

type autoInput struct {
	Auto bool `json:"auto"`
}

func (s *Server) saveUpdates(r *http.Request) (any, error) {
	var in autoInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	value := "on"
	if !in.Auto {
		value = "off"
	}
	if err := s.st.SetSetting(r.Context(), update.Setting, value); err != nil {
		return nil, err
	}
	return s.updates(r)
}

type versionBody struct {
	Version int64 `json:"version"`
}

// version lets an open window notice changes made elsewhere, such as Claude saving drafts.
func (s *Server) version(r *http.Request) (any, error) {
	v, err := s.st.Version(r.Context())
	return versionBody{v}, err
}

type tagInput struct {
	IDs    []int64 `json:"ids"`
	Event  string  `json:"event"`
	Remove bool    `json:"remove"`
}

type okBody struct {
	OK bool `json:"ok"`
}

func (s *Server) tag(r *http.Request) (any, error) {
	var in tagInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := s.st.Tag(r.Context(), in.IDs, in.Event, in.Remove); err != nil {
		return nil, err
	}
	return okBody{true}, nil
}

type importInput struct {
	CSV   string `json:"csv"`
	Event string `json:"event"`
}

func (s *Server) importCSV(r *http.Request) (any, error) {
	var in importInput
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	return importer.Import(r.Context(), s.st, strings.NewReader(in.CSV), in.Event)
}

func (s *Server) events(r *http.Request) (any, error) { return s.st.Events(r.Context()) }

func (s *Server) campaigns(r *http.Request) (any, error) { return s.st.Campaigns(r.Context()) }

func (s *Server) saveCampaign(r *http.Request) (any, error) {
	var in store.Campaign
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Channel != "" && in.Channel != compose.ChannelLinkedIn && in.Channel != compose.ChannelEmail {
		return nil, store.Invalid("channel must be linkedin, email or empty")
	}
	return s.st.SaveCampaign(r.Context(), in)
}

type settingsBody struct {
	compose.Settings
	Presets  []compose.Preset `json:"presets"`
	Detected string           `json:"detected"` // what an empty Agent falls back to
}

func (s *Server) settings(r *http.Request) (any, error) {
	set, err := compose.LoadSettings(r.Context(), s.st)
	if err != nil {
		return nil, err
	}
	return settingsBody{Settings: set, Presets: compose.Presets, Detected: compose.Detect()}, nil
}

func (s *Server) saveSettings(r *http.Request) (any, error) {
	var in compose.Settings
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if err := compose.SaveSettings(r.Context(), s.st, in); err != nil {
		return nil, err
	}
	return s.settings(r)
}

type testResult struct {
	Reply string `json:"reply"`
}

// testAgent checks the AI command with a tiny prompt, so a bad setup shows up before drafting.
func (*Server) testAgent(r *http.Request) (any, error) {
	var in compose.Settings
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	reply, err := compose.Run(r.Context(), in.AgentCommand(), "Reply with exactly: ready")
	if err != nil {
		return nil, store.Invalid(err.Error())
	}
	if !strings.Contains(strings.ToLower(reply), "ready") {
		return nil, errors.New("the tool answered, but not as expected: " + reply)
	}
	return testResult{reply}, nil
}
