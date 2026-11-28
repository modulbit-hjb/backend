package main

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/modulbit-hjb/backend/internal/parafraze"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

// putDite: the nurse switches the child mode (rucne: true/false, null = by
// age from the card) and sets the profile. A changed profile needs new child
// texts, so the concept (or a copy of the approved plan) waits for approval.
func (s *server) putDite() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Rucne  *bool    `json:"rucne"`
			Profil []string `json:"profil"`
			Kdo    string   `json:"kdo"`
		}
		if !decode(w, r, &req) {
			return
		}
		d, err := u.NastavDite(r.Context(), id, req.Rucne, req.Profil, req.Kdo)
		if err != nil {
			handleErr(w, "dite "+id, err)
			return
		}
		body := map[string]any{"dite": d, "plan_id": nil}
		if d.Je {
			planID, novy, err := u.KonceptProDite(r.Context(), id, req.Kdo)
			if err != nil {
				handleErr(w, "dite koncept "+id, err)
				return
			}
			if planID != "" {
				body["plan_id"] = planID
				if novy {
					s.poPrepoctu(id, uloziste.Prepocet{Vysledek: "novy_koncept", PlanID: planID}) // also starts pripravDetske
				} else {
					s.pripravDetske(id)
				}
			}
		}
		s.sestre("pacient", map[string]any{"pacient_id": id, "dite": d})
		s.sestre("plan", map[string]any{"pacient_id": id, "vysledek": "profil_ditete"})
		// The tablet switches between the child and adult look.
		s.pacientovi(id, "plan", map[string]any{"dite": d.Je})
		writeJSON(w, http.StatusOK, body)
	}
}

// detske serializes child-text runs per patient, so two recomputations in a
// row never ask the model twice for the same sentences.
type detske struct {
	mu    sync.Mutex
	zamky map[string]*sync.Mutex
}

func (d *detske) zamek(pacientID string) *sync.Mutex {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.zamky == nil {
		d.zamky = map[string]*sync.Mutex{}
	}
	if d.zamky[pacientID] == nil {
		d.zamky[pacientID] = &sync.Mutex{}
	}
	return d.zamky[pacientID]
}

// pripravDetske makes the child texts of the patient's concept in the
// background (cache first, then one model call) and tells the nurse when they
// are ready. Without OPENROUTER_API_KEY, after an error or a broken rule the
// sentence is marked "puvodni": the child then sees the original text.
func (s *server) pripravDetske(pacientID string) {
	go func() {
		z := s.detske.zamek(pacientID)
		z.Lock()
		defer z.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.detskeTexty(ctx, pacientID); err != nil {
			log.Printf("child texts %s: %v", pacientID, err)
		}
		s.sestre("plan", map[string]any{"pacient_id": pacientID, "vysledek": "detske_texty"})
	}()
}

func (s *server) detskeTexty(ctx context.Context, pacientID string) error {
	d, err := s.u.Dite(ctx, pacientID)
	if err != nil || !d.Je {
		return err
	}
	vety, err := s.u.CekajiciDetske(ctx, pacientID)
	if err != nil || len(vety) == 0 {
		return err
	}
	profil := d.AI()
	klic := profil.Klic()
	var zbyva []uloziste.DetskaVeta
	for _, v := range vety {
		text, jednodussi, ok, err := s.u.Parafraze(ctx, v.Hash(), klic)
		if err != nil {
			return err
		}
		if !ok {
			zbyva = append(zbyva, v)
			continue
		}
		if err := s.u.UlozDetskou(ctx, v, klic, text, jednodussi, uloziste.DetskyOK); err != nil {
			return err
		}
	}
	if len(zbyva) == 0 {
		return nil
	}
	puvodni := func(duvod string) error {
		for _, v := range zbyva {
			if err := s.u.UlozDetskou(ctx, v, klic, "", nil, uloziste.DetskyPuvodni); err != nil {
				return err
			}
		}
		if duvod != "" {
			log.Printf("child texts %s: %d sentences keep the original text: %s", pacientID, len(zbyva), duvod)
		}
		return nil
	}
	if s.parafraze == nil {
		return puvodni("")
	}
	vstup := make([]parafraze.Veta, len(zbyva))
	for i, v := range zbyva {
		vstup[i] = v.Veta
	}
	res, err := parafraze.Parafrazuj(ctx, s.parafraze, profil, vstup)
	if err != nil {
		// A failed run would otherwise leave the nurse waiting forever.
		if err2 := puvodni(err.Error()); err2 != nil {
			return err2
		}
		return nil
	}
	for i, v := range zbyva {
		r := res[i]
		if r.Text == "" {
			log.Printf("child text %s %s: original kept: %s", pacientID, v.ID, r.Chyba)
			if err := s.u.UlozDetskou(ctx, v, klic, "", nil, uloziste.DetskyPuvodni); err != nil {
				return err
			}
			continue
		}
		if err := s.u.UlozParafrazi(ctx, v.Veta, klic, r.Text, r.Jednodussi, s.parafraze.Model); err != nil {
			return err
		}
		if err := s.u.UlozDetskou(ctx, v, klic, r.Text, r.Jednodussi, uloziste.DetskyOK); err != nil {
			return err
		}
	}
	return nil
}
