package karta

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestNastaveniVzoroviPacienti(t *testing.T) {
	ted := time.Date(2026, 11, 24, 12, 0, 0, 0, time.FixedZone("CET", 3600))
	cases := []struct {
		soubor string
		chci   *VychoziNastaveni
	}{
		{"pacient_001_jan_novak.json", nil},   // 67, nothing in komunikace
		{"pacient_002_petr_dvorak.json", nil}, // 62
		{"pacient_003_lucie_markova.json", nil},
		// 74, "Nedoslýchá, nosí naslouchadlo … potřebuje větší písmo."
		{"pacient_004_marie_svobodova.json", &VychoziNastaveni{Pismo: "xlarge", Kontrast: true, Hlas: HlasPomaleji, Duvody: []string{"zrak", "sluch"}}},
		// 74, no komunikace: larger text by age only
		{"pacient_005_marie_novotna.json", &VychoziNastaveni{Pismo: "large", Duvody: []string{"vek"}}},
		{"pacient_005_marie_novotna_komplikace.json", &VychoziNastaveni{Pismo: "large", Duvody: []string{"vek"}}},
	}
	for _, c := range cases {
		t.Run(c.soubor, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", "sample-patients", c.soubor))
			if err != nil {
				t.Fatal(err)
			}
			k, _, err := Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			if got := Nastaveni(k.Pacient, ted); !reflect.DeepEqual(got, c.chci) {
				t.Errorf("got %+v, want %+v", got, c.chci)
			}
		})
	}
}

func TestNastaveniKomunikace(t *testing.T) {
	ted := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		vek        int
		komunikace string
		pismo      string
		kontrast   bool
		hlas       float64
		duvody     []string
	}{
		{40, "", "", false, 0, nil},
		{70, "", "large", false, 0, []string{"vek"}},
		{69, "", "", false, 0, nil},
		{55, "Špatně vidí, potřebuje velké písmo.", "xlarge", true, 0, []string{"zrak"}},
		{55, "SLABOZRAKÝ", "xlarge", true, 0, []string{"zrak"}},
		{80, "Nedoslýchavý.", "large", false, HlasPomaleji, []string{"sluch", "vek"}},
		{30, "Špatně slyší na pravé ucho.", "", false, HlasPomaleji, []string{"sluch"}},
		// glasses alone say nothing about reading, nor do unrelated notes
		{50, "Nosí brýle na čtení.", "", false, 0, nil},
		{50, "Mluví jen česky, je nervózní.", "", false, 0, nil},
	}
	for _, c := range cases {
		got := Nastaveni(Pacient{Vek: c.vek, Komunikace: c.komunikace}, ted)
		if c.duvody == nil {
			if got != nil {
				t.Errorf("%d %q: got %+v, want nil", c.vek, c.komunikace, got)
			}
			continue
		}
		want := &VychoziNastaveni{Pismo: c.pismo, Kontrast: c.kontrast, Hlas: c.hlas, Duvody: c.duvody}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%d %q: got %+v, want %+v", c.vek, c.komunikace, got, want)
		}
	}
}

func TestNastaveniJenZnameUdaje(t *testing.T) {
	prijem := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	p := Pacient{Vek: 74, Komunikace: "potřebuje větší písmo", ZnamoOd: NewCas(prijem)}
	if got := Nastaveni(p, prijem.Add(-time.Minute)); got != nil {
		t.Errorf("before znamo_od: got %+v, want nil", got)
	}
	if got := Nastaveni(p, prijem); got == nil || got.Pismo != "xlarge" {
		t.Errorf("at znamo_od: got %+v", got)
	}
}
