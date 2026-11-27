package uloziste

import (
	"testing"
	"time"

	"github.com/modulbit-hjb/backend/internal/plan"
)

func TestLekKOdskrtnuti(t *testing.T) {
	ted := time.Date(2026, 11, 23, 21, 0, 0, 0, time.UTC)
	pozdeji := ted.Add(9 * time.Hour)
	drive := ted.Add(-time.Hour)
	typy := map[string]string{"O04": "lek", "O08": "lek", "O10": "infuze", "O01": "dieta", "S01": "lek"}

	for _, c := range []struct {
		nazev       string
		v           plan.Veta
		ok, pozdeji bool
	}{
		{"lék, který platí", plan.Veta{Oblast: plan.Leky, Stav: plan.Ano, Zdroje: []string{"O04"}}, true, false},
		{"lék zadaný sestrou", plan.Veta{Oblast: plan.Leky, Stav: plan.Ano, Zdroje: []string{"S01"}}, true, false},
		{"lék, který už začal", plan.Veta{Oblast: plan.Leky, Stav: plan.Ano, Zdroje: []string{"O04"}, Od: &drive}, true, false},
		{"premedikace v přípravě", plan.Veta{Oblast: plan.Priprava, Stav: plan.Ano, Zdroje: []string{"O08"}}, true, false},
		{"lék až zítra", plan.Veta{Oblast: plan.Priprava, Stav: plan.Ano, Zdroje: []string{"O08"}, Od: &pozdeji}, false, true},
		{"pozastavený lék", plan.Veta{Oblast: plan.Leky, Stav: plan.Ne, Zdroje: []string{"O04"}}, false, false},
		{"infuze podává personál", plan.Veta{Oblast: plan.Leky, Stav: plan.Ano, Zdroje: []string{"O10"}}, false, false},
		{"bez léků, zeptat se", plan.Veta{Oblast: plan.Leky, Stav: plan.ZeptatSe, Zdroje: []string{"FIKT-003"}}, false, false},
		{"změna o léku", plan.Veta{Oblast: plan.Zmena, Zdroje: []string{"O04"}}, false, false},
		{"příprava, která není lék", plan.Veta{Oblast: plan.Priprava, Stav: plan.Ano, Zdroje: []string{"U07"}}, false, false},
		{"dieta", plan.Veta{Oblast: plan.Dieta, Stav: plan.Ano, Zdroje: []string{"O01"}}, false, false},
	} {
		id, ok, poz := lekKOdskrtnuti(c.v, typy, ted)
		if ok != c.ok || poz != c.pozdeji {
			t.Errorf("%s: ok=%v pozdeji=%v, want ok=%v pozdeji=%v", c.nazev, ok, poz, c.ok, c.pozdeji)
		}
		if ok && id != c.v.Zdroje[0] {
			t.Errorf("%s: id %q, want %q", c.nazev, id, c.v.Zdroje[0])
		}
	}
}
