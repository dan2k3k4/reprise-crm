// Package importer reads contacts from CSV files: badge scans, LinkedIn's Connections.csv, or any
// CSV with recognisable name and email columns.
package importer

import (
	"bufio"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// aliases maps CSV headers seen in the wild (lowercased, spaces as _) to contact fields.
// LinkedIn's Connections.csv: First Name, Last Name, URL, Email Address, Company, Position, Connected On.
var aliases = map[string]string{
	"job_title": "title", "jobtitle": "title", "position": "title", "organization": "company",
	"organisation": "company", "linkedin": "linkedin_url", "linkedin_profile": "linkedin_url",
	"url": "linkedin_url", "conference": "event", "note": "notes", "e-mail": "email",
	"email_address": "email", "firstname": "first_name", "lastname": "last_name", "surname": "last_name",
}

// Record is one contact read from a CSV row.
type Record struct {
	Fields store.Fields
	Event  string
}

// Parse reads records from CSV. If event is set, every record gets that event tag.
func Parse(r io.Reader, event string) ([]Record, error) {
	header, rows, err := readCSV(r)
	if err != nil {
		return nil, err
	}
	out := make([]Record, 0, len(rows))
	for _, row := range rows {
		out = append(out, toRecord(header, row, event))
	}
	return out, nil
}

// readCSV skips anything above the header line (LinkedIn adds a "Notes:" preamble) and returns
// the normalised header plus data rows.
func readCSV(r io.Reader) (header []string, rows [][]string, err error) {
	br := bufio.NewReader(r)
	if b, err := br.Peek(3); err == nil && string(b) == "\xef\xbb\xbf" {
		_, _ = br.Discard(3) // byte-order mark from Excel exports
	}
	all, err := io.ReadAll(br)
	if err != nil {
		return nil, nil, fmt.Errorf("read CSV: %w", err)
	}
	text := string(all)
	if i := strings.Index(text, "First Name,"); i > 0 {
		text = text[i:]
	}
	cr := csv.NewReader(strings.NewReader(text))
	cr.FieldsPerRecord = -1 // tolerate ragged rows
	records, err := cr.ReadAll()
	if err != nil {
		return nil, nil, store.Invalid("could not read the CSV: " + err.Error())
	}
	if len(records) == 0 {
		return nil, nil, store.Invalid("the CSV file is empty")
	}
	header = make([]string, len(records[0]))
	for i, h := range records[0] {
		key := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(h)), " ", "_")
		if alias, ok := aliases[key]; ok {
			key = alias
		}
		header[i] = key
	}
	return header, records[1:], nil
}

func toRecord(header, row []string, event string) Record {
	f := store.Fields{}
	for i, value := range row {
		value = strings.TrimSpace(value)
		if i >= len(header) || value == "" {
			continue
		}
		if _, seen := f[header[i]]; !seen {
			f[header[i]] = value
		}
	}
	if f["first_name"] == "" && f["last_name"] == "" && f["name"] != "" {
		f["first_name"], f["last_name"], _ = strings.Cut(f["name"], " ")
	}
	if on := f["connected_on"]; on != "" {
		f["connected_on"] = parseDate(on)
	}
	if event == "" {
		event = f["event"]
	}
	return Record{Fields: f, Event: event}
}

// parseDate turns LinkedIn's "05 Dec 2026" (and a few other formats) into 2026-12-05.
func parseDate(value string) string {
	for _, layout := range []string{time.DateOnly, "02 Jan 2006", "02/01/2006"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.Format(time.DateOnly)
		}
	}
	return value
}

// Result counts what an import did.
type Result struct {
	Added   int `json:"added"`
	Merged  int `json:"merged"`  // matched a contact you already had
	Skipped int `json:"skipped"` // no name or email
}

// Import adds every record to the store.
func Import(ctx context.Context, st *store.Store, r io.Reader, event string) (Result, error) {
	records, err := Parse(r, event)
	if err != nil {
		return Result{}, err
	}
	var res Result
	for _, rec := range records {
		if rec.Fields["first_name"] == "" && rec.Fields["last_name"] == "" && rec.Fields["email"] == "" {
			res.Skipped++
			continue
		}
		_, created, err := st.Add(ctx, rec.Fields, []string{rec.Event})
		if err != nil {
			return res, err
		}
		if created {
			res.Added++
		} else {
			res.Merged++
		}
	}
	return res, nil
}
