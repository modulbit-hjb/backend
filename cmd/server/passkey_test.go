package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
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

	"github.com/fxamacker/cbor/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/modulbit-hjb/backend/internal/udalosti"
	"github.com/modulbit-hjb/backend/internal/uloziste"
)

func TestSnadnyPin(t *testing.T) {
	for pin, snadny := range map[string]bool{
		"0000": true, "1111": true, "1234": true, "6789": true, "9876": true, "3210": true,
		"2486": false, "1235": false, "1357": false, "9753": false, "1212": false, "0909": false,
	} {
		if snadnyPin(pin) != snadny {
			t.Errorf("snadnyPin(%q) = %v, want %v", pin, !snadny, snadny)
		}
	}
}

func TestHashPin(t *testing.T) {
	a, err := hashPin("2486")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := hashPin("2486")
	if !strings.HasPrefix(a, "$argon2id$v=19$m=19456,t=2,p=1$") || strings.Contains(a, "2486") {
		t.Errorf("unexpected hash %q", a)
	}
	if a == b {
		t.Error("two hashes of one PIN are equal: no salt")
	}
}

// Every endpoint behind the passkey must refuse a session without one.
// Needs a database: TEST_DATABASE_URL=postgres://… go test ./cmd/server/
func TestPasskeyTok(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // runs after the cleanup below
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
	if err := pool.QueryRow(ctx, `insert into pacient (karta_id, jmeno, sim_cas) values ('TEST-PASSKEY', 'Test Passkey', now()) returning id::text`).Scan(&pacientID); err != nil {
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

	zavolej := func(cookie, method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		}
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
		req := httptest.NewRequest("POST", "/api/pacient/parovani", strings.NewReader(`{"kod":"`+kod+`"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		if rec.Code != 200 || out["passkey"] != false || out["pin"] != false {
			t.Fatalf("pair: %d %v", rec.Code, out)
		}
		for _, c := range rec.Result().Cookies() {
			if c.Name == sessionCookie {
				return c.Value
			}
		}
		t.Fatal("pair: no cookie")
		return ""
	}
	zamceno := func(cookie string, want bool) {
		t.Helper()
		for _, p := range []struct{ method, path string }{
			{"GET", "/api/pacient/plan"}, {"GET", "/api/pacient/hlas"}, {"GET", "/api/pacient/upozorneni"},
			{"POST", "/api/pacient/upozorneni"}, {"POST", "/api/pacient/vety/00000000-0000-0000-0000-000000000000/reakce"},
		} {
			code, out := zavolej(cookie, p.method, p.path, `{}`)
			if got := code == 403 && out["error"] == "passkey required"; got != want {
				t.Errorf("%s %s: %d %v, want locked=%v", p.method, p.path, code, out, want)
			}
		}
	}

	// Passkey.
	c := sparuj()
	zamceno(c, true)
	if code, out := zavolej(c, "GET", "/api/pacient", ""); code != 200 || out["passkey"] != false || out["jmeno"] != "Test Passkey" {
		t.Fatalf("who am I: %d %v", code, out)
	}
	if code, _ := zavolej(c, "POST", "/api/pacient/passkey", `{}`); code != 400 {
		t.Errorf("finish without options: want 400, got %d", code)
	}
	volby := func() map[string]any {
		t.Helper()
		code, out := zavolej(c, "POST", "/api/pacient/passkey/volby", "")
		pk, _ := out["publicKey"].(map[string]any)
		if code != 200 || pk == nil {
			t.Fatalf("options: %d %v", code, out)
		}
		return pk
	}
	pk := volby()
	if rp := pk["rp"].(map[string]any); rp["id"] != "localhost" {
		t.Errorf("rp: %v", rp)
	}
	if sel := pk["authenticatorSelection"].(map[string]any); sel["userVerification"] != "required" || sel["authenticatorAttachment"] != "platform" {
		t.Errorf("authenticatorSelection: %v", sel)
	}
	klic := novyKlic(t)

	// Wrong challenge, wrong origin: refused, and the options are used up.
	if code, _ := zavolej(c, "POST", "/api/pacient/passkey", klic.odpoved(t, "localhost", "AAAA", origin)); code != 400 {
		t.Errorf("wrong challenge: want 400, got %d", code)
	}
	pk = volby()
	if code, _ := zavolej(c, "POST", "/api/pacient/passkey", klic.odpoved(t, "localhost", pk["challenge"].(string), "https://jinde.example")); code != 400 {
		t.Errorf("wrong origin: want 400, got %d", code)
	}
	zamceno(c, true)

	pk = volby()
	dobra := klic.odpoved(t, "localhost", pk["challenge"].(string), origin)
	if code, out := zavolej(c, "POST", "/api/pacient/passkey", dobra); code != 200 || out["passkey"] != true {
		t.Fatalf("finish: %d %v", code, out)
	}
	if code, _ := zavolej(c, "POST", "/api/pacient/passkey", dobra); code != 400 {
		t.Errorf("replay: want 400, got %d", code)
	}
	zamceno(c, false)
	if code, out := zavolej(c, "GET", "/api/pacient", ""); code != 200 || out["passkey"] != true || out["pin"] != false {
		t.Errorf("who am I after passkey: %d %v", code, out)
	}
	// The registered key is excluded from the next registration.
	if ex, _ := volby()["excludeCredentials"].([]any); len(ex) != 1 {
		t.Errorf("excludeCredentials: %v", ex)
	}

	// PIN instead of a passkey, on another tablet.
	c = sparuj()
	zamceno(c, true)
	for _, spatny := range []string{`{"pin":"123"}`, `{"pin":"12a4"}`, `{"pin":"1234"}`, `{"pin":"0000"}`, `{"pin":2486}`} {
		if code, _ := zavolej(c, "POST", "/api/pacient/pin", spatny); code != 400 {
			t.Errorf("pin %s: want 400, got %d", spatny, code)
		}
	}
	if code, out := zavolej(c, "POST", "/api/pacient/pin", `{"pin":"2486"}`); code != 200 || out["pin"] != true {
		t.Fatalf("pin: %d %v", code, out)
	}
	if code, _ := zavolej(c, "POST", "/api/pacient/pin", `{"pin":"1357"}`); code != 409 {
		t.Errorf("second pin: want 409, got %d", code)
	}
	zamceno(c, false)
	var hash string
	if err := pool.QueryRow(ctx, `select pin_hash from session where pacient_id = $1 and pin_hash is not null`, pacientID).Scan(&hash); err != nil || !strings.HasPrefix(hash, "$argon2id$") {
		t.Errorf("stored pin: %q %v", hash, err)
	}

	// Unpairing cuts off a tablet even with a passkey.
	if code, _ := zavolej("", "DELETE", "/api/pacienti/"+pacientID+"/parovani", ""); code != 200 {
		t.Fatalf("unpair: %d", code)
	}
	if code, _ := zavolej(c, "GET", "/api/pacient", ""); code != 401 {
		t.Errorf("after unpair: want 401, got %d", code)
	}

	// Passkeys off: no fields, nothing locked, setup endpoints 503.
	s.passkey = nil
	h = s.routes()
	c = sparujBezPasskey(t, s, h, pacientID)
	if code, out := zavolej(c, "GET", "/api/pacient", ""); code != 200 || out["passkey"] != nil || out["pin"] != nil {
		t.Errorf("who am I with passkeys off: %d %v", code, out)
	}
	zamceno(c, false)
	if code, _ := zavolej(c, "POST", "/api/pacient/pin", `{"pin":"2486"}`); code != 503 {
		t.Errorf("pin with passkeys off: want 503, got %d", code)
	}
}

func sparujBezPasskey(t *testing.T, s *server, h http.Handler, pacientID string) string {
	t.Helper()
	kod, _, err := s.u.NovyKod(context.Background(), pacientID, "test")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/pacient/parovani", strings.NewReader(`{"kod":"`+kod+`"}`)))
	if strings.Contains(rec.Body.String(), "passkey") {
		t.Errorf("pair with passkeys off sends passkey: %s", rec.Body)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			return c.Value
		}
	}
	t.Fatal("pair: no cookie")
	return ""
}

// softwarovyKlic is a minimal platform authenticator: ES256, "none" attestation.
type softwarovyKlic struct {
	id  []byte
	key *ecdsa.PrivateKey
}

func novyKlic(t *testing.T) *softwarovyKlic {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	rand.Read(id)
	return &softwarovyKlic{id: id, key: k}
}

// odpoved is the body the tablet sends: PublicKeyCredential.toJSON().
func (k *softwarovyKlic) odpoved(t *testing.T, rpID, challenge, origin string) string {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	klient, _ := json.Marshal(map[string]any{"type": "webauthn.create", "challenge": challenge, "origin": origin, "crossOrigin": false})
	pub, err := k.key.PublicKey.ECDH()
	if err != nil {
		t.Fatal(err)
	}
	raw := pub.Bytes() // 0x04 || X || Y
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: raw[1:33], -3: raw[33:]})
	if err != nil {
		t.Fatal(err)
	}
	rp := sha256.Sum256([]byte(rpID))
	auth := append(rp[:], 0x01|0x04|0x40) // UP, UV, attested credential data
	auth = binary.BigEndian.AppendUint32(auth, 0)
	auth = append(auth, make([]byte, 16)...) // AAGUID
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(k.id)))
	auth = append(auth, k.id...)
	auth = append(auth, cose...)
	att, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": auth})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64(k.id), "rawId": b64(k.id), "type": "public-key", "authenticatorAttachment": "platform",
		"clientExtensionResults": map[string]any{},
		"response":               map[string]any{"clientDataJSON": b64(klient), "attestationObject": b64(att), "transports": []string{"internal"}},
	})
	return string(b)
}
