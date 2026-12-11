package programme

import "testing"

func TestLoadProgrammeK4(t *testing.T) {
	r, err := LoadProgramme("k4-2026-12")
	if err != nil {
		t.Fatal(err)
	}
	if r.Programme != "k4-2026-12" || r.K != 4 || len(r.Hypotheses) != 4 {
		t.Fatalf("unexpected k4 registry: %+v", r)
	}
	want := []string{"xs-momentum", "covered-call-spy", "hedged-pair", "xs-lowvol"}
	for i, name := range want {
		if r.Hypotheses[i].Name != name {
			t.Fatalf("hypothesis %d = %s, want %s", i+1, r.Hypotheses[i].Name, name)
		}
		if r.Hypotheses[i].Gate == nil {
			t.Fatalf("hypothesis %s carries no gate", name)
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
