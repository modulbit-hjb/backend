package iris

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOtazka(t *testing.T) {
	var prislo map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/planno/otazka" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if u, p, ok := r.BasicAuth(); !ok || u != "u" || p != "h" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewDecoder(r.Body).Decode(&prislo)
		w.Write([]byte(`{"odpoved":"oblast","oblast":"leky","id":null,"skore":0.91,"kandidati":[{"id":"V1","oblast":"leky","skore":0.4}]}`))
	}))
	defer srv.Close()
	k, err := New(srv.URL+"/fhir/r4", "u", "h")
	if err != nil {
		t.Fatal(err)
	}
	o, err := k.Otazka(context.Background(), "p1", "jaké dostanu léky", []VetaKOtazce{{ID: "V1", Oblast: "leky", Text: "Ráno lék."}})
	if err != nil {
		t.Fatal(err)
	}
	if o.Odpoved != OdpovedOblast || o.Oblast != "leky" || len(o.Kandidati) != 1 {
		t.Errorf("got %+v", o)
	}
	if prislo["pacient"] != "p1" || prislo["dotaz"] != "jaké dostanu léky" || len(prislo["vety"].([]any)) != 1 {
		t.Errorf("sent %v", prislo)
	}
}

func TestOtazkaNeznamaOdpoved(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"odpoved":"muzete-jist"}`))
	}))
	defer srv.Close()
	k, _ := New(srv.URL+"/fhir/r4", "", "")
	if _, err := k.Otazka(context.Background(), "p1", "x", nil); err == nil {
		t.Fatal("expected an error for an unknown answer")
	}
}
