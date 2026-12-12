package exchangecalendar

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestWebPhaseFixture writes PhaseAt for instants around holidays, closures,
// weekends and clock changes to web/src/lib/testdata/market-phases.json. The
// web app's copy of PhaseAt (web/src/lib/market.ts) must give the same phase
// for each. Run with UPDATE_WEB_FIXTURES=1 to rewrite the file.
func TestWebPhaseFixture(t *testing.T) {
	dates := []string{
		"2021-06-18", "2021-12-31", "2022-06-20", "2025-01-09",
		"2026-03-06", "2026-03-09", "2026-11-02", "2026-11-26",
		"2026-12-11", "2026-12-12", "2026-12-13", "2026-12-14", "2026-12-24", "2026-12-25",
		"2027-01-01", "2027-01-18", "2027-02-15", "2027-03-26", "2027-05-31",
		"2027-06-18", "2027-07-05", "2027-09-06", "2027-12-24",
	}
	clock := [][2]int{{0, 0}, {3, 59}, {4, 0}, {9, 29}, {9, 30}, {15, 59}, {16, 0}, {19, 59}, {20, 0}, {20, 59}, {21, 0}, {23, 59}}
	type instant struct {
		At    string `json:"at"`
		Phase Phase  `json:"phase"`
	}
	var cases []instant
	for _, date := range dates {
		day, err := time.Parse(time.DateOnly, date)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range clock {
			at := time.Date(day.Year(), day.Month(), day.Day(), c[0], c[1], 0, 0, newYork)
			cases = append(cases, instant{at.UTC().Format(time.RFC3339), PhaseAt(at)})
		}
	}
	want, err := json.MarshalIndent(cases, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	path := filepath.Join("..", "..", "web", "src", "lib", "testdata", "market-phases.json")
	if os.Getenv("UPDATE_WEB_FIXTURES") != "" {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("web/src/lib/testdata/market-phases.json is out of date; run UPDATE_WEB_FIXTURES=1 go test -run TestWebPhaseFixture ./internal/exchangecalendar")
	}
}
