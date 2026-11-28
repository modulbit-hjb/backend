package rukopis

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/modulbit-hjb/backend/internal/karta"
)

func testPrepis() *Prepis {
	return &Prepis{
		Pacient:  "FIKT-099",
		Hlavicka: &Hlavicka{Jmeno: "Test Testový", Vek: 50, Pohlavi: "muž", Pokoj: "3", Alergie: "neudává", Pracoviste: "Chirurgická klinika", Oddeleni: "standardní lůžkové oddělení"},
		Listy: []List{
			{List: 1, Druh: "ordinace", Datum: "2026-11-23", FotoIndex: 2, Radky: []Radek{
				{Cas: "08:00", Plny: "Nic ústy: Nejíst, nepít.", Podpis: "chir. amb."},
				{Cas: "12:00", Plny: "Dieta č. 0S čajová: Od 14:00 smí pít čaj.", Podpis: "odd."},
				{Cas: "12:00", Plny: "Midazolam 7,5 mg ústy 30 min před sálem.", Podpis: "anest."},
			}},
			{List: 2, Druh: "dekurz", Datum: "2026-11-23", FotoIndex: 1, Radky: []Radek{
				{Cas: "8:30", Plny: "Přijat na oddělení, pokoj 3.", Podpis: "sestra", Nejiste: []string{"3"}},
				{Cas: "22:00", Plny: "Indikováno CT, odvoz v 7:00.", Podpis: "lékař"},
				{Cas: "22:10", Plny: "CT přeplánováno, čas nepotvrzen.", Podpis: "lékař"},
				{Cas: "22:20", Plny: "Neplatný záznam.", Podpis: "lékař", CelyRadekPreskrtnut: true},
				{Cas: "23:00", Plny: "Glykémie 8,1.", Podpis: "sestra"},
			}},
		},
	}
}

func testTrideni() *Trideni {
	return &Trideni{
		Ordinace: []TridenaOrdinace{
			// Out of row order on purpose: ids follow the sheet.
			{Radek: "L1R2", Typ: "dieta", Nazev: "Dieta č. 0S čajová", Detail: "Smí pít čaj.", PlatiOd: "14:00", Ukoncuje: []string{"L1R1"}},
			{Radek: "L1R1", Typ: "lacneni", Nazev: "Nic ústy", Detail: "Nejíst, nepít.", PlatiOd: "hned"},
			{Radek: "L1R3", Typ: "lek", Nazev: "Midazolam 7,5 mg", Jednorazove: true, PlatiOd: "hned",
				Lek: &TridenyLek{Cesta: "ústy", Davkovani: "jednorázově", Ucel: "zklidnění", Zarazeni: "novy", Stav: "plati"}},
		},
		Udalosti: []TridenaUdalost{
			{Typ: "vysetreni", Nazev: "CT břicha", Sdeleni: "lze_sdelit", Historie: []TridenyZaznam{
				{Radek: "L2R3", Stav: "odlozeno", CasVysetreni: "nepotvrzen"},
				{Radek: "L2R2", Stav: "indikovano", CasVysetreni: "07:00"},
			}},
			{Typ: "presun", Nazev: "Přijetí na oddělení", Sdeleni: "lze_sdelit", Historie: []TridenyZaznam{
				{Radek: "L2R1", Stav: "dokonceno", CasVysetreni: "neuvedeno"},
				{Radek: "L2R1", Stav: "dokonceno", CasVysetreni: "neuvedeno"}, // twice
			}},
		},
		// L2R5 left out.
	}
}

func TestSestav(t *testing.T) {
	k, err := Sestav(testPrepis(), testTrideni(), nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := k.JSON()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := karta.Parse(data); err != nil {
		t.Fatalf("card does not validate: %v\n%s", err, data)
	}

	o := k.Ordinace
	if len(o) != 3 || o[0].Typ != "lacneni" || o[1].Typ != "dieta" || o[2].Typ != "lek" {
		t.Fatalf("ordinance order: %+v", o)
	}
	if got := o[1].PlatnostOd.String(); got != "2026-11-23T14:00:00+01:00" {
		t.Errorf("diet starts at %s, want 14:00 from plati_od", got)
	}
	if o[0].PlatnostDo == nil || o[0].PlatnostDo.String() != "2026-11-23T14:00:00+01:00" {
		t.Errorf("fasting should end when the diet starts, got %v", o[0].PlatnostDo)
	}
	if o[2].PlatnostDo == nil || o[2].PlatnostDo.String() != o[2].PlatnostOd.String() {
		t.Errorf("one-off dose should end where it starts")
	}
	if o[0].Ordinoval != "chirurg, ambulance" || o[2].Cesta != "ústy" {
		t.Errorf("ordinoval %q, cesta %q", o[0].Ordinoval, o[2].Cesta)
	}

	u := k.Udalosti
	if len(u) != 3 {
		t.Fatalf("want 3 events (admission, CT, left-out row), got %d", len(u))
	}
	if u[0].Typ != "presun" || len(u[0].Historie) != 1 || u[0].Historie[0].Cas.String() != "2026-11-23T08:30:00+01:00" {
		t.Errorf("admission: %+v", u[0])
	}
	ct := u[1]
	if ct.Historie[0].Stav != "indikovano" || ct.Historie[1].Stav != "odlozeno" {
		t.Errorf("CT history not in time order: %+v", ct.Historie)
	}
	if c := ct.Historie[0].CasVysetreni; !c.Uveden || c.Cas == nil || c.Cas.String() != "2026-11-24T07:00:00+01:00" {
		t.Errorf("7:00 written at 22:00 is tomorrow, got %+v", c)
	}
	if c := ct.Historie[1].CasVysetreni; !c.Uveden || c.Cas != nil {
		t.Errorf("nepotvrzen should be an explicit null, got %+v", c)
	}
	if u[2].Typ != "jine" || u[2].Sdeleni != karta.AzPoOsobnimSdeleni {
		t.Errorf("left-out row should go in hidden as jine: %+v", u[2])
	}

	if got := strings.Join(k.Prevod.Puvod["U02"], ","); got != "L2R2,L2R3" {
		t.Errorf("puvod U02 = %s", got)
	}
	proc := map[string]string{}
	for _, x := range k.Prevod.KeKontrole {
		proc[x.Radek] = x.Proc
	}
	for rid, want := range map[string]string{"L2R4": "přeškrtnutý", "L2R5": "nezařadil", "L2R1": "dvakrát"} {
		if !strings.Contains(proc[rid], want) {
			t.Errorf("ke_kontrole %s = %q, want %q", rid, proc[rid], want)
		}
	}
	if len(k.Prevod.Nejiste) != 1 || k.Prevod.Nejiste[0].ID != "U01" {
		t.Errorf("nejiste: %+v", k.Prevod.Nejiste)
	}
	if r := k.Prevod.Radky["L1R1"]; r.FotoIndex != 2 || r.Druh != "ordinace" {
		t.Errorf("row source: %+v", r)
	}
	if k.Pacient.Jmeno != "Test Testový" || k.Pacient.ZnamoOd.String() != "2026-11-23T08:00:00+01:00" ||
		k.Hospitalizace.Oddeleni != "standardní lůžkové oddělení, pokoj 3" || k.Hospitalizace.Prijeti != "2026-11-23T08:30:00+01:00" {
		t.Errorf("header: %+v %+v", k.Pacient, k.Hospitalizace)
	}

	// The backend keeps unknown fields, so prevod survives the upload.
	var raw map[string]json.RawMessage
	json.Unmarshal(data, &raw)
	if _, ok := raw["prevod"]; !ok {
		t.Error("prevod missing from JSON")
	}
}

// "8.00" is read as 08:00; an unreadable time is an error, not a card with a zero timestamp.
func TestSestavCas(t *testing.T) {
	p := testPrepis()
	p.Listy[0].Radky[0].Cas = "8.00"
	k, err := Sestav(p, testTrideni(), nil)
	if err != nil || k.Ordinace[0].PlatnostOd.String() != "2026-11-23T08:00:00+01:00" {
		t.Fatalf("8.00: %v", err)
	}
	p.Listy[0].Radky[0].Cas = "?"
	if _, err := Sestav(p, testTrideni(), nil); err == nil || !strings.Contains(err.Error(), "L1R1") {
		t.Fatalf("want error naming L1R1, got %v", err)
	}
}
