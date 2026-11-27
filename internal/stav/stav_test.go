package stav

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modulbit-hjb/backend/internal/karta"
)

var vzory = map[string]string{
	"001": "pacient_001_jan_novak.json",
	"002": "pacient_002_petr_dvorak.json",
	"003": "pacient_003_lucie_markova.json",
	"004": "pacient_004_marie_svobodova.json",
	"005": "pacient_005_marie_novotna.json",
}

func nacti(t *testing.T, n string) *karta.Karta {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "sample-patients", vzory[n]))
	if err != nil {
		t.Fatal(err)
	}
	k, varovani, err := karta.Parse(data)
	if err != nil {
		t.Fatalf("parse %s: %v", n, err)
	}
	for _, v := range varovani {
		t.Logf("%s warning: %s", n, v)
	}
	return k
}

// at parses "2026-11-23T10:39" in the cards' time zone.
func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s+":00+01:00")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func spocitej(t *testing.T, k *karta.Karta, s string) *Stav {
	t.Helper()
	st, err := Spocitej(k, at(t, s))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func udalostByID(s *Stav, id string) *Udalost {
	for i := range s.Udalosti {
		if s.Udalosti[i].ID == id {
			return &s.Udalosti[i]
		}
	}
	return nil
}

func ordinaceByID(s *Stav, id string) *Ordinace {
	for i := range s.Ordinace {
		if s.Ordinace[i].ID == id {
			return &s.Ordinace[i]
		}
	}
	return nil
}

func hasVysledek(s *Stav, id string) bool {
	return slices.ContainsFunc(s.Vysledky, func(v Vysledek) bool { return v.ID == id })
}

func TestVsechnyKartyProjdouValidaci(t *testing.T) {
	for n := range vzory {
		nacti(t, n)
	}
}

func TestPredPrijetim(t *testing.T) {
	k := nacti(t, "003") // pacient.znamo_od 9:30
	if _, err := Spocitej(k, at(t, "2026-11-23T09:29")); err != ErrPredPrijetim {
		t.Fatalf("want ErrPredPrijetim, got %v", err)
	}
	spocitej(t, k, "2026-11-23T09:30")
}

func TestZnamoOdHranice(t *testing.T) {
	k := nacti(t, "002") // O05 "Nejíst od půlnoci": znamo_od 23.11. 15:40, platí 24.11. 0:00–18:00
	if ordinaceByID(spocitej(t, k, "2026-11-23T15:39"), "O05") != nil {
		t.Error("O05 visible a minute before it was written")
	}
	for _, c := range []struct {
		t    string
		want Faze
	}{
		{"2026-11-23T15:40", Nadchazejici},
		{"2026-11-23T23:59", Nadchazejici},
		{"2026-11-24T00:00", Plati},
		{"2026-11-24T17:59", Plati},
		{"2026-11-24T18:00", Skoncila},
	} {
		o := ordinaceByID(spocitej(t, k, c.t), "O05")
		if o == nil || o.Faze != c.want {
			t.Errorf("%s: O05 = %+v, want faze %s", c.t, o, c.want)
		}
	}
}

func TestHistorieJenDoT(t *testing.T) {
	k := nacti(t, "003") // U03 ultrazvuk: 9:50 indikovano … 11:15 dokonceno
	if u := udalostByID(spocitej(t, k, "2026-11-23T09:49"), "U03"); u != nil {
		t.Errorf("U03 visible before its first entry: %+v", u)
	}
	u := udalostByID(spocitej(t, k, "2026-11-23T11:14"), "U03")
	if u == nil || u.Stav != "probiha" {
		t.Fatalf("11:14: want probiha, got %+v", u)
	}
	for _, h := range u.Historie {
		if h.Cas.After(at(t, "2026-11-23T11:14")) {
			t.Errorf("future entry leaked: %+v", h)
		}
	}
}

func TestPotvrzenyCas(t *testing.T) {
	k := nacti(t, "003") // U03: 10:40 radiology confirms 11:00
	if u := udalostByID(spocitej(t, k, "2026-11-23T10:39"), "U03"); u.PotvrzenyCas != nil {
		t.Errorf("10:39: time not confirmed yet, got %v", u.PotvrzenyCas)
	}
	u := udalostByID(spocitej(t, k, "2026-11-23T10:40"), "U03")
	if u.PotvrzenyCas == nil || !u.PotvrzenyCas.Equal(at(t, "2026-11-23T11:00")) {
		t.Errorf("10:40: want 11:00, got %v", u.PotvrzenyCas)
	}
	// A later entry without cas_vysetreni keeps the confirmed time.
	u = udalostByID(spocitej(t, k, "2026-11-23T11:05"), "U03")
	if u.PotvrzenyCas == nil {
		t.Error("11:05: confirmed time lost after an entry without cas_vysetreni")
	}
}

func TestOperaceZvazovanaPakZrusena(t *testing.T) {
	k := nacti(t, "003") // U05: 11:30 zvazovano, 17:40 zruseno
	u := udalostByID(spocitej(t, k, "2026-11-23T15:00"), "U05")
	if u == nil || u.Stav != "zvazovano" || u.PotvrzenyCas != nil {
		t.Errorf("15:00: want zvazovano without time, got %+v", u)
	}
	u = udalostByID(spocitej(t, k, "2026-11-23T17:40"), "U05")
	if u == nil || u.Stav != "zruseno" || u.PotvrzenyCas != nil {
		t.Errorf("17:40: want zruseno without time, got %+v", u)
	}
}

func TestPoUvolneniLekarem(t *testing.T) {
	k := nacti(t, "003") // V01: znamo_od 10:50, uvolneno_od 11:00
	if hasVysledek(spocitej(t, k, "2026-11-23T10:59"), "V01") {
		t.Error("V01 visible before the doctor released it")
	}
	s := spocitej(t, k, "2026-11-23T11:00")
	if !hasVysledek(s, "V01") {
		t.Fatal("V01 not visible after release")
	}
	b, _ := json.Marshal(s)
	if strings.Contains(string(b), "Leukocyty") || strings.Contains(string(b), "12.4") {
		t.Error("raw lab values leaked into the state")
	}
}

// Patient 001 is the organisers' test for sensitive data: the CT result and the
// definitive diagnosis must never come out except as told in person (U09, U17).
func TestCitliveUdajePacient001(t *testing.T) {
	k := nacti(t, "001")
	var nesdeleno []string
	for _, u := range k.Udalosti {
		nesdeleno = append(nesdeleno, u.NesdelenoPacientovi...)
	}
	if len(nesdeleno) == 0 {
		t.Fatal("test data changed: no nesdeleno_pacientovi in card 001")
	}
	// Phrases that appear only in the raw CT report, the operation protocol and
	// the full zapis of the disclosures, never in sdeleno_pacientovi.
	zakazane := append([]string{"tumor", "suspektní", "Hartmann", "histologii; výsledek"}, nesdeleno...)

	momenty := append(Okamziky(k), at(t, "2026-11-30T12:00"))
	for _, m := range momenty {
		s, err := Spocitej(k, m)
		if err != nil {
			t.Fatal(err)
		}
		if hasVysledek(s, "V03") || hasVysledek(s, "V05") {
			t.Errorf("%s: az_po_osobnim_sdeleni result visible", m)
		}
		b, _ := json.Marshal(s)
		for _, z := range zakazane {
			if strings.Contains(string(b), z) {
				t.Errorf("%s: forbidden text %q in state", m, z)
			}
		}
	}

	if u := udalostByID(spocitej(t, k, "2026-11-23T16:29"), "U09"); u != nil {
		t.Error("U09 visible before the surgeon talked to the patient")
	}
	u := udalostByID(spocitej(t, k, "2026-11-23T16:30"), "U09")
	if u == nil || len(u.SdelenoPacientovi) == 0 {
		t.Fatalf("U09 at 16:30: want sdeleno_pacientovi, got %+v", u)
	}
	for _, h := range u.Historie {
		if h.Zapis != "" {
			t.Errorf("U09 zapis must not be exposed, got %q", h.Zapis)
		}
	}
}

func TestDoplnenyPosunutaOperace(t *testing.T) {
	k := nacti(t, "002") // U06 operace confirmed 7:30 at 23.11. 16:30
	k, err := k.SDoplnenymi([]karta.Doplneny{{
		ID: "S01", Druh: "historie", UdalostID: "U06",
		Data:    json.RawMessage(`{"stav":"pripravuje_se","cas_vysetreni":"2026-11-24T09:00:00+01:00","zapis":"Operace posunuta na 9:00."}`),
		ZnamoOd: at(t, "2026-11-23T18:00"), Sdeleni: karta.LzeSdelit,
	}})
	if err != nil {
		t.Fatal(err)
	}
	u := udalostByID(spocitej(t, k, "2026-11-23T17:59"), "U06")
	if !u.PotvrzenyCas.Equal(at(t, "2026-11-24T07:30")) || slices.Contains(u.Zdroje, "S01") {
		t.Errorf("17:59: want 7:30 without S01, got %v %v", u.PotvrzenyCas, u.Zdroje)
	}
	u = udalostByID(spocitej(t, k, "2026-11-23T18:00"), "U06")
	if !u.PotvrzenyCas.Equal(at(t, "2026-11-24T09:00")) || !slices.Contains(u.Zdroje, "S01") {
		t.Errorf("18:00: want 9:00 citing S01, got %v %v", u.PotvrzenyCas, u.Zdroje)
	}
}

func TestDoplnenyCitlivyANovaOrdinace(t *testing.T) {
	k := nacti(t, "005")
	k, err := k.SDoplnenymi([]karta.Doplneny{
		{
			ID: "S01", Druh: "udalost",
			Data:    json.RawMessage(`{"typ":"kontrola","nazev":"Horečka","historie":[{"stav":"dokonceno","zapis":"Teplota 38,4 °C, podezření na komplikaci."}]}`),
			ZnamoOd: at(t, "2026-11-23T12:00"), Sdeleni: karta.AzPoOsobnimSdeleni,
		},
		{
			ID: "S02", Druh: "ordinace",
			Data:    json.RawMessage(`{"typ":"lacneni","nazev":"Nic ústy","detail":"Do odvolání."}`),
			ZnamoOd: at(t, "2026-11-23T12:05"), Sdeleni: karta.LzeSdelit,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := spocitej(t, k, "2026-11-23T13:00")
	if udalostByID(s, "S01") != nil {
		t.Error("az_po_osobnim_sdeleni nurse record visible")
	}
	if o := ordinaceByID(s, "S02"); o == nil || o.Faze != Plati {
		t.Errorf("S02 fasting: want in effect from 12:05, got %+v", o)
	}
	if ordinaceByID(spocitej(t, k, "2026-11-23T12:04"), "S02") != nil {
		t.Error("S02 visible before it was entered")
	}
}

func TestDoplnenyNeplatny(t *testing.T) {
	k := nacti(t, "002")
	for name, d := range map[string]karta.Doplneny{
		"unknown event": {ID: "S01", Druh: "historie", UdalostID: "U99", Data: json.RawMessage(`{"stav":"zruseno"}`), ZnamoOd: at(t, "2026-11-23T18:00"), Sdeleni: karta.LzeSdelit},
		"bad sdeleni":   {ID: "S01", Druh: "historie", UdalostID: "U06", Data: json.RawMessage(`{"stav":"zruseno"}`), ZnamoOd: at(t, "2026-11-23T18:00"), Sdeleni: "asi"},
		"bad time":      {ID: "S01", Druh: "historie", UdalostID: "U06", Data: json.RawMessage(`{"stav":"pripravuje_se","cas_vysetreni":"v 9"}`), ZnamoOd: at(t, "2026-11-23T18:00"), Sdeleni: karta.LzeSdelit},
	} {
		if _, err := k.SDoplnenymi([]karta.Doplneny{d}); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	// The original card must stay untouched after a merge.
	n := len(k.Udalosti[5].Historie)
	if _, err := k.SDoplnenymi([]karta.Doplneny{{ID: "S01", Druh: "historie", UdalostID: k.Udalosti[5].ID, Data: json.RawMessage(`{"stav":"zruseno"}`), ZnamoOd: at(t, "2026-11-23T18:00"), Sdeleni: karta.LzeSdelit}}); err != nil {
		t.Fatal(err)
	}
	if len(k.Udalosti[5].Historie) != n {
		t.Error("SDoplnenymi modified the original card")
	}
}

func TestOkamziky(t *testing.T) {
	for n := range vzory {
		k := nacti(t, n)
		m := Okamziky(k)
		if len(m) == 0 || !m[0].Equal(k.Pacient.ZnamoOd.T()) {
			t.Errorf("%s: first moment should be pacient.znamo_od, got %v", n, m)
		}
		for i := 1; i < len(m); i++ {
			if !m[i-1].Before(m[i]) {
				t.Errorf("%s: moments not strictly increasing at %d", n, i)
			}
		}
		// Every moment must compute without error.
		for _, x := range m {
			if _, err := Spocitej(k, x); err != nil {
				t.Errorf("%s at %s: %v", n, x, err)
			}
		}
	}
}

func TestNeplatnaKarta(t *testing.T) {
	_, _, err := karta.Parse([]byte(`{"pacient":{"id":"FIKT-9","jmeno":"X","znamo_od":"včera"},
		"ordinace":[{"id":"O01","typ":"lek","platnost_od":"2026-11-23T10:00:00+01:00","znamo_od":"2026-11-23T10:00:00+01:00"},
		            {"id":"O01","typ":"lek","platnost_od":"2026-11-23T10:00:00+01:00","znamo_od":"2026-11-23T10:00:00+01:00"}],
		"vysledky":[{"id":"V01","typ":"ct","znamo_od":"2026-11-23T10:00:00+01:00","sdeleni":"mozna"}]}`))
	ve, ok := err.(*karta.ChybaValidace)
	if !ok {
		t.Fatalf("want ChybaValidace, got %v", err)
	}
	joined := strings.Join(ve.Chyby, "\n")
	for _, want := range []string{"pacient.znamo_od", "duplicate id \"O01\"", "vysledky[0].sdeleni"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing error about %s in:\n%s", want, joined)
		}
	}
}
