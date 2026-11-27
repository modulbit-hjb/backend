package stav

import (
	"slices"
	"time"

	"github.com/modulbit-hjb/backend/internal/karta"
)

// Okamziky lists every moment at which the state may change, sorted and unique,
// for stepping through a hospitalisation in the simulation UI.
func Okamziky(k *karta.Karta) []time.Time {
	start := k.Pacient.ZnamoOd.T()
	var out []time.Time
	add := func(c *karta.Cas) {
		if c != nil && !c.IsZero() && !c.T().Before(start) {
			out = append(out, c.T())
		}
	}
	add(&k.Pacient.ZnamoOd)
	if d := k.Hospitalizace.PracovniDiagnoza; d != nil {
		add(&d.ZnamoOd)
	}
	for i := range k.Ordinace {
		o := &k.Ordinace[i]
		add(&o.ZnamoOd)
		add(&o.PlatnostOd)
		add(o.PlatnostDo)
		add(o.UvolnenoOd)
	}
	for i := range k.Udalosti {
		u := &k.Udalosti[i]
		add(u.UvolnenoOd)
		for j := range u.Historie {
			h := &u.Historie[j]
			add(&h.Cas)
			add(h.ZnamoOd)
			add(h.UvolnenoOd)
		}
	}
	for i := range k.Vysledky {
		add(&k.Vysledky[i].ZnamoOd)
		add(k.Vysledky[i].UvolnenoOd)
	}
	for i := range k.Pomucky {
		add(&k.Pomucky[i].ZnamoOd)
	}
	slices.SortFunc(out, time.Time.Compare)
	return slices.CompactFunc(out, time.Time.Equal)
}
