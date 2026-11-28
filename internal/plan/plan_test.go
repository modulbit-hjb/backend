package plan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modulbit-hjb/backend/internal/karta"
	"github.com/modulbit-hjb/backend/internal/stav"
)

var vzory = map[string]string{
	"001": "pacient_001_jan_novak.json",
	"002": "pacient_002_petr_dvorak.json",
	"003": "pacient_003_lucie_markova.json",
	"004": "pacient_004_marie_svobodova.json",
	"005": "pacient_005_marie_novotna.json",
	// Version 2 of FIKT-005: the same day with a complication, built from the handwriting transcript.
	"005k": "pacient_005_marie_novotna_komplikace.json",
}

func nacti(t *testing.T, n string) (*karta.Karta, []byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "sample-patients", vzory[n]))
	if err != nil {
		t.Fatal(err)
	}
	k, _, err := karta.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return k, data
}

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s+":00+01:00")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func sestav(t *testing.T, k *karta.Karta, tt time.Time) (*stav.Stav, *Plan) {
	t.Helper()
	s, err := stav.Spocitej(k, tt)
	if err != nil {
		t.Fatal(err)
	}
	return s, Sestav(s)
}

func veta(p *Plan, klic string) *Veta {
	for i := range p.Vety {
		if p.Vety[i].Klic == klic {
			return &p.Vety[i]
		}
	}
	return nil
}

// momenty: every moment something changes, plus a minute before each and the
// middle of each gap, so states between events are covered too.
func momenty(k *karta.Karta) []time.Time {
	m := stav.Okamziky(k)
	out := slices.Clone(m)
	for i, x := range m {
		if i > 0 {
			if b := x.Add(-time.Minute); b.After(m[0]) {
				out = append(out, b)
			}
			out = append(out, m[i-1].Add(x.Sub(m[i-1])/2))
		}
	}
	return append(out, m[len(m)-1].Add(12*time.Hour))
}

var casRe = regexp.MustCompile(`\b([0-9]{1,2}):([0-9]{2})\b`)

func normCas(h, m string) string { return strings.TrimLeft(h, "0") + ":" + m }

// povoleneCasy: every clock time the card mentions, as a timestamp or in text.
func povoleneCasy(t *testing.T, k *karta.Karta, raw []byte) map[string]bool {
	ok := map[string]bool{"0:00": true}
	for _, m := range casRe.FindAllStringSubmatch(string(raw), -1) {
		h := m[1]
		if h == "00" {
			h = "0"
		}
		ok[normCas(h, m[2])] = true
	}
	ts := regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[+-]\d{2}:\d{2}`)
	for _, s := range ts.FindAllString(string(raw), -1) {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		ok[hodiny(v.In(prague))] = true
	}
	return ok
}

func idKarty(k *karta.Karta) map[string]bool {
	ok := map[string]bool{k.Pacient.ID: true}
	for _, o := range k.Ordinace {
		ok[o.ID] = true
	}
	for _, u := range k.Udalosti {
		ok[u.ID] = true
	}
	for _, v := range k.Vysledky {
		ok[v.ID] = true
	}
	for _, p := range k.Pomucky {
		ok[p.ID] = true
	}
	return ok
}

// Invariants from #6, #7, #8 and #17, checked for every patient at every moment.
func TestInvarianty(t *testing.T) {
	for n := range vzory {
		k, raw := nacti(t, n)
		ids := idKarty(k)
		casy := povoleneCasy(t, k, raw)
		for _, m := range momenty(k) {
			s, p := sestav(t, k, m)
			where := n + " " + m.Format(time.RFC3339)
			klice := map[string]bool{}
			var stavJidla []Veta
			leky := 0
			for _, v := range p.Vety {
				if len(v.Zdroje) == 0 {
					t.Errorf("%s: sentence without source: %q", where, v.Text)
				}
				for _, z := range v.Zdroje {
					if !ids[z] {
						t.Errorf("%s: unknown source %q in %q", where, z, v.Text)
					}
				}
				if klice[v.Klic] {
					t.Errorf("%s: duplicate klic %s", where, v.Klic)
				}
				klice[v.Klic] = true
				if v.Stav == "" || v.Text == "" {
					t.Errorf("%s: empty stav or text: %+v", where, v)
				}
				for _, txt := range append([]string{v.Text}, v.Jednodussi...) {
					for _, c := range casRe.FindAllStringSubmatch(txt, -1) {
						if !casy[normCas(c[1], c[2])] {
							t.Errorf("%s: time %s not in the card: %q", where, c[0], txt)
						}
					}
				}
				kontrolujVarianty(t, where, s, v)
				kontrolujCas(t, where, s, v)
				if v.Klic == "jidlo_piti:stav" {
					stavJidla = append(stavJidla, v)
				}
				if v.Oblast == Leky {
					leky++
				}
			}
			if len(stavJidla) != 1 {
				t.Fatalf("%s: want exactly one fasting summary, got %d", where, len(stavJidla))
			}
			if leky == 0 {
				t.Errorf("%s: leky area is empty", where)
			}
			// #7: "you may eat" only with an active diet ordinance that allows food.
			if v := stavJidla[0]; v.Stav == Ano {
				ok := len(v.Zdroje) == 1 && slices.ContainsFunc(s.Ordinace, func(o stav.Ordinace) bool {
					return o.ID == v.Zdroje[0] && o.Typ == "dieta" && o.Faze == stav.Plati &&
						o.Kod != nil && Diety[*o.Kod].SmiJist
				})
				if !ok {
					t.Errorf("%s: Ano without an active diet ordinance: %+v", where, v)
				}
			}
			// Unconfirmed times are never stated.
			for _, u := range s.Udalosti {
				if u.PotvrzenyCas != nil {
					continue
				}
				for _, v := range p.Vety {
					if slices.Contains(v.Zdroje, u.ID) && (strings.Contains(v.Text, "Čas:") || strings.Contains(v.Text, "Odvoz na sál:")) {
						t.Errorf("%s: %s has no confirmed time but says %q", where, u.ID, v.Text)
					}
				}
			}
		}
	}
}

func TestLacneni(t *testing.T) {
	cases := []struct {
		pacient, t string
		stav       StavVety
		zdroje     []string
	}{
		{"001", "2026-11-23T11:00", Ne, []string{"O01"}},
		{"001", "2026-11-24T06:00", Ne, []string{"O01", "O14"}},
		{"002", "2026-11-23T16:00", Ano, []string{"O01"}},
		{"002", "2026-11-24T00:00", Ne, []string{"O05"}},
		{"002", "2026-11-24T06:00", Ne, []string{"O05", "O07"}},
		{"003", "2026-11-23T12:00", Ne, []string{"O01"}},
		{"003", "2026-11-23T17:59", Ne, []string{"O01"}},
		{"003", "2026-11-23T18:00", Ne, []string{"O06"}}, // tea only: still no food
		{"003", "2026-11-24T08:00", Ano, []string{"O07"}},
		{"004", "2026-11-24T10:00", Ne, []string{"O05", "O06"}},
		{"004", "2026-11-24T16:30", Ne, []string{"O10"}},
		{"005", "2026-11-23T07:00", ZeptatSe, []string{"FIKT-005"}}, // ICU, no diet ordered yet
		{"005", "2026-11-23T09:15", Ano, []string{"O02"}},
	}
	for _, c := range cases {
		k, _ := nacti(t, c.pacient)
		_, p := sestav(t, k, at(t, c.t))
		v := veta(p, "jidlo_piti:stav")
		if v == nil || v.Stav != c.stav || !slices.Equal(v.Zdroje, c.zdroje) {
			t.Errorf("%s %s: want %s %v, got %+v", c.pacient, c.t, c.stav, c.zdroje, v)
		}
	}
}

func TestLacneniOznameneDopredu(t *testing.T) {
	k, _ := nacti(t, "002")
	_, p := sestav(t, k, at(t, "2026-11-23T16:00"))
	v := veta(p, "jidlo_piti:O05")
	if v == nil || !strings.HasPrefix(v.Text, "Od půlnoci") {
		t.Fatalf("fasting from midnight not announced: %+v", v)
	}
}

func TestZvazovanaOperaceBezOrdinace(t *testing.T) {
	k, _ := nacti(t, "005")
	k, err := k.SDoplnenymi([]karta.Doplneny{{
		ID: "S01", Druh: "udalost", Sdeleni: karta.LzeSdelit, ZnamoOd: at(t, "2026-11-23T07:30"),
		Data: json.RawMessage(`{"typ":"operace","nazev":"Revize břicha","historie":[{"stav":"zvazovano"}]}`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, p := sestav(t, k, at(t, "2026-11-23T08:00"))
	v := veta(p, "jidlo_piti:stav")
	if v == nil || v.Stav != Nevime || !strings.Contains(v.Text, "nalačno") {
		t.Fatalf("want 'stay fasted', got %+v", v)
	}
	for _, j := range v.Jednodussi {
		if !strings.Contains(strings.ToLower(j), "nejezte a nepijte") {
			t.Errorf("simpler variant dropped the fasting instruction: %q", j)
		}
	}
}

// cas and od come from the card (a confirmed event time, the start of an
// ordinance not yet in effect) and the text states the same time.
func kontrolujCas(t *testing.T, where string, s *stav.Stav, v Veta) {
	t.Helper()
	if v.Cas != nil {
		ok := slices.ContainsFunc(s.Udalosti, func(u stav.Udalost) bool {
			return slices.Contains(v.Zdroje, u.ID) && u.PotvrzenyCas != nil && u.PotvrzenyCas.Equal(*v.Cas)
		})
		if !ok || !ZminujeCas(v.Text, *v.Cas) {
			t.Errorf("%s: cas %s not a confirmed event time stated in %q", where, v.Cas, v.Text)
		}
	}
	if v.Od != nil {
		ok := slices.ContainsFunc(s.Ordinace, func(o stav.Ordinace) bool {
			return slices.Contains(v.Zdroje, o.ID) && o.Faze == stav.Nadchazejici && o.PlatnostOd.Equal(*v.Od)
		})
		if !ok || !ZminujeCas(v.Text, *v.Od) {
			t.Errorf("%s: od %s not the start of an upcoming ordinance stated in %q", where, v.Od, v.Text)
		}
	}
	if v.Do != nil {
		ok := slices.ContainsFunc(s.Ordinace, func(o stav.Ordinace) bool {
			return slices.Contains(v.Zdroje, o.ID) && o.Typ != "lacneni" && o.PlatnostDo != nil && o.PlatnostDo.Equal(*v.Do)
		})
		if !ok || !ZminujeCas(v.Text, *v.Do) || !v.Do.After(s.T) {
			t.Errorf("%s: do %s not the future end of a non-fasting ordinance stated in %q", where, v.Do, v.Text)
		}
	}
	// Structured card fields are word for word in the text the nurse approves.
	pole := []*string{v.Nazev, v.Duvod}
	if v.Lek != nil {
		pole = append(pole, v.Lek.Cesta, v.Lek.Davkovani, v.Lek.Ucel, v.Lek.DuvodStavu)
		if v.Lek.Novy && !strings.Contains(v.Text, "ový lék") {
			t.Errorf("%s: lek.novy but the text does not say so: %q", where, v.Text)
		}
	}
	for _, f := range pole {
		if f != nil && !strings.Contains(v.Text, strings.TrimRight(*f, ".")) {
			t.Errorf("%s: field %q not in text %q", where, *f, v.Text)
		}
	}
	if v.Klic == "jidlo_piti:stav" && (v.Nazev != nil || v.Do != nil) {
		t.Errorf("%s: fasting summary must not carry nazev/do: %+v", where, v)
	}
}

func TestOrizniPodleTextu(t *testing.T) {
	t730, t2200 := at(t, "2026-11-24T07:30"), at(t, "2026-11-23T22:00")
	s := func(x string) *string { return &x }
	v := Veta{Text: "Nový lék Zolpidem 10 mg (ústy): při potřebě na spaní, nejpozději ve 22:00.",
		Od: &t730, Do: &t2200, Nazev: s("Zolpidem 10 mg"), Duvod: s("Kvůli operaci."),
		Lek: &Lek{Cesta: s("ústy"), Davkovani: s("při potřebě na spaní, nejpozději ve 22:00"), Ucel: s("spánek"), Novy: true}}
	OrizniPodleTextu(&v)
	if v.Od != nil || v.Do == nil || v.Duvod != nil || v.Nazev == nil || v.Lek.Ucel != nil || v.Lek.Davkovani == nil || !v.Lek.Novy {
		t.Errorf("after trim: %+v %+v", v, *v.Lek)
	}
	// A nurse edit that drops the name, the time and "nový" drops the fields too.
	v.Text = "Lék na spaní dostanete od sestry."
	OrizniPodleTextu(&v)
	if v.Do != nil || v.Nazev != nil || v.Lek.Cesta != nil || v.Lek.Davkovani != nil || v.Lek.Novy {
		t.Errorf("after edit: %+v %+v", v, *v.Lek)
	}
}

func TestZminujeCas(t *testing.T) {
	t730 := at(t, "2026-11-24T07:30")
	for text, want := range map[string]bool{
		"Odvoz na sál: v 7:30.": true,
		"Čas: v 17:30.":         false,
		"7:30":                  true,
		"v 7:305":               false,
		"Přesný čas nevíme.":    false,
	} {
		if got := ZminujeCas(text, t730); got != want {
			t.Errorf("ZminujeCas(%q) = %v", text, got)
		}
	}
	if !ZminujeCas("Od půlnoci (v úterý 24. 11. od 0:00): …", at(t, "2026-11-24T00:00")) {
		t.Error("midnight")
	}
}

func TestCasUdalostiJenPotvrzeny(t *testing.T) {
	k, _ := nacti(t, "002") // U06 time confirmed at 16:30
	_, p := sestav(t, k, at(t, "2026-11-23T16:29"))
	if v := veta(p, "operace:U06"); v == nil || v.Cas != nil {
		t.Errorf("16:29: want no cas, got %+v", v)
	}
	_, p = sestav(t, k, at(t, "2026-11-23T16:30"))
	if v := veta(p, "operace:U06"); v == nil || v.Cas == nil || !v.Cas.Equal(at(t, "2026-11-24T07:30")) {
		t.Errorf("16:30: want cas 7:30, got %+v", v)
	}
	if v := veta(p, "jidlo_piti:O05"); v == nil || v.Od == nil || !v.Od.Equal(at(t, "2026-11-24T00:00")) {
		t.Errorf("fasting from midnight: want od, got %+v", v)
	}
}

// #10: a simpler variant says the same in plainer words. It states no time
// the sentence does not, keeps the card's own texts word for word, and the
// fasting summary never turns "no" or "don't know" into "you may eat".
func kontrolujVarianty(t *testing.T, where string, s *stav.Stav, v Veta) {
	t.Helper()
	casyVety := map[string]bool{}
	for _, c := range casRe.FindAllStringSubmatch(v.Text, -1) {
		casyVety[normCas(c[1], c[2])] = true
	}
	var karetni []string
	for _, o := range s.Ordinace {
		if !slices.Contains(v.Zdroje, o.ID) {
			continue
		}
		for _, txt := range []string{o.Detail, o.Davkovani, o.DuvodStavu} {
			txt = strings.TrimSuffix(strings.TrimSpace(odkazRe.ReplaceAllString(txt, "")), ".")
			if txt != "" && strings.Contains(v.Text, txt) {
				karetni = append(karetni, txt)
			}
		}
	}
	if len(v.Jednodussi) > 3 {
		t.Errorf("%s: more than 3 variants: %q", where, v.Jednodussi)
	}
	for _, j := range v.Jednodussi {
		if j == v.Text || j == "" {
			t.Errorf("%s: empty or unchanged variant of %q", where, v.Text)
		}
		for _, c := range casRe.FindAllStringSubmatch(j, -1) {
			if !casyVety[normCas(c[1], c[2])] {
				t.Errorf("%s: variant states time %s the sentence does not: %q", where, c[0], j)
			}
		}
		for _, k := range karetni {
			if !strings.Contains(j, k) {
				t.Errorf("%s: variant dropped card text %q: %q", where, k, j)
			}
		}
		if v.Klic == "jidlo_piti:stav" && v.Stav != Ano && strings.Contains(strings.ToLower(j), "smíte jíst") {
			t.Errorf("%s: %s fasting summary variant says 'you may eat': %q", where, v.Stav, j)
		}
	}
	if v.Klic == "jidlo_piti:stav" && len(v.Jednodussi) < 2 {
		t.Errorf("%s: fasting summary needs at least 2 variants, got %q", where, v.Jednodussi)
	}
}

func TestNeznamaDieta(t *testing.T) {
	k, _ := nacti(t, "005")
	k, err := k.SDoplnenymi([]karta.Doplneny{{
		ID: "S01", Druh: "ordinace", Sdeleni: karta.LzeSdelit, ZnamoOd: at(t, "2026-11-23T07:30"),
		Data: json.RawMessage(`{"typ":"dieta","kod":"7X","nazev":"Neznámá"}`),
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, p := sestav(t, k, at(t, "2026-11-23T08:00"))
	if v := veta(p, "jidlo_piti:stav"); v == nil || v.Stav != ZeptatSe {
		t.Errorf("unknown diet code: want zeptat_se, got %+v", v)
	}
	if v := veta(p, "dieta:S01"); v == nil || v.Stav != ZeptatSe {
		t.Errorf("unknown diet code in dieta area: want zeptat_se, got %+v", v)
	}
}

func TestCasOperaceJenPotvrzeny(t *testing.T) {
	k, _ := nacti(t, "002") // U06: 16:30 confirmed for 24.11. 7:30
	_, p := sestav(t, k, at(t, "2026-11-23T16:29"))
	if v := veta(p, "operace:U06"); v == nil || !strings.Contains(v.Text, "Přesný čas zatím nevíme") {
		t.Errorf("16:29: %+v", v)
	}
	_, p = sestav(t, k, at(t, "2026-11-23T16:30"))
	if v := veta(p, "operace:U06"); v == nil || !strings.Contains(v.Text, "Odvoz na sál: v úterý 24. 11. v 7:30") {
		t.Errorf("16:30: %+v", v)
	}
}

func TestKontrastJenPredVysetrenim(t *testing.T) {
	k, _ := nacti(t, "001") // U05 CT with contrast: 14:20 probiha
	_, p := sestav(t, k, at(t, "2026-11-23T13:55"))
	if veta(p, "ct_uzv:U05:kontrast") == nil {
		t.Error("13:55: contrast info missing while preparing")
	}
	_, p = sestav(t, k, at(t, "2026-11-23T14:40"))
	if veta(p, "ct_uzv:U05:kontrast") != nil {
		t.Error("14:40: contrast info after the scan")
	}
	if v := veta(p, "ct_uzv:U05:info"); v == nil || v.Text != ctPo {
		t.Errorf("14:40: want post-CT text, got %+v", v)
	}
}

func TestCitliveUdajeVPlanu001(t *testing.T) {
	k, _ := nacti(t, "001")
	zakazane := []string{"tumor", "suspektní", "Hartmann", "histologii; výsledek", "ileus"}
	for _, u := range k.Udalosti {
		zakazane = append(zakazane, u.NesdelenoPacientovi...)
	}
	for _, m := range momenty(k) {
		_, p := sestav(t, k, m)
		b, _ := json.Marshal(p)
		for _, z := range zakazane {
			if strings.Contains(string(b), z) {
				t.Errorf("%s: forbidden text %q in plan", m, z)
			}
		}
	}
}

func TestPrazdnaOblastBezVet(t *testing.T) {
	k, _ := nacti(t, "005")
	_, p := sestav(t, k, at(t, "2026-11-23T07:00"))
	for _, v := range p.Vety {
		if v.Oblast == Dieta || v.Oblast == Mobilita || v.Oblast == Operace {
			t.Errorf("no data for %s yet, got %q", v.Oblast, v.Text)
		}
	}
}

func TestPoradiOblasti(t *testing.T) {
	k, _ := nacti(t, "002")
	_, p := sestav(t, k, at(t, "2026-11-24T10:00"))
	last := -1
	for i, v := range p.Vety {
		idx := slices.Index(PoradiOblasti, v.Oblast)
		if idx < last {
			t.Fatalf("area %s out of order", v.Oblast)
		}
		last = idx
		if v.Poradi != i+1 {
			t.Fatalf("poradi %d at position %d", v.Poradi, i)
		}
	}
}

func TestOblastJine(t *testing.T) {
	for nazev, want := range map[string]Oblast{
		"UZV břicha":              CtUzv,
		"CT hrudníku":             CtUzv,
		"sonografie ledvin":       CtUzv,
		"Odběr krve":              Odbery,
		"Kardiologické konzilium": Konzilia,
		"Edukace":                 Operace,
	} {
		if got := oblastJine(nazev); got != want {
			t.Errorf("%q: %s, want %s", nazev, got, want)
		}
	}
}
