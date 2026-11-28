package fhir

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/modulbit-hjb/backend/internal/karta"
)

// Organisers' format notes, not patient data: export leaves them out.
var bezFhir = []string{"jak_cist", "upozorneni"}

func vzoroveKarty(t *testing.T) []string {
	t.Helper()
	fs, err := filepath.Glob("../../sample-patients/pacient_*.json")
	if err != nil || len(fs) == 0 {
		t.Fatalf("no sample cards: %v", err)
	}
	return fs
}

func exportuj(t *testing.T, raw []byte) []byte {
	t.Helper()
	k, _, err := karta.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Export(k)
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var update = flag.Bool("update", false, "rewrite sample-patients/fhir from the sample cards")

// TestVzoryFhir: sample-patients/fhir holds each sample card as a FHIR Bundle
// (what GET /api/pacienti/{id}/fhir returns, without timestamp), for trying
// the FHIR upload. After a change to the export:
//
//	go test ./internal/fhir -run TestVzoryFhir -update
func TestVzoryFhir(t *testing.T) {
	dir := filepath.Join("..", "..", "sample-patients", "fhir")
	for _, f := range vzoroveKarty(t) {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		want := append(exportuj(t, raw), '\n')
		cil := filepath.Join(dir, strings.TrimSuffix(filepath.Base(f), ".json")+".fhir.json")
		if *update {
			if err := os.WriteFile(cil, want, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(cil)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is not the current export of %s; run with -update", cil, filepath.Base(f))
		}
	}
}

// TestRoundTrip: card → FHIR → card gives the uploaded JSON back, field for
// field, and the result is a valid card without any import fallback.
func TestRoundTrip(t *testing.T) {
	for _, f := range vzoroveKarty(t) {
		t.Run(filepath.Base(f), func(t *testing.T) {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			bundle := exportuj(t, raw)

			k, varovani, err := Import(bundle)
			if err != nil {
				t.Fatal(err)
			}
			if len(varovani) > 0 {
				t.Errorf("own export needed fallbacks: %v", varovani)
			}
			zpet, err := json.Marshal(k)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := karta.Parse(zpet); err != nil {
				t.Fatalf("imported card does not parse: %v", err)
			}

			puvodni := normalizuj(t, raw)
			for _, klic := range bezFhir {
				delete(puvodni.(map[string]any), klic)
			}
			if d := rozdil("", puvodni, normalizuj(t, zpet)); len(d) > 0 {
				t.Errorf("round trip changed %d fields:\n  %s", len(d), strings.Join(d, "\n  "))
			}
		})
	}
}

// normalizuj decodes JSON keeping numbers as written and drops fields that
// are null, "" or [] — the card treats them as missing, and FHIR has no empty
// values to carry them. cas_vysetreni is the exception: there null ("time no
// longer confirmed") differs from missing.
func normalizuj(t *testing.T, b []byte) any {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	var bezNull func(any) any
	bezNull = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if prazdna(c) && k != "cas_vysetreni" {
					delete(x, k)
				} else {
					x[k] = bezNull(c)
				}
			}
		case []any:
			for i := range x {
				x[i] = bezNull(x[i])
			}
		}
		return v
	}
	return bezNull(v)
}

func prazdna(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	}
	return false
}

func rozdil(cesta string, a, b any) []string {
	ma, okA := a.(map[string]any)
	mb, okB := b.(map[string]any)
	if okA && okB {
		klice := map[string]bool{}
		for k := range ma {
			klice[k] = true
		}
		for k := range mb {
			klice[k] = true
		}
		var out []string
		for k := range klice {
			va, inA := ma[k]
			vb, inB := mb[k]
			switch {
			case !inA:
				out = append(out, fmt.Sprintf("%s.%s: added %v", cesta, k, zkrat(vb)))
			case !inB:
				out = append(out, fmt.Sprintf("%s.%s: lost %v", cesta, k, zkrat(va)))
			default:
				out = append(out, rozdil(cesta+"."+k, va, vb)...)
			}
		}
		sort.Strings(out)
		return out
	}
	la, okA := a.([]any)
	lb, okB := b.([]any)
	if okA && okB && len(la) == len(lb) {
		var out []string
		for i := range la {
			out = append(out, rozdil(fmt.Sprintf("%s[%d]", cesta, i), la[i], lb[i])...)
		}
		return out
	}
	if !reflect.DeepEqual(a, b) {
		return []string{fmt.Sprintf("%s: %v → %v", cesta, zkrat(a), zkrat(b))}
	}
	return nil
}

func zkrat(v any) string {
	s := fmt.Sprint(v)
	if len(s) > 80 {
		s = s[:80] + "…"
	}
	return s
}

// TestExportJePlatnyFHIR checks the rules a FHIR validator rejects most
// often: empty strings/arrays/objects, missing or duplicate ids, and
// references that point nowhere.
func TestExportJePlatnyFHIR(t *testing.T) {
	for _, f := range vzoroveKarty(t) {
		t.Run(filepath.Base(f), func(t *testing.T) {
			raw, _ := os.ReadFile(f)
			var b struct {
				ResourceType string `json:"resourceType"`
				Type         string `json:"type"`
				Entry        []struct {
					Resource map[string]any `json:"resource"`
				} `json:"entry"`
			}
			out := exportuj(t, raw)
			if err := json.Unmarshal(out, &b); err != nil {
				t.Fatal(err)
			}
			if b.ResourceType != "Bundle" || b.Type != "collection" {
				t.Fatalf("got %s/%s", b.ResourceType, b.Type)
			}
			var full any
			json.Unmarshal(out, &full)
			for _, p := range prazdne("", full) {
				t.Errorf("empty value at %s", p)
			}

			ids := map[string]bool{}
			for i, e := range b.Entry {
				typ, _ := e.Resource["resourceType"].(string)
				id, _ := e.Resource["id"].(string)
				if typ == "" || id == "" {
					t.Errorf("entry[%d]: resourceType %q id %q", i, typ, id)
				}
				if ids[typ+"/"+id] {
					t.Errorf("duplicate %s/%s", typ, id)
				}
				ids[typ+"/"+id] = true
			}
			for _, r := range reference(full) {
				if !ids[r] {
					t.Errorf("reference %q does not resolve", r)
				}
			}
		})
	}
}

func prazdne(cesta string, v any) []string {
	switch x := v.(type) {
	case string:
		if x == "" {
			return []string{cesta}
		}
	case []any:
		if len(x) == 0 {
			return []string{cesta}
		}
		var out []string
		for i, c := range x {
			out = append(out, prazdne(fmt.Sprintf("%s[%d]", cesta, i), c)...)
		}
		return out
	case map[string]any:
		if len(x) == 0 {
			return []string{cesta}
		}
		var out []string
		for k, c := range x {
			out = append(out, prazdne(cesta+"."+k, c)...)
		}
		return out
	case nil:
		return []string{cesta + " (null)"}
	}
	return nil
}

func reference(v any) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			if s, ok := c.(string); ok && k == "reference" {
				out = append(out, s)
			}
			out = append(out, reference(c)...)
		}
	case []any:
		for _, c := range x {
			out = append(out, reference(c)...)
		}
	}
	return out
}

// TestImportCizihoBundlu: a Bundle from another system, without this
// project's extensions, still becomes a valid card, and every fallback is
// reported.
func TestImportCizihoBundlu(t *testing.T) {
	data, err := os.ReadFile("testdata/nis_bundle.json")
	if err != nil {
		t.Fatal(err)
	}
	k, varovani, err := Import(data)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(k)
	if _, _, err := karta.Parse(b); err != nil {
		t.Fatalf("card from foreign Bundle does not parse: %v\n%s", err, b)
	}

	p := k.Pacient
	if p.ID != "NIS-778899" || p.Jmeno != "Tomáš Beneš" || p.Pohlavi != "muž" || p.Jazyk != "cs" {
		t.Errorf("pacient: %+v", p)
	}
	if p.Vek != 71 || p.Rocnik == nil || *p.Rocnik != 1955 {
		t.Errorf("vek %d rocnik %v, want 71/1955", p.Vek, p.Rocnik)
	}
	if p.ZnamoOd.String() != "2026-11-24T07:40:00+01:00" {
		t.Errorf("znamo_od %q, want the Encounter start", p.ZnamoOd)
	}
	if got := strings.Join(p.ChronickaOnemocneni, "|"); got != "fibrilace síní" {
		t.Errorf("chronicka %q", got)
	}
	if p.Alergie != "penicilin" {
		t.Errorf("alergie %q", p.Alergie)
	}

	h := k.Hospitalizace
	if h.Oddeleni != "Chirurgie, pokoj 3" || h.Prijeti != "2026-11-24T07:40:00+01:00" || h.VstupniObtize != "bolest v pravém podbřišku" {
		t.Errorf("hospitalizace %+v", h)
	}
	if d := h.PracovniDiagnoza; d == nil || d.Text != "akutní apendicitida" || d.Sdeleni != karta.AzPoOsobnimSdeleni {
		t.Errorf("diagnoza %+v", d)
	}

	// The stopped medication is not a current order.
	if len(k.Ordinace) != 3 {
		t.Fatalf("ordinace: %d, want 3: %+v", len(k.Ordinace), k.Ordinace)
	}
	lek := k.Ordinace[0]
	if lek.ID != "O-mr-1" || lek.Typ != "lek" || lek.Stav != "plati" || lek.Nazev != "Metronidazol 500 mg" ||
		lek.Davkovani != "500 mg každých 8 hodin" || lek.Cesta != "intravenózně" ||
		lek.PlatnostOd.String() != "2026-11-24T09:00:00+01:00" {
		t.Errorf("lek %+v", lek)
	}
	if d := k.Ordinace[1]; d.Typ != "dieta" || d.Nazev != "Nic ústy" || d.PlatnostOd.String() != "2026-11-24T08:10:00+01:00" {
		t.Errorf("dieta %+v", d)
	}
	if s := k.Ordinace[2]; s.Typ != "jine" || s.Nazev != "Monitorace fyziologických funkcí á 2 h" {
		t.Errorf("service request %+v", s)
	}

	if len(k.Udalosti) != 2 {
		t.Fatalf("udalosti: %d, want 2", len(k.Udalosti))
	}
	op := k.Udalosti[0]
	if op.Typ != "operace" || op.Historie[0].Stav != "pripravuje_se" || op.Sdeleni != karta.AzPoOsobnimSdeleni {
		t.Errorf("operace %+v", op)
	}
	if u := k.Udalosti[1]; u.Typ != "jine" || u.Historie[0].Stav != "objednano" ||
		u.Historie[0].CasVysetreni.Cas == nil || u.Historie[0].CasVysetreni.Cas.String() != "2026-11-24T11:30:00+01:00" {
		t.Errorf("task %+v", u)
	}

	if len(k.Vysledky) != 2 {
		t.Fatalf("vysledky: %d, want 2 (report + orphan observation)", len(k.Vysledky))
	}
	var hod []map[string]any
	json.Unmarshal(k.Vysledky[0].Hodnoty, &hod)
	if len(hod) != 2 || hod[0]["ref"] != "4,0–10,0" || hod[0]["priznak"] != "vysoka" || hod[1]["ref"] != "do 5" {
		t.Errorf("hodnoty %s", k.Vysledky[0].Hodnoty)
	}
	if v := k.Vysledky[0]; v.Typ != "laborator" || v.Sdeleni != karta.PoUvolneniLekarem || v.UvolnenoOd != nil {
		t.Errorf("report %+v", v)
	}
	if v := k.Vysledky[1]; v.Nazev != "Tělesná teplota" || v.ZnamoOd.String() != "2026-11-24T08:30:00+01:00" {
		t.Errorf("orphan observation %+v", v)
	}

	if len(k.Pomucky) != 1 || k.Pomucky[0].Nazev != "Periferní žilní kanyla" || k.Pomucky[0].Umisteni != "pravé předloktí" {
		t.Errorf("pomucky %+v", k.Pomucky)
	}

	vse := strings.Join(varovani, "\n")
	for _, w := range []string{
		`udalost without sdeleni, set to "az_po_osobnim_sdeleni"`,
		`vysledek without sdeleni, set to "po_uvolneni_lekarem"`,
		"vysledky.znamo_od taken from meta.lastUpdated",
		"udalosti.historie.cas taken from meta.lastUpdated",
		`pracovni_diagnoza without sdeleni, set to "az_po_osobnim_sdeleni"`,
		"pacient.vek computed from birthDate",
		"skipped 1× MedicationRequest (status stopped)",
		"skipped 1× Practitioner (not used by the card)",
		`1× udalost without our type code, typ set to "jine"`,
		`1× ordinace without our category, typ set to "jine"`,
	} {
		if !strings.Contains(vse, w) {
			t.Errorf("warnings miss %q:\n%s", w, vse)
		}
	}

	// "jine" is a card value, so the stored card has no unknown-type warning.
	ulozena, _ := json.Marshal(k)
	_, kv, err := karta.Parse(ulozena)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range kv {
		if strings.Contains(w, "unknown value") {
			t.Errorf("card warning: %s", w)
		}
	}
}

func TestImportChyby(t *testing.T) {
	for name, in := range map[string]string{
		"not a bundle": `{"resourceType": "Patient", "id": "x"}`,
		"no patient":   `{"resourceType": "Bundle", "type": "collection", "entry": []}`,
		"two patients": `{"resourceType": "Bundle", "type": "collection", "entry": [
			{"resource": {"resourceType": "Patient", "id": "a"}}, {"resource": {"resourceType": "Patient", "id": "b"}}]}`,
		"no time": `{"resourceType": "Bundle", "type": "collection", "entry": [
			{"resource": {"resourceType": "Patient", "id": "a"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := Import([]byte(in))
			var ve *karta.ChybaValidace
			if !errors.As(err, &ve) {
				t.Fatalf("want ChybaValidace, got %v", err)
			}
		})
	}
}

func TestIsFHIR(t *testing.T) {
	raw, _ := os.ReadFile(vzoroveKarty(t)[0])
	if IsFHIR(raw) {
		t.Error("card detected as FHIR")
	}
	if !IsFHIR([]byte(`{"resourceType":"Bundle"}`)) {
		t.Error("Bundle not detected")
	}
}
