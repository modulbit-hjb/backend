// karta-kontrola checks a card file the way POST /api/karty would, then builds
// the patient's plan at every moment the card changes, so a generated card
// (e.g. from scripts/prepis_na_kartu.py) can be tested without a database.
//
//	go run ./cmd/karta-kontrola [-plan] CARD.json...
//
// Exit code 1 when any card is rejected or a plan cannot be built.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/modulbit-hjb/backend/internal/karta"
	"github.com/modulbit-hjb/backend/internal/plan"
	"github.com/modulbit-hjb/backend/internal/stav"
)

func main() {
	vypis := flag.Bool("plan", false, "print the plan at the last moment")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: karta-kontrola [-plan] CARD.json...")
		os.Exit(2)
	}
	ok := true
	for _, f := range flag.Args() {
		if err := zkontroluj(f, *vypis); err != nil {
			fmt.Printf("%s: %v\n", f, err)
			ok = false
		}
	}
	if !ok {
		os.Exit(1)
	}
}

func zkontroluj(soubor string, vypis bool) (err error) {
	data, err := os.ReadFile(soubor)
	if err != nil {
		return err
	}
	k, varovani, err := karta.Parse(data)
	for _, v := range varovani {
		fmt.Printf("%s: varování %s\n", soubor, v)
	}
	if err != nil {
		return err
	}
	okamziky := stav.Okamziky(k)
	var posledni *plan.Plan
	for _, t := range okamziky {
		s, err := stav.Spocitej(k, t)
		if err != nil {
			return fmt.Errorf("stav v %s: %w", t.Format("2006-01-02 15:04"), err)
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("plán v %s spadl: %v", t.Format("2006-01-02 15:04"), r)
				}
			}()
			posledni = plan.Sestav(s)
		}()
		if err != nil {
			return err
		}
	}
	vet := 0
	if posledni != nil {
		vet = len(posledni.Vety)
	}
	fmt.Printf("%s: OK, %d ordinací, %d událostí, plán spočítán v %d okamžicích, na konci %d vět\n",
		soubor, len(k.Ordinace), len(k.Udalosti), len(okamziky), vet)
	if vypis && posledni != nil {
		for _, v := range posledni.Vety {
			fmt.Printf("  [%s] %s  (%v)\n", v.Oblast, v.Text, v.Zdroje)
		}
	}
	return nil
}
