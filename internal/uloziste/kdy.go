package uloziste

import (
	"context"
	"errors"
	"time"

	"github.com/modulbit-hjb/backend/internal/karta"
	"github.com/modulbit-hjb/backend/internal/stav"
)

// doplnKdy sets Kdy on every sentence: when the thing it is about happens or
// happened, read from the sentence's card records as known at the plan's time
// (so nothing the hospital did not know yet). Sentences without such a record
// (e.g. the backend's own "ask the nurse") keep nil.
func doplnKdy(ctx context.Context, q querier, pacientID string, plany ...*UlozenyPlan) error {
	n, err := nacti(ctx, q, pacientID, false)
	if err != nil {
		return err
	}
	for _, p := range plany {
		if p == nil {
			continue
		}
		s, err := stav.Spocitej(n.Karta, p.SimCas)
		if errors.Is(err, stav.ErrPredPrijetim) {
			continue
		}
		if err != nil {
			return err
		}
		casy := casyZaznamu(n.Karta, s)
		for i := range p.Vety {
			for _, z := range p.Vety[i].Zdroje {
				if t, ok := casy[z]; ok {
					p.Vety[i].Kdy = &t
					break
				}
			}
		}
	}
	return nil
}

// casyZaznamu maps the id of every record visible in s to its time:
// an ordinance's start, an event's confirmed time (else its latest status),
// when a result became available to the patient, when an aid was put in or out.
func casyZaznamu(k *karta.Karta, s *stav.Stav) map[string]time.Time {
	m := map[string]time.Time{}
	for _, o := range s.Ordinace {
		m[o.ID] = o.PlatnostOd
	}
	for _, u := range s.Udalosti {
		var t time.Time
		switch {
		case u.PotvrzenyCas != nil:
			t = *u.PotvrzenyCas
		case len(u.Historie) > 0:
			t = u.Historie[len(u.Historie)-1].Cas
		default:
			continue
		}
		m[u.ID] = t
		// Nurse-entered entries (S01…) of this event share its time.
		for _, z := range u.Zdroje {
			if _, ok := m[z]; !ok {
				m[z] = t
			}
		}
	}
	videt := map[string]bool{}
	for _, r := range s.Vysledky {
		videt[r.ID] = true
	}
	for _, r := range k.Vysledky {
		if !videt[r.ID] {
			continue
		}
		t := r.ZnamoOd.T()
		if r.UvolnenoOd != nil && r.UvolnenoOd.T().After(t) {
			t = r.UvolnenoOd.T()
		}
		m[r.ID] = t
	}
	for _, p := range s.Pomucky {
		switch {
		case p.Odstraneno != nil:
			m[p.ID] = *p.Odstraneno
		case p.Zavedeno != nil:
			m[p.ID] = *p.Zavedeno
		}
	}
	return m
}
