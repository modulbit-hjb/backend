package karta

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// Doplneny is a row of doplneny_zaznam: a live change entered by a nurse.
// Data has the same shape as the matching item in the card.
type Doplneny struct {
	ID        string // "S01"
	Druh      string // ordinace | udalost | historie
	UdalostID string // druh=historie: which card event it extends
	Data      json.RawMessage
	ZnamoOd   time.Time
	Sdeleni   string
}

// SDoplnenymi returns a copy of the card with nurse-entered records merged in.
// The row's znamo_od and sdeleni always win over anything inside Data.
// The receiver is not modified.
func (k *Karta) SDoplnenymi(dopl []Doplneny) (*Karta, error) {
	out := *k
	out.Ordinace = slices.Clone(k.Ordinace)
	out.Udalosti = slices.Clone(k.Udalosti)
	idx := map[string]int{}
	for i, u := range out.Udalosti {
		idx[u.ID] = i
	}

	for _, d := range dopl {
		if d.ID == "" || d.ZnamoOd.IsZero() || !znameSdeleni[d.Sdeleni] {
			return nil, fmt.Errorf("doplneny %q: id, znamo_od and a valid sdeleni are required", d.ID)
		}
		znamo := NewCas(d.ZnamoOd)
		switch d.Druh {
		case "ordinace":
			var o Ordinace
			if err := json.Unmarshal(d.Data, &o); err != nil {
				return nil, fmt.Errorf("doplneny %s: %w", d.ID, err)
			}
			if err := over(d.ID, func(v *validator) {
				v.enum("typ", o.Typ, typyOrdinaci)
				v.cas("platnost_od", o.PlatnostOd, false)
				v.casOpt("platnost_do", o.PlatnostDo)
			}); err != nil {
				return nil, err
			}
			o.ID, o.ZnamoOd, o.Sdeleni = d.ID, znamo, d.Sdeleni
			if o.PlatnostOd.IsZero() {
				o.PlatnostOd = znamo
			}
			out.Ordinace = append(out.Ordinace, o)

		case "udalost":
			var u Udalost
			if err := json.Unmarshal(d.Data, &u); err != nil {
				return nil, fmt.Errorf("doplneny %s: %w", d.ID, err)
			}
			u.ID, u.Sdeleni = d.ID, d.Sdeleni
			if len(u.Historie) == 0 {
				return nil, fmt.Errorf("doplneny %s: udalost needs at least one historie entry", d.ID)
			}
			for i := range u.Historie {
				if err := overHistorii(d.ID, u.Historie[i]); err != nil {
					return nil, err
				}
				oznac(&u.Historie[i], d, znamo, u.UvolnenoOd)
			}
			idx[u.ID] = len(out.Udalosti)
			out.Udalosti = append(out.Udalosti, u)

		case "historie":
			i, ok := idx[d.UdalostID]
			if !ok {
				return nil, fmt.Errorf("doplneny %s: unknown udalost %q", d.ID, d.UdalostID)
			}
			var h HistorieZaznam
			if err := json.Unmarshal(d.Data, &h); err != nil {
				return nil, fmt.Errorf("doplneny %s: %w", d.ID, err)
			}
			if err := overHistorii(d.ID, h); err != nil {
				return nil, err
			}
			var uvolneno struct {
				UvolnenoOd *Cas `json:"uvolneno_od"`
			}
			json.Unmarshal(d.Data, &uvolneno)
			oznac(&h, d, znamo, uvolneno.UvolnenoOd)
			u := out.Udalosti[i]
			u.Historie = append(slices.Clone(u.Historie), h)
			out.Udalosti[i] = u

		default:
			return nil, fmt.Errorf("doplneny %s: unknown druh %q", d.ID, d.Druh)
		}
	}
	return &out, nil
}

func oznac(h *HistorieZaznam, d Doplneny, znamo Cas, uvolneno *Cas) {
	h.Zdroj, h.ZnamoOd, h.Sdeleni, h.UvolnenoOd = d.ID, &znamo, d.Sdeleni, uvolneno
	if h.Cas.IsZero() {
		h.Cas = znamo
	}
}

func over(id string, check func(v *validator)) error {
	v := validator{}
	check(&v)
	if len(v.chyby) > 0 {
		return fmt.Errorf("doplneny %s: %w", id, &ChybaValidace{Chyby: v.chyby})
	}
	return nil
}

func overHistorii(id string, h HistorieZaznam) error {
	return over(id, func(v *validator) {
		if h.Stav == "" {
			v.chyba("stav", "required")
		}
		v.cas("cas", h.Cas, false)
		v.casOpt("cas_vysetreni", h.CasVysetreni.Cas)
	})
}
