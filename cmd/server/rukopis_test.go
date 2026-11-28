package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modulbit-hjb/backend/internal/karta"
	"github.com/modulbit-hjb/backend/internal/rukopis"
	"github.com/modulbit-hjb/backend/internal/udalosti"
)

// falesnyOpenRouter answers like OpenRouter: an ordinace sheet for a 10 px wide
// photo, a dekurz sheet otherwise, and a classification for the card request.
func falesnyOpenRouter(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ResponseFormat struct {
				JSONSchema struct {
					Name string `json:"name"`
				} `json:"json_schema"`
			} `json:"response_format"`
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		var obsah string
		switch req.ResponseFormat.JSONSchema.Name {
		case "list":
			var casti []struct {
				ImageURL struct {
					URL string `json:"url"`
				} `json:"image_url"`
			}
			json.Unmarshal(req.Messages[1].Content, &casti)
			data, _ := base64.StdEncoding.DecodeString(casti[0].ImageURL.URL[strings.Index(casti[0].ImageURL.URL, ",")+1:])
			cfg, _, _ := image.DecodeConfig(bytes.NewReader(data))
			hlavicka := `"pacient_id":"FIKT-099","hlavicka":{"jmeno":"Test Testový","vek":50,"pohlavi":"muž","pokoj":"3","alergie":"neudává","pracoviste":"Chirurgická klinika","oddeleni":"standardní lůžkové oddělení"}`
			if cfg.Width == 10 {
				obsah = `{"cislo_listu":1,"druh":"ordinace","datum":"2026-11-23",` + hlavicka + `,"radky":[
					{"cas":"08:00","napsano":"Nic p.o.","plny":"Nic ústy.","podpis":"odd.","pisatel":"lekar","preskrtnuto":[],"cely_radek_preskrtnut":false,"nejiste":[]}]}`
			} else {
				obsah = `{"cislo_listu":2,"druh":"dekurz","datum":"2026-11-23",` + hlavicka + `,"radky":[
					{"cas":"08:30","napsano":"Přijat na odd.","plny":"Přijat na oddělení.","podpis":"sestra","pisatel":"sestra","preskrtnuto":[],"cely_radek_preskrtnut":false,"nejiste":["odd."]}]}`
			}
		case "karta":
			obsah = `{"ordinace":[{"radek":"L1R1","typ":"lacneni","nazev":"Nic ústy","detail":"","kod":null,"lek":null,"jednorazove":false,"plati_od":"hned","ukoncuje":[]}],
				"udalosti":[{"typ":"presun","nazev":"Přijetí","sdeleni":"lze_sdelit","kontrast":null,"historie":[{"radek":"L2R1","stav":"dokonceno","cas_vysetreni":"neuvedeno"}]}],
				"diagnoza":null,"vstupni_obtize":null,"ke_kontrole":[]}`
		default:
			t.Errorf("unexpected schema %q", req.ResponseFormat.JSONSchema.Name)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": obsah}}},
			"usage":   map[string]any{"prompt_tokens": 100, "completion_tokens": 50, "cost": 0.001},
		})
	}))
}

func testJPEG(w, h int) []byte {
	var buf bytes.Buffer
	jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h)), nil)
	return buf.Bytes()
}

func TestRukopisNavrhKarty(t *testing.T) {
	or := falesnyOpenRouter(t)
	defer or.Close()
	s := &server{hub: udalosti.NewHub(), done: make(chan struct{}), rukopis: rukopis.New("test", "")}
	s.rukopis.URL = or.URL
	h := s.routes()
	udalostiCh, zrus := s.hub.Odebirej(udalosti.KanalSestra)
	defer zrus()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for _, f := range []struct {
		nazev string
		data  []byte
	}{{"dekurz.jpg", testJPEG(20, 20)}, {"ordinace.jpg", testJPEG(10, 10)}} {
		fw, _ := mw.CreateFormFile("foto", f.nazev)
		fw.Write(f.data)
	}
	mw.Close()
	req := httptest.NewRequest("POST", "/api/rukopis", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST: %d %s", rec.Code, rec.Body)
	}
	var u ulohaRukopisu
	json.Unmarshal(rec.Body.Bytes(), &u)
	if u.ID == "" || u.Stav != "cte" || u.Listu != 2 {
		t.Fatalf("job: %+v", u)
	}

	// The nurse hears when it is done.
	deadline := time.After(5 * time.Second)
	for hotovo := false; !hotovo; {
		select {
		case e := <-udalostiCh:
			d, _ := e.Data.(map[string]any)
			hotovo = e.Typ == "rukopis" && (d["stav"] == "hotovo" || d["stav"] == "chyba")
		case <-deadline:
			t.Fatal("no rukopis event with stav hotovo")
		}
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/rukopis/"+u.ID, nil))
	json.Unmarshal(rec.Body.Bytes(), &u)
	if u.Stav != "hotovo" || len(u.Chyby) > 0 || u.Precteno != 2 {
		t.Fatalf("job after: %+v", u)
	}
	if u.CenaUSD < 0.0029 {
		t.Errorf("cost %v, want 3 calls", u.CenaUSD)
	}
	k, _, err := karta.Parse(u.Karta)
	if err != nil {
		t.Fatalf("draft does not validate: %v", err)
	}
	if k.Pacient.ID != "FIKT-099" || len(k.Ordinace) != 1 || len(k.Udalosti) != 1 {
		t.Errorf("draft: %s", u.Karta)
	}
	var prevod struct {
		Prevod rukopis.Prevod `json:"prevod"`
	}
	json.Unmarshal(u.Karta, &prevod)
	// Sheets are ordered by their number, photos keep upload order.
	if r := prevod.Prevod.Radky["L1R1"]; r.FotoIndex != 2 || r.Foto != "ordinace.jpg" {
		t.Errorf("L1R1 source: %+v", r)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/rukopis/"+u.ID+"/foto/2", nil))
	if b, _ := io.ReadAll(rec.Body); rec.Code != 200 || rec.Header().Get("Content-Type") != "image/jpeg" || len(b) == 0 {
		t.Errorf("photo: %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, path := range []string{"/api/rukopis/nic", "/api/rukopis/" + u.ID + "/foto/3"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 404 {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}

func TestRukopisChybneVstupy(t *testing.T) {
	h := (&server{hub: udalosti.NewHub(), done: make(chan struct{})}).routes()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/rukopis", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without key: %d", rec.Code)
	}

	s := &server{hub: udalosti.NewHub(), done: make(chan struct{}), rukopis: rukopis.New("test", "")}
	h = s.routes()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("foto", "list.heic")
	fw.Write([]byte("....ftypheic not a jpeg"))
	mw.Close()
	req := httptest.NewRequest("POST", "/api/rukopis", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "list.heic") {
		t.Errorf("HEIC: %d %s", rec.Code, rec.Body)
	}
}
