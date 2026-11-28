package karta

import (
	"strings"
	"time"
)

// VychoziNastaveni is how the tablet should look for this patient before they
// touch the settings (mentors: adapt to the patient, e.g. big text for an
// older patient who sees badly). Only from what the card says: a phrase in
// pacient.komunikace or the age. Nothing clinical; the patient can change it.
type VychoziNastaveni struct {
	Pismo    string  `json:"pismo,omitempty"` // "large" | "xlarge", empty = leave as is
	Kontrast bool    `json:"kontrast,omitempty"`
	Hlas     float64 `json:"hlas,omitempty"` // reading speed, 1 = normal, empty = leave as is
	// Why, for the line in Settings: "zrak" (card asks for bigger text / bad
	// sight), "sluch" (hard of hearing), "vek" (VekVetsiPismo or older).
	Duvody []string `json:"duvody"`
}

// VekVetsiPismo is the age from which the tablet starts with larger text
// when the card says nothing about sight.
const VekVetsiPismo = 70

// HlasPomaleji is the reading speed for a patient who is hard of hearing
// (the cards note the doctor "spoke slowly and loudly").
const HlasPomaleji = 0.85

// Phrases in komunikace, without diacritics and lower-case. Deliberately
// narrow: a card that only mentions glasses says nothing about reading.
var (
	frazeZrak = []string{
		"vetsi pismo", "velke pismo", "vetsi text", "velky text",
		"spatne vidi", "spatne videt", "spatny zrak", "zhorseny zrak", "slaby zrak", "slabozrak",
	}
	frazeSluch = []string{
		"nedoslych", "naslouchadl", "spatne slysi", "spatny sluch", "zhorseny sluch", "neslysi",
	}
)

// Nastaveni returns the default tablet settings for patient p at simulated
// time ted, or nil when the card gives no reason to change anything. Patient
// data not yet known at ted (znamo_od after ted) is not used.
func Nastaveni(p Pacient, ted time.Time) *VychoziNastaveni {
	if !p.ZnamoOd.IsZero() && p.ZnamoOd.T().After(ted) {
		return nil
	}
	n := VychoziNastaveni{Duvody: []string{}}
	k := bezDiakritiky(strings.ToLower(p.Komunikace))
	if obsahuje(k, frazeZrak) {
		n.Pismo, n.Kontrast = "xlarge", true
		n.Duvody = append(n.Duvody, "zrak")
	}
	if obsahuje(k, frazeSluch) {
		n.Hlas = HlasPomaleji
		n.Duvody = append(n.Duvody, "sluch")
	}
	if n.Pismo == "" && p.Vek >= VekVetsiPismo {
		n.Pismo = "large"
		n.Duvody = append(n.Duvody, "vek")
	}
	if len(n.Duvody) == 0 {
		return nil
	}
	return &n
}

func obsahuje(s string, fraze []string) bool {
	for _, f := range fraze {
		if strings.Contains(s, f) {
			return true
		}
	}
	return false
}

var diakritika = strings.NewReplacer(
	"á", "a", "č", "c", "ď", "d", "é", "e", "ě", "e", "í", "i", "ň", "n",
	"ó", "o", "ř", "r", "š", "s", "ť", "t", "ú", "u", "ů", "u", "ý", "y", "ž", "z",
)

func bezDiakritiky(s string) string { return diakritika.Replace(s) }
