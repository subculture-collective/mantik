package hostinfo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.subcult.tv/subculture-collective/mantik/internal/service"
)

func TestWatchlist(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state") // the directory does not exist yet
	if list, err := Watchlist(dir); err != nil || len(list) != 0 {
		t.Fatalf("a missing file holds nothing: %v %v", list, err)
	}
	for _, c := range []struct {
		symbol string
		added  bool
	}{{"TEST", true}, {"AAPL", true}, {"TEST", false}, {"BRK.B", true}} {
		added, err := ToggleWatch(dir, c.symbol)
		if err != nil || added != c.added {
			t.Fatalf("%s: added %v, %v", c.symbol, added, err)
		}
	}
	if list, err := Watchlist(dir); err != nil || !slices.Equal(list, []string{"AAPL", "BRK.B"}) {
		t.Fatalf("%v %v", list, err)
	}
	info, err := os.Stat(filepath.Join(dir, "watchlist.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file is private: %v %v", info, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "watchlist.json"), []byte(`["ok","OK","../x","TSLA"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if list, err := Watchlist(dir); err != nil || !slices.Equal(list, []string{"OK", "TSLA"}) {
		t.Errorf("entries that are not symbols are left out: %v %v", list, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "watchlist.json"), []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Watchlist(dir); err == nil {
		t.Error("a broken file is an error")
	}
	if _, err := ToggleWatch(dir, "X"); err == nil {
		t.Error("a broken file is not overwritten")
	}
}

func TestInvestigations(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "investigations")
	if list, err := LoadInvestigations(dir, 10); err != nil || len(list) != 0 {
		t.Fatalf("a missing directory holds nothing: %v %v", list, err)
	}
	for i, symbol := range []string{"AAA", "BBB", "CCC"} {
		v := Investigation{Schema: InvestigationSchema, Symbol: symbol, At: time.Date(2025, 1, 1+i, 0, 0, 0, 0, time.UTC), Evidence: []Evidence{{ID: "P1"}}}
		if _, err := SaveInvestigation(dir, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not a note"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "20250109T000000Z-OLD.json"), []byte(`{"schema":"other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := LoadInvestigations(dir, 2)
	if err != nil || len(list) != 2 || list[0].Symbol != "CCC" || list[1].Symbol != "BBB" {
		t.Fatalf("the newest two, newest first: %+v %v", list, err)
	}
	if _, err := SaveInvestigation(dir, Investigation{Symbol: "CCC", At: list[0].At}); err == nil {
		t.Error("a saved investigation is never replaced")
	}
	raw, err := json.Marshal(list[0])
	if err != nil || !strings.Contains(string(raw), `"symbol":"CCC"`) {
		t.Errorf("%s %v", raw, err)
	}
}

func TestBriefs(t *testing.T) {
	dir := t.TempDir()
	if list, err := LoadBriefs(filepath.Join(dir, "none")); err != nil || len(list) != 0 {
		t.Fatalf("a missing directory holds nothing: %v %v", list, err)
	}
	write := func(name string, r BriefReceipt) {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.json", BriefReceipt{Request: BriefRequest{Date: "2026-12-10"}, Brief: service.DailyBrief{BookID: "book"}})
	write("b.json", BriefReceipt{Request: BriefRequest{Date: "2026-12-12"}, Brief: service.DailyBrief{BookID: "book"}})
	write("no-book.json", BriefReceipt{Request: BriefRequest{Date: "2026-12-13"}})
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := LoadBriefs(dir)
	if err != nil || len(list) != 2 || list[0].Request.Date != "2026-12-12" || list[1].Request.Date != "2026-12-10" {
		t.Fatalf("newest day first, files that are not briefs skipped: %+v %v", list, err)
	}
}

func TestCollector(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, "qual-collect.env")
	if got := CollectorSettings(filepath.Join(dir, "missing.env")); len(got) != 0 {
		t.Errorf("a missing file holds nothing: %v", got)
	}
	if err := os.WriteFile(env, []byte("DATABASE_URL=postgres://secret\nQUAL_JOURNAL=\"/journal\"\n# QUAL_NOT=1\n  QUAL_API='http://x'\nQUAL_BARE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := CollectorSettings(env); len(got) != 2 || got["QUAL_JOURNAL"] != "/journal" || got["QUAL_API"] != "http://x" {
		t.Errorf("only QUAL_ settings are kept: %v", got)
	}
	if got := CollectorSettingsFile("/home/x"); got != "/home/x/.config/mantik/qual-collect.env" {
		t.Error(got)
	}
	if list, err := CollectorCycles(""); err != nil || len(list) != 0 {
		t.Errorf("no journal named holds nothing: %v %v", list, err)
	}
	if list, err := CollectorCycles(dir); err != nil || len(list) != 0 {
		t.Errorf("a missing journal holds nothing: %v %v", list, err)
	}
	journal := `{"at":"2026-12-10T14:45:00Z","status":"collected","declaration_id":"w1","plan_id":"p","cycle_id":"c1"}` + "\nnot json\n" +
		`{"at":"2026-12-11T14:45:00Z","status":"failed","reason":"no quote","declaration_id":"w1","plan_id":"p"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "qual-cycles.jsonl"), []byte(journal), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := CollectorCycles(dir)
	if err != nil || len(list) != 2 || list[0].Status != "failed" || list[1].CycleID != "c1" {
		t.Errorf("newest first, broken lines skipped: %+v %v", list, err)
	}
}

func TestDiskSpace(t *testing.T) {
	d, ok := DiskSpace(filepath.Join(t.TempDir(), "not", "made", "yet"))
	if !ok || d.Total == 0 || d.Free > d.Total {
		t.Errorf("the nearest parent that exists is read: %+v %v", d, ok)
	}
}
