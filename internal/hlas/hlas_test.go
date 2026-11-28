package hlas

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// testWAV is a mono 16-bit WAV at 22050 Hz (Piper medium) with n samples of v.
func testWAV(n int, v int16) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	b.WriteString("RIFF")
	binary.Write(&b, le, uint32(36+2*n))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(22050), uint32(44100), uint16(2), uint16(16)} {
		binary.Write(&b, le, v)
	}
	b.WriteString("data")
	binary.Write(&b, le, uint32(2*n))
	for range n {
		binary.Write(&b, le, v)
	}
	return b.Bytes()
}

type falesny struct {
	volani atomic.Int32
	cekej  chan struct{}
	chyba  error
	mu     sync.Mutex
	texty  []string
	ls     []float64
}

func (f *falesny) Syntetizuj(ctx context.Context, text string, ls float64) ([]byte, error) {
	f.volani.Add(1)
	f.mu.Lock()
	f.texty, f.ls = append(f.texty, text), append(f.ls, ls)
	f.mu.Unlock()
	if f.cekej != nil {
		<-f.cekej
	}
	if f.chyba != nil {
		return nil, f.chyba
	}
	return testWAV(10, int16(len(text))), nil
}

func novy(t *testing.T, f *falesny) *Hlas {
	t.Helper()
	h, err := New(t.Context(), f, t.TempDir(), "test-hlas")
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestVetaCache(t *testing.T) {
	f := &falesny{}
	h := novy(t, f)
	a, err := h.Veta(t.Context(), "Odběr krve v 7:30.", Normalni)
	if err != nil {
		t.Fatal(err)
	}
	b, err := h.Veta(t.Context(), "Odběr krve v 7:30.", Normalni)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("second read: %v, same=%v", err, bytes.Equal(a, b))
	}
	if n := f.volani.Load(); n != 1 {
		t.Errorf("same text and speed: %d syntheses, want 1", n)
	}
	if _, err := h.Veta(t.Context(), "Odběr krve v 7:30.", Pomaleji); err != nil {
		t.Fatal(err)
	}
	if n := f.volani.Load(); n != 2 {
		t.Errorf("other speed: %d syntheses, want 2", n)
	}
	if f.texty[0] != "Odběr krve v sedm třicet." || f.ls[0] != 1.0 || f.ls[1] != 1.3 {
		t.Errorf("Piper got %q at %v", f.texty, f.ls)
	}
	// A new process with the same directory reuses the files.
	h2, _ := New(t.Context(), f, h.adresar, "test-hlas")
	if _, err := h2.Veta(t.Context(), "Odběr krve v 7:30.", Normalni); err != nil || f.volani.Load() != 2 {
		t.Errorf("restart: err %v, %d syntheses, want 2", err, f.volani.Load())
	}
	// Another voice must not get the old recordings.
	h3, _ := New(t.Context(), f, h.adresar, "jiny-hlas")
	h3.Veta(t.Context(), "Odběr krve v 7:30.", Normalni)
	if n := f.volani.Load(); n != 3 {
		t.Errorf("other voice: %d syntheses, want 3", n)
	}
}

func TestVetaSoubezneJednou(t *testing.T) {
	f := &falesny{cekej: make(chan struct{})}
	h := novy(t, f)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := h.Veta(t.Context(), "Léky.", Normalni); err != nil {
				t.Error(err)
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(f.cekej)
	wg.Wait()
	if n := f.volani.Load(); n != 1 {
		t.Errorf("5 parallel requests: %d syntheses, want 1", n)
	}
}

func TestChybaSeNecachuje(t *testing.T) {
	f := &falesny{chyba: errors.New("connection refused")}
	h := novy(t, f)
	if _, err := h.Veta(t.Context(), "Léky.", Normalni); !errors.Is(err, ErrNedostupny) {
		t.Fatalf("want ErrNedostupny, got %v", err)
	}
	f.chyba = nil
	if _, err := h.Veta(t.Context(), "Léky.", Normalni); err != nil {
		t.Fatalf("after Piper is back: %v", err)
	}
	if _, err := h.Veta(t.Context(), " — ", Normalni); !errors.Is(err, ErrPrazdne) {
		t.Errorf("empty text: want ErrPrazdne, got %v", err)
	}
}

func TestNahravkaSpojiVetyAPauzy(t *testing.T) {
	h := novy(t, &falesny{})
	casti := []Cast{{Text: "Léky.", Pauza: 100 * time.Millisecond}, {Text: "Dieta.", Pauza: time.Second, Veta: "v2"}, {Text: "Pohyb.", Veta: "v3"}}
	b, zacatky, err := h.Nahravka(t.Context(), casti, Normalni)
	if err != nil {
		t.Fatal(err)
	}
	// Each part starts after the samples and pauses before it: 0, 10 + 0.1 s, 20 + 1.1 s.
	want := []Zacatek{{"", 0}, {"v2", time.Duration(10+2205) * time.Second / 22050}, {"v3", time.Duration(10+2205+10+22050) * time.Second / 22050}}
	if !slices.Equal(zacatky, want) {
		t.Errorf("starts %v, want %v", zacatky, want)
	}
	w, err := cistWAV(b)
	if err != nil {
		t.Fatal(err)
	}
	// 10 samples, 0.1 s of silence, 10 samples, 1 s of silence, 10 samples; no pause after the last.
	if got, want := len(w.pcm), 2*(10+2205+10+22050+10); got != want {
		t.Errorf("PCM %d bytes, want %d", got, want)
	}
	if size := binary.LittleEndian.Uint32(b[4:8]); int(size) != len(b)-8 {
		t.Errorf("RIFF size %d, file %d", size, len(b))
	}
	if z1, z2 := h.Znacka([]Cast{{Text: "Léky."}}, Normalni), h.Znacka([]Cast{{Text: "Léky."}}, Pomaleji); z1 == z2 {
		t.Error("ETag must differ by speed")
	}
}

func TestSpojWAVRuznyFormat(t *testing.T) {
	jiny := testWAV(10, 0)
	binary.LittleEndian.PutUint32(jiny[24:28], 16000)
	if _, _, err := spojWAV([]Usek{{Audio: testWAV(10, 0)}, {Audio: jiny}}); err == nil {
		t.Error("joined WAVs with different sample rates")
	}
	if _, err := cistWAV([]byte("RIFF....WAVEjunk")); err == nil {
		t.Error("accepted a WAV without chunks")
	}
}

func TestPriprav(t *testing.T) {
	f := &falesny{}
	h := novy(t, f)
	h.Priprav("p1", []string{"Léky.", "Dieta."})
	deadline := time.Now().Add(2 * time.Second)
	for f.volani.Load() < 4 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := f.volani.Load(); n != 4 {
		t.Fatalf("2 texts at 2 speeds: %d syntheses, want 4", n)
	}
	if _, err := h.Veta(t.Context(), "Dieta.", Pomaleji); err != nil || f.volani.Load() != 4 {
		t.Errorf("prepared text not cached: %v, %d", err, f.volani.Load())
	}
}

func TestPiperHTTP(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/synthesize" {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		json.NewDecoder(r.Body).Decode(&got)
		if strings.Contains(got["text"].(string), "chyba") {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Write(testWAV(5, 1))
	}))
	defer srv.Close()
	p := NovyPiper(srv.URL)
	b, err := p.Syntetizuj(t.Context(), "Dobrý den.", 1.3)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, testWAV(5, 1)) || got["text"] != "Dobrý den." || got["length_scale"] != 1.3 {
		t.Errorf("request %v, %d bytes", got, len(b))
	}
	if _, err := p.Syntetizuj(t.Context(), "chyba", 1); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("want Piper error, got %v", err)
	}
}
