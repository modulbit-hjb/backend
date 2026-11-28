package uloziste

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/modulbit-hjb/backend/internal/parafraze"
)

// Dite is the child mode of a patient: on by age from the card (vek < 18)
// unless the nurse switched it by hand, plus the profile the child texts follow.
type Dite struct {
	Je     bool     `json:"je"`
	Vek    *int     `json:"vek"`    // pacient.vek from the latest card, nil if missing
	Rucne  *bool    `json:"rucne"`  // nurse's switch; nil = by age
	Profil []string `json:"profil"` // strach_krev | citlivy | autismus
}

// AI is the profile for the paraphrase.
func (d *Dite) AI() parafraze.Profil {
	p := parafraze.Profil{Priznaky: d.Profil}
	if d.Vek != nil {
		p.Vek = *d.Vek
	}
	return p
}

const sqlDite = `
	select p.dite, p.profil,
	       case when (k.data->'pacient'->>'vek') ~ '^[0-9]{1,3}$' then (k.data->'pacient'->>'vek')::int end
	from pacient p
	left join lateral (select data from karta_verze where pacient_id = p.id order by verze desc limit 1) k on true
	where p.id = $1`

func nactiDite(ctx context.Context, q querier, pacientID string) (*Dite, error) {
	if err := platneID(pacientID); err != nil {
		return nil, err
	}
	d := Dite{}
	err := q.QueryRow(ctx, sqlDite, pacientID).Scan(&d.Rucne, &d.Profil, &d.Vek)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNenalezen
	}
	if err != nil {
		return nil, err
	}
	d.dopln()
	return &d, nil
}

func (d *Dite) dopln() {
	if d.Profil == nil {
		d.Profil = []string{}
	}
	switch {
	case d.Rucne != nil:
		d.Je = *d.Rucne
	default:
		d.Je = d.Vek != nil && *d.Vek < 18
	}
}

// Dite returns the patient's child mode and profile.
func (u *Uloziste) Dite(ctx context.Context, pacientID string) (*Dite, error) {
	return nactiDite(ctx, u.pool, pacientID)
}

// NastavDite stores the nurse's switch (nil = by age) and the profile.
func (u *Uloziste) NastavDite(ctx context.Context, pacientID string, rucne *bool, profil []string, kdo string) (*Dite, error) {
	if err := platneID(pacientID); err != nil {
		return nil, err
	}
	cisty := []string{}
	for _, p := range profil {
		if !parafraze.PlatnyPriznak(p) {
			return nil, &ChybaVstupu{fmt.Sprintf("unknown profil %q (strach_krev, citlivy, autismus)", p)}
		}
		if !slices.Contains(cisty, p) {
			cisty = append(cisty, p)
		}
	}
	slices.Sort(cisty)
	var d *Dite
	err := pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		if _, err := nacti(ctx, tx, pacientID, true); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update pacient set dite = $2, profil = $3 where id = $1`, pacientID, rucne, cisty); err != nil {
			return err
		}
		var err error
		if d, err = nactiDite(ctx, tx, pacientID); err != nil {
			return err
		}
		return audit(ctx, tx, pacientID, kdo, "profil_ditete", map[string]any{"rucne": rucne, "profil": cisty, "je": d.Je})
	})
	return d, err
}

// DetskaVeta is a concept sentence still waiting for its child text.
type DetskaVeta struct {
	ID string
	parafraze.Veta
}

// CekajiciDetske lists the concept's sentences without a child text yet.
func (u *Uloziste) CekajiciDetske(ctx context.Context, pacientID string) ([]DetskaVeta, error) {
	rows, err := u.pool.Query(ctx, `
		select v.id::text, v.oblast, coalesce(v.stav, ''), v.text
		from plan_veta v join plan p on p.id = v.plan_id
		where p.pacient_id = $1 and p.stav = 'koncept' and v.detsky_stav is null
		order by v.poradi`, pacientID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (DetskaVeta, error) {
		var v DetskaVeta
		err := row.Scan(&v.ID, &v.Oblast, &v.Stav, &v.Text)
		return v, err
	})
}

// Values of plan_veta.detsky_stav. Null = the child text is still being prepared.
const (
	DetskyOK      = "ok"       // paraphrase passed the checks
	DetskyPuvodni = "puvodni"  // AI off, failed or broke a rule: the child sees the original text
	DetskyRucne   = "upraveno" // the nurse wrote it
)

// UlozDetskou stores the child text of a concept sentence (text "" = the
// original stays). It only lands if the sentence still has the text the
// paraphrase was made from and the plan is still a concept, so an approved
// plan never changes under the nurse.
func (u *Uloziste) UlozDetskou(ctx context.Context, v DetskaVeta, profil, text string, jednodussi []string, stavDetske string) error {
	var t *string
	if text != "" {
		t = &text
	}
	if jednodussi == nil {
		jednodussi = []string{}
	}
	_, err := u.pool.Exec(ctx, `
		update plan_veta v set text_detsky = $2, jednodussi_detske = $3, detsky_stav = $4, detsky_profil = $5
		from plan p
		where v.id = $1 and p.id = v.plan_id and p.stav = 'koncept' and v.text = $6 and v.detsky_stav is null`,
		v.ID, t, jednodussi, stavDetske, profil, v.Text)
	return err
}

// Parafraze returns a cached paraphrase of the same sentence for the same profile.
func (u *Uloziste) Parafraze(ctx context.Context, hash, profil string) (text string, jednodussi []string, ok bool, err error) {
	err = u.pool.QueryRow(ctx, `select text, jednodussi from parafraze where zdroj_hash = $1 and profil = $2`, hash, profil).
		Scan(&text, &jednodussi)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, false, nil
	}
	return text, jednodussi, err == nil, err
}

// UlozParafrazi caches a checked paraphrase.
func (u *Uloziste) UlozParafrazi(ctx context.Context, v parafraze.Veta, profil, text string, jednodussi []string, model string) error {
	if jednodussi == nil {
		jednodussi = []string{}
	}
	_, err := u.pool.Exec(ctx, `
		insert into parafraze (zdroj_hash, profil, zdroj_text, text, jednodussi, model) values ($1, $2, $3, $4, $5, $6)
		on conflict (zdroj_hash, profil) do update set text = excluded.text, jednodussi = excluded.jednodussi, model = excluded.model, vytvoreno_at = now()`,
		v.Hash(), profil, v.Text, text, jednodussi, model)
	return err
}

// UpravDetskouVetu sets the child text of a concept sentence by hand. An empty
// text means "show the original text to the child".
func (u *Uloziste) UpravDetskouVetu(ctx context.Context, vetaID, text, kdo string) (pacientID string, err error) {
	text = strings.TrimSpace(text)
	if err := platneID(vetaID); err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		var stavPlanu string
		var pred *string
		err := tx.QueryRow(ctx, `
			select p.pacient_id::text, p.stav, v.text_detsky
			from plan_veta v join plan p on p.id = v.plan_id
			where v.id = $1 for update of p, v`, vetaID).Scan(&pacientID, &stavPlanu, &pred)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		}
		if err != nil {
			return err
		}
		if stavPlanu != "koncept" {
			return fmt.Errorf("%w: plan is %s, only sentences of a koncept can be edited", ErrKonflikt, stavPlanu)
		}
		var t *string
		stavDetske := DetskyPuvodni
		if text != "" {
			t, stavDetske = &text, DetskyRucne
		}
		if _, err := tx.Exec(ctx, `
			update plan_veta set text_detsky = $2, jednodussi_detske = '{}', detsky_stav = $3 where id = $1`,
			vetaID, t, stavDetske); err != nil {
			return err
		}
		return audit(ctx, tx, pacientID, kdo, "uprava_detske_vety", map[string]any{"veta": vetaID, "pred": pred, "po": text})
	})
	return pacientID, err
}

// KonceptProDite makes sure there is a concept whose child texts the nurse
// approves after the profile changed: the pending concept gets its child
// texts reset, or, with only an approved plan, a copy of it becomes the new
// concept. novy says a copy was made; planID is "" when there is no plan yet.
func (u *Uloziste) KonceptProDite(ctx context.Context, pacientID, kdo string) (planID string, novy bool, err error) {
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		if _, err := nacti(ctx, tx, pacientID, true); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `select id::text from plan where pacient_id = $1 and stav = 'koncept'`, pacientID).Scan(&planID)
		if err == nil {
			_, err = tx.Exec(ctx, `
				update plan_veta set text_detsky = null, jednodussi_detske = '{}', detsky_stav = null, detsky_profil = null
				where plan_id = $1`, planID)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var schvalenyID string
		err = tx.QueryRow(ctx, `select id::text from plan where pacient_id = $1 and stav = 'schvaleny'`, pacientID).Scan(&schvalenyID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `
			insert into plan (pacient_id, karta_verze_id, sim_cas, stav, predchozi_id)
			select pacient_id, karta_verze_id, sim_cas, 'koncept', id from plan where id = $1
			returning id::text`, schvalenyID).Scan(&planID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			insert into plan_veta (plan_id, oblast, poradi, stav, text, text_puvodni, jednodussi, zdroje, klic, cas, od, "do", nazev, duvod, lek)
			select $2, oblast, poradi, stav, text, text_puvodni, jednodussi, zdroje, klic, cas, od, "do", nazev, duvod, lek
			from plan_veta where plan_id = $1`, schvalenyID, planID); err != nil {
			return err
		}
		novy = true
		return audit(ctx, tx, pacientID, kdo, "novy_koncept", map[string]any{"plan": planID, "duvod": "profil_ditete"})
	})
	return planID, novy, err
}

// Child versions of the backend's own sentences (PlanProPacienta).
const (
	textMeniSeDite      = "Tvůj plán se teď mění. Zeptej se sestry."
	textPripravujemDite = "Tvůj plán ještě chystáme. Zeptej se sestry."
	textJidloSestraDite = "Než něco sníš nebo vypiješ, zeptej se sestry."
)
