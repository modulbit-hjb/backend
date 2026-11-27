package uloziste

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	AuditVychoziLimit = 50
	AuditMaxLimit     = 500
)

type AuditZaznam struct {
	ID        int64           `json:"id"`
	PacientID *string         `json:"pacient_id"`
	KartaID   *string         `json:"karta_id"`
	Jmeno     *string         `json:"jmeno"`
	Kdo       *string         `json:"kdo"`
	Akce      string          `json:"akce"`
	Data      json.RawMessage `json:"data"`
	Cas       time.Time       `json:"cas"`
}

type AuditFiltr struct {
	PacientID string   // empty = all patients
	Akce      []string // empty = all actions
	Pred      int64    // only entries with id < Pred (paging); 0 = from the newest
	Limit     int
}

var akceRe = regexp.MustCompile(`^[a-z_]{1,40}$`)

// Audit lists audit entries newest first. Dalsi is the Pred value for the
// next page, nil when there is none.
func (u *Uloziste) Audit(ctx context.Context, f AuditFiltr) (zaznamy []AuditZaznam, dalsi *int64, err error) {
	if f.Limit <= 0 {
		f.Limit = AuditVychoziLimit
	}
	if f.Limit > AuditMaxLimit {
		return nil, nil, &ChybaVstupu{"limit must be at most 500"}
	}
	var pacient *string
	if f.PacientID != "" {
		if err := platneID(f.PacientID); err != nil {
			return nil, nil, err
		}
		if err := u.existuje(ctx, u.pool, f.PacientID); err != nil {
			return nil, nil, err
		}
		pacient = &f.PacientID
	}
	var akce []string
	for _, a := range f.Akce {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		if !akceRe.MatchString(a) {
			return nil, nil, &ChybaVstupu{"unknown akce " + a}
		}
		akce = append(akce, a)
	}
	var pred *int64
	if f.Pred > 0 {
		pred = &f.Pred
	}

	// One extra row tells whether another page exists.
	rows, err := u.pool.Query(ctx, `
		select a.id, a.pacient_id::text, p.karta_id, p.jmeno, a.kdo, a.akce, coalesce(a.data, '{}'::jsonb), a.cas
		from audit_log a left join pacient p on p.id = a.pacient_id
		where ($1::uuid is null or a.pacient_id = $1)
		  and ($2::text[] is null or a.akce = any($2))
		  and ($3::bigint is null or a.id < $3)
		order by a.id desc
		limit $4`, pacient, akce, pred, f.Limit+1)
	if err != nil {
		return nil, nil, err
	}
	zaznamy, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (AuditZaznam, error) {
		var z AuditZaznam
		err := row.Scan(&z.ID, &z.PacientID, &z.KartaID, &z.Jmeno, &z.Kdo, &z.Akce, &z.Data, &z.Cas)
		return z, err
	})
	if err != nil {
		return nil, nil, err
	}
	if len(zaznamy) > f.Limit {
		zaznamy = zaznamy[:f.Limit]
		id := zaznamy[f.Limit-1].ID
		dalsi = &id
	}
	if zaznamy == nil {
		zaznamy = []AuditZaznam{}
	}
	return zaznamy, dalsi, nil
}
