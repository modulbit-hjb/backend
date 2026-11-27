// Package plan builds the patient's daily plan from the filtered state
// (stav.Spocitej) using fixed templates only. Every sentence cites the ids of
// the card records it is built from; nothing is inferred.
package plan

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/modulbit-hjb/backend/internal/stav"
)

type Oblast string

// Values match the plan_veta.oblast check constraint.
const (
	JidloPiti Oblast = "jidlo_piti"
	Dieta     Oblast = "dieta"
	Mobilita  Oblast = "mobilita"
	Operace   Oblast = "operace"
	Priprava  Oblast = "priprava"
	Konzilia  Oblast = "konzilia"
	Odbery    Oblast = "odbery"
	CtUzv     Oblast = "ct_uzv"
	Leky      Oblast = "leky"
	Vysledky  Oblast = "vysledky"
	Zmena     Oblast = "zmena"
)

// PoradiOblasti is the fixed order of areas in the plan.
var PoradiOblasti = []Oblast{JidloPiti, Dieta, Mobilita, Operace, Priprava, Konzilia, Odbery, CtUzv, Leky, Vysledky}

type StavVety string

const (
	Ano      StavVety = "ano"
	Ne       StavVety = "ne"
	Nevime   StavVety = "nevime"
	ZeptatSe StavVety = "zeptat_se"
)

// Veta mirrors a plan_veta row.
type Veta struct {
	Oblast     Oblast   `json:"oblast"`
	Poradi     int      `json:"poradi"`
	Stav       StavVety `json:"stav"`
	Text       string   `json:"text"`
	Jednodussi []string `json:"jednodussi"`
	Zdroje     []string `json:"zdroje"`
	// Cas is when the event happens (confirmed times only), Od when an
	// ordinance that is not in effect yet starts. The text always states the
	// same time (ZminujeCas); nil when there is none.
	Cas *time.Time `json:"cas"`
	Od  *time.Time `json:"od"`
	// Do is when an ordinance ends, also stated in the text.
	Do *time.Time `json:"do"`
	// Nazev is the name of the card record the sentence is about, Duvod the
	// card's reason, Lek a medication's details. Card text word for word,
	// set only while the text contains it (OrizniPodleTextu).
	Nazev *string `json:"nazev"`
	Duvod *string `json:"duvod"`
	Lek   *Lek    `json:"lek"`
	// Stable across plans (area + record id), used to compare plans.
	Klic string `json:"klic"`

	ordinace *stav.Ordinace // set by zOrdinace while building
}

type Plan struct {
	T       time.Time `json:"t"`
	KartaID string    `json:"karta_id"`
	Vety    []Veta    `json:"vety"`
}

// Sestav builds the plan for the state's moment.
func Sestav(s *stav.Stav) *Plan {
	b := &builder{s: s, ref: s.T.In(prague), oblasti: map[Oblast][]Veta{}}
	b.jidloPiti()
	b.ordinace()
	b.udalosti()
	b.vysledky()
	b.leky()

	p := &Plan{T: s.T, KartaID: s.Pacient.ID, Vety: []Veta{}}
	for _, o := range PoradiOblasti {
		for _, v := range b.oblasti[o] {
			if v.ordinace != nil {
				b.doplnOrdinaci(&v, *v.ordinace)
				v.ordinace = nil
			}
			OrizniPodleTextu(&v)
			v.Poradi = len(p.Vety) + 1
			p.Vety = append(p.Vety, v)
		}
	}
	return p
}

type builder struct {
	s       *stav.Stav
	ref     time.Time // T in local time, for day boundaries and formatting
	oblasti map[Oblast][]Veta
}

// cast is one part of a sentence. Required parts carry the facts and are
// never dropped; optional ones (template explanations, reasons) are dropped
// one by one from the end to make the simpler variants for "Nerozumím".
// Card text is always required: we cannot tell which of its clauses are safe
// to drop (e.g. "Potom už nic, ani vodu").
type cast struct {
	text      string
	volitelna bool
}

func p(s string) cast { return cast{text: s} }
func d(s string) cast { return cast{text: s, volitelna: true} }

func (b *builder) add(o Oblast, klic string, st StavVety, zdroje []string, parts ...cast) *Veta {
	return b.addV(o, klic, st, zdroje, nil, parts...)
}

// addV is add with handwritten simpler variants, from least to most simplified.
// They must say the same as the sentence in plainer words, keep every card
// text the sentence contains, and never be less strict (tests check this).
//
// It returns the new sentence (valid until the next add) or nil when all parts are empty.
func (b *builder) addV(o Oblast, klic string, st StavVety, zdroje []string, varianty []string, parts ...cast) *Veta {
	var ps []cast
	for _, c := range parts {
		if c.text = vetou(c.text); c.text != "" {
			ps = append(ps, c)
		}
	}
	if len(ps) == 0 {
		return nil
	}
	join := func(cs []cast) string {
		out := make([]string, len(cs))
		for i, c := range cs {
			out[i] = c.text
		}
		return strings.Join(out, " ")
	}
	text := join(ps)
	jednodussi := []string{}
	cur := ps
	for {
		last := -1
		for j := len(cur) - 1; j >= 0; j-- {
			if cur[j].volitelna {
				last = j
				break
			}
		}
		if last < 0 {
			break
		}
		cur = slices.Delete(slices.Clone(cur), last, last+1)
		jednodussi = append(jednodussi, join(cur))
	}
	for _, v := range varianty {
		if v = vetou(v); v != "" && v != text && !slices.Contains(jednodussi, v) {
			jednodussi = append(jednodussi, v)
		}
	}
	if len(jednodussi) > 3 {
		jednodussi = jednodussi[len(jednodussi)-3:]
	}
	b.oblasti[o] = append(b.oblasti[o], Veta{
		Oblast: o, Stav: st, Text: text, Jednodussi: jednodussi,
		Zdroje: slices.Compact(slices.Clone(zdroje)), Klic: string(o) + ":" + klic,
	})
	return &b.oblasti[o][len(b.oblasti[o])-1]
}

// References like "(O06)" in card texts point at other records; they mean nothing to the patient.
var odkazRe = regexp.MustCompile(`\s*\((?:[OUVPS]\d{2,}(?:,\s*)?)+\)`)

// vetou cleans card text and makes it a sentence ending with a full stop.
func vetou(s string) string {
	s = strings.TrimSpace(odkazRe.ReplaceAllString(s, ""))
	if s == "" {
		return ""
	}
	if !strings.ContainsAny(s[len(s)-1:], ".!?") {
		s += "."
	}
	return s
}

func velke(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

func male(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(r)) + s[n:]
}

// spoj joins sentence fragments for a variant, skipping empty ones.
func spoj(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = vetou(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, " ")
}
