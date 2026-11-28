package iris

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/modulbit-hjb/backend/internal/fhir"
	"github.com/modulbit-hjb/backend/internal/karta"
)

// falesnyServer is a tiny FHIR server over the exported sample cards. It
// behaves like IRIS where it matters: $everything leaves out Task, searches
// are paged, and paging links name a host other than the one we called.
type falesnyServer struct {
	zdroje  []json.RawMessage
	chyba   bool
	prijato []fhir.Bundle
}

const naStranu = 25

func (f *falesnyServer) najdi(typ string, ok func(r map[string]any, raw string) bool) []json.RawMessage {
	var out []json.RawMessage
	for _, raw := range f.zdroje {
		var r map[string]any
		json.Unmarshal(raw, &r)
		if (typ == "" || r["resourceType"] == typ) && ok(r, string(raw)) {
			out = append(out, raw)
		}
	}
	return out
}

func (f *falesnyServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if u, p, _ := r.BasicAuth(); u != "SuperUser" || p != "SYS" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if f.chyba {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"resourceType":"OperationOutcome","issue":[{"severity":"error","diagnostics":"database is down"}]}`))
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/fhir/r4/" {
		f.transakce(w, r)
		return
	}
	cesta := strings.TrimPrefix(r.URL.Path, "/fhir/r4/")
	q := r.URL.Query()
	cast := strings.Split(cesta, "/")
	var vysledek []json.RawMessage
	switch {
	case cesta == "metadata":
		w.Write([]byte(`{"resourceType":"CapabilityStatement"}`))
		return
	case len(cast) == 3 && cast[0] == "Patient" && cast[2] == "$everything":
		ref := `"Patient/` + cast[1] + `"`
		pac := f.najdi("Patient", func(m map[string]any, _ string) bool { return m["id"] == cast[1] })
		if len(pac) == 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		vysledek = append(pac, f.najdi("", func(m map[string]any, raw string) bool {
			return m["resourceType"] != "Task" && m["resourceType"] != "Patient" && strings.Contains(raw, ref)
		})...)
	case len(cast) == 2:
		x := f.najdi(cast[0], func(m map[string]any, _ string) bool { return m["id"] == cast[1] })
		if len(x) == 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write(x[0])
		return
	case cesta == "Patient" && q.Has("name"):
		hledane := strings.ToLower(q.Get("name"))
		vysledek = f.najdi("Patient", func(_ map[string]any, raw string) bool {
			var p fhir.Resource
			json.Unmarshal([]byte(raw), &p)
			return strings.Contains(strings.ToLower(fhir.Shrnuti(&p).Jmeno), hledane)
		})
	case cesta == "Patient" && q.Has("identifier"):
		hodnota := q.Get("identifier")
		vysledek = f.najdi("Patient", func(_ map[string]any, raw string) bool {
			var p fhir.Resource
			json.Unmarshal([]byte(raw), &p)
			for _, i := range p.Identifier {
				if i.Value == hodnota {
					return true
				}
			}
			return false
		})
	case cesta == "Task":
		ref := `"` + q.Get("patient") + `"`
		vysledek = f.najdi("Task", func(_ map[string]any, raw string) bool { return strings.Contains(raw, ref) })
	case cesta == "Encounter":
		subjekty := map[string]bool{}
		for _, s := range strings.Split(q.Get("subject"), ",") {
			subjekty[s] = s != ""
		}
		vysledek = f.najdi("Encounter", func(m map[string]any, _ string) bool {
			ref, _ := m["subject"].(map[string]any)["reference"].(string)
			return m["status"] == q.Get("status") && (len(subjekty) == 0 || subjekty[ref] || !q.Has("subject"))
		})
		if q.Get("_include") == "Encounter:subject" {
			for _, e := range append([]json.RawMessage(nil), vysledek...) {
				var m struct{ Subject struct{ Reference string } }
				json.Unmarshal(e, &m)
				id := strings.TrimPrefix(m.Subject.Reference, "Patient/")
				vysledek = append(vysledek, f.najdi("Patient", func(p map[string]any, _ string) bool { return p["id"] == id })...)
			}
		}
	default:
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	od, _ := strconv.Atoi(q.Get("_od"))
	b := fhir.Bundle{ResourceType: "Bundle", Type: "searchset"}
	do := min(od+naStranu, len(vysledek))
	for _, raw := range vysledek[od:do] {
		b.Entry = append(b.Entry, fhir.Entry{Resource: raw})
	}
	if do < len(vysledek) {
		q.Set("_od", strconv.Itoa(do))
		b.Link = append(b.Link, fhir.Link{Relation: "next", URL: "http://jiny-host:52773/fhir/r4/" + cesta + "?" + q.Encode()})
	}
	json.NewEncoder(w).Encode(b)
}

// transakce applies PUT, DELETE and POST like a server: the server keeps
// versionId and lastUpdated in meta.
func (f *falesnyServer) transakce(w http.ResponseWriter, r *http.Request) {
	var tx fhir.Bundle
	if err := json.NewDecoder(r.Body).Decode(&tx); err != nil || tx.Type != "transaction" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.prijato = append(f.prijato, tx)
	out := fhir.Bundle{ResourceType: "Bundle", Type: "transaction-response"}
	for n, e := range tx.Entry {
		status := "200 OK"
		switch e.Request.Method {
		case "DELETE":
			status = "204 No Content"
			f.zdroje = f.najdi("", func(m map[string]any, _ string) bool {
				return m["resourceType"].(string)+"/"+m["id"].(string) != e.Request.URL
			})
		case "PUT", "POST":
			var m map[string]any
			json.Unmarshal(e.Resource, &m)
			if e.Request.Method == "POST" {
				m["id"] = "srv-" + strconv.Itoa(len(f.prijato)) + "-" + strconv.Itoa(n)
			}
			meta, _ := m["meta"].(map[string]any)
			if meta == nil {
				meta = map[string]any{}
			}
			meta["versionId"], meta["lastUpdated"] = "1", "2026-11-28T12:00:00Z"
			m["meta"] = meta
			url := m["resourceType"].(string) + "/" + m["id"].(string)
			pred := len(f.zdroje)
			f.zdroje = f.najdi("", func(x map[string]any, _ string) bool {
				return x["resourceType"].(string)+"/"+x["id"].(string) != url
			})
			if len(f.zdroje) == pred {
				status = "201 Created"
			}
			raw, _ := json.Marshal(m)
			f.zdroje = append(f.zdroje, raw)
		}
		out.Entry = append(out.Entry, fhir.Entry{Response: &fhir.EntryResponse{Status: status}})
	}
	json.NewEncoder(w).Encode(out)
}

const synthea = `{"resourceType":"Patient","id":"13",
	"identifier":[{"system":"https://github.com/synthetichealth/synthea","value":"ea6f7f29-8553-4456-8fa9-3d629ffcd5f7"}],
	"name":[{"use":"official","family":"Walsh511","given":["Jarred626"]}],"gender":"male","birthDate":"1980-02-01"}`

func vzorove(t *testing.T) []*karta.Karta {
	t.Helper()
	fs, _ := filepath.Glob("../../sample-patients/pacient_*.json")
	var out []*karta.Karta
	for _, f := range fs {
		if strings.Contains(f, "_komplikace") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		k, _, err := karta.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, k)
	}
	if len(out) == 0 {
		t.Fatal("no sample cards")
	}
	return out
}

func spust(t *testing.T) (*Klient, *falesnyServer, []*karta.Karta) {
	t.Helper()
	karty := vzorove(t)
	f := &falesnyServer{zdroje: []json.RawMessage{json.RawMessage(synthea)}}
	for _, k := range karty {
		b, err := fhir.Export(k)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range b.Entry {
			f.zdroje = append(f.zdroje, e.Resource)
		}
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	kl, err := New(srv.URL+"/fhir/r4/", "SuperUser", "SYS")
	if err != nil {
		t.Fatal(err)
	}
	return kl, f, karty
}

func kartaJSON(t *testing.T, k *karta.Karta) any {
	t.Helper()
	raw, _ := json.Marshal(k)
	var v any
	json.Unmarshal(raw, &v)
	return v
}

// TestPacientBundle: what PacientBundle reads back imports to the same card
// as the export it was written from, Tasks included.
func TestPacientBundle(t *testing.T) {
	kl, _, karty := spust(t)
	for _, k := range karty {
		t.Run(k.Pacient.ID, func(t *testing.T) {
			b, _ := fhir.Export(k)
			raw, _ := json.Marshal(b)
			want, _, err := fhir.Import(raw)
			if err != nil {
				t.Fatal(err)
			}

			z, err := kl.PacientBundle(context.Background(), k.Pacient.ID)
			if err != nil {
				t.Fatal(err)
			}
			got, varovani, err := fhir.Import(z)
			if err != nil {
				t.Fatal(err)
			}
			if len(varovani) > 0 {
				t.Errorf("warnings: %v", varovani)
			}
			if !reflect.DeepEqual(kartaJSON(t, want), kartaJSON(t, got)) {
				t.Error("card read from the server differs from the exported one")
			}
			if len(got.Udalosti) != len(k.Udalosti) {
				t.Errorf("%d events, want %d (Tasks missing?)", len(got.Udalosti), len(k.Udalosti))
			}
		})
	}
	if _, err := kl.PacientBundle(context.Background(), "neni"); !errors.Is(err, ErrNenalezen) {
		t.Errorf("unknown patient: got %v", err)
	}
	if _, err := kl.PacientBundle(context.Background(), "../metadata"); !errors.Is(err, ErrNenalezen) {
		t.Errorf("invalid id: got %v", err)
	}
}

func TestHospitalizovani(t *testing.T) {
	kl, _, karty := spust(t)
	ps, err := kl.Hospitalizovani(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != len(karty) {
		t.Fatalf("got %d patients, want the %d sample cards (not the Synthea one)", len(ps), len(karty))
	}
	for _, p := range ps {
		if p.Hospitalizace == nil || p.Hospitalizace.Oddeleni == "" || p.Hospitalizace.EncounterID == "" {
			t.Errorf("%s: hospitalizace %+v", p.FhirID, p.Hospitalizace)
		}
		if p.KartaID != p.FhirID || p.Jmeno == "" {
			t.Errorf("%s: summary %+v", p.FhirID, p.ShrnutiPacienta)
		}
	}
	for _, k := range karty {
		for _, p := range ps {
			if p.KartaID == k.Pacient.ID && p.Hospitalizace.Pokoj != karta.Pokoj(k.Hospitalizace.Oddeleni) {
				t.Errorf("%s: pokoj %q, want %q", p.KartaID, p.Hospitalizace.Pokoj, karta.Pokoj(k.Hospitalizace.Oddeleni))
			}
		}
	}
}

func TestHledej(t *testing.T) {
	kl, _, _ := spust(t)
	ctx := context.Background()

	ps, err := kl.Hledej(ctx, "walsh")
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].FhirID != "13" || ps[0].Hospitalizace != nil ||
		ps[0].KartaID != "ea6f7f29-8553-4456-8fa9-3d629ffcd5f7" || ps[0].Pohlavi != "muž" || *ps[0].Rocnik != 1980 {
		t.Errorf("walsh: %+v", ps)
	}

	ps, err = kl.Hledej(ctx, "FIKT-002")
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].FhirID != "FIKT-002" || ps[0].Hospitalizace == nil {
		t.Errorf("FIKT-002: %+v", ps)
	}

	ps, err = kl.Hledej(ctx, "  ")
	if err != nil || len(ps) == 0 {
		t.Errorf("empty query should list patients in hospital: %v %v", ps, err)
	}
}

func TestNajdiPacienta(t *testing.T) {
	kl, _, _ := spust(t)
	ctx := context.Background()
	for karta, want := range map[string]string{
		"FIKT-002":                             "FIKT-002",
		"ea6f7f29-8553-4456-8fa9-3d629ffcd5f7": "13",
	} {
		if got, err := kl.NajdiPacienta(ctx, karta); err != nil || got != want {
			t.Errorf("%s: got %q %v, want %q", karta, got, err, want)
		}
	}
	for _, karta := range []string{"neni", "a b", "13"} {
		if _, err := kl.NajdiPacienta(ctx, karta); !errors.Is(err, ErrNenalezen) {
			t.Errorf("%s: got %v, want ErrNenalezen", karta, err)
		}
	}
}

func TestChybaServeru(t *testing.T) {
	kl, f, _ := spust(t)
	f.chyba = true
	_, err := kl.Hospitalizovani(context.Background())
	var ch *Chyba
	if !errors.As(err, &ch) || ch.Status != 500 || ch.Zprava != "database is down" {
		t.Errorf("got %v", err)
	}
	if err := kl.Dostupny(context.Background()); err == nil {
		t.Error("Dostupny: no error")
	}
}
