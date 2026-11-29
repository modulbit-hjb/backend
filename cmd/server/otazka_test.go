package main

import (
	"testing"
	"time"

	"github.com/modulbit-hjb/backend/internal/iris"
	"github.com/modulbit-hjb/backend/internal/plan"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

func idsVet(v any) []string {
	var out []string
	for _, x := range v.([]uloziste.PacientskaVeta) {
		out = append(out, klicVety(x))
	}
	return out
}

func TestOdpovedTabletu(t *testing.T) {
	ted := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	rano, vecer := ted.Add(-4*time.Hour), ted.Add(6*time.Hour)
	vety := []uloziste.PacientskaVeta{
		{ID: "d1", Oblast: plan.Dieta, Text: "Máte dietu 4."},
		{Oblast: plan.JidloPiti, Text: "Zeptejte se sestry, jestli smíte jíst."},
		{ID: "l1", Oblast: plan.Leky, Text: "Ráno lék na tlak."},
		{ID: "l2", Oblast: plan.Leky, Text: "Večer lék na spaní."},
		{ID: "o0", Oblast: plan.Operace, Text: "Přijetí: hotovo.", Kdy: &rano},
		{ID: "o1", Oblast: plan.Operace, Text: "Operace v 18:00.", Kdy: &vecer},
	}
	for _, c := range []struct {
		jmeno   string
		o       iris.OdpovedNaOtazku
		odpoved string
		ids     []string
	}{
		// diet question: the fasting (safety) sentence comes first
		{"dieta", iris.OdpovedNaOtazku{Odpoved: "oblast", Oblast: "dieta"}, "veta", []string{"bez-id-jidlo_piti", "d1"}},
		{"leky", iris.OdpovedNaOtazku{Odpoved: "oblast", Oblast: "leky"}, "veta", []string{"l1", "l2"}},
		{"leky podle IRIS", iris.OdpovedNaOtazku{Odpoved: "oblast", Oblast: "leky", Poradi: []string{"l2", "l1"}}, "veta", []string{"l2", "l1"}},
		// food keeps plan order even when IRIS ranks the diet first
		{"dieta poradi", iris.OdpovedNaOtazku{Odpoved: "oblast", Oblast: "dieta", Poradi: []string{"d1"}}, "veta", []string{"bez-id-jidlo_piti", "d1"}},
		// what already happened goes after what is ahead, even when IRIS ranks it first
		{"operace", iris.OdpovedNaOtazku{Odpoved: "oblast", Oblast: "operace", Poradi: []string{"o0", "o1"}}, "veta", []string{"o1", "o0"}},
		{"oblast bez vet", iris.OdpovedNaOtazku{Odpoved: "oblast", Oblast: "odbery"}, "nevim", nil},
		{"veta prvni", iris.OdpovedNaOtazku{Odpoved: "veta", ID: "l2"}, "veta", []string{"l2", "l1"}},
		{"veta zmizela", iris.OdpovedNaOtazku{Odpoved: "veta", ID: "x9"}, "nevim", nil},
		{"spatne", iris.OdpovedNaOtazku{Odpoved: "spatne"}, "spatne", nil},
		{"nevim", iris.OdpovedNaOtazku{Odpoved: "nevim"}, "nevim", nil},
	} {
		got := odpovedTabletu(vety, &c.o, ted)
		if got["odpoved"] != c.odpoved {
			t.Errorf("%s: odpoved %v, want %s", c.jmeno, got["odpoved"], c.odpoved)
		}
		if ids := idsVet(got["vety"]); len(ids) != len(c.ids) || (len(ids) > 0 && ids[0] != c.ids[0]) {
			t.Errorf("%s: vety %v, want %v", c.jmeno, ids, c.ids)
		}
	}
}
