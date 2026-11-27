package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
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

func TestBezSessionNicNevraci(t *testing.T) {
	h := sPacientem(nil, func(w http.ResponseWriter, r *http.Request, id string) {
		t.Fatal("handler reached without a session")
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest("GET", "/api/pacient/plan", nil))
	if rec.Code != 401 {
		t.Errorf("want 401, got %d", rec.Code)
	}
}
