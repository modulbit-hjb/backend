package uloziste

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/modulbit-hjb/backend/internal/plan"
	"github.com/modulbit-hjb/backend/internal/stav"
)

type UlozenaVeta struct {
	ID string `json:"id"`
	plan.Veta
	TextPuvodni string `json:"text_puvodni"`
	// Reakce: the patient's latest reaction (rozumim | nerozumim), nil if none.
	Reakce    *string `json:"reakce"`
	Nerozumim int     `json:"nerozumim"`
	// Vzato is set only on a medication the patient can tick off now (see
	// lekKOdskrtnuti): true when ticked off on the current simulated day.
	Vzato *bool `json:"vzato"`
	// Kdy is when the thing the sentence is about happens or happened (see
	// doplnKdy); nil when no card record behind it has a time.
	Kdy *time.Time `json:"kdy"`
	// Child mode (see Dite): the paraphrase the nurse approves with the plan.
	// DetskyStav: nil = still being prepared (or not a child), ok, puvodni
	// (the child sees text: AI off, failed or broke a rule), upraveno (nurse).
	TextDetsky       *string  `json:"text_detsky"`
	JednodussiDetske []string `json:"jednodussi_detske"`
	DetskyStav       *string  `json:"detsky_stav"`
}

type UlozenyPlan struct {
	ID          string        `json:"id"`
	Stav        string        `json:"stav"`
	SimCas      time.Time     `json:"sim_cas"`
	PredchoziID *string       `json:"predchozi_id"`
	VytvorenoAt time.Time     `json:"vytvoreno_at"`
	Schvalil    *string       `json:"schvalil"`
	SchvalenoAt *time.Time    `json:"schvaleno_at"`
	Vety        []UlozenaVeta `json:"vety"`
}

// puvodni returns the plan's sentences as generated, ignoring nurse edits.
func (p *UlozenyPlan) puvodni() []plan.Veta {
	out := make([]plan.Veta, len(p.Vety))
	for i, v := range p.Vety {
		out[i] = v.Veta
		out[i].Text = v.TextPuvodni
	}
	return out
}

// nactiPlan loads the patient's plan in the given state, or nil.
func nactiPlan(ctx context.Context, q querier, pacientID, stavPlanu string) (*UlozenyPlan, error) {
	var p UlozenyPlan
	err := q.QueryRow(ctx, `
		select id::text, stav, sim_cas, predchozi_id::text, vytvoreno_at, schvalil, schvaleno_at
		from plan where pacient_id = $1 and stav = $2`, pacientID, stavPlanu).
		Scan(&p.ID, &p.Stav, &p.SimCas, &p.PredchoziID, &p.VytvorenoAt, &p.Schvalil, &p.SchvalenoAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `
		select v.id::text, v.oblast, v.poradi, coalesce(v.stav, ''), v.text, v.text_puvodni, v.jednodussi, v.zdroje, v.klic, v.cas, v.od,
		       v."do", v.nazev, v.duvod, v.lek, v.text_detsky, v.jednodussi_detske, v.detsky_stav,
		       (select typ from reakce where plan_veta_id = v.id order by cas desc, id desc limit 1),
		       (select count(*) from reakce where plan_veta_id = v.id and typ = 'nerozumim')
		from plan_veta v where v.plan_id = $1 order by v.poradi`, p.ID)
	if err != nil {
		return nil, err
	}
	p.Vety, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (UlozenaVeta, error) {
		var v UlozenaVeta
		err := row.Scan(&v.ID, &v.Oblast, &v.Poradi, &v.Stav, &v.Text, &v.TextPuvodni, &v.Jednodussi, &v.Zdroje, &v.Klic, &v.Cas, &v.Od,
			&v.Do, &v.Nazev, &v.Duvod, &v.Lek, &v.TextDetsky, &v.JednodussiDetske, &v.DetskyStav, &v.Reakce, &v.Nerozumim)
		return v, err
	})
	return &p, err
}

// Plany returns the current concept and the approved plan (either may be nil).
func (u *Uloziste) Plany(ctx context.Context, pacientID string) (koncept, schvaleny *UlozenyPlan, err error) {
	if err := platneID(pacientID); err != nil {
		return nil, nil, err
	}
	var exists bool
	if err := u.pool.QueryRow(ctx, `select exists(select 1 from pacient where id = $1)`, pacientID).Scan(&exists); err != nil {
		return nil, nil, err
	}
	if !exists {
		return nil, nil, ErrNenalezen
	}
	if koncept, err = nactiPlan(ctx, u.pool, pacientID, "koncept"); err != nil {
		return nil, nil, err
	}
	if schvaleny, err = nactiPlan(ctx, u.pool, pacientID, "schvaleny"); err != nil {
		return nil, nil, err
	}
	if koncept != nil || schvaleny != nil {
		err = doplnVzato(ctx, u.pool, pacientID, koncept, schvaleny)
	}
	if err == nil && (koncept != nil || schvaleny != nil) {
		err = doplnKdy(ctx, u.pool, pacientID, koncept, schvaleny)
	}
	return koncept, schvaleny, err
}

type Prepocet struct {
	// novy_koncept | beze_zmeny (same as the approved plan, nothing to approve)
	// | koncept_beze_zmeny (same as the pending concept, nurse edits kept)
	Vysledek string `json:"vysledek"`
	PlanID   string `json:"plan_id"`
	Zmen     int    `json:"zmen"`
}

// Prepocitej rebuilds the plan for the patient's current sim_cas from the
// latest card version and nurse records.
func (u *Uloziste) Prepocitej(ctx context.Context, pacientID, kdo string) (Prepocet, error) {
	var res Prepocet
	err := pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		n, err := nacti(ctx, tx, pacientID, true)
		if err != nil {
			return err
		}
		s, err := stav.Spocitej(n.Karta, n.SimCas)
		if err != nil {
			return err
		}
		novy := plan.Sestav(s)

		schvaleny, err := nactiPlan(ctx, tx, pacientID, "schvaleny")
		if err != nil {
			return err
		}
		koncept, err := nactiPlan(ctx, tx, pacientID, "koncept")
		if err != nil {
			return err
		}
		vyrad := func() error {
			if koncept == nil {
				return nil
			}
			_, err := tx.Exec(ctx, `update plan set stav = 'nahrazeny' where id = $1`, koncept.ID)
			return err
		}

		switch {
		// First, so a concept made only for new child texts (KonceptProDite,
		// same sentences as the approved plan) survives a recomputation.
		case koncept != nil && plan.Stejne(koncept.puvodni(), novy.Vety):
			res = Prepocet{Vysledek: "koncept_beze_zmeny", PlanID: koncept.ID}
			return nil
		case schvaleny != nil && plan.Stejne(schvaleny.puvodni(), novy.Vety):
			// Back to (or still at) what the nurse approved: a pending concept is obsolete.
			res = Prepocet{Vysledek: "beze_zmeny", PlanID: schvaleny.ID}
			return vyrad()
		}
		if err := vyrad(); err != nil {
			return err
		}

		vety := novy.Vety
		var predchozi *string
		if schvaleny != nil {
			predchozi = &schvaleny.ID
			zmeny := plan.Porovnej(schvaleny.puvodni(), novy.Vety)
			res.Zmen = len(zmeny)
			vety = append(zmeny, vety...)
		}
		if err := tx.QueryRow(ctx, `
			insert into plan (pacient_id, karta_verze_id, sim_cas, stav, predchozi_id)
			values ($1, $2, $3, 'koncept', $4) returning id::text`,
			pacientID, n.KartaVerzeID, n.SimCas, predchozi).Scan(&res.PlanID); err != nil {
			return err
		}
		for i, v := range vety {
			if _, err := tx.Exec(ctx, `
				insert into plan_veta (plan_id, oblast, poradi, stav, text, text_puvodni, jednodussi, zdroje, klic, cas, od, "do", nazev, duvod, lek)
				values ($1, $2, $3, nullif($4, ''), $5, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
				res.PlanID, v.Oblast, i+1, v.Stav, v.Text, v.Jednodussi, v.Zdroje, v.Klic, v.Cas, v.Od, v.Do, v.Nazev, v.Duvod, v.Lek); err != nil {
				return err
			}
		}
		res.Vysledek = "novy_koncept"
		return audit(ctx, tx, pacientID, kdo, "novy_koncept", map[string]any{"plan": res.PlanID, "zmen": res.Zmen, "sim_cas": n.SimCas})
	})
	return res, err
}

// Schval approves a concept: the previous approved plan becomes nahrazeny
// first (one approved plan per patient), then the concept becomes schvaleny.
func (u *Uloziste) Schval(ctx context.Context, planID, schvalil string) (pacientID string, err error) {
	if strings.TrimSpace(schvalil) == "" {
		return "", &ChybaVstupu{"schvalil is required"}
	}
	if err := platneID(planID); err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `select pacient_id::text from plan where id = $1`, planID).Scan(&pacientID); errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		} else if err != nil {
			return err
		}
		// Same lock order as Prepocitej: patient first, then plans.
		if _, err := tx.Exec(ctx, `select 1 from pacient where id = $1 for update`, pacientID); err != nil {
			return err
		}
		var stavPlanu string
		if err := tx.QueryRow(ctx, `select stav from plan where id = $1`, planID).Scan(&stavPlanu); err != nil {
			return err
		}
		if stavPlanu != "koncept" {
			return fmt.Errorf("%w: plan is %s, only a koncept can be approved", ErrKonflikt, stavPlanu)
		}
		if _, err := tx.Exec(ctx, `update plan set stav = 'nahrazeny' where pacient_id = $1 and stav = 'schvaleny'`, pacientID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update plan set stav = 'schvaleny', schvalil = $2, schvaleno_at = now() where id = $1`, planID, schvalil); err != nil {
			return err
		}
		// Open "nerozumi" alerts point at a sentence of the old plan, which the
		// patient can no longer react to. Move them to the same sentence (klic)
		// of the new plan, so "Rozumím" there closes them; close the ones whose
		// sentence is gone from the plan.
		if _, err := tx.Exec(ctx, `
			update upozorneni a set plan_veta_id = n.id
			from plan_veta s, plan_veta n
			where a.pacient_id = $1 and a.typ = 'nerozumi' and a.vyrizeno_at is null
			  and s.id = a.plan_veta_id and s.plan_id <> $2
			  and n.plan_id = $2 and n.klic = s.klic`, pacientID, planID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			update upozorneni a set vyrizeno_at = now(), vyridil = 'plán se změnil'
			from plan_veta s
			where a.pacient_id = $1 and a.typ = 'nerozumi' and a.vyrizeno_at is null
			  and s.id = a.plan_veta_id and s.plan_id <> $2`, pacientID, planID); err != nil {
			return err
		}
		return audit(ctx, tx, pacientID, schvalil, "schvaleni", map[string]any{"plan": planID})
	})
	return pacientID, err
}

// UpravVetu changes the text of a sentence in a concept. text_puvodni and
// zdroje stay, so the source stays traceable.
func (u *Uloziste) UpravVetu(ctx context.Context, vetaID, text, kdo string) (pacientID string, err error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", &ChybaVstupu{"text is required"}
	}
	if err := platneID(vetaID); err != nil {
		return "", err
	}
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		var stavPlanu, puvodni string
		var v plan.Veta
		err := tx.QueryRow(ctx, `
			select p.pacient_id::text, p.stav, v.text, v.cas, v.od, v."do", v.nazev, v.duvod, v.lek
			from plan_veta v join plan p on p.id = v.plan_id
			where v.id = $1 for update of p, v`, vetaID).Scan(&pacientID, &stavPlanu, &puvodni, &v.Cas, &v.Od, &v.Do, &v.Nazev, &v.Duvod, &v.Lek)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		}
		if err != nil {
			return err
		}
		if stavPlanu != "koncept" {
			return fmt.Errorf("%w: plan is %s, only sentences of a koncept can be edited", ErrKonflikt, stavPlanu)
		}
		// The simpler variants were derived from the generated text and could
		// contradict the edit; without them "Nerozumím" escalates to the nurse.
		// The child text is made again from the edited text (detsky_stav null).
		// Structured fields (times, card texts) stay only while the text still
		// states them, so the tablet never shows anything the nurse edited out.
		v.Text = text
		plan.OrizniPodleTextu(&v)
		if _, err := tx.Exec(ctx, `
			update plan_veta set text = $2, jednodussi = '{}', cas = $3, od = $4, "do" = $5, nazev = $6, duvod = $7, lek = $8,
			       text_detsky = null, jednodussi_detske = '{}', detsky_stav = null, detsky_profil = null
			where id = $1`, vetaID, text, v.Cas, v.Od, v.Do, v.Nazev, v.Duvod, v.Lek); err != nil {
			return err
		}
		return audit(ctx, tx, pacientID, kdo, "uprava_vety", map[string]any{"veta": vetaID, "pred": puvodni, "po": text})
	})
	return pacientID, err
}

type PacientskaVeta struct {
	ID         string        `json:"id,omitempty"`
	Oblast     plan.Oblast   `json:"oblast"`
	Stav       plan.StavVety `json:"stav,omitempty"`
	Text       string        `json:"text"`
	Jednodussi []string      `json:"jednodussi"`
	Cas        *time.Time    `json:"cas"`
	Od         *time.Time    `json:"od"`
	Do         *time.Time    `json:"do"`
	Kdy        *time.Time    `json:"kdy"`
	Zdroje     []string      `json:"zdroje"`
	Nazev      *string       `json:"nazev"`
	Duvod      *string       `json:"duvod"`
	Lek        *plan.Lek     `json:"lek"`
	// So the tablet can restore its state after a reload.
	Reakce    *string `json:"reakce,omitempty"`
	Nerozumim int     `json:"nerozumim"`
	// Vzato: null = nothing to tick off; true/false = medication taken today or not.
	Vzato *bool `json:"vzato"`
}

type PacientskyPlan struct {
	// MeniSe: a newer concept waits for approval.
	MeniSe      bool       `json:"meni_se"`
	Upozorneni  string     `json:"upozorneni,omitempty"`
	SchvalenoAt *time.Time `json:"schvaleno_at"`
	// SimCas is the patient's "now" (as GET /api/pacient), so a time move
	// that leaves the plan unchanged still reaches the tablet with the plan.
	SimCas time.Time `json:"sim_cas"`
	// Dalsi is the id of the sentence about the next event with a confirmed
	// time after the patient's current time ("Další vás čeká"). Nil when there
	// is none or while the plan is changing.
	Dalsi *string `json:"dalsi"`
	// Dite: the tablet shows the child mode (mascot, simpler UI); texts are
	// the approved child texts where there are some. Nil for adults.
	Dite  *Dite            `json:"dite"`
	Vety  []PacientskaVeta `json:"vety"`
}

const (
	textMeniSe      = "Váš plán se mění, zeptejte se sestry."
	textPripravujem = "Plán dne pro Vás zatím připravujeme. Zeptejte se sestry."
	textJidloSestra = "Zeptejte se sestry, co teď smíte jíst a pít."
)

// PlanProPacienta is what the patient sees: the last approved plan only. While
// a newer concept waits, food and drink fall back to "ask the nurse" so an
// outdated fasting state is never shown (#13).
func (u *Uloziste) PlanProPacienta(ctx context.Context, pacientID string) (*PacientskyPlan, error) {
	koncept, schvaleny, err := u.Plany(ctx, pacientID)
	if err != nil {
		return nil, err
	}
	var ted time.Time
	if err := u.pool.QueryRow(ctx, `select sim_cas from pacient where id = $1`, pacientID).Scan(&ted); err != nil {
		return nil, err
	}
	dite, err := nactiDite(ctx, u.pool, pacientID)
	if err != nil {
		return nil, err
	}
	tMeniSe, tPripravujem, tJidloSestra := textMeniSe, textPripravujem, textJidloSestra
	if dite.Je {
		tMeniSe, tPripravujem, tJidloSestra = textMeniSeDite, textPripravujemDite, textJidloSestraDite
	} else {
		dite = nil
	}
	// Backend's own safety sentence: no card record behind it, hence no id and no sources.
	jidloSestra := PacientskaVeta{Oblast: plan.JidloPiti, Stav: plan.ZeptatSe, Text: tJidloSestra, Jednodussi: []string{}, Zdroje: []string{}}
	out := &PacientskyPlan{MeniSe: koncept != nil, SimCas: ted, Dite: dite, Vety: []PacientskaVeta{}}
	if schvaleny == nil {
		out.Upozorneni = tPripravujem
		out.Vety = append(out.Vety, jidloSestra)
		return out, nil
	}
	out.SchvalenoAt = schvaleny.SchvalenoAt
	if out.MeniSe {
		out.Upozorneni = tMeniSe
	}
	var dalsiCas time.Time
	jidloHotovo := false
	for _, v := range schvaleny.Vety {
		if !out.MeniSe && v.Cas != nil && v.Cas.After(ted) && (out.Dalsi == nil || v.Cas.Before(dalsiCas)) {
			id := v.ID
			out.Dalsi, dalsiCas = &id, *v.Cas
		}
		if out.MeniSe && v.Oblast == plan.JidloPiti {
			if !jidloHotovo {
				out.Vety = append(out.Vety, jidloSestra)
				jidloHotovo = true
			}
			continue
		}
		veta, jednodussi := v.Veta, v.Jednodussi
		// Only an approved child text; otherwise the original approved text.
		// Times and card texts stay only where the child text states them, so
		// the tablet shows nothing next to it that the child text left out
		// (e.g. „Odběr krve“ for a child afraid of blood).
		if dite != nil && v.TextDetsky != nil {
			veta.Text, jednodussi = *v.TextDetsky, v.JednodussiDetske
			if veta.Lek != nil {
				l := *veta.Lek
				veta.Lek = &l
			}
			plan.OrizniPodleTextu(&veta)
		}
		out.Vety = append(out.Vety, PacientskaVeta{ID: v.ID, Oblast: v.Oblast, Stav: v.Stav, Text: veta.Text,
			Jednodussi: jednodussi, Cas: veta.Cas, Od: veta.Od, Do: veta.Do, Kdy: v.Kdy, Zdroje: v.Zdroje, Nazev: veta.Nazev, Duvod: veta.Duvod, Lek: veta.Lek,
			Reakce: v.Reakce, Nerozumim: v.Nerozumim, Vzato: v.Vzato})
	}
	return out, nil
}
