package uloziste

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/modulbit-hjb/backend/internal/plan"
)

// PoKolikaNerozumimSestru: after this many "Nerozumím" on one sentence the
// tablet offers to call the nurse.
const PoKolikaNerozumimSestru = 3

type ReakceVysledek struct {
	VetaID string `json:"veta_id"`
	Typ    string `json:"typ"`
	// Pokus: which "Nerozumím" this is for the sentence (0 for "Rozumím").
	Pokus int `json:"pokus"`
	// Jednodussi: the variant to show now, nil when there is none left.
	Jednodussi      *string `json:"jednodussi"`
	NabidnoutSestru bool    `json:"nabidnout_sestru"`
	UpozorneniID    *string `json:"upozorneni_id,omitempty"`
}

// Reaguj records Rozumím / Nerozumím on a sentence of the patient's approved
// plan. Nerozumím keeps one open "nerozumi" alert per sentence for the nurse;
// Rozumím closes it.
func (u *Uloziste) Reaguj(ctx context.Context, pacientID, vetaID, typ string) (*ReakceVysledek, error) {
	if typ != "rozumim" && typ != "nerozumim" {
		return nil, &ChybaVstupu{`typ must be "rozumim" or "nerozumim"`}
	}
	if err := platneID(vetaID); err != nil {
		return nil, err
	}
	res := &ReakceVysledek{VetaID: vetaID, Typ: typ}
	err := pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		var stavPlanu, oblast string
		var jednodussi []string
		var meniSe bool
		// Locking the sentence serialises double taps, so attempts are counted exactly.
		err := tx.QueryRow(ctx, `
			select p.stav, v.oblast, v.jednodussi,
			       exists (select 1 from plan k where k.pacient_id = $2 and k.stav = 'koncept')
			from plan_veta v join plan p on p.id = v.plan_id
			where v.id = $1 and p.pacient_id = $2 for update of v`, vetaID, pacientID).Scan(&stavPlanu, &oblast, &jednodussi, &meniSe)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		}
		if err != nil {
			return err
		}
		// While a change waits for approval the tablet hides the fasting
		// sentences (PlanProPacienta); their variants must not leak back.
		if stavPlanu != "schvaleny" || (meniSe && oblast == string(plan.JidloPiti)) {
			return fmt.Errorf("%w: the plan has changed, reload it", ErrKonflikt)
		}

		if typ == "rozumim" {
			if _, err := tx.Exec(ctx, `insert into reakce (plan_veta_id, typ, pokus) values ($1, 'rozumim', 0)`, vetaID); err != nil {
				return err
			}
			// Closes the alert of this sentence also when it was raised on the
			// same sentence (klic) of an earlier plan.
			_, err := tx.Exec(ctx, `
				update upozorneni a set vyrizeno_at = now(), vyridil = 'pacient: rozumím'
				from plan_veta s, plan_veta v
				where v.id = $1 and a.pacient_id = $2 and a.typ = 'nerozumi' and a.vyrizeno_at is null
				  and s.id = a.plan_veta_id and s.klic = v.klic`, vetaID, pacientID)
			return err
		}

		if err := tx.QueryRow(ctx, `
			select count(*) + 1 from reakce where plan_veta_id = $1 and typ = 'nerozumim'`, vetaID).Scan(&res.Pokus); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `insert into reakce (plan_veta_id, typ, pokus) values ($1, 'nerozumim', $2)`, vetaID, res.Pokus); err != nil {
			return err
		}
		if res.Pokus <= len(jednodussi) {
			res.Jednodussi = &jednodussi[res.Pokus-1]
		}
		res.NabidnoutSestru = res.Pokus >= PoKolikaNerozumimSestru || res.Jednodussi == nil

		// One open alert per sentence: reuse the one raised on the same sentence
		// (klic) of an earlier plan and point it at this one.
		var id string
		err = tx.QueryRow(ctx, `
			update upozorneni set plan_veta_id = $1
			where id = (select a.id from upozorneni a join plan_veta s on s.id = a.plan_veta_id
			            join plan_veta v on v.id = $1
			            where a.pacient_id = $2 and a.typ = 'nerozumi' and a.vyrizeno_at is null and s.klic = v.klic
			            order by a.vytvoreno_at limit 1)
			returning id::text`, vetaID, pacientID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `
				insert into upozorneni (pacient_id, typ, plan_veta_id) values ($1, 'nerozumi', $2) returning id::text`,
				pacientID, vetaID).Scan(&id)
		}
		if err != nil {
			return err
		}
		res.UpozorneniID = &id
		return nil
	})
	return res, err
}

type UpozorneniDetail struct {
	ID          string     `json:"id"`
	PacientID   string     `json:"pacient_id"`
	Jmeno       string     `json:"jmeno"`
	Pokoj       *string    `json:"pokoj"`
	Typ         string     `json:"typ"`
	VetaID      *string    `json:"veta_id"`
	VetaText    *string    `json:"veta_text"`
	VytvorenoAt time.Time  `json:"vytvoreno_at"`
	PrijatoAt   *time.Time `json:"prijato_at"` // the nurse is on the way ("Jdu tam"), still open
	VyrizenoAt  *time.Time `json:"vyrizeno_at"`
	Vyridil     *string    `json:"vyridil"`
}

const upozorneniSelect = `
	select a.id::text, a.pacient_id::text, p.jmeno, p.pokoj, a.typ, a.plan_veta_id::text, v.text,
	       a.vytvoreno_at, a.prijato_at, a.vyrizeno_at, a.vyridil
	from upozorneni a join pacient p on p.id = a.pacient_id
	left join plan_veta v on v.id = a.plan_veta_id`

func scanUpozorneni(row pgx.CollectableRow) (UpozorneniDetail, error) {
	var a UpozorneniDetail
	err := row.Scan(&a.ID, &a.PacientID, &a.Jmeno, &a.Pokoj, &a.Typ, &a.VetaID, &a.VetaText, &a.VytvorenoAt, &a.PrijatoAt, &a.VyrizenoAt, &a.Vyridil)
	return a, err
}

// NoveUpozorneni records "Je mi zle" or "Zavolat sestru". While one of the
// same type is open, pressing again returns it instead of adding another;
// if the nurse had already accepted it, it alarms again (novy = true).
func (u *Uloziste) NoveUpozorneni(ctx context.Context, pacientID, typ string, vetaID *string) (a *UpozorneniDetail, novy bool, err error) {
	if typ != "je_mi_zle" && typ != "zavolat_sestru" {
		return nil, false, &ChybaVstupu{`typ must be "je_mi_zle" or "zavolat_sestru"`}
	}
	if vetaID != nil {
		if err := platneID(*vetaID); err != nil {
			return nil, false, &ChybaVstupu{"unknown veta_id"}
		}
	}
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `select 1 from pacient where id = $1 for update`, pacientID); err != nil {
			return err
		}
		var id string
		var prijato *time.Time
		err := tx.QueryRow(ctx, `
			select id::text, prijato_at from upozorneni where pacient_id = $1 and typ = $2 and vyrizeno_at is null
			order by vytvoreno_at limit 1`, pacientID, typ).Scan(&id, &prijato)
		if err == nil && prijato != nil {
			novy = true
			_, err = tx.Exec(ctx, `update upozorneni set prijato_at = null where id = $1`, id)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			novy = true
			// A sentence id is kept only if it belongs to this patient.
			err = tx.QueryRow(ctx, `
				insert into upozorneni (pacient_id, typ, plan_veta_id)
				values ($1, $2, (select v.id from plan_veta v join plan p on p.id = v.plan_id
				                 where v.id = $3::uuid and p.pacient_id = $1))
				returning id::text`, pacientID, typ, vetaID).Scan(&id)
			if err == nil {
				err = audit(ctx, tx, pacientID, "pacient", "nove_upozorneni", map[string]any{"upozorneni": id, "typ": typ})
			}
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, upozorneniSelect+` where a.id = $1`, id)
		if err != nil {
			return err
		}
		detail, err := pgx.CollectExactlyOneRow(rows, scanUpozorneni)
		a = &detail
		return err
	})
	return a, novy, err
}

// Upozorneni lists open alerts, oldest first ("je mi zle" before the rest);
// with vse also the last 100 handled ones.
func (u *Uloziste) Upozorneni(ctx context.Context, vse bool) ([]UpozorneniDetail, error) {
	where := ` where a.vyrizeno_at is null order by (a.typ = 'je_mi_zle') desc, a.vytvoreno_at`
	if vse {
		where = ` where a.vyrizeno_at is null or a.vyrizeno_at > now() - interval '1 day'
		          order by a.vyrizeno_at is not null, (a.typ = 'je_mi_zle') desc, a.vytvoreno_at desc limit 100`
	}
	rows, err := u.pool.Query(ctx, upozorneniSelect+where)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanUpozorneni)
}

// Vyrid marks an alert handled and returns its patient and type.
func (u *Uloziste) Vyrid(ctx context.Context, id, vyridil string) (pacientID, typ string, err error) {
	if strings.TrimSpace(vyridil) == "" {
		return "", "", &ChybaVstupu{"vyridil is required"}
	}
	if err := platneID(id); err != nil {
		return "", "", err
	}
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		var vyrizeno *time.Time
		err := tx.QueryRow(ctx, `select pacient_id::text, typ, vyrizeno_at from upozorneni where id = $1 for update`, id).Scan(&pacientID, &typ, &vyrizeno)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		}
		if err != nil {
			return err
		}
		if vyrizeno != nil {
			return fmt.Errorf("%w: alert already handled", ErrKonflikt)
		}
		if _, err := tx.Exec(ctx, `update upozorneni set vyrizeno_at = now(), vyridil = $2 where id = $1`, id, vyridil); err != nil {
			return err
		}
		return audit(ctx, tx, pacientID, vyridil, "vyrizeni_upozorneni", map[string]any{"upozorneni": id})
	})
	return pacientID, typ, err
}

// Prijmi records that the nurse is on the way ("Jdu tam"). The alert stays
// open (the nurse still sees it) until Vyrid; accepting twice is fine.
func (u *Uloziste) Prijmi(ctx context.Context, id, kdo string) (pacientID, typ string, err error) {
	if strings.TrimSpace(kdo) == "" {
		return "", "", &ChybaVstupu{"kdo is required"}
	}
	if err := platneID(id); err != nil {
		return "", "", err
	}
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		var vyrizeno, prijato *time.Time
		err := tx.QueryRow(ctx, `select pacient_id::text, typ, prijato_at, vyrizeno_at from upozorneni where id = $1 for update`, id).Scan(&pacientID, &typ, &prijato, &vyrizeno)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		}
		if err != nil {
			return err
		}
		if vyrizeno != nil {
			return fmt.Errorf("%w: alert already handled", ErrKonflikt)
		}
		if prijato != nil {
			return nil
		}
		if _, err := tx.Exec(ctx, `update upozorneni set prijato_at = now() where id = $1`, id); err != nil {
			return err
		}
		return audit(ctx, tx, pacientID, kdo, "prijeti_upozorneni", map[string]any{"upozorneni": id})
	})
	return pacientID, typ, err
}

// OdvolanoPacientem is what a withdrawn alert shows as "vyridil".
const OdvolanoPacientem = "pacient: odvoláno"

// Odvolej withdraws the patient's own "Je mi zle" or "Zavolat sestru" while
// it is still open ("byl to omyl"). The alert is not deleted: the nurse still
// sees it among handled ones, closed by the patient.
func (u *Uloziste) Odvolej(ctx context.Context, pacientID, id string) (typ string, err error) {
	if err := platneID(id); err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		var vyrizeno *time.Time
		err := tx.QueryRow(ctx, `
			select typ, vyrizeno_at from upozorneni where id = $1 and pacient_id = $2 for update`,
			id, pacientID).Scan(&typ, &vyrizeno)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		}
		if err != nil {
			return err
		}
		// "Nerozumím" alerts are closed by "Rozumím" on the sentence.
		if typ != "je_mi_zle" && typ != "zavolat_sestru" {
			return &ChybaVstupu{"only je_mi_zle and zavolat_sestru can be withdrawn"}
		}
		if vyrizeno != nil {
			return fmt.Errorf("%w: alert already handled", ErrKonflikt)
		}
		if _, err := tx.Exec(ctx, `update upozorneni set vyrizeno_at = now(), vyridil = $2 where id = $1`, id, OdvolanoPacientem); err != nil {
			return err
		}
		return audit(ctx, tx, pacientID, "pacient", "odvolani_upozorneni", map[string]any{"upozorneni": id, "typ": typ})
	})
	return typ, err
}

// UpozorneniPacienta lists the patient's open alerts, oldest first, so the
// tablet can show "Sestra o vás ví" again after a reload.
func (u *Uloziste) UpozorneniPacienta(ctx context.Context, pacientID string) ([]UpozorneniDetail, error) {
	rows, err := u.pool.Query(ctx, upozorneniSelect+`
		where a.pacient_id = $1 and a.vyrizeno_at is null order by a.vytvoreno_at`, pacientID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanUpozorneni)
}

// VsechnaUpozorneniPacienta lists all the patient's alerts, handled ones
// too, oldest first (for writing them to the hospital system).
func (u *Uloziste) VsechnaUpozorneniPacienta(ctx context.Context, pacientID string) ([]UpozorneniDetail, error) {
	rows, err := u.pool.Query(ctx, upozorneniSelect+`
		where a.pacient_id = $1 order by a.vytvoreno_at`, pacientID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanUpozorneni)
}
