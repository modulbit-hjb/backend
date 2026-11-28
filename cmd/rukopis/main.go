// rukopis reads photos of handwritten sheets and turns them into a patient card,
// the same way POST /api/rukopis does, from the command line. Used to score the
// prompts against the organisers' transcripts (scripts/ocr_vse.sh).
//
//	go run ./cmd/rukopis precti [-cache DIR] PREPIS.json FOTO.jpg...   # photos → transcript
//	go run ./cmd/rukopis karta [-pacient-z KARTA.json] PREPIS.json KARTA.json  # transcript → card
//
// OPENROUTER_API_KEY must be set; RUKOPIS_MODEL picks the model.
// -cache keeps each sheet's reading by photo hash, model and prompt version,
// so a re-run only pays for photos it has not read yet.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/modulbit-hjb/backend/internal/karta"
	"github.com/modulbit-hjb/backend/internal/rukopis"
)

func main() {
	if len(os.Args) < 2 {
		pouziti()
	}
	klic := os.Getenv("OPENROUTER_API_KEY")
	if klic == "" {
		fmt.Fprintln(os.Stderr, "OPENROUTER_API_KEY is not set")
		os.Exit(2)
	}
	k := rukopis.New(klic, os.Getenv("RUKOPIS_MODEL"))
	ctx := context.Background()
	var err error
	switch os.Args[1] {
	case "precti":
		err = precti(ctx, k, os.Args[2:])
	case "karta":
		err = prevod(ctx, k, os.Args[2:])
	default:
		pouziti()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func pouziti() {
	fmt.Fprintln(os.Stderr, "usage: rukopis precti [-cache DIR] PREPIS.json FOTO...\n       rukopis karta [-pacient-z KARTA.json] PREPIS.json KARTA.json")
	os.Exit(2)
}

func precti(ctx context.Context, k *rukopis.Klient, args []string) error {
	fs := flag.NewFlagSet("precti", flag.ExitOnError)
	cache := fs.String("cache", "", "directory for per-sheet readings")
	fs.Parse(args)
	if fs.NArg() < 2 {
		pouziti()
	}
	var fotky []rukopis.Foto
	for _, f := range fs.Args()[1:] {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		data, typ, err := rukopis.PripravFoto(data)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		fotky = append(fotky, rukopis.Foto{Nazev: filepath.Base(f), Data: data, Typ: typ})
	}
	ctecka := rukopis.Ctecka(k.PrectiList)
	if *cache != "" {
		if err := os.MkdirAll(*cache, 0o755); err != nil {
			return err
		}
		ctecka = sCache(*cache, k.Model, k.PrectiList)
	}
	p, err := rukopis.Precti(ctx, fotky, ctecka, k.Model, func(n int) {
		fmt.Fprintf(os.Stderr, "\r  přečteno %d/%d", n, len(fotky))
	})
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	if err := zapis(fs.Arg(0), p); err != nil {
		return err
	}
	radku := 0
	for _, l := range p.Listy {
		radku += len(l.Radky)
	}
	fmt.Fprintf(os.Stderr, "%s: %d listů, %d řádků, tokeny in %d out %d, $%.4f\n", fs.Arg(0), len(p.Listy), radku, p.Cena.Vstup, p.Cena.Vystup, p.Cena.USD)
	return nil
}

// sCache reads a sheet from the cache, or reads it and stores it. A cached
// sheet costs nothing, so its price is not counted again.
func sCache(dir, model string, precti rukopis.Ctecka) rukopis.Ctecka {
	return func(ctx context.Context, f rukopis.Foto) (*rukopis.PrectenyList, rukopis.Cena, error) {
		h := sha256.Sum256(f.Data)
		soubor := filepath.Join(dir, fmt.Sprintf("%s.%s.v%s.json", hex.EncodeToString(h[:8]), strings.ReplaceAll(model, "/", "_"), rukopis.VerzePromptu))
		var z struct {
			List *rukopis.PrectenyList `json:"list"`
			Cena rukopis.Cena          `json:"cena"`
		}
		if b, err := os.ReadFile(soubor); err == nil && json.Unmarshal(b, &z) == nil && z.List != nil {
			return z.List, rukopis.Cena{}, nil
		}
		l, c, err := precti(ctx, f)
		if err != nil {
			return nil, c, err
		}
		z.List, z.Cena = l, c
		return l, c, zapis(soubor, z)
	}
}

func prevod(ctx context.Context, k *rukopis.Klient, args []string) error {
	fs := flag.NewFlagSet("karta", flag.ExitOnError)
	pacientZ := fs.String("pacient-z", "", "take pacient/hospitalizace from this card (scoring only)")
	fs.Parse(args)
	if fs.NArg() != 2 {
		pouziti()
	}
	b, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	var p rukopis.Prepis
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	var hlavicka *karta.Karta
	if *pacientZ != "" {
		kb, err := os.ReadFile(*pacientZ)
		if err != nil {
			return err
		}
		if hlavicka, _, err = karta.Parse(kb); err != nil {
			return err
		}
	}
	out, err := k.NaKartu(ctx, &p, hlavicka)
	if err != nil {
		return err
	}
	data, err := out.JSON()
	if err != nil {
		return err
	}
	if err := os.WriteFile(fs.Arg(1), append(data, '\n'), 0o644); err != nil {
		return err
	}
	if _, varovani, err := karta.Parse(data); err != nil {
		return fmt.Errorf("%s: card does not validate: %w", fs.Arg(1), err)
	} else if len(varovani) > 0 {
		fmt.Fprintf(os.Stderr, "%s: %d varování\n", fs.Arg(1), len(varovani))
	}
	fmt.Fprintf(os.Stderr, "%s: %d ordinací, %d událostí, %d ke kontrole, %d s nejistým slovem, celkem $%.4f\n", fs.Arg(1),
		len(out.Ordinace), len(out.Udalosti), len(out.Prevod.KeKontrole), len(out.Prevod.Nejiste), out.Prevod.CenaUSD)
	return nil
}

func zapis(soubor string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(soubor, append(b, '\n'), 0o644)
}
