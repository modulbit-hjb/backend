package uloziste

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type PolozkaSeznamu struct {
	ID         string    `json:"id"`
	KartaID    string    `json:"karta_id"`
	Jmeno      string    `json:"jmeno"`
	Pokoj      *string   `json:"pokoj"`
	SimCas     time.Time `json:"sim_cas"`
	VerzeKarty int       `json:"verze_karty"`
	// ceka_na_schvaleni | schvaleno | zadny
	StavPlanu   string     `json:"stav_planu"`
	KonceptID   *string    `json:"koncept_id"`
	SchvalenoAt *time.Time `json:"schvaleno_at"`
	Upozorneni  Upozorneni `json:"upozorneni"`
	// Sparovano: number of tablets with an active session.
	Sparovano    int        `json:"sparovano"`
	ArchivovanAt *time.Time `json:"archivovan_at"`
	Dite         Dite       `json:"dite"`
}

// Upozorneni counts open (unhandled) alerts by type.
type Upozorneni struct {
	JeMiZle       int `json:"je_mi_zle"`
	ZavolatSestru int `json:"zavolat_sestru"`
	Nerozumi      int `json:"nerozumi"`
}

// Seznam lists active patients, or archived ones with archiv. Patients with
// open "je mi zle" alerts come first, then by room.
func (u *Uloziste) Seznam(ctx context.Context, archiv bool) ([]PolozkaSeznamu, error) {
	rows, err := u.pool.Query(ctx, `
		select p.id::text, p.karta_id, p.jmeno, p.pokoj, p.sim_cas,
		       (select max(verze) from karta_verze where pacient_id = p.id),
		       k.id::text, s.schvaleno_at,
		       count(*) filter (where a.typ = 'je_mi_zle'),
		       count(*) filter (where a.typ = 'zavolat_sestru'),
		       count(*) filter (where a.typ = 'nerozumi'),
		       p.archivovan_at,
		       (select count(*) from session where pacient_id = p.id and zruseno_at is null),
		       p.dite, p.profil,
		       (select case when (data->'pacient'->>'vek') ~ '^[0-9]{1,3}$' then (data->'pacient'->>'vek')::int end
		        from karta_verze where pacient_id = p.id order by verze desc limit 1)
		from pacient p
		left join plan k on k.pacient_id = p.id and k.stav = 'koncept'
		left join plan s on s.pacient_id = p.id and s.stav = 'schvaleny'
		left join upozorneni a on a.pacient_id = p.id and a.vyrizeno_at is null
		where (p.archivovan_at is not null) = $1
		group by p.id, k.id, s.schvaleno_at
		order by count(*) filter (where a.typ = 'je_mi_zle') desc, nullif(regexp_replace(p.pokoj, '\D', '', 'g'), '')::int nulls last, p.pokoj, p.jmeno`, archiv)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PolozkaSeznamu, error) {
		var p PolozkaSeznamu
		err := row.Scan(&p.ID, &p.KartaID, &p.Jmeno, &p.Pokoj, &p.SimCas, &p.VerzeKarty,
			&p.KonceptID, &p.SchvalenoAt,
			&p.Upozorneni.JeMiZle, &p.Upozorneni.ZavolatSestru, &p.Upozorneni.Nerozumi, &p.ArchivovanAt, &p.Sparovano,
			&p.Dite.Rucne, &p.Dite.Profil, &p.Dite.Vek)
		p.Dite.dopln()
		switch {
		case p.KonceptID != nil:
			p.StavPlanu = "ceka_na_schvaleni"
		case p.SchvalenoAt != nil:
			p.StavPlanu = "schvaleno"
		default:
			p.StavPlanu = "zadny"
		}
		return p, err
	})
}

// Archivuj marks the patient archived and unpairs every tablet: active
// sessions are revoked and unused pairing codes deleted.
func (u *Uloziste) Archivuj(ctx context.Context, id, kdo string) error {
	if err := platneID(id); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `update pacient set archivovan_at = now() where id = $1 and archivovan_at is null`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return u.existujeNeboKonflikt(ctx, tx, id)
		}
		if _, err := zrusParovani(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, id, kdo, "archivace", map[string]any{})
	})
}

// Obnov returns an archived patient to the active list. Tablets stay unpaired.
func (u *Uloziste) Obnov(ctx context.Context, id, kdo string) error {
	if err := platneID(id); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `update pacient set archivovan_at = null where id = $1 and archivovan_at is not null`, id)
		// Meanwhile the card was uploaded again as a new active patient.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return fmt.Errorf("%w: an active patient with the same card already exists", ErrKonflikt)
		}
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return u.existujeNeboKonflikt(ctx, tx, id)
		}
		return audit(ctx, tx, id, kdo, "obnoveni", map[string]any{})
	})
}

func (u *Uloziste) existujeNeboKonflikt(ctx context.Context, q querier, id string) error {
	var exists bool
	if err := q.QueryRow(ctx, `select exists(select 1 from pacient where id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNenalezen
	}
	return fmt.Errorf("%w: patient is already in that state", ErrKonflikt)
}

// Karta returns the latest card version of the patient exactly as uploaded, for
// the nurse's edit form (an edit is uploaded back as a new version).
func (u *Uloziste) Karta(ctx context.Context, pacientID string) (data json.RawMessage, verze int, err error) {
	if err := platneID(pacientID); err != nil {
		return nil, 0, err
	}
	err = u.pool.QueryRow(ctx, `
		select data, verze from karta_verze where pacient_id = $1 order by verze desc limit 1`, pacientID).Scan(&data, &verze)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, ErrNenalezen
	}
	return data, verze, err
}

// Zdroj returns the record a plan sentence cites, exactly as stored: from the
// latest card version (O…, U…, V…, P…, or the card id for the patient
// header), or the nurse's record for S…. For the nurse only: it is unfiltered.
func (u *Uloziste) Zdroj(ctx context.Context, pacientID, zdrojID string) (json.RawMessage, error) {
	if err := platneID(pacientID); err != nil {
		return nil, err
	}
	if strings.HasPrefix(zdrojID, "S") {
		var out json.RawMessage
		err := u.pool.QueryRow(ctx, `
			select jsonb_build_object('id', id, 'druh', druh, 'udalost_id', udalost_id, 'data', data,
			                          'znamo_od', znamo_od, 'sdeleni', sdeleni, 'zadal', zadal, 'vytvoreno_at', vytvoreno_at)
			from doplneny_zaznam where pacient_id = $1 and id = $2`, pacientID, zdrojID).Scan(&out)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNenalezen
		}
		return out, err
	}
	var data []byte
	err := u.pool.QueryRow(ctx, `
		select data from karta_verze where pacient_id = $1 order by verze desc limit 1`, pacientID).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNenalezen
	}
	if err != nil {
		return nil, err
	}
	var k struct {
		Pacient  json.RawMessage   `json:"pacient"`
		Ordinace []json.RawMessage `json:"ordinace"`
		Udalosti []json.RawMessage `json:"udalosti"`
		Vysledky []json.RawMessage `json:"vysledky"`
		Pomucky  []json.RawMessage `json:"pomucky"`
	}
	if err := json.Unmarshal(data, &k); err != nil {
		return nil, err
	}
	var hlavicka struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(k.Pacient, &hlavicka) == nil && hlavicka.ID == zdrojID {
		return k.Pacient, nil
	}
	for _, sekce := range [][]json.RawMessage{k.Ordinace, k.Udalosti, k.Vysledky, k.Pomucky} {
		for _, r := range sekce {
			var x struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(r, &x) == nil && x.ID == zdrojID {
				return r, nil
			}
		}
	}
	return nil, ErrNenalezen
}

// VAplikaci says a card id is already a patient here.
type VAplikaci struct {
	PacientID   string `json:"pacient_id"`
	VerzeKarty  int    `json:"verze_karty"`
	Archivovany bool   `json:"archivovany"`
}

// PodleKaret looks up patients by karta_id. An active patient wins over
// archived ones with the same card.
func (u *Uloziste) PodleKaret(ctx context.Context, kartaIDs []string) (map[string]VAplikaci, error) {
	out := map[string]VAplikaci{}
	if len(kartaIDs) == 0 {
		return out, nil
	}
	rows, err := u.pool.Query(ctx, `
		select distinct on (p.karta_id) p.karta_id, p.id::text,
		       (select max(verze) from karta_verze where pacient_id = p.id),
		       p.archivovan_at is not null
		from pacient p
		where p.karta_id = any($1)
		order by p.karta_id, p.archivovan_at desc nulls first`, kartaIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kartaID string
		var v VAplikaci
		if err := rows.Scan(&kartaID, &v.PacientID, &v.VerzeKarty, &v.Archivovany); err != nil {
			return nil, err
		}
		out[kartaID] = v
	}
	return out, rows.Err()
}
