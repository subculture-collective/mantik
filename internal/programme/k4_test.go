package programme

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// frozenK4 pins the second programme as frozen pins the first. An entry's
// hold is not part of its digest, so lifting one keeps its pin.
var frozenK4 = struct {
	Version int
	Header  string
	Entries map[string]string
}{1, "163a246d10b279eed70cfb302aad277c73cab0aed75860ca482f78388eb31caf", map[string]string{
	"xs-momentum":      "d1cbd2eb6e52b64cbeb3cdd411e89c581e5914b8f18f284e56fd5d1598fba0d2",
	"covered-call-spy": "a3c9ec06b7cd70347935204413dfb26346a729904cc21801f511a1200f4a7ce1",
	"hedged-pair":      "2a39772c42427f5788f28062979851c47a4cddc98321a0c57ccef5b03f91aca9",
	"xs-lowvol":        "08acb912182b3ef5675adbf4d9db56b893c51a4d3cba078010e0c3067b182b9c",
}}

func TestLoadProgrammeK4(t *testing.T) {
	r, err := LoadProgramme("k4-2026-12")
	if err != nil {
		t.Fatal(err)
	}
	if r.Programme != "k4-2026-12" || r.K != 4 || len(r.Hypotheses) != 4 {
		t.Fatalf("unexpected k4 registry: %+v", r)
	}
	if r.Version != frozenK4.Version || r.Header() != frozenK4.Header {
		t.Fatal("registry header or version changed", r.Version, r.Header())
	}
	for _, h := range r.Hypotheses {
		if got := h.Digest(); got != frozenK4.Entries[h.Name] {
			t.Fatalf("entry %s changed after registration: %s", h.Name, got)
		}
	}
	if _, err := LoadProgramme("nope-2026-12"); err == nil {
		t.Fatal("unknown programme accepted")
	}
	def, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if def.Programme != "k8-2026-12" {
		t.Fatalf("default programme changed: %s", def.Programme)
	}
}

// Every entry is on hold: none binds or becomes a gate, and none could be
// registered today without its hold.
func TestProgrammeK4IsOnHold(t *testing.T) {
	r, err := LoadProgramme("k4-2026-12")
	if err != nil {
		t.Fatal(err)
	}
	for i, h := range r.Hypotheses {
		held := "hypothesis " + h.Name + " is on hold: " + h.Hold
		if _, _, err := r.RunBinding(h.Name, nil); h.Hold == "" || err == nil || err.Error() != held {
			t.Error(h.Name, "bound", err)
		}
		if _, err := WalkForward(r, h, RunInput{Hypothesis: h.Name, Window: h.Gate.Windows[0].Name}, nil); err == nil || err.Error() != held {
			t.Error(h.Name, "became a gate", err)
		}
		var lifted Registry
		if err := json.NewDecoder(bytes.NewReader(RegistryFileV2)).Decode(&lifted); err != nil {
			t.Fatal(err)
		}
		lifted.Hypotheses[i].Hold = ""
		if err := lifted.Validate(); err == nil || !strings.Contains(err.Error(), h.Name) {
			t.Error(h.Name, "valid without its hold", err)
		}
	}
}
