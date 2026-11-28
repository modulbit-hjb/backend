package fhir

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modulbit-hjb/backend/internal/karta"
)

const testBase = "http://iris:52773/fhir/r4"

// TestTransakce: every sample card's export becomes a transaction of PUTs on
// the Bundle's own ids, every reference points at one of those PUTs, and the
// transaction still imports to the same card.
func TestTransakce(t *testing.T) {
	for _, f := range vzoroveKarty(t) {
		t.Run(filepath.Base(f), func(t *testing.T) {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			k, _, err := karta.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			b, err := Export(k)
			if err != nil {
				t.Fatal(err)
			}
			tx, err := Transakce(b, testBase+"/")
			if err != nil {
				t.Fatal(err)
			}
			if b.Type != "collection" {
				t.Errorf("input Bundle changed to %q", b.Type)
			}
			if tx.Type != "transaction" || len(tx.Entry) != len(b.Entry) {
				t.Fatalf("got type %q with %d entries, want transaction with %d", tx.Type, len(tx.Entry), len(b.Entry))
			}

			urls := map[string]bool{}
			for i, e := range tx.Entry {
				var h struct{ ResourceType, ID string }
				json.Unmarshal(e.Resource, &h)
				want := h.ResourceType + "/" + h.ID
				if e.Request == nil || e.Request.Method != "PUT" || e.Request.URL != want {
					t.Errorf("entry[%d]: request %+v, want PUT %s", i, e.Request, want)
				}
				if e.FullURL != testBase+"/"+want {
					t.Errorf("entry[%d]: fullUrl %q", i, e.FullURL)
				}
				urls[want] = true
			}

			out, err := json.Marshal(tx)
			if err != nil {
				t.Fatal(err)
			}
			var full any
			json.Unmarshal(out, &full)
			for _, r := range reference(full) {
				if !urls[r] {
					t.Errorf("reference %q is not PUT by this transaction", r)
				}
			}

			zColl, _ := json.Marshal(b)
			k1, _, err := Import(zColl)
			if err != nil {
				t.Fatal(err)
			}
			// What a server gives back: the stored resources, without the
			// transaction's Bundle.meta.
			ulozeno := *tx
			ulozeno.Meta = nil
			out, _ = json.Marshal(ulozeno)
			k2, varovani, err := Import(out)
			if err != nil {
				t.Fatal(err)
			}
			if len(varovani) > 0 {
				t.Errorf("transaction import needed fallbacks: %v", varovani)
			}
			j1, _ := json.Marshal(k1)
			j2, _ := json.Marshal(k2)
			if string(j1) != string(j2) {
				t.Error("transaction imports to a different card than the collection")
			}
		})
	}
}

func TestTransakceBezBase(t *testing.T) {
	b := &Bundle{ResourceType: "Bundle", Type: "collection", Entry: []Entry{
		{Resource: json.RawMessage(`{"resourceType":"Patient","id":"P1"}`)},
	}}
	tx, err := Transakce(b, "")
	if err != nil {
		t.Fatal(err)
	}
	if tx.Entry[0].FullURL != "" || tx.Entry[0].Request.URL != "Patient/P1" {
		t.Errorf("got %+v", tx.Entry[0])
	}
}

func TestTransakceSearchset(t *testing.T) {
	b := &Bundle{ResourceType: "Bundle", Type: "searchset", Entry: []Entry{
		{FullURL: "http://jinde/fhir/Patient/13", Resource: json.RawMessage(`{"resourceType":"Patient","id":"13"}`)},
		{Resource: json.RawMessage(`{"resourceType":"OperationOutcome","issue":[{"severity":"information"}]}`)},
	}}
	tx, err := Transakce(b, testBase)
	if err != nil {
		t.Fatal(err)
	}
	if len(tx.Entry) != 1 || tx.Entry[0].FullURL != testBase+"/Patient/13" {
		t.Errorf("got %+v", tx.Entry)
	}
}

func TestTransakceChyby(t *testing.T) {
	entry := func(s string) Entry { return Entry{Resource: json.RawMessage(s)} }
	for _, tc := range []struct {
		nazev string
		b     *Bundle
		chyba string
	}{
		{"nil", nil, "needs a Bundle"},
		{"not a Bundle", &Bundle{ResourceType: "Patient"}, "needs a Bundle"},
		{"already a transaction", &Bundle{ResourceType: "Bundle", Type: "transaction"}, `"transaction" Bundle`},
		{"no id", &Bundle{ResourceType: "Bundle", Type: "collection", Entry: []Entry{
			entry(`{"resourceType":"Patient"}`),
		}}, `id "" is not a valid FHIR id`},
		{"bad id", &Bundle{ResourceType: "Bundle", Type: "collection", Entry: []Entry{
			entry(`{"resourceType":"Patient","id":"a b"}`),
		}}, `id "a b"`},
		{"duplicate", &Bundle{ResourceType: "Bundle", Type: "collection", Entry: []Entry{
			entry(`{"resourceType":"Patient","id":"P1"}`),
			entry(`{"resourceType":"Patient","id":"P1"}`),
		}}, "Patient/P1 is already entry[0]"},
		{"not a resource", &Bundle{ResourceType: "Bundle", Type: "collection", Entry: []Entry{
			entry(`{"id":"P1"}`),
		}}, "entry[0]: not a resource"},
	} {
		t.Run(tc.nazev, func(t *testing.T) {
			_, err := Transakce(tc.b, testBase)
			if err == nil || !strings.Contains(err.Error(), tc.chyba) {
				t.Errorf("got %v, want an error containing %q", err, tc.chyba)
			}
		})
	}
}
