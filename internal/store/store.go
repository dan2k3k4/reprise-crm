// Package store keeps contacts, their event tags, campaigns, messages and settings in SQLite.
//
// A campaign is one reason to write (an event follow-up, a Christmas note): a shared brief plus an
// audience (an event tag and/or "connected since"). Each contact has at most one message per
// campaign; the campaign "" holds one-off messages.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, so release builds need no cgo
)

// ErrNotFound is returned when a contact id does not exist.
var ErrNotFound = errors.New("not found")

// ValidationError is a problem with the input, safe to show to the user as is.
type ValidationError struct{ msg string }

func (e *ValidationError) Error() string { return e.msg }

// Invalid returns a ValidationError.
func Invalid(msg string) error { return &ValidationError{msg} }

// ContactFields are the editable contact columns, in display order.
var ContactFields = []string{
	"first_name", "last_name", "email", "also_to", "cc", "title", "company", "linkedin_url", "connected_on", "notes", "context",
}

// Fields is a partial set of contact columns, keyed by ContactFields names.
type Fields map[string]string

// Store is a handle on the database. It is safe for concurrent use.
type Store struct {
	db    *sql.DB
	mu    sync.Mutex
	watch *sql.Conn // kept for Version: data_version only compares within one connection
}

const schema = `
CREATE TABLE IF NOT EXISTS contacts (
	id INTEGER PRIMARY KEY,
	first_name TEXT NOT NULL DEFAULT '', last_name TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '',
	also_to TEXT NOT NULL DEFAULT '', cc TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', company TEXT NOT NULL DEFAULT '', linkedin_url TEXT NOT NULL DEFAULT '',
	connected_on TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT '', context TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS contact_events (
	contact_id INTEGER NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
	event TEXT NOT NULL,
	PRIMARY KEY (contact_id, event)
);
CREATE TABLE IF NOT EXISTS campaigns (
	name TEXT PRIMARY KEY, brief TEXT NOT NULL DEFAULT '', event TEXT NOT NULL DEFAULT '',
	since TEXT NOT NULL DEFAULT '', channel TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS messages (
	contact_id INTEGER NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
	campaign TEXT NOT NULL DEFAULT '',
	channel TEXT NOT NULL DEFAULT '', draft TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT '',
	sent_at TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (contact_id, campaign)
);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS contact_history (
	id INTEGER PRIMARY KEY,
	contact_id INTEGER NOT NULL REFERENCES contacts(id) ON DELETE CASCADE,
	field TEXT NOT NULL, old TEXT NOT NULL, at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS contact_history_contact ON contact_history (contact_id, id);
`

// migrate adds the columns newer versions need to databases made by older ones.
// ponytail: column checks; a schema version in settings when a change is more than a new column.
func migrate(ctx context.Context, db *sql.DB) error {
	for _, col := range []string{"cc", "also_to"} {
		var has int
		err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('contacts') WHERE name = ?`, col).Scan(&has)
		if err != nil {
			return fmt.Errorf("check schema: %w", err)
		}
		if has == 0 {
			if _, err := db.ExecContext(ctx, "ALTER TABLE contacts ADD COLUMN "+col+" TEXT NOT NULL DEFAULT ''"); err != nil {
				return fmt.Errorf("add %s column: %w", col, err)
			}
		}
	}
	return nil
}

// historyTrigger keeps the value each contact field had before a change, whoever made it (the app,
// the CLI, Claude or an import). Edits to one field within two minutes count as one change, so
// saving as you type keeps the value from before you started, not every keystroke.
func historyTrigger() string {
	var b strings.Builder
	b.WriteString("DROP TRIGGER IF EXISTS contact_history;\nCREATE TRIGGER contact_history AFTER UPDATE ON contacts BEGIN\n")
	for _, f := range ContactFields {
		fmt.Fprintf(&b, `INSERT INTO contact_history (contact_id, field, old) SELECT OLD.id, '%[1]s', OLD.%[1]s
	WHERE OLD.%[1]s IS NOT NEW.%[1]s AND NOT EXISTS (SELECT 1 FROM contact_history
	WHERE contact_id = OLD.id AND field = '%[1]s' AND at > datetime('now', '-2 minutes'));
`, f)
	}
	b.WriteString("END;")
	return b.String()
}

// Open opens (creating if needed) the database at path, readable by the owner only.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create data folder: %w", err)
	}
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(30000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return nil, errors.Join(fmt.Errorf("create schema: %w", err), db.Close())
	}
	if err := migrate(ctx, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if _, err := db.ExecContext(ctx, historyTrigger()); err != nil {
		return nil, errors.Join(fmt.Errorf("create history trigger: %w", err), db.Close())
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, errors.Join(fmt.Errorf("protect database file: %w", err), db.Close())
	}
	return &Store{db: db}, nil
}

// Version changes whenever another connection commits, in this process or another one (such as
// `reprise mcp` saving a draft for Claude), so an open window knows when to reload.
func (s *Store) Version(ctx context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx = context.WithoutCancel(ctx) // an aborted poll must not interrupt the kept connection
	var err error
	for range 2 { // a broken connection gets one fresh replacement
		if s.watch == nil {
			if s.watch, err = s.db.Conn(ctx); err != nil {
				return 0, fmt.Errorf("version: %w", err)
			}
		}
		var v int64
		if err = s.watch.QueryRowContext(ctx, "PRAGMA data_version").Scan(&v); err == nil {
			return v, nil
		}
		_ = s.watch.Close() // broken: replace it
		s.watch = nil
	}
	return 0, fmt.Errorf("version: %w", err)
}

// Close closes the database.
func (s *Store) Close() error {
	s.mu.Lock()
	if s.watch != nil {
		_ = s.watch.Close() // returns it to the pool, which closes next
	}
	s.mu.Unlock()
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close database: %w", err)
	}
	return nil
}

var linkedinSlug = regexp.MustCompile(`(?i)linkedin\.com/in/([^/?#]+)`)

// CleanLinkedIn normalises profile URLs to https://www.linkedin.com/in/<slug>, so the same
// person matches across CSV files.
func CleanLinkedIn(url string) string {
	if m := linkedinSlug.FindStringSubmatch(url); m != nil {
		return "https://www.linkedin.com/in/" + strings.ToLower(m[1])
	}
	return strings.TrimSpace(url)
}

// clean keeps known fields only, trimmed, with the LinkedIn URL normalised.
func clean(f Fields) Fields {
	out := Fields{}
	for _, name := range ContactFields {
		if v, ok := f[name]; ok {
			out[name] = strings.TrimSpace(v)
		}
	}
	if v, ok := out["linkedin_url"]; ok {
		out["linkedin_url"] = CleanLinkedIn(v)
	}
	return out
}

// Add inserts a contact, or fills the blank fields of the one already known by the same email or
// LinkedIn URL. Event tags are added either way. It reports whether a new contact was created.
func (s *Store) Add(ctx context.Context, f Fields, events []string) (id int64, created bool, err error) {
	f = clean(f)
	if f["first_name"] == "" && f["last_name"] == "" && f["email"] == "" {
		return 0, false, Invalid("a contact needs a name or an email")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)

	id, err = findExisting(ctx, tx, f["email"], f["linkedin_url"])
	switch {
	case errors.Is(err, sql.ErrNoRows):
		id, err = insertContact(ctx, tx, f)
		created = true
	case err == nil:
		err = fillBlanks(ctx, tx, id, f)
	}
	if err != nil {
		return 0, false, err
	}
	if err := tagTx(ctx, tx, []int64{id}, events, false); err != nil {
		return 0, false, err
	}
	return id, created, commit(tx)
}

// ponytail: exact email/LinkedIn match; fuzzy name matching when duplicates actually bite.
func findExisting(ctx context.Context, tx *sql.Tx, email, linkedin string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM contacts WHERE (?1 != '' AND lower(email) = lower(?1)) OR (?2 != '' AND linkedin_url = ?2)`,
		email, linkedin).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("find contact: %w", err)
	}
	return id, nil
}

func insertContact(ctx context.Context, tx *sql.Tx, f Fields) (int64, error) {
	cols, args := make([]string, 0, len(f)), make([]any, 0, len(f))
	for _, name := range ContactFields {
		if v, ok := f[name]; ok {
			cols, args = append(cols, name), append(args, v)
		}
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(cols)), ",")
	//nolint:gosec // G202: column names come from the ContactFields allowlist, values are bound
	res, err := tx.ExecContext(ctx, "INSERT INTO contacts ("+strings.Join(cols, ",")+") VALUES ("+marks+")", args...)
	if err != nil {
		return 0, fmt.Errorf("insert contact: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("insert contact: %w", err)
	}
	return id, nil
}

func fillBlanks(ctx context.Context, tx *sql.Tx, id int64, f Fields) error {
	for _, name := range ContactFields {
		if v := f[name]; v != "" {
			//nolint:gosec // G202: column name comes from the ContactFields allowlist
			_, err := tx.ExecContext(ctx,
				"UPDATE contacts SET "+name+" = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? AND "+name+" = ''", v, id)
			if err != nil {
				return fmt.Errorf("merge contact: %w", err)
			}
		}
	}
	return nil
}

// Update edits the given fields of a contact.
func (s *Store) Update(ctx context.Context, id int64, f Fields) error {
	f = clean(f)
	if len(f) == 0 {
		return nil
	}
	sets, args := make([]string, 0, len(f)), make([]any, 0, len(f)+1)
	for _, name := range ContactFields {
		if v, ok := f[name]; ok {
			sets, args = append(sets, name+" = ?"), append(args, v)
		}
	}
	//nolint:gosec // G202: column names come from the ContactFields allowlist, values are bound
	res, err := s.db.ExecContext(ctx,
		"UPDATE contacts SET "+strings.Join(sets, ", ")+", updated_at = CURRENT_TIMESTAMP WHERE id = ?", append(args, id)...)
	if err != nil {
		return fmt.Errorf("update contact: %w", err)
	}
	return mustAffect(res)
}

// Change is the value a contact field had before it was changed.
type Change struct {
	ID    int64  `json:"id"`
	Field string `json:"field"`
	Old   string `json:"old"`
	At    string `json:"at"` // UTC, "2006-01-02 15:04:05"
}

// History lists a contact's earlier values, newest first.
func (s *Store) History(ctx context.Context, id int64) ([]Change, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, field, old, at FROM contact_history WHERE contact_id = ? ORDER BY id DESC LIMIT 100", id)
	if err != nil {
		return nil, fmt.Errorf("read history: %w", err)
	}
	defer closeRows(rows)
	out := []Change{}
	for rows.Next() {
		var c Change
		if err := rows.Scan(&c.ID, &c.Field, &c.Old, &c.At); err != nil {
			return nil, fmt.Errorf("read history: %w", err)
		}
		out = append(out, c)
	}
	return out, rowsErr(rows)
}

// SetEvents replaces all event tags of a contact.
func (s *Store) SetEvents(ctx context.Context, id int64, events []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	if _, err := tx.ExecContext(ctx, "DELETE FROM contact_events WHERE contact_id = ?", id); err != nil {
		return fmt.Errorf("clear events: %w", err)
	}
	if err := tagTx(ctx, tx, []int64{id}, events, false); err != nil {
		return err
	}
	return commit(tx)
}

// Tag adds (or with remove, removes) one event tag on several contacts.
func (s *Store) Tag(ctx context.Context, ids []int64, event string, remove bool) error {
	event = strings.TrimSpace(event)
	if event == "" {
		return Invalid("an event needs a name")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	if err := tagTx(ctx, tx, ids, []string{event}, remove); err != nil {
		return err
	}
	return commit(tx)
}

func tagTx(ctx context.Context, tx *sql.Tx, ids []int64, events []string, remove bool) error {
	query := "INSERT OR IGNORE INTO contact_events (contact_id, event) VALUES (?, ?)"
	if remove {
		query = "DELETE FROM contact_events WHERE contact_id = ? AND event = ?"
	}
	for _, id := range ids {
		for _, event := range events {
			if event = strings.TrimSpace(event); event == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, query, id, event); err != nil {
				return fmt.Errorf("tag contact %d: %w", id, err)
			}
		}
	}
	return nil
}

// EventCount is an event tag and how many contacts carry it.
type EventCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Events lists event tags, most recently used first.
func (s *Store) Events(ctx context.Context) ([]EventCount, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT event, COUNT(*) FROM contact_events GROUP BY event ORDER BY MAX(rowid) DESC")
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer closeRows(rows)
	out := []EventCount{}
	for rows.Next() {
		var e EventCount
		if err := rows.Scan(&e.Name, &e.Count); err != nil {
			return nil, fmt.Errorf("list events: %w", err)
		}
		out = append(out, e)
	}
	return out, rowsErr(rows)
}

// Setting returns a stored setting, or "" when unset.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read setting %s: %w", key, err)
	}
	return v, nil
}

// SetSetting stores a setting.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", key, value)
	if err != nil {
		return fmt.Errorf("save setting %s: %w", key, err)
	}
	return nil
}

func mustAffect(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func rollback(tx *sql.Tx) { _ = tx.Rollback() } // no-op after a successful commit

func commit(tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func closeRows(rows *sql.Rows) { _ = rows.Close() } // read-only; Err() reports scan failures

func rowsErr(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read rows: %w", err)
	}
	return nil
}
