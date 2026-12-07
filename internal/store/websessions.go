package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Lifetimes of web page sign-ins.
const (
	// LoginTokenTTL is how long a login link from the bot can be used (once).
	LoginTokenTTL = 15 * time.Minute
	// SessionTTL is how long a web page sign-in lasts.
	SessionTTL = 30 * 24 * time.Hour
)

const webSessionsTable = `
-- Web page sign-ins: one-time login links (kind 'login') and the sessions they
-- open (kind 'session'). Only SHA-256 hashes of the tokens are stored.
CREATE TABLE IF NOT EXISTS web_sessions (
	token_hash TEXT PRIMARY KEY,
	kind       TEXT NOT NULL CHECK (kind IN ('login', 'session')),
	user_id    TEXT NOT NULL,
	expires_at INTEGER NOT NULL
);
`

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CreateLoginToken returns a one-time token that signs userID in to the web
// page within LoginTokenTTL.
func (s *Store) CreateLoginToken(ctx context.Context, userID string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO web_sessions (token_hash, kind, user_id, expires_at) VALUES ($1, 'login', $2, $3)`,
		hashToken(token), userID, time.Now().Add(LoginTokenTTL).Unix())
	return token, err
}

// ErrInvalidToken means a login token or session is unknown, used or expired.
var ErrInvalidToken = errors.New("invalid or expired token")

// RedeemLoginToken uses up a login token and opens a session for its user,
// returning the session token and the user.
func (s *Store) RedeemLoginToken(ctx context.Context, token string) (session, userID string, err error) {
	session, err = newToken()
	if err != nil {
		return "", "", err
	}
	err = s.DB.DoTxn(ctx, nil, func(ctx context.Context) error {
		err := s.DB.QueryRow(ctx, `DELETE FROM web_sessions WHERE token_hash = $1 AND kind = 'login' AND expires_at > $2 RETURNING user_id`,
			hashToken(token), time.Now().Unix()).Scan(&userID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidToken
		} else if err != nil {
			return err
		}
		_, err = s.DB.Exec(ctx, `INSERT INTO web_sessions (token_hash, kind, user_id, expires_at) VALUES ($1, 'session', $2, $3)`,
			hashToken(session), userID, time.Now().Add(SessionTTL).Unix())
		return err
	})
	if err != nil {
		return "", "", err
	}
	return session, userID, nil
}

// SessionUser returns the user signed in with a session token.
func (s *Store) SessionUser(ctx context.Context, session string) (string, error) {
	var userID string
	err := s.DB.QueryRow(ctx, `SELECT user_id FROM web_sessions WHERE token_hash = $1 AND kind = 'session' AND expires_at > $2`,
		hashToken(session), time.Now().Unix()).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrInvalidToken
	}
	return userID, err
}

// EndSession signs a session out.
func (s *Store) EndSession(ctx context.Context, session string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM web_sessions WHERE token_hash = $1 AND kind = 'session'`, hashToken(session))
	return err
}

// Edit replaces the games, kind, platforms and extra text of the entry stored
// for e.RepoURL with e's, keeping when and by whom it was added. It returns the
// entry as it was before, or ErrNotFound when the repo isn't in the list.
func (s *Store) Edit(ctx context.Context, e Entry, by string) (*Entry, error) {
	games := NormalizeGames(e.Games)
	if len(games) == 0 {
		return nil, fmt.Errorf("entry for %s has no game", e.RepoURL)
	}
	if len(e.OSes) == 0 {
		return nil, fmt.Errorf("entry for %s has no platform", e.RepoURL)
	}
	var before *Entry
	err := s.DB.DoTxn(ctx, nil, func(ctx context.Context) error {
		existing, err := s.query(ctx, `WHERE repo_url = $1`, e.RepoURL)
		if err != nil {
			return err
		}
		if len(existing) == 0 {
			return ErrNotFound
		}
		before = &existing[0]
		var addedBy string
		var addedAt int64
		if err := s.DB.QueryRow(ctx, `SELECT added_by, added_at FROM recomps WHERE repo_url = $1 ORDER BY id LIMIT 1`,
			e.RepoURL).Scan(&addedBy, &addedAt); err != nil {
			return err
		}
		if _, err := s.DB.Exec(ctx, `DELETE FROM recomps WHERE repo_url = $1`, e.RepoURL); err != nil {
			return err
		}
		var oses []string
		for _, os := range e.OSes {
			if !slices.Contains(oses, os) {
				oses = append(oses, os)
			}
		}
		for _, g := range games {
			for _, os := range oses {
				if _, err := s.DB.Exec(ctx, `
					INSERT INTO recomps (repo_url, game, original_system, kind, os, added_by, added_at)
					VALUES ($1, $2, $3, $4, $5, $6, $7)`,
					e.RepoURL, g.Game, g.OriginalSystem, e.Kind, os, addedBy, addedAt); err != nil {
					return err
				}
			}
		}
		if e.Extra == before.Extra {
			return nil
		}
		return s.SetExtra(ctx, e.RepoURL, e.Extra, by)
	})
	if err != nil {
		return nil, err
	}
	return before, nil
}

// MaxExtraLen caps the extra text stored per repository.
const MaxExtraLen = 4000

// ErrNotFound means the repo isn't in the list.
var ErrNotFound = errors.New("not in the list")
