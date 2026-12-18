package cli

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"git.subcult.tv/subculture-collective/mantik/internal/service"
	"github.com/charmbracelet/x/ansi"
)

func TestPositionHistoryPane(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/sections/testdata/position-history.json")
	if err != nil {
		t.Fatal(err)
	}
	var v service.PositionHistory
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MANTIK_API_TOKEN", "test-history-token")
	base := tuiService(t, map[string]any{"/v1/position-history": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer test-history-token" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write(raw)
	})})
	m := testTUI(t, base)
	m.do(m.goTo("portfolio", "position-history"))
	m.press("end", "enter")
	wantOnScreen(t, m, "Expired · missed entry", "Capital decision", "No trade")
	m.press("esc")
	pane := m.state(m.section()).pane
	i := 0
	for _, p := range v.Positions {
		for _, r := range p.Records {
			if i >= len(pane.rows) {
				t.Fatal(m.screen())
			}
			row := pane.rows[i]
			i++
			if row.key != r.Key || row.cells[0].text != p.Opportunity || row.cells[1].text != r.Kind || row.cells[2].text != p.State {
				t.Fatal(row)
			}
			detail := ansi.Strip(strings.Join(row.detail(180), "\n"))
			for _, f := range append(r.Facts, p.Summary...) {
				if !strings.Contains(detail, f.Label) || !strings.Contains(detail, f.Value) {
					t.Fatal(row.key, f, detail)
				}
			}
			if strings.Contains(detail, "test-history-token") || strings.Contains(detail, "unfinalized narrative") {
				t.Fatal("private text in terminal")
			}
			if p.Opportunity == "missed" && strings.Contains(detail, "Realized net") {
				t.Fatal(detail)
			}
		}
	}
	if i != len(pane.rows) || len(v.Positions) != 2 || v.Positions[0].State != "Partial exit" || v.Positions[1].State != "Expired · missed entry" {
		t.Fatal("missing or unexpected sources")
	}
}
