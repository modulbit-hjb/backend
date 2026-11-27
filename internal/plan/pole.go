package plan

import (
	"strings"
	"time"

	"github.com/modulbit-hjb/backend/internal/stav"
)

// Lek holds a medication's card fields for the tablet (route, dosage, purpose,
// the card's reason for its state). Each is the card text word for word and
// set only while the sentence states it, so the tablet never shows anything
// the nurse did not approve in the text.
type Lek struct {
	Cesta      *string `json:"cesta"`
	Davkovani  *string `json:"davkovani"`
	Ucel       *string `json:"ucel"`
	DuvodStavu *string `json:"duvod_stavu"`
	// Novy: a new medication, as the sentence says ("Nový lék …").
	Novy bool `json:"novy"`
}

// zOrdinace marks the sentence as being about ordinance o; Sestav then adds
// its structured fields (doplnOrdinaci). v may be nil.
func (v *Veta) zOrdinace(o stav.Ordinace) {
	if v != nil {
		v.ordinace = &o
	}
}

// doplnOrdinaci adds the structured fields of an ordinance to its sentence:
// od (not in effect yet), do (ends at a known time, stated in the text),
// nazev and duvod from the card.
func (b *builder) doplnOrdinaci(v *Veta, o stav.Ordinace) {
	if o.Faze == stav.Nadchazejici {
		t := o.PlatnostOd
		v.Od = &t
	}
	if t := o.PlatnostDo; t != nil && maKonec(o) && t.After(b.s.T) && !t.Equal(o.PlatnostOd) {
		konec := *t
		v.Do = &konec
		if !ZminujeCas(v.Text, konec) {
			veta := "Platí " + b.do(konec) + "."
			v.Text += " " + veta
			for i, j := range v.Jednodussi {
				if !ZminujeCas(j, konec) {
					v.Jednodussi[i] = j + " " + veta
				}
			}
		}
	}
	v.Nazev, v.Duvod = kartou(o.Nazev), kartou(o.Duvod)
	if o.Typ == "lek" {
		v.Lek = &Lek{Cesta: kartou(o.Cesta), Davkovani: kartou(o.Davkovani), Ucel: kartou(o.Ucel),
			DuvodStavu: kartou(o.DuvodStavu), Novy: o.Zarazeni == "novy" && o.Stav == "plati"}
	}
}

// maKonec: whether the sentence may state when the ordinance ends. Not for
// fasting or a diet not yet set: their end in the card is often a
// placeholder next to "do odvolání", and "fasting ends at X" must never read
// as "then you may eat". What follows is a new plan, approved again.
func maKonec(o stav.Ordinace) bool {
	switch o.Typ {
	case "lacneni":
		return false
	case "dieta":
		if o.Kod == nil {
			return false
		}
		_, known := Diety[*o.Kod]
		return known
	}
	return true
}

// do formats the end of an ordinance: "do 22:00", "do půlnoci (do 0:00)",
// "v úterý 24. 11. do 18:00".
func (b *builder) do(t time.Time) string {
	t = t.In(prague)
	if t.Hour() == 0 && t.Minute() == 0 {
		den1 := t.Add(-time.Minute)
		if stejnyDen(den1, b.ref) {
			return "do půlnoci (do 0:00)"
		}
		return den(den1) + " do půlnoci (do 0:00)"
	}
	if stejnyDen(t, b.ref) {
		return "do " + hodiny(t)
	}
	return den(t) + " do " + hodiny(t)
}

// kartou is a card text as sentences show it (references like "(O06)"
// removed), nil when empty.
func kartou(s string) *string {
	s = strings.TrimSpace(odkazRe.ReplaceAllString(s, ""))
	if s == "" {
		return nil
	}
	return &s
}

func veTextu(text string, s *string) *string {
	if s == nil || !strings.Contains(text, strings.TrimRight(*s, ".")) {
		return nil
	}
	return s
}

// OrizniPodleTextu drops every structured field the text does not state:
// times not written in it, card texts not contained in it. Applied to every
// generated sentence and after a nurse edits one.
func OrizniPodleTextu(v *Veta) {
	for _, t := range []**time.Time{&v.Cas, &v.Od, &v.Do} {
		if *t != nil && !ZminujeCas(v.Text, **t) {
			*t = nil
		}
	}
	v.Nazev, v.Duvod = veTextu(v.Text, v.Nazev), veTextu(v.Text, v.Duvod)
	if l := v.Lek; l != nil {
		l.Cesta, l.Davkovani, l.Ucel, l.DuvodStavu =
			veTextu(v.Text, l.Cesta), veTextu(v.Text, l.Davkovani), veTextu(v.Text, l.Ucel), veTextu(v.Text, l.DuvodStavu)
		l.Novy = l.Novy && strings.Contains(strings.ToLower(v.Text), "nový lék")
	}
}
