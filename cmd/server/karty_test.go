package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/modulbit-hjb/backend/internal/fhir"
	"github.com/modulbit-hjb/backend/internal/karta"
)

// A FHIR upload is stored as the card it converts to, so the plan and the
// edit form read the same format whatever was uploaded.
func TestNactiKartuZFhir(t *testing.T) {
	raw, err := os.ReadFile("../../sample-patients/pacient_002_petr_dvorak.json")
	if err != nil {
		t.Fatal(err)
	}
	k, _, err := karta.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	b, err := fhir.Export(k)
	if err != nil {
		t.Fatal(err)
	}
	bundle, _ := json.Marshal(b)

	for _, ct := range []string{"application/fhir+json; charset=utf-8", "application/json"} {
		ulozit, k2, _, err := nactiKartu(bundle, ct)
		if err != nil {
			t.Fatalf("%s: %v", ct, err)
		}
		if k2.Pacient.ID != "FIKT-002" || len(k2.Ordinace) != len(k.Ordinace) {
			t.Errorf("%s: got %s with %d ordinace", ct, k2.Pacient.ID, len(k2.Ordinace))
		}
		if fhir.IsFHIR(ulozit) || !strings.Contains(string(ulozit), `"pacient"`) {
			t.Errorf("%s: stored body is not a card: %.80s", ct, ulozit)
		}
	}

	// A plain card passes through byte for byte.
	ulozit, _, _, err := nactiKartu(raw, "application/json")
	if err != nil || string(ulozit) != string(raw) {
		t.Errorf("plain card changed on upload (err %v)", err)
	}
}

func TestNactiKartuFhirChyba(t *testing.T) {
	_, _, _, err := nactiKartu([]byte(`{"resourceType":"Bundle","type":"collection"}`), "application/fhir+json")
	if _, ok := err.(*karta.ChybaValidace); !ok {
		t.Fatalf("want ChybaValidace, got %v", err)
	}
}
