package uloziste

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Passkeys of a tablet (frontend #46): pairing is finished only once the
// tablet registered a passkey or, when it cannot, set a PIN.

// UlozPasskeyVolby keeps the running registration (webauthn.SessionData as
// JSON) on the session until the tablet sends the created key. A new call
// replaces an unfinished one.
func (u *Uloziste) UlozPasskeyVolby(ctx context.Context, s *Session, data []byte) error {
	_, err := u.pool.Exec(ctx, `update session set passkey_volby = $2 where token_hash = $1`, s.hash, data)
	return err
}

// PouzijPasskeyVolby returns the running registration and clears it, so each
// challenge can be answered once. ErrNenalezen when none is running.
func (u *Uloziste) PouzijPasskeyVolby(ctx context.Context, s *Session) ([]byte, error) {
	var data []byte
	err := u.pool.QueryRow(ctx, `
		update session n set passkey_volby = null
		from (select token_hash, passkey_volby from session where token_hash = $1 for update) o
		where n.token_hash = o.token_hash and o.passkey_volby is not null
		returning o.passkey_volby`, s.hash).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNenalezen
	}
	return data, err
}

// Passkeys returns the stored credentials (webauthn.Credential as JSON)
// registered from this tablet.
func (u *Uloziste) Passkeys(ctx context.Context, s *Session) ([][]byte, error) {
	rows, err := u.pool.Query(ctx, `select data from passkey where session_hash = $1 order by vytvoreno_at`, s.hash)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[[]byte])
}

// UlozPasskey stores a verified credential. A credential ID that is already
// stored is a conflict.
func (u *Uloziste) UlozPasskey(ctx context.Context, s *Session, credID, data []byte) error {
	err := pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			insert into passkey (id, session_hash, pacient_id, data) values ($1, $2, $3, $4)`,
			credID, s.hash, s.PacientID, data); err != nil {
			return err
		}
		return audit(ctx, tx, s.PacientID, "", "passkey", map[string]any{})
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return fmt.Errorf("%w: passkey is already registered", ErrKonflikt)
	}
	if err == nil {
		s.Passkey = true
	}
	return err
}

// NastavPin stores the PIN hash. The PIN is set once, like a passkey;
// a second attempt is a conflict.
func (u *Uloziste) NastavPin(ctx context.Context, s *Session, pinHash string) error {
	err := pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `update session set pin_hash = $2 where token_hash = $1 and pin_hash is null`, s.hash, pinHash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: PIN is already set", ErrKonflikt)
		}
		return audit(ctx, tx, s.PacientID, "", "pin", map[string]any{})
	})
	if err == nil {
		s.Pin = true
	}
	return err
}

// Unlocking the tablet when the app is opened again: the patient confirms with
// the passkey or the PIN set at pairing. The running sign-in (challenge) is
// kept in passkey_volby like a registration, and used once.

// AktualizujPasskey stores the credential again after a sign-in (sign counter, flags).
func (u *Uloziste) AktualizujPasskey(ctx context.Context, s *Session, credID, data []byte) error {
	_, err := u.pool.Exec(ctx, `update passkey set data = $3 where id = $1 and session_hash = $2`, credID, s.hash, data)
	return err
}

// MaxPinChyb wrong PINs in a row revoke the session: 4 digits are 10 000
// guesses, so the tablet then needs a new code from the nurse.
const MaxPinChyb = 5

// PokusPin reserves one PIN attempt before the PIN is checked, so parallel
// guesses cannot get around the limit. It returns the stored hash and how
// many attempts are left after this one. A session that used up its attempts
// is revoked here and gets ErrZablokovano.
func (u *Uloziste) PokusPin(ctx context.Context, s *Session) (pinHash string, zbyva int, err error) {
	err = pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error {
		var n int
		var h *string
		err := tx.QueryRow(ctx, `
			update session set pin_chyby = pin_chyby + 1
			where token_hash = $1 and zruseno_at is null
			returning pin_chyby, pin_hash`, s.hash).Scan(&n, &h)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNenalezen
		}
		if err != nil {
			return err
		}
		if h == nil {
			return fmt.Errorf("%w: this tablet has no PIN", ErrKonflikt)
		}
		if n > MaxPinChyb {
			if err := zablokuj(ctx, tx, s); err != nil {
				return err
			}
			return ErrZablokovano
		}
		pinHash, zbyva = *h, MaxPinChyb-n
		return nil
	})
	return pinHash, zbyva, err
}

// PinSedi clears the wrong attempts after a correct PIN.
func (u *Uloziste) PinSedi(ctx context.Context, s *Session) error {
	_, err := u.pool.Exec(ctx, `update session set pin_chyby = 0 where token_hash = $1`, s.hash)
	return err
}

// Zablokuj revokes the session after its last wrong PIN.
func (u *Uloziste) Zablokuj(ctx context.Context, s *Session) error {
	return pgx.BeginFunc(ctx, u.pool, func(tx pgx.Tx) error { return zablokuj(ctx, tx, s) })
}

func zablokuj(ctx context.Context, q querier, s *Session) error {
	if _, err := q.Exec(ctx, `update session set zruseno_at = now() where token_hash = $1 and zruseno_at is null`, s.hash); err != nil {
		return err
	}
	return audit(ctx, q, s.PacientID, "", "zruseni_parovani", map[string]any{"session": 1, "duvod": "spatny_pin"})
}
