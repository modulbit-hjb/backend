package uloziste

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/modulbit-hjb/backend/internal/karta"
	"github.com/modulbit-hjb/backend/internal/plan"
)

// lekKOdskrtnuti returns the medication order a sentence is about, when the
// nurse can tick it off at ted (the patient took it): a drug to take (stav ano, not an infusion,
// which staff give) that is already in effect. ok is false otherwise; then
// pozdeji says whether it is a drug that only starts later.
func lekKOdskrtnuti(v plan.Veta, typy map[string]string, ted time.Time) (id string, ok, pozdeji bool) {
	if (v.Oblast != plan.Leky && v.Oblast != plan.Priprava) || v.Stav != plan.Ano || len(v.Zdroje) != 1 {
		return "", false, false
	}
	id = v.Zdroje[0]
	if typy[id] != "lek" {
		return "", false, false
	}
	if v.Od != nil && v.Od.After(ted) {
		return id, false, true
	}
	return id, true, false
}

func typyOrdinaci(k *karta.Karta) map[string]string {
	typy := make(map[string]string, len(k.Ordinace))
	for _, o := range k.Ordinace {
		typy[o.ID] = o.Typ
	}
	return typy
}

const denPacienta = `(select (sim_cas at time zone 'Europe/Prague')::date from pacient where id = $1)`

// doplnVzato sets Vzato on the sentences that can be ticked off now:
// true when the nurse ticked them off on the patient's current simulated day.
func doplnVzato(ctx context.Context, q querier, pacientID string, plany ...*UlozenyPlan) error {
	n, err := nacti(ctx, q, pacientID, false)
	if err != nil {
		return err
	}
	rows, err := q.Query(ctx, `
		select ordinace_id from vzati_leku
		where pacient_id = $1 and den = `+denPacienta+` and zruseno_at is null`, pacientID)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	vzate := make(map[string]bool, len(ids))
	for _, id := range ids {
		vzate[id] = true
	}
	typy := typyOrdinaci(n.Karta)
	for _, p := range plany {
		if p == nil {
			continue
		}
		for i := range p.Vety {
			if id, ok, _ := lekKOdskrtnuti(p.Vety[i].Veta, typy, n.SimCas); ok {
				b := vzate[id]
				p.Vety[i].Vzato = &b
			}
		}
	}
	return nil
}

type VzatoVysledek struct {
	PacientID  string `json:"pacient_id"`
	VetaID     string `json:"veta_id"`
	OrdinaceID string `json:"ordinace_id"`
	Vzato      bool   `json:"vzato"`
	// Den is the patient's simulated day the tick applies to (YYYY-MM-DD).
	Den string `json:"den"`
	// Zmeneno is false when the medication already had this value.
	Zmeneno bool `json:"-"`
}

// NastavVzato records that the nurse saw the patient take (or, with vzato
// false, cancels that record for) the medication a sentence of the approved
// plan is about, for the patient's current simulated day. Only the nurse
// station calls it; the tablet just shows the result. Repeating the same
// value changes nothing.
func (u *Uloziste) NastavVzato(ctx context.Context, vetaID string, vzato bool, kdo string) (*VzatoVysledek, error) {
	if err := platneID(vetaID); err != nil {
		return nil, err
	}
	res := &VzatoVysledek{VetaID: vetaID, Vzato: vzato}
	err := pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		var pacientID string
		err := tx.QueryRow(ctx, `
			select p.pacient_id::text from plan_veta v join plan p on p.id = v.plan_id
			where v.id = $1`, vetaID).Scan(&pacientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		}
		if err != nil {
			return err
		}
		res.PacientID = pacientID
		n, err := nacti(ctx, tx, pacientID, true)
		if err != nil {
			return err
		}
		var stavPlanu string
		var v plan.Veta
		err = tx.QueryRow(ctx, `
			select p.stav, v.oblast, coalesce(v.stav, ''), v.zdroje, v.od
			from plan_veta v join plan p on p.id = v.plan_id
			where v.id = $1 and p.pacient_id = $2`, vetaID, pacientID).Scan(&stavPlanu, &v.Oblast, &v.Stav, &v.Zdroje, &v.Od)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		}
		if err != nil {
			return err
		}
		if stavPlanu != "schvaleny" {
			return fmt.Errorf("%w: the plan has changed, reload it", ErrKonflikt)
		}
		id, ok, pozdeji := lekKOdskrtnuti(v, typyOrdinaci(n.Karta), n.SimCas)
		switch {
		case pozdeji:
			return fmt.Errorf("%w: this medication starts later", ErrKonflikt)
		case !ok:
			return &ChybaVstupu{"only a medication the patient takes can be ticked off"}
		}
		res.OrdinaceID = id

		if err := tx.QueryRow(ctx, `select to_char(`+denPacienta+`, 'YYYY-MM-DD')`, pacientID).Scan(&res.Den); err != nil {
			return err
		}
		var tag pgconn.CommandTag
		if vzato {
			tag, err = tx.Exec(ctx, `
				insert into vzati_leku (pacient_id, ordinace_id, den, sim_cas)
				values ($1, $2, $3::date, $4)
				on conflict (pacient_id, ordinace_id, den) where zruseno_at is null do nothing`,
				pacientID, id, res.Den, n.SimCas)
		} else {
			tag, err = tx.Exec(ctx, `
				update vzati_leku set zruseno_at = now()
				where pacient_id = $1 and ordinace_id = $2 and den = $3::date and zruseno_at is null`,
				pacientID, id, res.Den)
		}
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		res.Zmeneno = true
		akce := "vzato_lek"
		if !vzato {
			akce = "vzato_lek_zruseno"
		}
		if kdo == "" {
			kdo = "sestra"
		}
		return audit(ctx, tx, pacientID, kdo, akce, map[string]any{"ordinace": id, "den": res.Den, "sim_cas": n.SimCas})
	})
	return res, err
}
