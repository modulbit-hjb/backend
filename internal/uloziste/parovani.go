package uloziste

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/modulbit-hjb/backend/internal/karta"
)

const PlatnostKodu = 30 * time.Minute

var ErrNeplatnyKod = errors.New("invalid, expired or used pairing code")

// NovyKod creates a one-time 6-digit pairing code for the patient. Earlier
// unused codes of this patient stop working; expired ones of anyone are deleted.
func (u *Uloziste) NovyKod(ctx context.Context, pacientID, kdo string) (kod string, platiDo time.Time, err error) {
	if err := platneID(pacientID); err != nil {
		return "", time.Time{}, err
	}
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		var archivovan *time.Time
		if err := tx.QueryRow(ctx, `select archivovan_at from pacient where id = $1 for update`, pacientID).Scan(&archivovan); errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		} else if err != nil {
			return err
		}
		if archivovan != nil {
			return fmt.Errorf("%w: patient is archived", ErrKonflikt)
		}
		if _, err := tx.Exec(ctx, `
			delete from parovaci_kod where pouzit_at is null and (plati_do < now() or pacient_id = $1)`, pacientID); err != nil {
			return err
		}
		// An active code must be unique (partial unique index); retry on collision.
		for range 10 {
			if kod, err = sestCislic(); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `savepoint kod`)
			if err != nil {
				return err
			}
			err = tx.QueryRow(ctx, `
				insert into parovaci_kod (kod, pacient_id, plati_do) values ($1, $2, now() + make_interval(secs => $3))
				returning plati_do`, kod, pacientID, PlatnostKodu.Seconds()).Scan(&platiDo)
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				if _, err := tx.Exec(ctx, `rollback to savepoint kod`); err != nil {
					return err
				}
				continue
			}
			if err != nil {
				return err
			}
			return audit(ctx, tx, pacientID, kdo, "parovaci_kod", map[string]any{"plati_do": platiDo})
		}
		return errors.New("could not find a free pairing code")
	})
	return kod, platiDo, err
}

func sestCislic() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// Sparuj redeems a pairing code and returns a new session token. Only the
// token's hash is stored.
func (u *Uloziste) Sparuj(ctx context.Context, kod string) (token, pacientID string, err error) {
	if len(kod) != 6 {
		return "", "", ErrNeplatnyKod
	}
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		var kodID string
		err := tx.QueryRow(ctx, `
			select k.id::text, k.pacient_id::text from parovaci_kod k join pacient p on p.id = k.pacient_id
			where k.kod = $1 and k.pouzit_at is null and k.plati_do > now() and p.archivovan_at is null
			for update of k`, kod).Scan(&kodID, &pacientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNeplatnyKod
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update parovaci_kod set pouzit_at = now() where id = $1`, kodID); err != nil {
			return err
		}
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		token = base64.RawURLEncoding.EncodeToString(b)
		if _, err := tx.Exec(ctx, `insert into session (token_hash, pacient_id) values ($1, $2)`, hashTokenu(token), pacientID); err != nil {
			return err
		}
		return audit(ctx, tx, pacientID, "", "sparovani", map[string]any{})
	})
	return token, pacientID, err
}

func hashTokenu(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// Session is a valid tablet session (not revoked, patient not archived).
type Session struct {
	PacientID string
	Passkey   bool // at least one passkey registered from this tablet
	Pin       bool // PIN set instead of a passkey
	hash      string
}

// Zabezpecena: the tablet finished pairing with a passkey or a PIN (#46).
func (s *Session) Zabezpecena() bool { return s.Passkey || s.Pin }

// PacientZTokenu returns the session of a valid token: not revoked and the
// patient not archived.
func (u *Uloziste) PacientZTokenu(ctx context.Context, token string) (*Session, error) {
	if token == "" {
		return nil, ErrNenalezen
	}
	s := Session{hash: hashTokenu(token)}
	err := u.pool.QueryRow(ctx, `
		select s.pacient_id::text, s.pin_hash is not null, exists(select 1 from passkey k where k.session_hash = s.token_hash)
		from session s join pacient p on p.id = s.pacient_id
		where s.token_hash = $1 and s.zruseno_at is null and p.archivovan_at is null`, s.hash).Scan(&s.PacientID, &s.Pin, &s.Passkey)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNenalezen
	}
	if err != nil {
		return nil, err
	}
	// Last seen, at most once a minute so polling tablets don't write on every request.
	_, err = u.pool.Exec(ctx, `
		update session set naposledy_at = now()
		where token_hash = $1 and (naposledy_at is null or naposledy_at < now() - interval '1 minute')`, s.hash)
	return &s, err
}

// ZrusParovani unpairs all tablets of the patient and drops unused codes.
func (u *Uloziste) ZrusParovani(ctx context.Context, pacientID, kdo string) (int64, error) {
	if err := platneID(pacientID); err != nil {
		return 0, err
	}
	var n int64
	err := pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		if err := u.existuje(ctx, tx, pacientID); err != nil {
			return err
		}
		var err error
		if n, err = zrusParovani(ctx, tx, pacientID); err != nil {
			return err
		}
		return audit(ctx, tx, pacientID, kdo, "zruseni_parovani", map[string]any{"session": n})
	})
	return n, err
}

func zrusParovani(ctx context.Context, q querier, pacientID string) (int64, error) {
	tag, err := q.Exec(ctx, `update session set zruseno_at = now() where pacient_id = $1 and zruseno_at is null`, pacientID)
	if err != nil {
		return 0, err
	}
	if _, err := q.Exec(ctx, `delete from parovaci_kod where pacient_id = $1 and pouzit_at is null`, pacientID); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (u *Uloziste) existuje(ctx context.Context, q querier, id string) error {
	var exists bool
	if err := q.QueryRow(ctx, `select exists(select 1 from pacient where id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNenalezen
	}
	return nil
}

type InfoPacienta struct {
	KartaID string    `json:"karta_id"`
	Jmeno   string    `json:"jmeno"`
	Pokoj   *string   `json:"pokoj"`
	SimCas  time.Time `json:"sim_cas"`
	// How the tablet should look for this patient by default (big text, slower
	// voice), from the card at sim_cas; null when the card gives no reason.
	VychoziNastaveni *karta.VychoziNastaveni `json:"vychozi_nastaveni"`
	// Dite: the tablet switches to the child mode; nil for adults.
	Dite *Dite `json:"dite"`
}

func (u *Uloziste) Info(ctx context.Context, pacientID string) (*InfoPacienta, error) {
	var i InfoPacienta
	err := u.pool.QueryRow(ctx, `select karta_id, jmeno, pokoj, sim_cas from pacient where id = $1`, pacientID).
		Scan(&i.KartaID, &i.Jmeno, &i.Pokoj, &i.SimCas)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNenalezen
	}
	if err != nil {
		return nil, err
	}
	if d, err := nactiDite(ctx, u.pool, pacientID); err != nil {
		return nil, err
	} else if d.Je {
		i.Dite = d
	}
	// Default settings are a convenience: if the card cannot be loaded the
	// tablet still gets its name and time and keeps its current look.
	if k, simCas, err := u.NactiPacienta(ctx, pacientID); err != nil {
		log.Printf("default settings %s: %v", pacientID, err)
	} else {
		i.VychoziNastaveni = karta.Nastaveni(k.Pacient, simCas)
	}
	return &i, nil
}
