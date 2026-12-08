package importer_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dan2k3k4/reprise-crm/internal/importer"
	"github.com/dan2k3k4/reprise-crm/internal/store"
)

const badges = "\xef\xbb\xbfid,name,first_name,last_name,email,linkedin_url,title,company,Notes,conference\n" +
	"1,Ada Lovelace,,,ada@example.com,https://www.linkedin.com/in/Ada/,CTO,Engines,Talked about AI,Paris Summit\n" +
	"2,Ada Lovelace,,,ADA@example.com,,,,,Paris Summit\n" +
	"3,,Grace,Hopper,,,,Navy,,Paris Summit\n" +
	"4,,,,,,,,,\n"

const linkedin = `Notes:
"When exporting your connection data, you may notice that some of the email addresses are missing."

First Name,Last Name,URL,Email Address,Company,Position,Connected On
Ada,Lovelace,https://www.linkedin.com/in/ada,,Engines,CTO,05 Dec 2026
Alan,Turing,https://www.linkedin.com/in/aturing,,Bletchley,Researcher,14 Mar 2026
`

func TestParseMapsColumns(t *testing.T) {
	recs, err := importer.Parse(strings.NewReader(badges), "")
	if err != nil {
		t.Fatal(err)
	}
	ada := recs[0]
	if ada.Fields["first_name"] != "Ada" || ada.Fields["last_name"] != "Lovelace" || ada.Fields["notes"] != "Talked about AI" {
		t.Errorf("name split or notes alias failed: %v", ada.Fields)
	}
	if ada.Event != "Paris Summit" {
		t.Errorf("event from conference column = %q", ada.Event)
	}
	recs, err = importer.Parse(strings.NewReader(linkedin), "Override")
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].Fields["connected_on"] != "2026-12-05" || recs[0].Fields["title"] != "CTO" {
		t.Errorf("LinkedIn export: %+v", recs)
	}
	if recs[1].Event != "Override" {
		t.Errorf("--event should override: %q", recs[1].Event)
	}
}

func TestParseRejectsBadFiles(t *testing.T) {
	for name, text := range map[string]string{"empty": "", "broken quote": "a,b\n\"unterminated,x\n"} {
		_, err := importer.Parse(strings.NewReader(text), "")
		if _, ok := errors.AsType[*store.ValidationError](err); !ok {
			t.Errorf("%s: want ValidationError, got %v", name, err)
		}
	}
}

func TestImportMergesAcrossFiles(t *testing.T) {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	got, err := importer.Import(t.Context(), st, strings.NewReader(badges), "")
	if err != nil {
		t.Fatal(err)
	}
	if want := (importer.Result{Added: 2, Merged: 1, Skipped: 1}); got != want {
		t.Errorf("badges: %+v, want %+v", got, want)
	}
	got, err = importer.Import(t.Context(), st, strings.NewReader(linkedin), "")
	if err != nil {
		t.Fatal(err)
	}
	if want := (importer.Result{Added: 1, Merged: 1}); got != want {
		t.Errorf("linkedin: %+v, want %+v", got, want)
	}
	rows, _, err := st.Query(t.Context(), store.Filter{Search: "Lovelace"})
	if err != nil || len(rows) != 1 || rows[0].ConnectedOn != "2026-12-05" {
		t.Errorf("Ada should be one contact with the LinkedIn date: %+v %v", rows, err)
	}
	if _, err := importer.Import(t.Context(), st, strings.NewReader(""), ""); err == nil {
		t.Error("empty file should fail")
	}
}
