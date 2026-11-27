package main

import (
	"net/http"
)

// getPacienti lists active patients; ?archiv=1 lists archived ones.
func (s *server) getPacienti() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		archiv := r.URL.Query().Get("archiv") == "1"
		list, err := u.Seznam(r.Context(), archiv)
		if err != nil {
			handleErr(w, "list", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"pacienti": list})
	}
}

func (s *server) postArchivovat(obnovit bool) http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var req struct {
			Kdo string `json:"kdo"`
		}
		if r.ContentLength != 0 && !decode(w, r, &req) {
			return
		}
		f, akce := u.Archivuj, "archivovan"
		if obnovit {
			f, akce = u.Obnov, "obnoven"
		}
		if err := f(r.Context(), id, req.Kdo); err != nil {
			handleErr(w, akce+" "+id, err)
			return
		}
		s.sestre("pacient", map[string]any{"pacient_id": id, "stav": akce})
		if !obnovit {
			s.pacientovi(id, "odparovano", nil)
		}
		writeJSON(w, http.StatusOK, map[string]any{"pacient_id": id, "stav": akce})
	}
}

// getKarta returns the latest card for the nurse's edit form:
// {"verze": 2, "karta": {…as uploaded…}}. The edit goes back via POST /api/karty.
func (s *server) getKarta() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		data, verze, err := u.Karta(r.Context(), id)
		if err != nil {
			handleErr(w, "card "+id, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"verze": verze, "karta": data})
	}
}

// getZdroj returns the raw record a sentence cites (nurse view only).
func (s *server) getZdroj() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		id, zdroj := r.PathValue("id"), r.PathValue("zdroj")
		raw, err := u.Zdroj(r.Context(), id, zdroj)
		if err != nil {
			handleErr(w, "source "+id+"/"+zdroj, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(raw)
	}
}
