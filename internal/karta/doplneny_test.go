package karta

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func nactiVzor(t *testing.T, soubor string) *Karta {
	t.Helper()
	data, err := os.ReadFile("../../sample-patients/" + soubor)
	if err != nil {
		t.Fatal(err)
	}
	k, _, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// A nurse changes U08 of FIKT-005 version 1; version 2 (complication) has no
// U08. Validating a new record stays strict, a stored patient keeps working.
func TestDoplneniKUdalostiKteraVNoveVerziNeni(t *testing.T) {
	znamo, _ := time.Parse(time.RFC3339, "2026-11-23T10:00:00+01:00")
	dopl := []Doplneny{
		{ID: "S01", Druh: "historie", UdalostID: "U08", Data: json.RawMessage(`{"stav":"odlozeno","duvod":"Horečka."}`), ZnamoOd: znamo, Sdeleni: LzeSdelit},
		{ID: "S02", Druh: "historie", UdalostID: "U03", Data: json.RawMessage(`{"stav":"dokonceno"}`), ZnamoOd: znamo, Sdeleni: LzeSdelit},
		{ID: "S03", Druh: "ordinace", Data: json.RawMessage(`{"typ":"sledovani","nazev":"Měření teploty"}`), ZnamoOd: znamo, Sdeleni: LzeSdelit},
	}
	v1 := nactiVzor(t, "pacient_005_marie_novotna.json")
	v2 := nactiVzor(t, "pacient_005_marie_novotna_komplikace.json")

	if _, err := v1.SDoplnenymi(dopl); err != nil {
		t.Fatalf("version 1 has U08: %v", err)
	}
	if _, err := v2.SDoplnenymi(dopl); err == nil {
		t.Fatal("strict merge must reject a change to an event the card does not have")
	}

	k, vynechane, err := v2.SDoplnenymiBezOsirelych(dopl)
	if err != nil {
		t.Fatal(err)
	}
	if len(vynechane) != 1 || vynechane[0].ID != "S01" {
		t.Fatalf("want only S01 left out, got %+v", vynechane)
	}
	// U03 exists in both versions: S02 still applies, and so does the ordinance S03.
	var u03 *Udalost
	for i := range k.Udalosti {
		if k.Udalosti[i].ID == "U03" {
			u03 = &k.Udalosti[i]
		}
	}
	if u03 == nil || u03.Historie[len(u03.Historie)-1].Zdroj != "S02" {
		t.Errorf("S02 not merged into U03: %+v", u03)
	}
	if o := k.Ordinace[len(k.Ordinace)-1]; o.ID != "S03" {
		t.Errorf("S03 not merged, last ordinance is %s", o.ID)
	}
	if len(v2.Udalosti) != len(k.Udalosti) || len(v2.Ordinace)+1 != len(k.Ordinace) {
		t.Error("merge changed the receiver or added the wrong records")
	}
}
