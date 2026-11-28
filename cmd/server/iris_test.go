package main

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/modulbit-hjb/backend/internal/fhir"
	"github.com/modulbit-hjb/backend/internal/karta"
)

// TestStejnaKarta: a card read back from FHIR equals the uploaded one, even
// though FHIR drops the organisers' notes; a real change is a change.
func TestStejnaKarta(t *testing.T) {
	raw, err := os.ReadFile("../../sample-patients/pacient_001_jan_novak.json")
	if err != nil {
		t.Fatal(err)
	}
	nahrana, _, err := karta.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := fhir.Export(nahrana)
	z, _ := json.Marshal(b)
	zFhir, _, err := fhir.Import(z)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := stejnaKarta(nahrana, zFhir); err != nil || !ok {
		t.Errorf("card back from FHIR counted as a change (%v)", err)
	}
	slices.Reverse(zFhir.Udalosti)
	slices.Reverse(zFhir.Ordinace)
	if ok, err := stejnaKarta(nahrana, zFhir); err != nil || !ok {
		t.Errorf("items in another order counted as a change (%v)", err)
	}
	zFhir.Pacient.Alergie += "; penicilin"
	if ok, _ := stejnaKarta(nahrana, zFhir); ok {
		t.Error("changed allergy not detected")
	}
}
