package main

import (
	"net/http"

	"github.com/modulbit-hjb/backend/internal/uloziste"
)

// getPacienti lists active patients; ?archiv=1 lists archived ones.
func getPacienti(u *uloziste.Uloziste) http.HandlerFunc {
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

func postArchivovat(u *uloziste.Uloziste, obnovit bool) http.HandlerFunc {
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
		writeJSON(w, http.StatusOK, map[string]any{"pacient_id": id, "stav": akce})
	}
}

// getZdroj returns the raw record a sentence cites (nurse view only).
func getZdroj(u *uloziste.Uloziste) http.HandlerFunc {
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
