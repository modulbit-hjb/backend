package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modulbit-hjb/backend/internal/udalosti"
)

func TestOmezovac(t *testing.T) {
	o := novyOmezovac(3, 5)
	for i := range 3 {
		if !o.smi("a") {
			t.Fatalf("attempt %d of a blocked too early", i)
		}
		o.chyba("a")
	}
	if o.smi("a") {
		t.Error("a not blocked after 3 wrong codes")
	}
	o.chyba("b")
	o.chyba("c")
	if o.smi("d") {
		t.Error("global cap of 5 wrong codes per minute not applied")
	}
}

// Every tablet endpoint except pairing must refuse a request without a session.
func TestBezSessionNicNevraci(t *testing.T) {
	s := &server{hub: udalosti.NewHub(), lim: novyOmezovac(10, 100), done: make(chan struct{})}
	h := s.routes()
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/pacient"},
		{"POST", "/api/pacient/passkey/volby"},
		{"POST", "/api/pacient/passkey"},
		{"POST", "/api/pacient/pin"},
		{"GET", "/api/pacient/plan"},
		{"GET", "/api/pacient/hlas"},
		{"GET", "/api/pacient/udalosti"},
		{"POST", "/api/pacient/vety/00000000-0000-0000-0000-000000000000/reakce"},
		{"PUT", "/api/pacient/vety/00000000-0000-0000-0000-000000000000/vzato"},
		{"GET", "/api/pacient/upozorneni"},
		{"POST", "/api/pacient/upozorneni"},
		{"POST", "/api/pacient/upozorneni/00000000-0000-0000-0000-000000000000/odvolat"},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(`{"typ":"je_mi_zle"}`))
		req.AddCookie(&http.Cookie{Name: "jina", Value: "x"})
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: want 401, got %d", c.method, c.path, rec.Code)
		}
	}
}

// Bad audit query parameters are refused before the database is touched.
func TestAuditSpatneParametry(t *testing.T) {
	s := &server{hub: udalosti.NewHub(), lim: novyOmezovac(10, 100), done: make(chan struct{})}
	h := s.routes()
	for _, q := range []string{"limit=0", "limit=abc", "pred=-1", "pred=1.5"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/audit?"+q, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("?%s: want 400, got %d", q, rec.Code)
		}
	}
}
