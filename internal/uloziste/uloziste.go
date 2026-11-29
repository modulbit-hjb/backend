// Package uloziste is the PostgreSQL layer: cards, nurse records, plans and
// their approval. Every write that changes what a patient may see runs in a
// transaction that first locks the patient row, so recomputation, approval
// and edits for one patient never interleave.
package uloziste

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/modulbit-hjb/backend/internal/karta"
)

var (
	ErrNenalezen = errors.New("not found")
	ErrKonflikt  = errors.New("conflict")
	// ErrZablokovano: too many wrong PINs, the session was revoked.
	ErrZablokovano = errors.New("too many wrong PINs")
)

// ChybaVstupu is a client error with a message safe to return.
type ChybaVstupu struct{ Zprava string }

func (e *ChybaVstupu) Error() string { return e.Zprava }

type Uloziste struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Uloziste { return &Uloziste{pool: pool} }

func (u *Uloziste) Ping(ctx context.Context) error { return u.pool.Ping(ctx) }

// Migruj adds columns that db/schema.sql gained after a database was created
// (schema.sql runs only on an empty volume).
func (u *Uloziste) Migruj(ctx context.Context) error {
	_, err := u.pool.Exec(ctx, `
		alter table upozorneni add column if not exists prijato_at timestamptz;
		alter table session add column if not exists pin_hash text;
		alter table session add column if not exists passkey_volby jsonb;
		alter table session add column if not exists pin_chyby int not null default 0;
		create table if not exists passkey (
			id              bytea primary key,
			session_hash    text not null references session(token_hash),
			pacient_id      uuid not null references pacient(id),
			data            jsonb not null,
			vytvoreno_at    timestamptz not null default now()
		);
		create index if not exists passkey_session_hash_idx on passkey (session_hash);
		alter table pacient add column if not exists dite boolean;
		alter table pacient add column if not exists profil text[] not null default '{}';
		alter table plan_veta add column if not exists text_detsky text;
		alter table plan_veta add column if not exists jednodussi_detske text[] not null default '{}';
		alter table plan_veta add column if not exists detsky_stav text;
		alter table plan_veta add column if not exists detsky_profil text;
		create table if not exists parafraze (
			zdroj_hash      text not null,
			profil          text not null,
			zdroj_text      text not null,
			text            text not null,
			jednodussi      text[] not null default '{}',
			model           text not null,
			vytvoreno_at    timestamptz not null default now(),
			primary key (zdroj_hash, profil)
		);`)
	return err
}

type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func platneID(id string) error {
	if !uuidRe.MatchString(id) {
		return ErrNenalezen
	}
	return nil
}

type nacteny struct {
	Karta        *karta.Karta // latest version, nurse records merged in
	KartaVerzeID string
	SimCas       time.Time
}

// nacti loads a patient. With lock, the patient row is locked until the
// transaction ends.
func nacti(ctx context.Context, q querier, id string, lock bool) (*nacteny, error) {
	if err := platneID(id); err != nil {
		return nil, err
	}
	sql := `select sim_cas from pacient where id = $1`
	if lock {
		sql += ` for update`
	}
	var n nacteny
	if err := q.QueryRow(ctx, sql, id).Scan(&n.SimCas); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNenalezen
	} else if err != nil {
		return nil, err
	}
	var data []byte
	if err := q.QueryRow(ctx, `
		select id::text, data from karta_verze where pacient_id = $1 order by verze desc limit 1`,
		id).Scan(&n.KartaVerzeID, &data); err != nil {
		return nil, fmt.Errorf("latest card: %w", err)
	}
	k, _, err := karta.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("stored card no longer parses: %w", err)
	}
	dopl, err := nactiDoplneni(ctx, q, id)
	if err != nil {
		return nil, err
	}
	// A nurse's change to an event a newer card version no longer has is left
	// out (UlozKartu warns about it), so the patient does not stop working.
	if n.Karta, _, err = k.SDoplnenymiBezOsirelych(dopl); err != nil {
		return nil, err
	}
	return &n, nil
}

// nactiDoplneni loads the nurse-entered records of a patient in entry order.
func nactiDoplneni(ctx context.Context, q querier, pacientID string) ([]karta.Doplneny, error) {
	rows, err := q.Query(ctx, `
		select id, druh, coalesce(udalost_id, ''), data, znamo_od, sdeleni
		from doplneny_zaznam where pacient_id = $1 order by vytvoreno_at, id`, pacientID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (karta.Doplneny, error) {
		var d karta.Doplneny
		err := row.Scan(&d.ID, &d.Druh, &d.UdalostID, &d.Data, &d.ZnamoOd, &d.Sdeleni)
		return d, err
	})
}

// NactiPacienta returns the merged card and the patient's simulated time.
func (u *Uloziste) NactiPacienta(ctx context.Context, id string) (*karta.Karta, time.Time, error) {
	n, err := nacti(ctx, u.pool, id, false)
	if err != nil {
		return nil, time.Time{}, err
	}
	return n.Karta, n.SimCas, nil
}

func audit(ctx context.Context, q querier, pacientID, kdo, akce string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	var k *string
	if kdo = strings.TrimSpace(kdo); kdo != "" {
		k = &kdo
	}
	_, err = q.Exec(ctx, `insert into audit_log (pacient_id, kdo, akce, data) values ($1, $2, $3, $4)`,
		pacientID, k, akce, b)
	return err
}

// UlozKartu stores an upload as a new card version and creates the patient
// on first upload, with sim_cas = pacient.znamo_od (hospitalizace.prijeti is
// free text in some cards). varovani lists nurse changes to events the new
// version no longer has: they stay stored but no longer apply.
func (u *Uloziste) UlozKartu(ctx context.Context, k *karta.Karta, raw []byte) (pacientID string, verze int, varovani []string, err error) {
	var pokoj *string
	if p := karta.Pokoj(k.Hospitalizace.Oddeleni); p != "" {
		pokoj = &p
	}
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		// The upsert locks the patient row, so concurrent uploads get distinct versions.
		if err := tx.QueryRow(ctx, `
			insert into pacient (karta_id, jmeno, pokoj, sim_cas) values ($1, $2, $3, $4)
			on conflict (karta_id) where archivovan_at is null do update set jmeno = excluded.jmeno, pokoj = excluded.pokoj
			returning id::text`,
			k.Pacient.ID, k.Pacient.Jmeno, pokoj, k.Pacient.ZnamoOd.T()).Scan(&pacientID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
			insert into karta_verze (pacient_id, verze, data)
			select $1, coalesce(max(verze), 0) + 1, $2::jsonb from karta_verze where pacient_id = $1
			returning verze`, pacientID, string(raw)).Scan(&verze); err != nil {
			return err
		}
		dopl, err := nactiDoplneni(ctx, tx, pacientID)
		if err != nil {
			return err
		}
		_, vynechane, err := k.SDoplnenymiBezOsirelych(dopl)
		if err != nil {
			return err
		}
		varovani = nil // a retried transaction starts over
		var ids []string
		for _, d := range vynechane {
			ids = append(ids, d.ID)
			varovani = append(varovani, fmt.Sprintf(
				"doplněný údaj %s (změna u události %s) se už nepoužije: nová verze karty událost %s nemá", d.ID, d.UdalostID, d.UdalostID))
		}
		data := map[string]any{"verze": verze}
		if len(ids) > 0 {
			data["vynechane_doplneni"] = ids
		}
		return audit(ctx, tx, pacientID, "", "nahrani_karty", data)
	})
	return pacientID, verze, varovani, err
}

// NastavSimCas moves the simulated time. It must not precede pacient.znamo_od.
func (u *Uloziste) NastavSimCas(ctx context.Context, id string, t time.Time, kdo string) error {
	return pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		n, err := nacti(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if t.Before(n.Karta.Pacient.ZnamoOd.T()) {
			return &ChybaVstupu{"sim_cas is before the patient is known (pacient.znamo_od)"}
		}
		if _, err := tx.Exec(ctx, `update pacient set sim_cas = $2 where id = $1`, id, t); err != nil {
			return err
		}
		return audit(ctx, tx, id, kdo, "zmena_casu", map[string]any{"sim_cas": t})
	})
}

type DoplnenyVstup struct {
	Druh      string          `json:"druh"`
	UdalostID string          `json:"udalost_id"`
	Data      json.RawMessage `json:"data"`
	ZnamoOd   time.Time       `json:"znamo_od"`
	Sdeleni   string          `json:"sdeleni"`
	Zadal     string          `json:"zadal"`
}

// PridejDoplneny stores a live change from a nurse under the next free S-id.
// It is validated by merging it into the card; nothing is overwritten.
func (u *Uloziste) PridejDoplneny(ctx context.Context, pacientID string, in DoplnenyVstup) (string, error) {
	if in.ZnamoOd.IsZero() || len(in.Data) == 0 {
		return "", &ChybaVstupu{"znamo_od and data are required"}
	}
	if (in.Druh == "historie") != (in.UdalostID != "") {
		return "", &ChybaVstupu{"udalost_id is required for druh=historie and only for it"}
	}
	var id string
	err := pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		n, err := nacti(ctx, tx, pacientID, true)
		if err != nil {
			return err
		}
		var cislo int
		if err := tx.QueryRow(ctx, `
			select coalesce(max(substring(id from 2)::int), 0) + 1 from doplneny_zaznam where pacient_id = $1`,
			pacientID).Scan(&cislo); err != nil {
			return err
		}
		id = fmt.Sprintf("S%02d", cislo)
		d := karta.Doplneny{ID: id, Druh: in.Druh, UdalostID: in.UdalostID, Data: in.Data, ZnamoOd: in.ZnamoOd, Sdeleni: in.Sdeleni}
		if _, err := n.Karta.SDoplnenymi([]karta.Doplneny{d}); err != nil {
			return &ChybaVstupu{err.Error()}
		}
		var udalost, zadal *string
		if in.UdalostID != "" {
			udalost = &in.UdalostID
		}
		if in.Zadal != "" {
			zadal = &in.Zadal
		}
		if _, err := tx.Exec(ctx, `
			insert into doplneny_zaznam (id, pacient_id, druh, udalost_id, data, znamo_od, sdeleni, zadal)
			values ($1, $2, $3, $4, $5, $6, $7, $8)`,
			id, pacientID, in.Druh, udalost, []byte(in.Data), in.ZnamoOd, in.Sdeleni, zadal); err != nil {
			return err
		}
		return audit(ctx, tx, pacientID, in.Zadal, "novy_udaj", map[string]any{"id": id, "druh": in.Druh})
	})
	return id, err
}
