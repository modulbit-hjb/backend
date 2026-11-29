package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/modulbit-hjb/backend/internal/udalosti"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

func TestOverPin(t *testing.T) {
	h, err := hashPin("2486")
	if err != nil {
		t.Fatal(err)
	}
	for pin, want := range map[string]bool{"2486": true, "2487": false, "6842": false} {
		if ok, err := overPin(pin, h); err != nil || ok != want {
			t.Errorf("overPin(%q) = %v, %v; want %v", pin, ok, err, want)
		}
	}
	if _, err := overPin("2486", "$2a$10$bcrypt"); err == nil {
		t.Error("foreign hash format accepted")
	}
}

// Unlocking with the passkey and with the PIN, and the PIN attempt limit.
// Needs a database: TEST_DATABASE_URL=postgres://… go test ./cmd/server/
func TestOdemknuti(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := &server{u: uloziste.New(pool), hub: udalosti.NewHub(), lim: novyOmezovac(10, 100), done: make(chan struct{})}
	if err := s.u.Migruj(ctx); err != nil {
		t.Fatal(err)
	}
	const origin = "http://localhost:5173"
	if s.passkey, err = novyPasskey("localhost", origin); err != nil {
		t.Fatal(err)
	}
	h := s.routes()

	var pacientID string
	if err := pool.QueryRow(ctx, `insert into pacient (karta_id, jmeno, sim_cas) values ('TEST-ODEMKNUTI', 'Test Odemknutí', now()) returning id::text`).Scan(&pacientID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`delete from passkey where pacient_id = $1`, `delete from audit_log where pacient_id = $1`,
			`delete from session where pacient_id = $1`, `delete from parovaci_kod where pacient_id = $1`, `delete from pacient where id = $1`,
		} {
			pool.Exec(ctx, q, pacientID)
		}
	})

	zavolej := func(cookie, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	sparuj := func() string {
		t.Helper()
		kod, _, err := s.u.NovyKod(ctx, pacientID, "test")
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/pacient/parovani", strings.NewReader(`{"kod":"`+kod+`"}`)))
		for _, c := range rec.Result().Cookies() {
			if c.Name == sessionCookie {
				return c.Value
			}
		}
		t.Fatalf("pair: %d %s", rec.Code, rec.Body)
		return ""
	}
	volby := func(c, path string) string {
		t.Helper()
		code, out := zavolej(c, path, "")
		pk, _ := out["publicKey"].(map[string]any)
		if code != 200 || pk == nil {
			t.Fatalf("%s: %d %v", path, code, out)
		}
		return pk["challenge"].(string)
	}

	// Before pairing is finished there is nothing to unlock.
	c := sparuj()
	for _, p := range []string{"/api/pacient/odemknout/volby", "/api/pacient/odemknout/pin"} {
		if code, out := zavolej(c, p, `{"pin":"2486"}`); code != 403 || out["error"] != "passkey required" {
			t.Errorf("%s before pairing finished: %d %v", p, code, out)
		}
	}

	// Passkey.
	klic := novyKlic(t)
	if code, out := zavolej(c, "/api/pacient/passkey", klic.odpoved(t, "localhost", volby(c, "/api/pacient/passkey/volby"), origin)); code != 200 {
		t.Fatalf("register: %d %v", code, out)
	}
	if code, _ := zavolej(c, "/api/pacient/odemknout/klic", `{}`); code != 400 {
		t.Errorf("unlock without options: want 400, got %d", code)
	}
	if code, _ := zavolej(c, "/api/pacient/odemknout/klic", klic.podpis(t, "localhost", "AAAA", origin, 1)); code != 400 {
		t.Errorf("unlock with a wrong challenge: want 400, got %d", code)
	}
	jiny := novyKlic(t)
	jiny.id = klic.id // same credential ID, different private key
	if code, _ := zavolej(c, "/api/pacient/odemknout/klic", jiny.podpis(t, "localhost", volby(c, "/api/pacient/odemknout/volby"), origin, 1)); code != 400 {
		t.Errorf("unlock signed by another key: want 400, got %d", code)
	}
	dobry := klic.podpis(t, "localhost", volby(c, "/api/pacient/odemknout/volby"), origin, 1)
	if code, out := zavolej(c, "/api/pacient/odemknout/klic", dobry); code != 200 || out["odemceno"] != true {
		t.Fatalf("unlock: %d %v", code, out)
	}
	if code, _ := zavolej(c, "/api/pacient/odemknout/klic", dobry); code != 400 {
		t.Errorf("replay: want 400, got %d", code)
	}
	if code, out := zavolej(c, "/api/pacient/odemknout/pin", `{"pin":"2486"}`); code != 409 {
		t.Errorf("PIN on a tablet with only a passkey: want 409, got %d %v", code, out)
	}

	// PIN, on another tablet.
	c = sparuj()
	if code, _ := zavolej(c, "/api/pacient/pin", `{"pin":"2486"}`); code != 200 {
		t.Fatalf("set pin: %d", code)
	}
	if code, _ := zavolej(c, "/api/pacient/odemknout/volby", ""); code != 409 {
		t.Errorf("passkey options on a tablet with only a PIN: want 409, got %d", code)
	}
	if code, _ := zavolej(c, "/api/pacient/odemknout/pin", `{"pin":"12a4"}`); code != 400 {
		t.Errorf("malformed pin: want 400, got %d", code)
	}
	for i := 4; i >= 1; i-- { // 4 wrong, then the right one clears the count
		if code, out := zavolej(c, "/api/pacient/odemknout/pin", `{"pin":"1357"}`); code != 400 || out["zbyva"] != float64(i) {
			t.Fatalf("wrong pin: %d %v, want zbyva %d", code, out, i)
		}
	}
	if code, out := zavolej(c, "/api/pacient/odemknout/pin", `{"pin":"2486"}`); code != 200 || out["odemceno"] != true {
		t.Fatalf("right pin: %d %v", code, out)
	}
	for i := 4; i >= 1; i-- {
		if code, out := zavolej(c, "/api/pacient/odemknout/pin", `{"pin":"1357"}`); code != 400 || out["zbyva"] != float64(i) {
			t.Fatalf("wrong pin after reset: %d %v, want zbyva %d", code, out, i)
		}
	}
	if code, out := zavolej(c, "/api/pacient/odemknout/pin", `{"pin":"1357"}`); code != 401 || out["error"] != "too many wrong PINs" {
		t.Fatalf("5th wrong pin: %d %v", code, out)
	}
	if code, _ := zavolej(c, "/api/pacient/odemknout/pin", `{"pin":"2486"}`); code != 401 {
		t.Errorf("right pin after lockout: want 401, got %d", code)
	}
	var n int
	if err := pool.QueryRow(ctx, `select count(*) from audit_log where pacient_id = $1 and akce = 'zruseni_parovani' and data->>'duvod' = 'spatny_pin'`, pacientID).Scan(&n); err != nil || n != 1 {
		t.Errorf("audit of the lockout: %d %v", n, err)
	}

	// Passkeys off: 503.
	s.passkey = nil
	h = s.routes()
	c = sparujBezPasskey(t, s, h, pacientID)
	if code, _ := zavolej(c, "/api/pacient/odemknout/pin", `{"pin":"2486"}`); code != 503 {
		t.Errorf("unlock with passkeys off: want 503, got %d", code)
	}
}

// podpis is the body the tablet sends after navigator.credentials.get().
func (k *softwarovyKlic) podpis(t *testing.T, rpID, challenge, origin string, citac uint32) string {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	klient, _ := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": challenge, "origin": origin, "crossOrigin": false})
	rp := sha256.Sum256([]byte(rpID))
	auth := append(rp[:], 0x01|0x04) // UP, UV
	auth = binary.BigEndian.AppendUint32(auth, citac)
	hk := sha256.Sum256(klient)
	d := sha256.Sum256(append(append([]byte{}, auth...), hk[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.key, d[:])
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64(k.id), "rawId": b64(k.id), "type": "public-key", "authenticatorAttachment": "platform",
		"clientExtensionResults": map[string]any{},
		"response":               map[string]any{"clientDataJSON": b64(klient), "authenticatorData": b64(auth), "signature": b64(sig)},
	})
	return string(b)
}
