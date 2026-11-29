package parafraze

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/modulbit-hjb/backend/internal/rukopis"
)

func TestKlic(t *testing.T) {
	a := Profil{Vek: 8, Priznaky: []string{Autismus, StrachKrev}}
	b := Profil{Vek: 11, Priznaky: []string{StrachKrev, Autismus, StrachKrev}}
	if a.Klic() != b.Klic() || a.Klic() != "7-12|autismus,strach_krev" {
		t.Fatalf("klic %q vs %q", a.Klic(), b.Klic())
	}
	if (Profil{Vek: 5}).Pasmo() != "do6" || (Profil{Vek: 15}).Pasmo() != "13-17" || (Profil{}).Pasmo() != "7-12" {
		t.Fatal("pasmo")
	}
}

func TestZkontroluj(t *testing.T) {
	krev := Profil{Vek: 8, Priznaky: []string{StrachKrev}}
	nic := Profil{Vek: 8}
	cases := []struct {
		nazev string
		v     Veta
		text  string
		p     Profil
		ok    bool
	}{
		{"ok", Veta{"odbery", "ano", "Zítra v 6:00 Vám sestra odebere krev."}, "Zítra v 6:00 ti sestřička vezme z ruky malý vzorek.", krev, true},
		{"nový čas", Veta{"odbery", "ano", "Zítra Vám sestra odebere krev."}, "Zítra v 6:00 ti sestřička vezme vzorek.", nic, false},
		{"číslo slovy", Veta{"operace", "ano", "Operace bude zítra."}, "Operace bude zítra za dvě hodiny.", nic, false},
		{"jednoduše projde", Veta{"mobilita", "ano", "Můžete chodit."}, "Můžeš jednoduše chodit.", nic, true},
		{"slovo krev", Veta{"odbery", "ano", "Sestra Vám odebere krev."}, "Sestřička ti vezme trochu krve.", krev, false},
		{"krev bez strachu", Veta{"odbery", "ano", "Sestra Vám odebere krev."}, "Sestřička ti vezme trochu krve.", nic, true},
		{"zrána projde", Veta{"odbery", "ano", "Sestra Vám odebere vzorek."}, "Zrána ti sestřička vezme vzorek.", krev, true},
		{"slib", Veta{"odbery", "ano", "Sestra Vám odebere krev."}, "Nebude to bolet.", nic, false},
		{"lačnění", Veta{"jidlo_piti", "ne", "Teď nesmíte jíst."}, "Teď nic nejez.", nic, true},
		{"nesmíš jíst", Veta{"jidlo_piti", "ne", "Teď nesmíte jíst."}, "Teď nesmíš jíst.", nic, true},
		{"nemůžeš jíst", Veta{"jidlo_piti", "ne", "Teď nesmíte jíst."}, "Teď nemůžeš jíst ani pít.", nic, true},
		{"smíš jíst při lačnění", Veta{"jidlo_piti", "ne", "Teď nesmíte jíst."}, "Nesmíš pít, ale smíš jíst.", nic, false},
		{"lačnění ztracené", Veta{"jidlo_piti", "ne", "Teď nesmíte jíst."}, "Teď počkej na sestřičku.", nic, false},
		{"smí jíst navíc", Veta{"jidlo_piti", "zeptat_se", "Zeptejte se sestry, co smíte jíst a pít."}, "Zeptej se sestřičky. Můžeš jíst.", nic, false},
		{"zeptat se", Veta{"jidlo_piti", "zeptat_se", "Zeptejte se sestry, co smíte jíst a pít."}, "Než něco sníš nebo vypiješ, zeptej se sestřičky.", nic, true},
		{"zvažováno", Veta{"operace", "nevime", "Operace: ještě nevíme, jestli bude."}, "Operace možná bude.", nic, false},
		{"zvažováno ok", Veta{"operace", "nevime", "Operace: ještě nevíme, jestli bude."}, "Ještě se nerozhodlo, jestli bude operace.", nic, true},
		{"nalačno nejisté", Veta{"jidlo_piti", "nevime", "Zůstaňte nalačno: nejezte a nepijte, dokud Vám sestra neřekne jinak."}, "Zatím nic nejez a nepij, dokud ti sestřička neřekne.", nic, true},
	}
	for _, c := range cases {
		err := Zkontroluj(c.v, c.text, c.p)
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, chci ok=%v", c.nazev, err, c.ok)
		}
	}
}

type falesnyModel struct{ odpoved string }

func (f falesnyModel) JSON(_ context.Context, system string, uzivatel any, _ string, _ map[string]any, _ int, out any) (rukopis.Cena, error) {
	if !strings.Contains(system, "autistického") || !strings.Contains(uzivatel.(string), "id 2") {
		panic("prompt")
	}
	return rukopis.Cena{}, json.Unmarshal([]byte(f.odpoved), out)
}

func TestParafrazuj(t *testing.T) {
	m := falesnyModel{`{"vety":[
		{"id":"1","text":"Teď nic nejez a nepij.","jednodussi":"Nejez."},
		{"id":"2","text":"Operace bude v 9:00.","jednodussi":""}]}`}
	vety := []Veta{
		{"jidlo_piti", "ne", "Teď nesmíte jíst."},
		{"operace", "nevime", "Operace: ještě nevíme, jestli bude."},
		{"leky", "ano", "Lék dostanete."},
	}
	out, err := Parafrazuj(context.Background(), m, Profil{Vek: 9, Priznaky: []string{Autismus}}, vety)
	if err != nil {
		t.Fatal(err)
	}
	if out[0].Text != "Teď nic nejez a nepij." || len(out[0].Jednodussi) != 1 {
		t.Errorf("0: %+v", out[0])
	}
	if out[1].Text != "" || out[1].Chyba == "" {
		t.Errorf("1 should fall back: %+v", out[1])
	}
	if out[2].Text != "" || out[2].Chyba == "" {
		t.Errorf("2 missing should fall back: %+v", out[2])
	}
}

// davkovyModel fails the requests listed in selze (0-based) and answers the
// others with „Lék dostaneš.“ for every sentence.
type davkovyModel struct {
	selze  map[int]bool
	volani int
}

func (d *davkovyModel) JSON(_ context.Context, _ string, uzivatel any, _ string, _ map[string]any, _ int, out any) (rukopis.Cena, error) {
	n := d.volani
	d.volani++
	if d.selze[n] {
		return rukopis.Cena{}, errors.New("model stopped: length")
	}
	var o odpoved
	for i := 1; strings.Contains(uzivatel.(string), "id "+strconv.Itoa(i)+" |"); i++ {
		o.Vety = append(o.Vety, struct {
			ID         string `json:"id"`
			Text       string `json:"text"`
			Jednodussi string `json:"jednodussi"`
		}{strconv.Itoa(i), "Lék dostaneš.", ""})
	}
	b, _ := json.Marshal(o)
	return rukopis.Cena{}, json.Unmarshal(b, out)
}

func TestParafrazujSelhanaDavka(t *testing.T) {
	vety := make([]Veta, davka+5)
	for i := range vety {
		vety[i] = Veta{"leky", "ano", "Lék dostanete."}
	}
	m := &davkovyModel{selze: map[int]bool{0: true}}
	out, err := Parafrazuj(context.Background(), m, Profil{Vek: 9}, vety)
	if err != nil {
		t.Fatalf("one failed batch must not fail the run: %v", err)
	}
	if m.volani != 2 {
		t.Fatalf("volani = %d, the second batch must still be asked", m.volani)
	}
	for i, r := range out {
		if i < davka && (r.Text != "" || r.Chyba == "") {
			t.Errorf("%d: failed batch should keep the original: %+v", i, r)
		}
		if i >= davka && r.Text != "Lék dostaneš." {
			t.Errorf("%d: second batch lost: %+v", i, r)
		}
	}

	m = &davkovyModel{selze: map[int]bool{0: true, 1: true}}
	if _, err := Parafrazuj(context.Background(), m, Profil{Vek: 9}, vety); err == nil {
		t.Fatal("every batch failed, want an error")
	}
}
