package fhir

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modulbit-hjb/backend/internal/karta"
)

func TestCarePlan(t *testing.T) {
	raw, _ := os.ReadFile(vzoroveKarty(t)[0])
	k, _, err := karta.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Export(k)
	pol := Polozky(b)
	if len(pol) == 0 {
		t.Fatal("no card items in the export")
	}
	var nejaka string
	for id := range pol {
		nejaka = id
		break
	}
	cas := time.Date(2026, 11, 23, 14, 0, 0, 0, time.UTC)
	cp, err := CarePlan(CilPlanu{ID: IDPlanu(k.Pacient.ID), Pacient: "FIKT-001", Encounter: "FIKT-001-hospitalizace", Polozky: pol}, PlanDne{
		ID: "plan-1", SimCas: cas, Schvalil: "Jana", SchvalenoAt: cas, FiktivniData: true,
		Vety: []VetaPlanu{
			{Oblast: "jidlo_piti", Stav: "ne", Text: "Nejezte.", Zdroje: []string{nejaka, "X99"}},
			{Oblast: "operace", Stav: "ano", Text: "Operace ve 14:00.", Cas: &cas},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !JePlanno(cp) {
		t.Error("CarePlan without the planno tag")
	}
	var full any
	json.Unmarshal(cp, &full)
	for _, p := range prazdne("", full) {
		t.Errorf("empty value at %s", p)
	}
	refs := reference(full)
	for _, r := range refs {
		ok := r == "Patient/FIKT-001" || r == "Encounter/FIKT-001-hospitalizace"
		for _, v := range pol {
			ok = ok || r == v
		}
		if !ok {
			t.Errorf("reference %q is not the patient, the encounter or a card item", r)
		}
	}
	s := string(cp)
	for _, want := range []string{`"id":"FIKT-001-plan"`, `"description":"Nejezte."`, `"valueString":"X99"`, `"status":"scheduled"`, `"HTEST"`, `"display":"Jana"`} {
		if !strings.Contains(s, want) {
			t.Errorf("CarePlan has no %s", want)
		}
	}
	if _, err := CarePlan(CilPlanu{}, PlanDne{}); err == nil {
		t.Error("CarePlan without patient: no error")
	}
}

// TestDoplneneZpet: the card written back with the nurse's records (S01…,
// history entries on card events) imports to the card without them, since
// the app keeps those records apart and adds them again itself.
func TestDoplneneZpet(t *testing.T) {
	raw, _ := os.ReadFile(vzoroveKarty(t)[0])
	k, _, err := karta.Parse(raw)
	if err != nil || len(k.Udalosti) == 0 {
		t.Fatal(err)
	}
	znamo := time.Date(2026, 11, 23, 12, 30, 0, 0, time.FixedZone("CET", 3600))
	sl, err := k.SDoplnenymi([]karta.Doplneny{
		{ID: "S01", Druh: "ordinace", ZnamoOd: znamo, Sdeleni: karta.LzeSdelit,
			Data: json.RawMessage(`{"typ":"lek","nazev":"Paracetamol 1 g i.v.","stav":"plati"}`)},
		{ID: "S02", Druh: "udalost", ZnamoOd: znamo, Sdeleni: karta.LzeSdelit,
			Data: json.RawMessage(`{"typ":"vysetreni","nazev":"RTG hrudníku","historie":[{"stav":"indikovano"}]}`)},
		{ID: "S03", Druh: "historie", UdalostID: k.Udalosti[0].ID, ZnamoOd: znamo, Sdeleni: karta.LzeSdelit,
			Data: json.RawMessage(`{"stav":"odlozeno","duvod":"Na sále je akutní případ."}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Export(sl)
	z, _ := json.Marshal(b)
	if !strings.Contains(string(z), `"S03"`) || !strings.Contains(string(z), "FIKT-001-S01") {
		t.Fatal("nurse records not in the export")
	}
	zpet, _, err := Import(z)
	if err != nil {
		t.Fatal(err)
	}
	b0, _ := Export(k)
	z0, _ := json.Marshal(b0)
	cista, _, _ := Import(z0)
	j1, _ := json.Marshal(cista)
	j2, _ := json.Marshal(zpet)
	if string(j1) != string(j2) {
		t.Error("import kept nurse records in the card")
	}
	if _, _, err := karta.Parse(j2); err != nil {
		t.Errorf("card from the written-back bundle does not parse: %v", err)
	}
}
