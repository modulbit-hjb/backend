package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/modulbit-hjb/backend/internal/karta"
	"github.com/modulbit-hjb/backend/internal/rukopis"
)

const (
	maxFotek       = 12
	maxFotoBytes   = 25 << 20
	maxRukopisBody = maxFotek*maxFotoBytes + 1<<20
	// Jobs live in memory only: the result is a draft the nurse uploads herself.
	ulohaPlati   = 2 * time.Hour
	ulohaTimeout = 10 * time.Minute
)

// ulohaRukopisu is one upload of handwritten sheets being read into a draft card.
type ulohaRukopisu struct {
	ID       string `json:"id"`
	Stav     string `json:"stav"` // cte | prevadi | hotovo | chyba
	Listu    int    `json:"listu"`
	Precteno int    `json:"precteno"`
	Chyba    string `json:"chyba,omitempty"`
	// Karta is the draft for POST /api/karty, with "prevod" (what to check).
	Karta json.RawMessage `json:"karta,omitempty"`
	// Chyby: the draft does not pass card validation yet (e.g. unreadable header);
	// the nurse fixes it before uploading. Varovani as from POST /api/karty.
	Chyby     []string  `json:"chyby,omitempty"`
	Varovani  []string  `json:"varovani,omitempty"`
	CenaUSD   float64   `json:"cena_usd"`
	Vytvoreno time.Time `json:"vytvoreno"`

	fotky []rukopis.Foto
}

type ulohyRukopisu struct {
	mu sync.Mutex
	m  map[string]*ulohaRukopisu
}

func (u *ulohyRukopisu) pridej(x *ulohaRukopisu) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.m == nil {
		u.m = map[string]*ulohaRukopisu{}
	}
	for id, y := range u.m {
		if time.Since(y.Vytvoreno) > ulohaPlati {
			delete(u.m, id)
		}
	}
	u.m[x.ID] = x
}

// zmen updates a job under the lock and returns a copy for the event.
func (u *ulohyRukopisu) zmen(id string, f func(*ulohaRukopisu)) ulohaRukopisu {
	u.mu.Lock()
	defer u.mu.Unlock()
	x := u.m[id]
	f(x)
	return *x
}

func (u *ulohyRukopisu) vezmi(id string) (ulohaRukopisu, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	x, ok := u.m[id]
	if !ok {
		return ulohaRukopisu{}, false
	}
	return *x, true
}

// postRukopis takes photos of ordinace / dekurz sheets (multipart, field "foto",
// one file per sheet) and starts reading them. 202 with the job; the draft card
// comes from GET /api/rukopis/{id} and the "rukopis" event on /api/udalosti.
func (s *server) postRukopis() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.rukopis == nil {
			writeErr(w, http.StatusServiceUnavailable, "handwriting reading is off (OPENROUTER_API_KEY not set)")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxRukopisBody)
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, "expected multipart/form-data with files in field \"foto\": "+err.Error())
			return
		}
		defer r.MultipartForm.RemoveAll()
		soubory := r.MultipartForm.File["foto"]
		if len(soubory) == 0 || len(soubory) > maxFotek {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("send 1 to %d photos in field \"foto\"", maxFotek))
			return
		}
		var fotky []rukopis.Foto
		for _, fh := range soubory {
			f, err := fh.Open()
			if err != nil {
				writeErr(w, http.StatusBadRequest, fh.Filename+": "+err.Error())
				return
			}
			data, err := io.ReadAll(io.LimitReader(f, maxFotoBytes+1))
			f.Close()
			if err != nil || len(data) > maxFotoBytes {
				writeErr(w, http.StatusBadRequest, fh.Filename+": unreadable or larger than 25 MB")
				return
			}
			data, typ, err := rukopis.PripravFoto(data)
			if err != nil {
				writeErr(w, http.StatusBadRequest, fh.Filename+": "+err.Error())
				return
			}
			fotky = append(fotky, rukopis.Foto{Nazev: fh.Filename, Data: data, Typ: typ})
		}
		id := make([]byte, 8)
		rand.Read(id)
		u := &ulohaRukopisu{ID: hex.EncodeToString(id), Stav: "cte", Listu: len(fotky), Vytvoreno: time.Now(), fotky: fotky}
		odpoved := *u
		s.ulohy.pridej(u)
		go s.zpracujRukopis(u.ID, fotky)
		w.Header().Set("Location", "/api/rukopis/"+u.ID)
		writeJSON(w, http.StatusAccepted, odpoved)
	}
}

func (s *server) zpracujRukopis(id string, fotky []rukopis.Foto) {
	ctx, cancel := context.WithTimeout(context.Background(), ulohaTimeout)
	defer cancel()
	go func() {
		select {
		case <-s.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	oznam := func(x ulohaRukopisu) {
		s.sestre("rukopis", map[string]any{"id": x.ID, "stav": x.Stav, "precteno": x.Precteno, "listu": x.Listu})
	}
	selhalo := func(err error) {
		log.Printf("rukopis %s: %v", id, err)
		oznam(s.ulohy.zmen(id, func(x *ulohaRukopisu) { x.Stav, x.Chyba = "chyba", err.Error() }))
	}

	p, err := s.rukopis.Precti(ctx, fotky, func(n int) {
		oznam(s.ulohy.zmen(id, func(x *ulohaRukopisu) { x.Precteno = n }))
	})
	if err != nil {
		selhalo(err)
		return
	}
	oznam(s.ulohy.zmen(id, func(x *ulohaRukopisu) { x.Stav, x.CenaUSD = "prevadi", p.Cena.USD }))
	k, err := s.rukopis.NaKartu(ctx, p, nil)
	if err != nil {
		selhalo(err)
		return
	}
	data, err := k.JSON()
	if err != nil {
		selhalo(err)
		return
	}
	_, varovani, err := karta.Parse(data)
	var chyby []string
	var ve *karta.ChybaValidace
	if errors.As(err, &ve) {
		chyby = ve.Chyby
	} else if err != nil {
		chyby = []string{err.Error()}
	}
	oznam(s.ulohy.zmen(id, func(x *ulohaRukopisu) {
		x.Stav, x.Karta, x.Chyby, x.Varovani, x.CenaUSD = "hotovo", data, chyby, varovani, k.Prevod.CenaUSD
	}))
}

func (s *server) getRukopis() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.ulohy.vezmi(r.PathValue("id"))
		if !ok {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		writeJSON(w, http.StatusOK, u)
	}
}

// getRukopisFoto returns the n-th uploaded photo (1-based, prevod.radky[].foto_index),
// as sent to the model, so the nurse can compare the draft with the paper.
func (s *server) getRukopisFoto() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.ulohy.vezmi(r.PathValue("id"))
		n, err := strconv.Atoi(r.PathValue("n"))
		if !ok || err != nil || n < 1 || n > len(u.fotky) {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		f := u.fotky[n-1]
		w.Header().Set("Content-Type", f.Typ)
		w.Header().Set("Cache-Control", "private, max-age=7200")
		w.Write(f.Data)
	}
}
