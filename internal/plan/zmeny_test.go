package plan

import (
	"strings"
	"testing"
)

func TestPorovnejZruseniOperace003(t *testing.T) {
	k, _ := nacti(t, "003")
	_, pred := sestav(t, k, at(t, "2026-11-23T17:00"))
	_, po := sestav(t, k, at(t, "2026-11-23T18:00"))
	z := Porovnej(pred.Vety, po.Vety)
	if len(z) == 0 {
		t.Fatal("no changes reported")
	}
	if z[0].Klic != "zmena:jidlo_piti:stav" {
		t.Errorf("food and drink must come first, got %s", z[0].Klic)
	}
	var text []string
	for _, v := range z {
		if v.Oblast != Zmena || v.Stav != "" || len(v.Zdroje) == 0 {
			t.Errorf("bad change sentence: %+v", v)
		}
		text = append(text, v.Text)
	}
	all := strings.Join(text, "\n")
	for _, want := range []string{"Operace slepého střeva: nebude", "Už neplatí: Nic ústy", "Nově: Máte dietu č. 0S"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in:\n%s", want, all)
		}
	}
}

func TestStejnePlanyBezZmen(t *testing.T) {
	k, _ := nacti(t, "002")
	// Nothing in card 002 happens between 13:50 and 14:25.
	_, a := sestav(t, k, at(t, "2026-11-23T13:50"))
	_, b := sestav(t, k, at(t, "2026-11-23T14:25"))
	if !Stejne(a.Vety, b.Vety) {
		t.Error("plans with identical content reported as different")
	}
	if z := Porovnej(a.Vety, b.Vety); len(z) != 0 {
		t.Errorf("unexpected changes: %+v", z)
	}
	_, c := sestav(t, k, at(t, "2026-11-23T14:30"))
	if Stejne(a.Vety, c.Vety) {
		t.Error("informed consent at 14:30 not detected")
	}
}

func TestUkonceneUdalostiNehlasit(t *testing.T) {
	k, _ := nacti(t, "002")
	_, vecer := sestav(t, k, at(t, "2026-11-23T23:59"))
	_, rano := sestav(t, k, at(t, "2026-11-24T00:00"))
	for _, v := range Porovnej(vecer.Vety, rano.Vety) {
		if strings.HasPrefix(v.Text, "Už neplatí: Odběr krve") || strings.HasPrefix(v.Text, "Už neplatí: EKG") {
			t.Errorf("finished event dropping off at midnight reported: %q", v.Text)
		}
	}
}
