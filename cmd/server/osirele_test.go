package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/modulbit-hjb/backend/internal/udalosti"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

// A nurse changes an event (U08) of FIKT-005 version 1, then version 2 without
// that event is uploaded. The upload must succeed with a warning and the
// patient must keep working (it used to answer 500 everywhere).
//
// Needs a database: TEST_DATABASE_URL=postgres://… go test ./cmd/server/
func TestNovaVerzeBezUdalostiSeZmenouSestry(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := &server{u: uloziste.New(pool), hub: udalosti.NewHub(), lim: novyOmezovac(10, 100), done: make(chan struct{})}
	if err := s.u.Migruj(ctx); err != nil {
		t.Fatal(err)
	}
	h := s.routes()

	zavolej := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	karta := func(soubor string) string {
		t.Helper()
		b, err := os.ReadFile("../../sample-patients/" + soubor)
		if err != nil {
			t.Fatal(err)
		}
		// Own card id, so the test does not touch a FIKT-005 already in the database.
		return strings.ReplaceAll(string(b), `"FIKT-005"`, `"TEST-OSIRELE"`)
	}

	kod, out := zavolej("POST", "/api/karty", karta("pacient_005_marie_novotna.json"))
	if kod != 201 {
		t.Fatalf("upload v1: %d %v", kod, out)
	}
	id := out["pacient_id"].(string)
	t.Cleanup(func() {
		for _, q := range []string{
			`delete from plan where pacient_id = $1`, `delete from doplneny_zaznam where pacient_id = $1`,
			`delete from karta_verze where pacient_id = $1`, `delete from audit_log where pacient_id = $1`,
			`delete from upozorneni where pacient_id = $1`, `delete from pacient where id = $1`,
		} {
			if _, err := pool.Exec(ctx, q, id); err != nil {
				t.Logf("cleanup %q: %v", q, err)
			}
		}
	})

	if kod, out := zavolej("POST", "/api/pacienti/"+id+"/doplneny", `{"druh":"historie","udalost_id":"U08",
		"data":{"stav":"odlozeno","duvod":"Horečka."},"znamo_od":"2026-11-23T10:00:00+01:00","sdeleni":"lze_sdelit","zadal":"test"}`); kod != 200 {
		t.Fatalf("doplneny: %d %v", kod, out)
	}

	kod, out = zavolej("POST", "/api/karty", karta("pacient_005_marie_novotna_komplikace.json"))
	if kod != 201 {
		t.Fatalf("upload v2: %d %v", kod, out)
	}
	varovani, _ := json.Marshal(out["varovani"])
	if !strings.Contains(string(varovani), "S01") || !strings.Contains(string(varovani), "U08") {
		t.Errorf("upload v2 should warn about S01 / U08, got %s", varovani)
	}
	if out["verze"] != float64(2) {
		t.Errorf("want version 2, got %v", out["verze"])
	}

	for _, cesta := range []string{"/plany", "/nahled", "/stav", "/okamziky", "/karta"} {
		if kod, out := zavolej("GET", "/api/pacienti/"+id+cesta, ""); kod != 200 {
			t.Errorf("GET %s after v2: %d %v", cesta, kod, out)
		}
	}
	// A new change to U08 is still refused: version 2 has no such event.
	if kod, _ := zavolej("POST", "/api/pacienti/"+id+"/doplneny", `{"druh":"historie","udalost_id":"U08",
		"data":{"stav":"zruseno"},"znamo_od":"2026-11-23T12:00:00+01:00","sdeleni":"lze_sdelit"}`); kod == 200 {
		t.Error("a change to an event the current card does not have must be refused")
	}
}
