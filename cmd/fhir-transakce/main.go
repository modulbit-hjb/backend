// fhir-transakce prints a FHIR transaction Bundle for a patient card or a
// collection Bundle, ready to POST to a FHIR server's base URL:
//
//	go run ./cmd/fhir-transakce -base http://localhost:52773/fhir/r4 sample-patients/pacient_001_jan_novak.json |
//	  curl -u SuperUser:SYS -H 'Content-Type: application/fhir+json' --data-binary @- http://localhost:52773/fhir/r4/
//
// Without a file argument it reads stdin.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/modulbit-hjb/backend/internal/fhir"
	"github.com/modulbit-hjb/backend/internal/karta"
)

func main() {
	base := flag.String("base", "", "FHIR server base URL for fullUrl (empty = no fullUrl)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: fhir-transakce [-base URL] [card.json | bundle.fhir.json]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() > 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0), *base, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fhir-transakce:", err)
		os.Exit(1)
	}
}

func run(soubor, base string, w io.Writer) error {
	var raw []byte
	var err error
	if soubor == "" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(soubor)
	}
	if err != nil {
		return err
	}

	var b *fhir.Bundle
	if fhir.IsFHIR(raw) {
		b = &fhir.Bundle{}
		if err := json.Unmarshal(raw, b); err != nil {
			return err
		}
	} else {
		k, varovani, err := karta.Parse(raw)
		if err != nil {
			return err
		}
		for _, v := range varovani {
			fmt.Fprintln(os.Stderr, "warning:", v)
		}
		if b, err = fhir.Export(k); err != nil {
			return err
		}
	}

	tx, err := fhir.Transakce(b, base)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(tx)
}
