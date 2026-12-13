// Package mcpserver lets Claude (Desktop or Code) work with reprise over the Model Context Protocol.
// Claude reads the contacts and the same writing instructions reprise's own drafting uses, then saves
// drafts back. Nothing here sends a message: sending always stays with the person, in reprise.
package mcpserver

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dan2k3k4/reprise-crm/internal/compose"
	"github.com/dan2k3k4/reprise-crm/internal/importer"
	"github.com/dan2k3k4/reprise-crm/internal/store"
)

const instructions = `reprise is the user's personal CRM for following up with people they met.
To draft follow-ups: list_campaigns, find_contacts with the campaign and status "new", then for each
person call prepare_draft, write the message exactly as its prompt asks, and save it with save_draft.
Write one message per person. Never claim a message was sent: the user reviews and sends every one.`

// New returns the MCP server. full adds the tools that change contacts and campaigns, for Claude
// Code; without it, Claude can read and save drafts and notes only (the Claude Desktop extension).
func New(st *store.Store, version string, full bool) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "reprise", Title: "reprise", Version: version},
		&mcp.ServerOptions{Instructions: instructions})
	t := tools{st}
	read := &mcp.ToolAnnotations{ReadOnlyHint: true}
	write := &mcp.ToolAnnotations{DestructiveHint: new(false)}
	mcp.AddTool(s, &mcp.Tool{
		Name: "list_campaigns", Annotations: read,
		Description: "List campaigns: a named group of people with a brief every message follows.",
	}, t.campaigns)
	mcp.AddTool(s, &mcp.Tool{
		Name: "list_events", Annotations: read,
		Description: "List the events contacts are tagged with, and how many people each has.",
	}, t.events)
	mcp.AddTool(s, &mcp.Tool{
		Name: "find_contacts", Annotations: read,
		Description: "Find contacts. With a campaign, returns its audience and each person's message status for it.",
	}, t.find)
	mcp.AddTool(s, &mcp.Tool{
		Name: "prepare_draft", Annotations: read,
		Description: "Get everything to write one follow-up: the contact, the channel and the full writing prompt " +
			"(campaign brief, the user's writing voice and rules). Write the message exactly as the prompt asks.",
	}, t.prepare)
	mcp.AddTool(s, &mcp.Tool{
		Name: "save_draft", Annotations: write,
		Description: "Save a draft for the user to review and send. Refuses to replace an existing draft unless replace is true.",
	}, t.saveDraft)
	mcp.AddTool(s, &mcp.Tool{
		Name: "add_note", Annotations: write,
		Description: "Add a dated note to a contact, such as what you talked about.",
	}, t.addNote)
	if full {
		mcp.AddTool(s, &mcp.Tool{
			Name: "import_csv", Annotations: write,
			Description: "Import contacts from a CSV file (badge scans, LinkedIn Connections.csv). People already there are merged.",
		}, t.importCSV)
		mcp.AddTool(s, &mcp.Tool{
			Name: "add_contact", Annotations: write,
			Description: "Add a contact, or merge into the existing one with the same email or LinkedIn URL.",
		}, t.addContact)
		mcp.AddTool(s, &mcp.Tool{
			Name: "update_contact", Annotations: write,
			Description: "Change a contact's fields. Only the fields given are changed.",
		}, t.updateContact)
		mcp.AddTool(s, &mcp.Tool{
			Name: "tag_contacts", Annotations: write,
			Description: "Tag contacts with an event they were met at, or remove the tag.",
		}, t.tag)
		mcp.AddTool(s, &mcp.Tool{
			Name: "save_campaign", Annotations: write,
			Description: "Create or update a campaign. Only the fields given are changed on an existing one.",
		}, t.saveCampaign)
	}
	return s
}

// Run serves MCP over in and out (stdin and stdout for Claude) until the client disconnects.
func Run(ctx context.Context, st *store.Store, version string, full bool, in io.Reader, out io.Writer) error {
	transport := &mcp.IOTransport{Reader: io.NopCloser(in), Writer: nopCloser{out}}
	if err := New(st, version, full).Run(ctx, transport); err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	return nil
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

type tools struct{ st *store.Store }

type none struct{}

func (t tools) campaigns(ctx context.Context, _ *mcp.CallToolRequest, _ none) (*mcp.CallToolResult, list[store.Campaign], error) {
	c, err := t.st.Campaigns(ctx)
	return nil, list[store.Campaign]{c}, err
}

func (t tools) events(ctx context.Context, _ *mcp.CallToolRequest, _ none) (*mcp.CallToolResult, list[store.EventCount], error) {
	e, err := t.st.Events(ctx)
	return nil, list[store.EventCount]{e}, err
}

// list wraps a slice: structured tool output must be an object.
type list[T any] struct {
	Items []T `json:"items"`
}

type findInput struct {
	Campaign string `json:"campaign,omitempty" jsonschema:"campaign name: limits to its audience and shows its message status"`
	Event    string `json:"event,omitempty" jsonschema:"only people tagged with this event"`
	Status   string `json:"status,omitempty" jsonschema:"new, drafted, sent or skipped (for the campaign)"`
	Search   string `json:"search,omitempty" jsonschema:"text to find in name, email, company, title or notes"`
	Limit    int    `json:"limit,omitempty" jsonschema:"most to return, default 50"`
}

// contact is a compact view of a store.Row for lists.
type contact struct {
	ID            int64    `json:"id"`
	Name          string   `json:"name"`
	Title         string   `json:"title,omitempty"`
	Company       string   `json:"company,omitempty"`
	Events        []string `json:"events,omitempty"`
	Status        string   `json:"status"`
	HasDraft      bool     `json:"has_draft"`
	LastContacted string   `json:"last_contacted,omitempty"`
}

type found struct {
	Total int       `json:"total"`
	Items []contact `json:"items"`
}

func (t tools) find(ctx context.Context, _ *mcp.CallToolRequest, in findInput) (*mcp.CallToolResult, found, error) {
	if in.Limit <= 0 {
		in.Limit = 50
	}
	rows, total, err := t.st.Query(ctx, store.Filter{
		Campaign: in.Campaign, Event: in.Event, Status: in.Status, Search: in.Search, Limit: in.Limit,
	})
	out := found{Total: total, Items: make([]contact, 0, len(rows))}
	for i := range rows {
		r := &rows[i]
		out.Items = append(out.Items, contact{
			ID: r.ID, Name: r.Name(), Title: r.Title, Company: r.Company, Events: r.Events,
			Status: r.Status, HasDraft: r.Draft != "", LastContacted: r.LastContacted,
		})
	}
	return nil, out, err
}

type draftInput struct {
	ID       int64  `json:"id" jsonschema:"the contact's id"`
	Campaign string `json:"campaign,omitempty" jsonschema:"campaign name; empty for a one-off message"`
	Channel  string `json:"channel,omitempty" jsonschema:"linkedin or email; empty picks one for the person"`
}

// check refuses a campaign that doesn't exist (a typo would save drafts nobody sees) and a channel
// reprise can't send on.
func (t tools) check(ctx context.Context, in *draftInput) error {
	if in.Channel != "" && in.Channel != compose.ChannelLinkedIn && in.Channel != compose.ChannelEmail {
		return store.Invalid("channel must be linkedin or email")
	}
	if in.Campaign == "" {
		return nil
	}
	campaigns, err := t.st.Campaigns(ctx)
	if err != nil {
		return err
	}
	for _, c := range campaigns {
		if c.Name == in.Campaign {
			return nil
		}
	}
	return store.Invalid(fmt.Sprintf("there is no campaign %q: list_campaigns shows them", in.Campaign))
}

func (t tools) prepare(ctx context.Context, _ *mcp.CallToolRequest, in draftInput) (*mcp.CallToolResult, compose.Request, error) {
	if err := t.check(ctx, &in); err != nil {
		return nil, compose.Request{}, err
	}
	req, err := compose.Prepare(ctx, t.st, in.ID, in.Campaign, in.Channel)
	return nil, req, err
}

type saveInput struct {
	draftInput
	Draft   string `json:"draft" jsonschema:"the message; for email start with a Subject: line"`
	Replace bool   `json:"replace,omitempty" jsonschema:"replace an existing draft (the user may have edited it)"`
}

type saved struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

func (t tools) saveDraft(ctx context.Context, _ *mcp.CallToolRequest, in saveInput) (*mcp.CallToolResult, saved, error) {
	draft := strings.TrimSpace(in.Draft)
	if draft == "" {
		return nil, saved{}, store.Invalid("draft is empty")
	}
	if err := t.check(ctx, &in.draftInput); err != nil {
		return nil, saved{}, err
	}
	row, err := t.st.Get(ctx, in.ID, in.Campaign)
	if err != nil {
		return nil, saved{}, err
	}
	if row.Draft != "" && !in.Replace {
		return nil, saved{}, store.Invalid(row.Name() + " already has a draft, which the user may have edited; pass replace: true only if they asked")
	}
	if row.Status == "sent" {
		return nil, saved{}, store.Invalid(row.Name() + " was already sent this message")
	}
	channel := in.Channel
	if channel == "" {
		camp, err := t.st.Campaign(ctx, in.Campaign)
		if err != nil {
			return nil, saved{}, err
		}
		channel = compose.Channel(&row, camp.Channel)
	}
	status := "drafted"
	row, err = t.st.SaveMessage(ctx, in.ID, in.Campaign, store.Message{Channel: &channel, Draft: &draft, Status: &status})
	return nil, saved{ID: row.ID, Name: row.Name(), Status: row.Status}, err
}

type noteInput struct {
	ID   int64  `json:"id" jsonschema:"the contact's id"`
	Note string `json:"note"`
}

func (t tools) addNote(ctx context.Context, _ *mcp.CallToolRequest, in noteInput) (*mcp.CallToolResult, saved, error) {
	note := strings.TrimSpace(in.Note)
	if note == "" {
		return nil, saved{}, store.Invalid("note is empty")
	}
	row, err := t.st.Get(ctx, in.ID, "")
	if err != nil {
		return nil, saved{}, err
	}
	notes := strings.TrimSpace(row.Notes + "\n" + time.Now().Format(time.DateOnly) + ": " + note)
	if err := t.st.Update(ctx, in.ID, store.Fields{"notes": notes}); err != nil {
		return nil, saved{}, err
	}
	return nil, saved{ID: row.ID, Name: row.Name(), Status: row.Status}, nil
}

type importInput struct {
	Path  string `json:"path" jsonschema:"absolute path to the CSV file"`
	Event string `json:"event,omitempty" jsonschema:"tag everyone in the file with this event"`
}

func (t tools) importCSV(ctx context.Context, _ *mcp.CallToolRequest, in importInput) (*mcp.CallToolResult, importer.Result, error) {
	f, err := os.Open(in.Path)
	if err != nil {
		return nil, importer.Result{}, fmt.Errorf("open csv: %w", err)
	}
	defer func() { _ = f.Close() }() // read-only
	res, err := importer.Import(ctx, t.st, f, in.Event)
	return nil, res, err
}

// contactInput holds contact fields; empty ones are ignored.
type contactInput struct {
	FirstName   string `json:"first_name,omitempty"`
	LastName    string `json:"last_name,omitempty"`
	Email       string `json:"email,omitempty"`
	AlsoTo      string `json:"also_to,omitempty" jsonschema:"more email addresses to send to, comma separated"`
	CC          string `json:"cc,omitempty" jsonschema:"more email addresses to copy, comma separated"`
	Title       string `json:"title,omitempty" jsonschema:"job title"`
	Company     string `json:"company,omitempty"`
	LinkedInURL string `json:"linkedin_url,omitempty"`
	ConnectedOn string `json:"connected_on,omitempty" jsonschema:"YYYY-MM-DD"`
	Notes       string `json:"notes,omitempty" jsonschema:"what you talked about"`
	Context     string `json:"context,omitempty" jsonschema:"what to mention in their drafts"`
}

func (c *contactInput) fields() store.Fields {
	f := store.Fields{}
	for k, v := range map[string]string{
		"first_name": c.FirstName, "last_name": c.LastName, "email": c.Email, "also_to": c.AlsoTo, "cc": c.CC, "title": c.Title,
		"company": c.Company, "linkedin_url": c.LinkedInURL, "connected_on": c.ConnectedOn,
		"notes": c.Notes, "context": c.Context,
	} {
		if v != "" {
			f[k] = v
		}
	}
	return f
}

type addInput struct {
	contactInput
	Events []string `json:"events,omitempty" jsonschema:"events you met them at"`
}

type added struct {
	ID      int64 `json:"id"`
	Created bool  `json:"created" jsonschema:"false when merged into an existing contact"`
}

func (t tools) addContact(ctx context.Context, _ *mcp.CallToolRequest, in addInput) (*mcp.CallToolResult, added, error) {
	id, created, err := t.st.Add(ctx, in.fields(), in.Events)
	return nil, added{ID: id, Created: created}, err
}

type updateInput struct {
	ID int64 `json:"id"`
	contactInput
}

func (t tools) updateContact(ctx context.Context, _ *mcp.CallToolRequest, in updateInput) (*mcp.CallToolResult, added, error) {
	return nil, added{ID: in.ID}, t.st.Update(ctx, in.ID, in.fields())
}

type tagInput struct {
	IDs    []int64 `json:"ids" jsonschema:"contact ids"`
	Event  string  `json:"event"`
	Remove bool    `json:"remove,omitempty" jsonschema:"remove the tag instead of adding it"`
}

type tagged struct {
	Count int `json:"count"`
}

func (t tools) tag(ctx context.Context, _ *mcp.CallToolRequest, in tagInput) (*mcp.CallToolResult, tagged, error) {
	return nil, tagged{Count: len(in.IDs)}, t.st.Tag(ctx, in.IDs, in.Event, in.Remove)
}

type campaignInput struct {
	Name    string  `json:"name"`
	Brief   *string `json:"brief,omitempty" jsonschema:"what every message should say"`
	Event   *string `json:"event,omitempty" jsonschema:"audience: people tagged with this event"`
	Since   *string `json:"since,omitempty" jsonschema:"audience: connected or added on or after YYYY-MM-DD"`
	Channel *string `json:"channel,omitempty" jsonschema:"linkedin, email, or empty to pick per person"`
}

func (t tools) saveCampaign(ctx context.Context, _ *mcp.CallToolRequest, in campaignInput) (*mcp.CallToolResult, store.Campaign, error) {
	c, err := t.st.Campaign(ctx, in.Name)
	if err != nil {
		return nil, c, err
	}
	for dst, src := range map[*string]*string{&c.Brief: in.Brief, &c.Event: in.Event, &c.Since: in.Since, &c.Channel: in.Channel} {
		if src != nil {
			*dst = *src
		}
	}
	if c.Channel != "" && c.Channel != compose.ChannelLinkedIn && c.Channel != compose.ChannelEmail {
		return nil, c, store.Invalid("channel must be linkedin, email or empty")
	}
	c, err = t.st.SaveCampaign(ctx, c)
	return nil, c, err
}
