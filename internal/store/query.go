package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Campaign is a shared brief plus the audience it goes to.
type Campaign struct {
	Name    string `json:"name"`
	Brief   string `json:"brief"`
	Event   string `json:"event"`   // audience: contacts tagged with this event
	Since   string `json:"since"`   // audience: connected (or added) on or after this YYYY-MM-DD
	Channel string `json:"channel"` // default channel: "linkedin", "email" or "" (pick per contact)
}

// Row is a contact together with its message for one campaign.
type Row struct {
	ID            int64    `json:"id"`
	FirstName     string   `json:"first_name"`
	LastName      string   `json:"last_name"`
	Email         string   `json:"email"`
	AlsoTo        string   `json:"also_to"` // more addresses to send emails to, comma separated
	CC            string   `json:"cc"`      // more addresses to copy on emails, comma separated
	Title         string   `json:"title"`
	Company       string   `json:"company"`
	LinkedInURL   string   `json:"linkedin_url"`
	ConnectedOn   string   `json:"connected_on"`
	Notes         string   `json:"notes"`
	Context       string   `json:"context"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
	Events        []string `json:"events"`
	Campaign      string   `json:"campaign"`
	Channel       string   `json:"channel"`
	Draft         string   `json:"draft"`
	Status        string   `json:"status"` // new, drafted, sent or skipped
	SentAt        string   `json:"sent_at"`
	LastContacted string   `json:"last_contacted"` // latest sent_at across all campaigns
}

// Name is the display name: first and last name, or the email when both are empty.
func (r *Row) Name() string {
	if n := strings.TrimSpace(r.FirstName + " " + r.LastName); n != "" {
		return n
	}
	return r.Email
}

// Filter narrows a Query. The zero value lists every contact with its one-off message.
type Filter struct {
	Campaign    string
	Event       string
	Status      string
	Search      string // matches name, email, company, title and notes
	ID          int64
	AnyAudience bool // ignore the campaign's audience rules (to open any contact)
	Limit       int  // 0 = no limit
	Offset      int
}

// Message holds the message fields to change; nil fields are left as they are.
type Message struct {
	Channel *string `json:"channel"`
	Draft   *string `json:"draft"`
	Status  *string `json:"status"`
	SentAt  *string `json:"sent_at"`
}

// Campaign returns a saved campaign, or an empty one with that name.
func (s *Store) Campaign(ctx context.Context, name string) (Campaign, error) {
	c := Campaign{Name: name}
	err := s.db.QueryRowContext(ctx, "SELECT brief, event, since, channel FROM campaigns WHERE name = ?", name).
		Scan(&c.Brief, &c.Event, &c.Since, &c.Channel)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return c, fmt.Errorf("read campaign: %w", err)
	}
	return c, nil
}

// SaveCampaign creates or replaces a campaign.
func (s *Store) SaveCampaign(ctx context.Context, c Campaign) (Campaign, error) {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return c, Invalid("a campaign needs a name")
	}
	if c.Since != "" {
		if _, err := time.Parse(time.DateOnly, c.Since); err != nil {
			return c, Invalid("since must be a date like 2026-01-31")
		}
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO campaigns (name, brief, event, since, channel) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET brief = excluded.brief, event = excluded.event,
		since = excluded.since, channel = excluded.channel`,
		c.Name, strings.TrimSpace(c.Brief), strings.TrimSpace(c.Event), c.Since, c.Channel)
	if err != nil {
		return c, fmt.Errorf("save campaign: %w", err)
	}
	return c, nil
}

// Campaigns lists campaigns, newest first.
func (s *Store) Campaigns(ctx context.Context) ([]Campaign, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT name, brief, event, since, channel FROM campaigns ORDER BY rowid DESC")
	if err != nil {
		return nil, fmt.Errorf("list campaigns: %w", err)
	}
	defer closeRows(rows)
	out := []Campaign{}
	for rows.Next() {
		var c Campaign
		if err := rows.Scan(&c.Name, &c.Brief, &c.Event, &c.Since, &c.Channel); err != nil {
			return nil, fmt.Errorf("list campaigns: %w", err)
		}
		out = append(out, c)
	}
	return out, rowsErr(rows)
}

const selectRows = `SELECT c.id, c.first_name, c.last_name, c.email, c.also_to, c.cc, c.title, c.company, c.linkedin_url,
	c.connected_on, c.notes, c.context, c.created_at, c.updated_at,
	(SELECT json_group_array(event) FROM contact_events WHERE contact_id = c.id),
	COALESCE(m.channel, ''), COALESCE(m.draft, ''), COALESCE(NULLIF(m.status, ''), 'new'), COALESCE(m.sent_at, ''),
	COALESCE((SELECT MAX(sent_at) FROM messages WHERE contact_id = c.id), ''),
	COUNT(*) OVER ()
	FROM contacts c LEFT JOIN messages m ON m.contact_id = c.id AND m.campaign = ?
	WHERE 1`

// where builds the filter conditions; the campaign's audience applies unless AnyAudience is set.
func (s *Store) where(ctx context.Context, f Filter) (cond string, args []any, err error) {
	var b strings.Builder
	add := func(cond string, value any) {
		b.WriteString(" AND " + cond)
		args = append(args, value)
	}
	hasEvent := "EXISTS (SELECT 1 FROM contact_events e WHERE e.contact_id = c.id AND e.event = ?)"
	if f.Campaign != "" && !f.AnyAudience {
		camp, campErr := s.Campaign(ctx, f.Campaign)
		if campErr != nil {
			return "", nil, campErr
		}
		if camp.Event != "" {
			add(hasEvent, camp.Event)
		}
		if camp.Since != "" {
			add("COALESCE(NULLIF(c.connected_on, ''), date(c.created_at)) >= ?", camp.Since)
		}
	}
	if f.Event != "" {
		add(hasEvent, f.Event)
	}
	if f.Status != "" {
		add("COALESCE(NULLIF(m.status, ''), 'new') = ?", f.Status)
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
		add(`(c.first_name || ' ' || c.last_name || ' ' || c.email || ' ' || c.company || ' ' || c.title || ' ' || c.notes)
			LIKE ? ESCAPE '\'`, like)
	}
	if f.ID != 0 {
		add("c.id = ?", f.ID)
	}
	return b.String(), args, nil
}

// Query lists contacts with their message for f.Campaign, newest first, and the total match count
// before Limit and Offset.
func (s *Store) Query(ctx context.Context, f Filter) ([]Row, int, error) {
	cond, args, err := s.where(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = -1 // SQLite: no limit
	}
	args = append(append([]any{f.Campaign}, args...), limit, f.Offset)
	rows, err := s.db.QueryContext(ctx, selectRows+cond+" ORDER BY c.id DESC LIMIT ? OFFSET ?", args...)
	if err != nil {
		return nil, 0, fmt.Errorf("query contacts: %w", err)
	}
	defer closeRows(rows)
	out, total := []Row{}, 0
	for rows.Next() {
		r := Row{Campaign: f.Campaign}
		var events string
		if err := rows.Scan(&r.ID, &r.FirstName, &r.LastName, &r.Email, &r.AlsoTo, &r.CC, &r.Title, &r.Company, &r.LinkedInURL,
			&r.ConnectedOn, &r.Notes, &r.Context, &r.CreatedAt, &r.UpdatedAt, &events,
			&r.Channel, &r.Draft, &r.Status, &r.SentAt, &r.LastContacted, &total); err != nil {
			return nil, 0, fmt.Errorf("query contacts: %w", err)
		}
		if err := json.Unmarshal([]byte(events), &r.Events); err != nil {
			return nil, 0, fmt.Errorf("decode events: %w", err)
		}
		out = append(out, r)
	}
	return out, total, rowsErr(rows)
}

// Get returns one contact with its message for a campaign, whether or not it is in the audience.
func (s *Store) Get(ctx context.Context, id int64, campaign string) (Row, error) {
	rows, _, err := s.Query(ctx, Filter{Campaign: campaign, ID: id, AnyAudience: true})
	if err != nil {
		return Row{}, err
	}
	if len(rows) == 0 {
		return Row{}, fmt.Errorf("contact %d: %w", id, ErrNotFound)
	}
	return rows[0], nil
}

// SaveMessage creates or edits a contact's message for a campaign and returns the updated row.
func (s *Store) SaveMessage(ctx context.Context, id int64, campaign string, m Message) (Row, error) {
	if _, err := s.Get(ctx, id, ""); err != nil {
		return Row{}, err
	}
	sets, args := []string{}, []any{}
	for col, v := range map[string]*string{"channel": m.Channel, "draft": m.Draft, "status": m.Status, "sent_at": m.SentAt} {
		if v != nil {
			sets, args = append(sets, col+" = ?"), append(args, *v)
		}
	}
	query := "INSERT OR IGNORE INTO messages (contact_id, campaign) VALUES (?, ?)"
	if _, err := s.db.ExecContext(ctx, query, id, campaign); err != nil {
		return Row{}, fmt.Errorf("save message: %w", err)
	}
	if len(sets) > 0 {
		query = "UPDATE messages SET " + strings.Join(sets, ", ") + " WHERE contact_id = ? AND campaign = ?"
		if _, err := s.db.ExecContext(ctx, query, append(args, id, campaign)...); err != nil {
			return Row{}, fmt.Errorf("save message: %w", err)
		}
	}
	return s.Get(ctx, id, campaign)
}

// MarkSent records that the message was sent today.
func (s *Store) MarkSent(ctx context.Context, id int64, campaign string, today time.Time) (Row, error) {
	status, sentAt := "sent", today.Format(time.DateOnly)
	return s.SaveMessage(ctx, id, campaign, Message{Status: &status, SentAt: &sentAt})
}
