// Package stav answers "what may the app know and tell the patient at time T".
//
// It applies both filters before anything reaches plan templates, so forbidden
// data cannot leak into a sentence by mistake:
//   - time: only records with znamo_od ≤ T (and historie entries with cas ≤ T)
//   - disclosure: the sdeleni field; nesdeleno_pacientovi, raw lab values and
//     the free-text zapis of a personal disclosure are never part of the output
package stav

import (
	"errors"
	"slices"
	"time"

	"github.com/modulbit-hjb/backend/internal/karta"
)

var ErrPredPrijetim = errors.New("simulated time is before the patient is known (pacient.znamo_od)")

type Stav struct {
	T        time.Time  `json:"t"`
	Pacient  Pacient    `json:"pacient"`
	Diagnoza *Diagnoza  `json:"diagnoza,omitempty"`
	Ordinace []Ordinace `json:"ordinace"`
	Udalosti []Udalost  `json:"udalosti"`
	Vysledky []Vysledek `json:"vysledky"`
	Pomucky  []Pomucka  `json:"pomucky"`
}

type Pacient struct {
	ID         string `json:"id"`
	Jmeno      string `json:"jmeno"`
	Vek        int    `json:"vek"`
	Jazyk      string `json:"jazyk"`
	Komunikace string `json:"komunikace,omitempty"`
	Alergie    string `json:"alergie"`
}

type Diagnoza struct {
	Text  string `json:"text"`
	Zdroj string `json:"zdroj"`
}

// Faze of an ordinance at T.
type Faze string

const (
	Nadchazejici Faze = "nadchazejici" // known, not yet in effect (e.g. fasting from midnight)
	Plati        Faze = "plati"
	Skoncila     Faze = "skoncila"
)

type Ordinace struct {
	ID            string     `json:"id"`
	Typ           string     `json:"typ"`
	Faze          Faze       `json:"faze"`
	Kod           *string    `json:"kod,omitempty"`
	Nazev         string     `json:"nazev,omitempty"`
	Detail        string     `json:"detail,omitempty"`
	Duvod         string     `json:"duvod,omitempty"`
	Zarazeni      string     `json:"zarazeni,omitempty"`
	Cesta         string     `json:"cesta,omitempty"`
	Davkovani     string     `json:"davkovani,omitempty"`
	Ucel          string     `json:"ucel,omitempty"`
	Stav          string     `json:"stav,omitempty"`
	DuvodStavu    string     `json:"duvod_stavu,omitempty"`
	PosledniDavka string     `json:"posledni_davka,omitempty"`
	PlatnostOd    time.Time  `json:"platnost_od"`
	PlatnostDo    *time.Time `json:"platnost_do"`
}

type Udalost struct {
	ID       string `json:"id"`
	Typ      string `json:"typ"`
	Nazev    string `json:"nazev"`
	Kontrast string `json:"kontrast,omitempty"`
	// Stav of the latest visible historie entry.
	Stav string `json:"stav"`
	// Confirmed time only (cas_vysetreni). nil = not known; an estimate is never a time.
	PotvrzenyCas *time.Time `json:"potvrzeny_cas"`
	Historie     []Zaznam   `json:"historie"`
	// Only for typ=sdeleni: what the doctor told the patient in person.
	SdelenoPacientovi []string `json:"sdeleno_pacientovi,omitempty"`
	// Ids a sentence about this event must cite: the event plus any S01… entries.
	Zdroje []string `json:"zdroje"`
}

type Zaznam struct {
	Stav  string    `json:"stav"`
	Cas   time.Time `json:"cas"`
	Zapis string    `json:"zapis,omitempty"`
	Duvod string    `json:"duvod,omitempty"`
	Zdroj string    `json:"zdroj"`
}

// Vysledek carries the doctor's conclusion or released text, never raw values.
type Vysledek struct {
	ID          string     `json:"id"`
	Typ         string     `json:"typ"`
	Nazev       string     `json:"nazev"`
	Odber       *time.Time `json:"odber,omitempty"`
	ZaverLekare string     `json:"zaver_lekare,omitempty"`
	Text        string     `json:"text,omitempty"`
}

type Pomucka struct {
	ID         string     `json:"id"`
	Nazev      string     `json:"nazev"`
	Umisteni   string     `json:"umisteni,omitempty"`
	Stav       string     `json:"stav"`
	Zavedeno   *time.Time `json:"zavedeno,omitempty"`
	Odstraneno *time.Time `json:"odstraneno,omitempty"`
}

// Spocitej returns what is known and may be shown at time t. Nurse-entered
// records must already be merged in (karta.SDoplnenymi).
func Spocitej(k *karta.Karta, t time.Time) (*Stav, error) {
	if t.Before(k.Pacient.ZnamoOd.T()) {
		return nil, ErrPredPrijetim
	}
	known := func(c karta.Cas) bool { return !c.T().After(t) }

	s := &Stav{
		T: t,
		Pacient: Pacient{
			ID: k.Pacient.ID, Jmeno: k.Pacient.Jmeno, Vek: k.Pacient.Vek, Jazyk: k.Pacient.Jazyk,
			Komunikace: k.Pacient.Komunikace, Alergie: k.Pacient.Alergie,
		},
		Ordinace: []Ordinace{}, Udalosti: []Udalost{}, Vysledky: []Vysledek{}, Pomucky: []Pomucka{},
	}

	if d := k.Hospitalizace.PracovniDiagnoza; d != nil && known(d.ZnamoOd) && smi(d.Sdeleni, nil, t) {
		s.Diagnoza = &Diagnoza{Text: d.Text, Zdroj: "hospitalizace.pracovni_diagnoza"}
	}

	for _, o := range k.Ordinace {
		// Card ordinances have no sdeleni and are instructions about the patient's care.
		sdeleni := o.Sdeleni
		if sdeleni == "" {
			sdeleni = karta.LzeSdelit
		}
		if !known(o.ZnamoOd) || !smi(sdeleni, o.UvolnenoOd, t) {
			continue
		}
		s.Ordinace = append(s.Ordinace, Ordinace{
			ID: o.ID, Typ: o.Typ, Faze: faze(o, t), Kod: o.Kod, Nazev: o.Nazev, Detail: o.Detail,
			Duvod: o.Duvod, Zarazeni: o.Zarazeni, Cesta: o.Cesta, Davkovani: o.Davkovani, Ucel: o.Ucel,
			Stav: o.Stav, DuvodStavu: o.DuvodStavu, PosledniDavka: o.PosledniDavka,
			PlatnostOd: o.PlatnostOd.T(), PlatnostDo: tp(o.PlatnostDo),
		})
	}

	for _, u := range k.Udalosti {
		if v, ok := udalost(u, t); ok {
			s.Udalosti = append(s.Udalosti, v)
		}
	}

	for _, r := range k.Vysledky {
		if !known(r.ZnamoOd) || !smi(r.Sdeleni, r.UvolnenoOd, t) {
			continue
		}
		s.Vysledky = append(s.Vysledky, Vysledek{
			ID: r.ID, Typ: r.Typ, Nazev: r.Nazev, Odber: tp(r.Odber), ZaverLekare: r.ZaverLekare, Text: r.Text,
		})
	}

	for _, m := range k.Pomucky {
		if !known(m.ZnamoOd) {
			continue
		}
		s.Pomucky = append(s.Pomucky, Pomucka{
			ID: m.ID, Nazev: m.Nazev, Umisteni: m.Umisteni, Stav: m.Stav,
			Zavedeno: tp(m.Zavedeno), Odstraneno: tp(m.Odstraneno),
		})
	}
	return s, nil
}

// smi applies the sdeleni rule. Unknown or missing values are hidden (fail closed).
func smi(sdeleni string, uvolnenoOd *karta.Cas, t time.Time) bool {
	switch sdeleni {
	case karta.LzeSdelit:
		return true
	case karta.PoUvolneniLekarem:
		return uvolnenoOd != nil && !uvolnenoOd.T().After(t)
	default: // az_po_osobnim_sdeleni: only via sdeleno_pacientovi of a typ=sdeleni event
		return false
	}
}

func faze(o karta.Ordinace, t time.Time) Faze {
	switch {
	case t.Before(o.PlatnostOd.T()):
		return Nadchazejici
	case o.PlatnostDo != nil && !t.Before(o.PlatnostDo.T()):
		return Skoncila
	default:
		return Plati
	}
}

func udalost(u karta.Udalost, t time.Time) (Udalost, bool) {
	osobni := u.Typ == "sdeleni"
	type vis struct {
		h   karta.HistorieZaznam
		pos int
	}
	var visible []vis
	for i, h := range u.Historie {
		if h.Cas.T().After(t) || (h.ZnamoOd != nil && h.ZnamoOd.T().After(t)) {
			continue
		}
		if !osobni {
			sdeleni, uvolneno := u.Sdeleni, u.UvolnenoOd
			if h.Sdeleni != "" {
				sdeleni, uvolneno = h.Sdeleni, h.UvolnenoOd
			}
			if !smi(sdeleni, uvolneno, t) {
				continue
			}
		}
		visible = append(visible, vis{h, i})
	}
	if len(visible) == 0 {
		return Udalost{}, false
	}
	// Nurse entries are appended at the end but may describe an earlier moment.
	slices.SortStableFunc(visible, func(a, b vis) int { return a.h.Cas.T().Compare(b.h.Cas.T()) })

	out := Udalost{ID: u.ID, Typ: u.Typ, Nazev: u.Nazev, Kontrast: u.Kontrast, Zdroje: []string{u.ID}}
	for _, v := range visible {
		zdroj := v.h.Zdroj
		if zdroj == "" {
			zdroj = u.ID
		} else if !slices.Contains(out.Zdroje, zdroj) {
			out.Zdroje = append(out.Zdroje, zdroj)
		}
		z := Zaznam{Stav: v.h.Stav, Cas: v.h.Cas.T(), Duvod: v.h.Duvod, Zdroj: zdroj}
		if !osobni {
			// A disclosure's zapis is the doctor's full note; only sdeleno_pacientovi may be shown.
			z.Zapis = v.h.Zapis
		}
		out.Historie = append(out.Historie, z)
		if v.h.CasVysetreni.Uveden {
			out.PotvrzenyCas = tp(v.h.CasVysetreni.Cas)
		}
	}
	out.Stav = visible[len(visible)-1].h.Stav
	if out.Stav == "zruseno" || out.Stav == "odlozeno" {
		out.PotvrzenyCas = nil
	}
	if osobni {
		out.SdelenoPacientovi = slices.Clone(u.SdelenoPacientovi)
	}
	return out, true
}

func tp(c *karta.Cas) *time.Time {
	if c == nil || c.IsZero() {
		return nil
	}
	t := c.T()
	return &t
}
