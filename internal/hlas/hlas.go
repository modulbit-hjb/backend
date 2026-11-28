// Package hlas reads approved plan texts aloud: it turns them into words fit
// for speech, synthesizes each sentence with Piper once per speed, keeps the
// WAV on disk and joins sentences into longer recordings.
package hlas

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

type Syntetizator interface {
	Syntetizuj(ctx context.Context, text string, lengthScale float64) ([]byte, error)
}

type Rychlost string

const (
	Normalni Rychlost = "normalni"
	Pomaleji Rychlost = "pomaleji"
)

// Piper slows speech by stretching phonemes; 1.3 stays natural for one voice.
var lengthScale = map[Rychlost]float64{Normalni: 1.0, Pomaleji: 1.3}

func PlatnaRychlost(r Rychlost) bool { _, ok := lengthScale[r]; return ok }

var (
	// ErrNedostupny: synthesis failed (Piper down, timeout, bad output).
	ErrNedostupny = errors.New("voice unavailable")
	ErrPrazdne    = errors.New("nothing to read")
)

// Cast is one sentence of a recording and the pause after it. Veta is the
// plan sentence it reads ("" for a section name or the notice).
type Cast struct {
	Text  string
	Pauza time.Duration
	Veta  string
}

// Zacatek is where a part of a recording starts, so the tablet can show
// which sentence is being read. Veta is "" for a section name or the notice.
type Zacatek struct {
	Veta string
	Od   time.Duration
}

type Hlas struct {
	synt    Syntetizator
	adresar string
	hlasID  string
	// Piper gets one CPU; parallel requests would only queue there.
	sem chan struct{}
	sf  singleflight.Group

	zaklad context.Context
	mu     sync.Mutex
	bezi   map[string]priprava
	gen    uint64
}

type priprava struct {
	gen    uint64
	cancel context.CancelFunc
}

// New keeps audio in adresar. hlasID names the voice model and is part of
// the cache key, so changing the voice never serves the old recordings.
// Background work stops when zaklad is cancelled.
func New(zaklad context.Context, synt Syntetizator, adresar, hlasID string) (*Hlas, error) {
	if err := os.MkdirAll(adresar, 0o755); err != nil {
		return nil, fmt.Errorf("voice cache: %w", err)
	}
	return &Hlas{synt: synt, adresar: adresar, hlasID: hlasID, sem: make(chan struct{}, 1),
		zaklad: zaklad, bezi: map[string]priprava{}}, nil
}

func (h *Hlas) klic(rec string, r Rychlost) string {
	sum := sha256.Sum256([]byte(h.hlasID + "\x00" + strconv.FormatFloat(lengthScale[r], 'f', -1, 64) + "\x00" + rec))
	return hex.EncodeToString(sum[:])
}

func (h *Hlas) cesta(klic string) string { return filepath.Join(h.adresar, klic[:2], klic+".wav") }

// Veta returns the audio of one approved sentence, from the cache when it
// was read at this speed before.
func (h *Hlas) Veta(ctx context.Context, text string, r Rychlost) ([]byte, error) {
	rec := ProRec(text)
	if rec == "" {
		return nil, ErrPrazdne
	}
	k := h.klic(rec, r)
	if b, err := os.ReadFile(h.cesta(k)); err == nil {
		return b, nil
	}
	ch := h.sf.DoChan(k, func() (any, error) {
		// Detached: a tablet that gives up should not waste a synthesis
		// already under way, the next request gets it from the cache.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		if b, err := os.ReadFile(h.cesta(k)); err == nil {
			return b, nil
		}
		select {
		case h.sem <- struct{}{}:
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %v", ErrNedostupny, ctx.Err())
		}
		b, err := h.synt.Syntetizuj(ctx, rec, lengthScale[r])
		<-h.sem
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNedostupny, err)
		}
		if err := h.uloz(k, b); err != nil {
			log.Printf("voice cache: %v", err)
		}
		return b, nil
	})
	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.([]byte), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (h *Hlas) uloz(k string, b []byte) error {
	dir := filepath.Dir(h.cesta(k))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), h.cesta(k))
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// Znacka identifies a recording without synthesizing it, for ETag.
func (h *Hlas) Znacka(casti []Cast, r Rychlost) string {
	s := sha256.New()
	for _, c := range casti {
		fmt.Fprintf(s, "%s/%d\n", h.klic(ProRec(c.Text), r), c.Pauza)
	}
	return hex.EncodeToString(s.Sum(nil))[:32]
}

// Nahravka reads the parts one after another as one WAV and says where each
// part starts in it (parts with nothing to say are left out).
func (h *Hlas) Nahravka(ctx context.Context, casti []Cast, r Rychlost) ([]byte, []Zacatek, error) {
	var useky []Usek
	var vety []string
	for _, c := range casti {
		b, err := h.Veta(ctx, c.Text, r)
		if errors.Is(err, ErrPrazdne) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		useky = append(useky, Usek{Audio: b, Pauza: c.Pauza})
		vety = append(vety, c.Veta)
	}
	if len(useky) == 0 {
		return nil, nil, ErrPrazdne
	}
	b, od := useky[0].Audio, []time.Duration{0}
	if len(useky) > 1 {
		var err error
		if b, od, err = spojWAV(useky); err != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrNedostupny, err)
		}
	}
	zacatky := make([]Zacatek, len(vety))
	for i, v := range vety {
		zacatky[i] = Zacatek{Veta: v, Od: od[i]}
	}
	return b, zacatky, nil
}

// Priprav synthesizes texts in the background at both speeds, so the tablet
// plays them at once. A newer call with the same klic replaces the old one.
// It stops at the first failure: with Piper down, every next try would wait
// for the same timeout.
func (h *Hlas) Priprav(klic string, texty []string) {
	ctx, cancel := context.WithCancel(h.zaklad)
	h.mu.Lock()
	if stara, ok := h.bezi[klic]; ok {
		stara.cancel()
	}
	h.gen++
	gen := h.gen
	h.bezi[klic] = priprava{gen, cancel}
	h.mu.Unlock()
	go func() {
		defer func() {
			cancel()
			h.mu.Lock()
			// A newer call may have replaced this one; leave its entry.
			if h.bezi[klic].gen == gen {
				delete(h.bezi, klic)
			}
			h.mu.Unlock()
		}()
		for _, r := range []Rychlost{Normalni, Pomaleji} {
			for _, t := range texty {
				if _, err := h.Veta(ctx, t, r); err != nil && !errors.Is(err, ErrPrazdne) {
					if ctx.Err() == nil {
						log.Printf("voice prepare %s: %v", klic, err)
					}
					return
				}
			}
		}
	}()
}
