package store

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestWebSessions(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	token, err := s.CreateLoginToken(ctx, "@mod:x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionUser(ctx, token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("a login token works as a session: %v", err)
	}
	session, user, err := s.RedeemLoginToken(ctx, token)
	if err != nil || user != "@mod:x" {
		t.Fatalf("RedeemLoginToken = %q, %v", user, err)
	}
	if _, _, err := s.RedeemLoginToken(ctx, token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("a login token worked twice: %v", err)
	}
	if u, err := s.SessionUser(ctx, session); err != nil || u != "@mod:x" {
		t.Errorf("SessionUser = %q, %v", u, err)
	}
	if _, _, err := s.RedeemLoginToken(ctx, session); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("a session works as a login token: %v", err)
	}
	if err := s.EndSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionUser(ctx, session); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("session still valid after sign-out: %v", err)
	}
	if _, err := s.PurgeExpired(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestEdit(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	e := Entry{RepoURL: "https://github.com/a/b", Games: []GameRef{{Game: "Zelda", OriginalSystem: "N64"}}, Kind: KindRecomp, OSes: []string{"windows", "linux"}}
	if err := s.Add(ctx, e, "@adder:x"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetExtra(ctx, e.RepoURL, "old notes", "@adder:x"); err != nil {
		t.Fatal(err)
	}
	edited := Entry{RepoURL: e.RepoURL, Games: []GameRef{{Game: "Zelda OoT", OriginalSystem: "Nintendo 64"}, {Game: "Zelda MM", OriginalSystem: "Nintendo 64"}},
		Kind: KindDecomp, OSes: []string{"macos"}, Extra: "new notes"}
	before, err := s.Edit(ctx, edited, "@mod:x")
	if err != nil {
		t.Fatal(err)
	}
	if before.Games[0].Game != "Zelda" || before.Extra != "old notes" {
		t.Errorf("before = %+v", before)
	}
	got, _ := s.GetByRepo(ctx, e.RepoURL)
	if got.Kind != KindDecomp || len(got.Games) != 2 || got.Games[1].Game != "Zelda MM" || !slices.Equal(got.OSes, []string{"macos"}) || got.Extra != "new notes" {
		t.Errorf("after = %+v", got)
	}
	var addedBy string
	if err := s.DB.QueryRow(ctx, `SELECT DISTINCT added_by FROM recomps WHERE repo_url = $1`, e.RepoURL).Scan(&addedBy); err != nil || addedBy != "@adder:x" {
		t.Errorf("added_by = %q, %v", addedBy, err)
	}

	// Clearing the extra text.
	edited.Extra = ""
	if _, err := s.Edit(ctx, edited, "@mod:x"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetByRepo(ctx, e.RepoURL); got.Extra != "" {
		t.Errorf("extra = %q", got.Extra)
	}

	if _, err := s.Edit(ctx, Entry{RepoURL: "https://github.com/no/pe", Games: e.Games, Kind: KindRecomp, OSes: []string{"linux"}}, "@mod:x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("editing a missing repo: %v", err)
	}
	if _, err := s.Edit(ctx, Entry{RepoURL: e.RepoURL, Games: e.Games, Kind: KindRecomp}, "@mod:x"); err == nil {
		t.Error("an entry without platforms was saved")
	}
}
