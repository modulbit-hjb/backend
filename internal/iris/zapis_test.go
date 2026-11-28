package iris

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modulbit-hjb/backend/internal/fhir"
	"github.com/modulbit-hjb/backend/internal/karta"
)

var kdy = time.Date(2026, 11, 28, 14, 0, 0, 0, time.UTC)

func res(s string) json.RawMessage { return json.RawMessage(s) }

const tag = `"meta":{"tag":[{"system":"https://modulbit-hjb.github.io/fhir/CodeSystem/zdroj","code":"planno"}]}`

func TestSestavZapis(t *testing.T) {
	nove := &fhir.Bundle{ResourceType: "Bundle", Type: "collection", Entry: []fhir.Entry{
		{Resource: res(`{"resourceType":"Patient","id":"P",` + tag + `,"gender":"male"}`)},
		{Resource: res(`{"resourceType":"Task","id":"P-U01",` + tag + `,"status":"ready"}`)},
	}}
	ulozeno := func(s string) Ulozeny {
		var h struct{ ResourceType, ID string }
		json.Unmarshal([]byte(s), &h)
		return Ulozeny{Typ: h.ResourceType, ID: h.ID, Raw: res(s)}
	}

	t.Run("empty server", func(t *testing.T) {
		tx, s, err := SestavZapis(nove, nil, "", "P", "Jana", kdy)
		if err != nil || tx == nil {
			t.Fatal(tx, err)
		}
		if len(tx.Entry) != 3 || len(s.Zapsano) != 2 || len(s.Smazano) != 0 || !s.Odeslano {
			t.Errorf("got %d entries, %+v", len(tx.Entry), s)
		}
		if p := tx.Entry[2]; p.Request.Method != "POST" || p.Request.URL != "Provenance" || !strings.Contains(string(p.Resource), `"Jana"`) {
			t.Errorf("provenance entry %+v %s", p.Request, p.Resource)
		}
	})

	t.Run("nothing changed", func(t *testing.T) {
		st := []Ulozeny{
			ulozeno(`{"resourceType":"Patient","id":"P","meta":{"versionId":"3","lastUpdated":"2026-11-28T10:00:00Z","tag":[{"system":"https://modulbit-hjb.github.io/fhir/CodeSystem/zdroj","code":"planno"}]},"gender":"male"}`),
			ulozeno(`{"resourceType":"Task","id":"P-U01",` + tag + `,"status":"ready"}`),
			ulozeno(`{"resourceType":"Provenance","id":"9",` + tag + `}`),
		}
		tx, s, err := SestavZapis(nove, st, "", "P", "", kdy)
		if err != nil || tx != nil || s.Odeslano || s.BezeZmeny != 2 {
			t.Errorf("got %v %+v %v", tx, s, err)
		}
	})

	t.Run("change and deletes", func(t *testing.T) {
		st := []Ulozeny{
			ulozeno(`{"resourceType":"Patient","id":"P",` + tag + `,"gender":"male"}`),
			ulozeno(`{"resourceType":"Task","id":"P-U01",` + tag + `,"status":"requested"}`),
			ulozeno(`{"resourceType":"Task","id":"P-U02",` + tag + `,"status":"ready"}`),
			ulozeno(`{"resourceType":"Observation","id":"nemocnice-1","status":"final"}`),
			ulozeno(`{"resourceType":"Provenance","id":"9",` + tag + `}`),
		}
		tx, s, err := SestavZapis(nove, st, "", "P", "", kdy)
		if err != nil || tx == nil {
			t.Fatal(err)
		}
		if !slices.Equal(s.Zapsano, []string{"Task/P-U01"}) || !slices.Equal(s.Smazano, []string{"Task/P-U02"}) || s.BezeZmeny != 1 {
			t.Errorf("got %+v", s)
		}
		prov := tx.Entry[len(tx.Entry)-1].Resource
		if !strings.Contains(string(prov), `"Task/P-U01"`) || strings.Contains(string(prov), "P-U02") {
			t.Errorf("provenance targets: %s", prov)
		}
	})

	t.Run("only deletes", func(t *testing.T) {
		st := []Ulozeny{
			ulozeno(`{"resourceType":"Patient","id":"P",` + tag + `,"gender":"male"}`),
			ulozeno(`{"resourceType":"Task","id":"P-U01",` + tag + `,"status":"ready"}`),
			ulozeno(`{"resourceType":"Task","id":"P-U09",` + tag + `,"status":"ready"}`),
		}
		tx, s, err := SestavZapis(nove, st, "", "P", "", kdy)
		if err != nil || tx == nil || len(s.Smazano) != 1 {
			t.Fatal(s, err)
		}
		if prov := tx.Entry[len(tx.Entry)-1].Resource; !strings.Contains(string(prov), `"Patient/P"`) {
			t.Errorf("provenance without changes should point at the patient: %s", prov)
		}
	})
}

// TestZapisKarty: a card written to the server reads back as the same card,
// writing it again sends nothing, and a new card version that drops items
// deletes them on the server.
func TestZapisKarty(t *testing.T) {
	kl, f, _ := spust(t)
	f.zdroje = nil
	ctx := context.Background()

	zapis := func(soubor string) Souhrn {
		t.Helper()
		raw, err := os.ReadFile("../../sample-patients/" + soubor)
		if err != nil {
			t.Fatal(err)
		}
		k, _, err := karta.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := fhir.Export(k)
		st, err := kl.Zdroje(ctx, k.Pacient.ID)
		if err != nil && err != ErrNenalezen {
			t.Fatal(err)
		}
		tx, s, err := SestavZapis(b, st, kl.Base(), k.Pacient.ID, "Jana", kdy)
		if err != nil {
			t.Fatal(err)
		}
		if tx != nil {
			if _, err := kl.Odesli(ctx, tx); err != nil {
				t.Fatal(err)
			}
		}
		return s
	}

	s := zapis("pacient_005_marie_novotna.json")
	if !s.Odeslano || len(s.Smazano) != 0 || len(s.Zapsano) == 0 {
		t.Fatalf("first write: %+v", s)
	}
	if s := zapis("pacient_005_marie_novotna.json"); s.Odeslano {
		t.Errorf("second write sent something: %+v", s)
	}
	s = zapis("pacient_005_marie_novotna_komplikace.json")
	if !slices.Contains(s.Smazano, "Task/FIKT-005-U05") || !slices.Contains(s.Zapsano, "Task/FIKT-005-U21") {
		t.Errorf("new version: %+v", s)
	}
	st, err := kl.Zdroje(ctx, "FIKT-005")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range st {
		if u.URL() == "Task/FIKT-005-U05" {
			t.Error("dropped item still on the server")
		}
	}
}
