package plan

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/snapshoty from the current templates")

// Key moments of each patient's stay (#17). The snapshot is what the patient
// would see, so a template change shows up in review as a text diff.
var okamzikySnapshotu = map[string][][2]string{
	"001": {
		{"2026-11-23T11:00", "ambulance, čeká na vyšetření"},
		{"2026-11-23T13:55", "příprava na CT s kontrastem"},
		{"2026-11-23T19:30", "příprava na akutní operaci"},
		{"2026-11-24T08:00", "ráno po operaci na JIP"},
	},
	"002": {
		{"2026-11-23T13:00", "příjem k plánované operaci"},
		{"2026-11-23T16:30", "večer před operací, čas potvrzen"},
		{"2026-11-24T06:30", "ráno před operací, lačnění"},
		{"2026-11-24T11:30", "po operaci, propuštění objednáno"},
	},
	"003": {
		{"2026-11-23T10:00", "ambulance, ultrazvuk objednán"},
		{"2026-11-23T12:00", "sledování, operace se zvažuje"},
		{"2026-11-23T18:00", "operace nebude"},
		{"2026-11-24T12:30", "příprava na propuštění"},
	},
	"004": {
		{"2026-11-23T10:30", "ambulance, ultrazvuk objednán"},
		{"2026-11-24T10:00", "ráno před ERCP, lačnění"},
		{"2026-11-24T15:00", "po ERCP, operace žlučníku se zvažuje"},
	},
	"005": {
		{"2026-11-23T07:00", "JIP po operaci, dieta neurčena"},
		{"2026-11-23T09:15", "překlad na standardní oddělení"},
		{"2026-11-23T20:00", "večer"},
	},
	"005k": {
		{"2026-11-23T11:15", "horečka a bolest, čeká na lékaře"},
		{"2026-11-23T12:40", "lačnění, CT objednáno"},
		{"2026-11-23T15:00", "po vysvětlení, příprava na urgentní operaci"},
		{"2026-11-23T18:30", "JIP po operační revizi"},
	},
}

func TestSnapshoty(t *testing.T) {
	for n, momenty := range okamzikySnapshotu {
		t.Run(n, func(t *testing.T) {
			k, _ := nacti(t, n)
			var b strings.Builder
			fmt.Fprintf(&b, "# Pacient %s (%s). Vygenerováno: go test ./internal/plan -run TestSnapshoty -update\n", n, k.Pacient.ID)
			for _, m := range momenty {
				_, p := sestav(t, k, at(t, m[0]))
				fmt.Fprintf(&b, "\n## %s – %s\n\n", m[0], m[1])
				for _, v := range p.Vety {
					fmt.Fprintf(&b, "[%s] %s (%s)", v.Klic, v.Stav, strings.Join(v.Zdroje, ", "))
					if v.Cas != nil {
						fmt.Fprintf(&b, " cas=%s", v.Cas.In(prague).Format("2.1. 15:04"))
					}
					if v.Od != nil {
						fmt.Fprintf(&b, " od=%s", v.Od.In(prague).Format("2.1. 15:04"))
					}
					if v.Do != nil {
						fmt.Fprintf(&b, " do=%s", v.Do.In(prague).Format("2.1. 15:04"))
					}
					fmt.Fprintf(&b, "\n  %s\n", v.Text)
					if pole := polaVety(v); pole != "" {
						fmt.Fprintf(&b, "    · %s\n", pole)
					}
					for i, j := range v.Jednodussi {
						fmt.Fprintf(&b, "    %d> %s\n", i+1, j)
					}
				}
			}
			got := b.String()
			path := filepath.Join("testdata", "snapshoty", n+".txt")
			if *update {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if got != string(want) {
				t.Errorf("plan for %s differs from %s; review the diff and rerun with -update if intended:\n%s",
					n, path, prvniRozdil(string(want), got))
			}
		})
	}
}

// polaVety lists the structured card fields of a sentence on one line.
func polaVety(v Veta) string {
	var out []string
	add := func(k string, s *string) {
		if s != nil {
			out = append(out, k+"="+*s)
		}
	}
	add("nazev", v.Nazev)
	add("duvod", v.Duvod)
	if l := v.Lek; l != nil {
		add("cesta", l.Cesta)
		add("davkovani", l.Davkovani)
		add("ucel", l.Ucel)
		add("duvod_stavu", l.DuvodStavu)
		if l.Novy {
			out = append(out, "novy")
		}
	}
	return strings.Join(out, " | ")
}

// prvniRozdil shows the first differing line with a little context.
func prvniRozdil(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < max(len(w), len(g)); i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return fmt.Sprintf("line %d\n  want: %s\n  got:  %s", i+1, wl, gl)
		}
	}
	return ""
}
