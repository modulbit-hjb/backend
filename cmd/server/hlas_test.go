package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/modulbit-hjb/backend/internal/hlas"
	"github.com/modulbit-hjb/backend/internal/plan"
	"github.com/modulbit-hjb/backend/internal/udalosti"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

func testPlan() *uloziste.PacientskyPlan {
	return &uloziste.PacientskyPlan{
		Upozorneni: "Váš plán se mění, zeptejte se sestry.",
		Vety: []uloziste.PacientskaVeta{
			{ID: "z1", Oblast: plan.Zmena, Text: "Nově: odběr krve."},
			{Oblast: plan.JidloPiti, Text: "Zeptejte se sestry, co teď smíte jíst a pít."},
			{ID: "l1", Oblast: plan.Leky, Text: "Lék A.", Jednodussi: []string{"A."}},
			{ID: "l2", Oblast: plan.Leky, Text: "Lék B."},
		},
	}
}

func texty(c []hlas.Cast) []string {
	out := make([]string, len(c))
	for i, x := range c {
		out[i] = x.Text
	}
	return out
}

func TestCastiHlasu(t *testing.T) {
	p := testPlan()
	q := func(s string) url.Values { v, _ := url.ParseQuery(s); return v }

	cely, err := castiHlasu(p, q(""))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Váš plán se mění, zeptejte se sestry.", "Co se změnilo.", "Nově: odběr krve.",
		"Jídlo a pití.", "Zeptejte se sestry, co teď smíte jíst a pít.", "Léky.", "Lék A.", "Lék B."}
	if got := texty(cely); len(got) != len(want) {
		t.Fatalf("whole plan %q", got)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("whole plan [%d] = %q, want %q", i, got[i], want[i])
			}
		}
	}
	// Longer pause before each section name than between sentences.
	if cely[2].Pauza != pauzaOblast || cely[6].Pauza != pauzaVeta {
		t.Errorf("pauses %v / %v", cely[2].Pauza, cely[6].Pauza)
	}
	// Plan sentences carry their id (the tablet highlights them), names and the notice do not.
	for i, id := range []string{"", "", "z1", "", "", "", "l1", "l2"} {
		if cely[i].Veta != id {
			t.Errorf("whole plan [%d] veta %q, want %q", i, cely[i].Veta, id)
		}
	}

	for _, c := range []struct {
		q    string
		want []string
	}{
		{"veta=l1", []string{"Lék A."}},
		{"veta=l1&varianta=1", []string{"A."}},
		{"oblast=leky", []string{"Lék A.", "Lék B."}},
		{"oblast=zmena", []string{"Nově: odběr krve."}},
		{"oblast=vysledky", nil},
	} {
		got, err := castiHlasu(p, q(c.q))
		if err != nil || len(got) != len(c.want) {
			t.Errorf("?%s: %q, %v", c.q, texty(got), err)
			continue
		}
		for i := range got {
			if got[i].Text != c.want[i] {
				t.Errorf("?%s: %q", c.q, texty(got))
			}
		}
	}

	var ve *uloziste.ChybaVstupu
	for _, bad := range []string{"veta=l1&oblast=leky", "varianta=1", "veta=l1&varianta=2", "veta=l2&varianta=1", "veta=l1&varianta=x", "oblast=nic"} {
		if _, err := castiHlasu(p, q(bad)); !errors.As(err, &ve) {
			t.Errorf("?%s: want a 400, got %v", bad, err)
		}
	}
	// Another patient's sentence, or one no longer in the approved plan.
	if _, err := castiHlasu(p, q("veta=cizi")); !errors.Is(err, uloziste.ErrNenalezen) {
		t.Errorf("unknown sentence: want ErrNenalezen, got %v", err)
	}
}

// Without PIPER_URL the voice answers 503 before reading any plan, so the
// tablet can fall back to speech in the browser.
func TestHlasBezPiperu(t *testing.T) {
	s := &server{hub: udalosti.NewHub(), lim: novyOmezovac(10, 100), done: make(chan struct{})}
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/pacienti/00000000-0000-0000-0000-000000000000/hlas", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("want 503, got %d", rec.Code)
	}
}

func TestHlavickaVet(t *testing.T) {
	got := hlavickaVet([]hlas.Zacatek{{Od: 0}, {Veta: "z1", Od: 1520 * time.Millisecond}, {Veta: "a&b", Od: 2315 * time.Millisecond}})
	if want := "=0.000&z1=1.520&a%26b=2.315"; got != want {
		t.Errorf("X-Vety %q, want %q", got, want)
	}
	if got := hlavickaVet(nil); got != "" {
		t.Errorf("no sentences: %q", got)
	}
}
