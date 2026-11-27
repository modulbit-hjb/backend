package main

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/modulbit-hjb/backend/internal/uloziste"
)

// getAudit lists the audit trail newest first:
// ?pacient=<uuid>&akce=a,b&pred=<id>&limit=<n>.
func (s *server) getAudit() http.HandlerFunc {
	u := s.u
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f := uloziste.AuditFiltr{PacientID: q.Get("pacient")}
		if a := q.Get("akce"); a != "" {
			f.Akce = strings.Split(a, ",")
		}
		var ok bool
		if f.Pred, ok = kladneCislo(w, q.Get("pred"), "pred"); !ok {
			return
		}
		limit, ok := kladneCislo(w, q.Get("limit"), "limit")
		if !ok {
			return
		}
		f.Limit = int(min(limit, uloziste.AuditMaxLimit+1))
		zaznamy, dalsi, err := u.Audit(r.Context(), f)
		if err != nil {
			handleErr(w, "audit", err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"zaznamy": zaznamy, "dalsi": dalsi})
	}
}

// kladneCislo parses an optional positive integer query parameter (0 when
// empty). On a bad value it writes 400 and returns false.
func kladneCislo(w http.ResponseWriter, v, nazev string) (int64, bool) {
	if v == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		writeErr(w, http.StatusBadRequest, nazev+" must be a positive integer")
		return 0, false
	}
	return n, true
}
