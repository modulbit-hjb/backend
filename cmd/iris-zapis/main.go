// iris-zapis writes patient cards to the IRIS FHIR server the way the
// backend writes back: one transaction per card, PUT what is new or
// changed, DELETE what the card no longer has (only resources tagged
// planno). It stands in for the hospital system in the demo.
//
//	go run ./cmd/iris-zapis sample-patients/pacient_00*.json
//	go run ./cmd/iris-zapis -smazat          # delete everything tagged planno
//
// IRIS_FHIR_URL, IRIS_USER and IRIS_PASSWORD as for the backend
// (default http://127.0.0.1:52773/fhir/r4, SuperUser/SYS).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/modulbit-hjb/backend/internal/fhir"
	"github.com/modulbit-hjb/backend/internal/iris"
	"github.com/modulbit-hjb/backend/internal/karta"
)

// typy are the resource types the app writes, for -smazat.
var typy = []string{
	"Provenance", "Communication", "CarePlan", "Observation", "DiagnosticReport", "DeviceUseStatement", "Device",
	"Task", "MedicationRequest", "NutritionOrder", "ServiceRequest", "MedicationStatement",
	"AllergyIntolerance", "Condition", "Encounter", "Patient",
}

func main() {
	smazat := flag.Bool("smazat", false, "delete every resource tagged planno instead of writing cards")
	flag.Parse()
	if !*smazat && flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: iris-zapis CARD.json... | iris-zapis -smazat")
		os.Exit(2)
	}
	kl, err := iris.New(env("IRIS_FHIR_URL", "http://127.0.0.1:52773/fhir/r4"), env("IRIS_USER", "SuperUser"), env("IRIS_PASSWORD", "SYS"))
	if err != nil {
		chyba(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if *smazat {
		chyba(smazatVse(ctx, kl))
		return
	}
	for _, f := range flag.Args() {
		s, err := zapsat(ctx, kl, f)
		if err != nil {
			chyba(fmt.Errorf("%s: %w", f, err))
		}
		fmt.Printf("%s -> zapsáno %d, smazáno %d, beze změny %d\n", f, len(s.Zapsano), len(s.Smazano), s.BezeZmeny)
	}
}

func zapsat(ctx context.Context, kl *iris.Klient, soubor string) (iris.Souhrn, error) {
	raw, err := os.ReadFile(soubor)
	if err != nil {
		return iris.Souhrn{}, err
	}
	k, _, err := karta.Parse(raw)
	if err != nil {
		return iris.Souhrn{}, err
	}
	b, err := fhir.Export(k)
	if err != nil {
		return iris.Souhrn{}, err
	}
	var pacient string
	for _, e := range b.Entry {
		var h struct{ ResourceType, ID string }
		if json.Unmarshal(e.Resource, &h) == nil && h.ResourceType == "Patient" {
			pacient = h.ID
		}
	}
	stav, err := kl.Zdroje(ctx, pacient)
	if err != nil && !errors.Is(err, iris.ErrNenalezen) {
		return iris.Souhrn{}, err
	}
	// The hospital system keeps the app's own records (plan, alerts) when the card changes.
	var karta []iris.Ulozeny
	for _, u := range stav {
		if u.Typ != "CarePlan" && u.Typ != "Communication" {
			karta = append(karta, u)
		}
	}
	tx, s, err := iris.SestavZapis(b, karta, kl.Base(), pacient, "iris-zapis (NIS)", time.Now())
	if err != nil || tx == nil {
		return s, err
	}
	_, err = kl.Odesli(ctx, tx)
	return s, err
}

func smazatVse(ctx context.Context, kl *iris.Klient) error {
	n := 0
	for _, typ := range typy {
		zz, err := kl.Oznacene(ctx, typ)
		if err != nil {
			return fmt.Errorf("%s: %w", typ, err)
		}
		if len(zz) == 0 {
			continue
		}
		tx := &fhir.Bundle{ResourceType: "Bundle", Type: "transaction"}
		for _, z := range zz {
			tx.Entry = append(tx.Entry, fhir.Entry{Request: &fhir.EntryRequest{Method: "DELETE", URL: z.URL()}})
		}
		if _, err := kl.Odesli(ctx, tx); err != nil {
			return fmt.Errorf("%s: %w", typ, err)
		}
		n += len(zz)
	}
	fmt.Printf("smazáno %d zdrojů se štítkem planno\n", n)
	return nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func chyba(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "iris-zapis:", err)
		os.Exit(1)
	}
}
