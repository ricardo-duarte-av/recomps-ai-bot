package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
)

func TestStore(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	e := Entry{RepoURL: "https://github.com/pret/pokeemerald", Games: []GameRef{{Game: "Pokémon Emerald", OriginalSystem: "Game Boy Advance"}}, Kind: "decomp", OSes: []string{"windows", "linux", "macos"}}
	if err := s.Add(ctx, e, "@mod:x"); err != nil {
		t.Fatal(err)
	}
	// Re-adding is idempotent.
	if err := s.Add(ctx, e, "@mod:x"); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetByRepo(ctx, e.RepoURL)
	if err != nil || got == nil || !slices.Equal(got.OSes, e.OSes) {
		t.Fatalf("GetByRepo = %+v, %v", got, err)
	}
	found, err := s.SearchGames(ctx, "emerald")
	if err != nil || len(found) != 1 {
		t.Fatalf("SearchGames = %+v, %v", found, err)
	}
	games, _ := s.Games(ctx)
	if len(games) != 1 {
		t.Fatalf("Games = %v", games)
	}
	tk := Entry{RepoURL: "https://github.com/N64Recomp/N64Recomp", Games: []GameRef{{OriginalSystem: "Nintendo 64"}}, Kind: KindToolkit, OSes: []string{"linux"}}
	if err := s.Add(ctx, tk, "@mod:x"); err != nil {
		t.Fatal(err)
	}
	games, _ = s.Games(ctx)
	if want := []string{"(toolkit) | Nintendo 64", "Pokémon Emerald | Game Boy Advance"}; !slices.Equal(games, want) {
		t.Fatalf("Games with a toolkit = %v, want %v", games, want)
	}
	if _, err := s.Remove(ctx, tk.RepoURL, nil); err != nil {
		t.Fatal(err)
	}

	p := Pending{EventID: "$ev", RoomID: "!r", Action: "remove", Entry: *got, RequestedBy: "@mod:x"}
	if err := s.SavePending(ctx, p); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.HasPending(ctx, "$ev"); !ok {
		t.Fatal("expected pending")
	}
	taken, err := s.TakePending(ctx, "$ev")
	if err != nil || taken == nil || !SameGames(taken.Entry.Games, e.Games) {
		t.Fatalf("TakePending = %+v, %v", taken, err)
	}
	if again, _ := s.TakePending(ctx, "$ev"); again != nil {
		t.Fatal("pending should be consumed")
	}

	n, err := s.Remove(ctx, e.RepoURL, nil)
	if err != nil || n != 3 {
		t.Fatalf("Remove = %d, %v", n, err)
	}
}

func TestExtra(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := Entry{RepoURL: "https://github.com/papand7/nightfire-recomp", Games: []GameRef{{Game: "007: Nightfire", OriginalSystem: "PlayStation 2"}}, Kind: "recomp", OSes: []string{"windows", "linux"}}
	if err := s.Add(ctx, e, "@mod:x"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetExtra(ctx, e.RepoURL, "File1: https://file1.com\nFile2: https://file2.com", "@mod:x"); err != nil {
		t.Fatal(err)
	}
	// Re-adding must keep the extra text.
	if err := s.Add(ctx, e, "@mod:x"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetByRepo(ctx, e.RepoURL)
	if got == nil || got.Extra != "File1: https://file1.com\nFile2: https://file2.com" || len(got.OSes) != 2 {
		t.Fatalf("GetByRepo = %+v", got)
	}
	// Removing one platform keeps it; removing the last drops it.
	s.Remove(ctx, e.RepoURL, []string{"linux"})
	if got, _ := s.GetByRepo(ctx, e.RepoURL); got == nil || got.Extra == "" {
		t.Fatalf("extra lost after partial remove: %+v", got)
	}
	s.Remove(ctx, e.RepoURL, []string{"windows"})
	var n int
	s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM recomp_extras`).Scan(&n)
	if n != 0 {
		t.Fatal("extra should be deleted with the last platform")
	}
	// Clearing.
	s.Add(ctx, e, "@mod:x")
	s.SetExtra(ctx, e.RepoURL, "x", "@mod:x")
	s.SetExtra(ctx, e.RepoURL, "", "@mod:x")
	if got, _ := s.GetByRepo(ctx, e.RepoURL); got.Extra != "" {
		t.Fatalf("not cleared: %q", got.Extra)
	}
}

func TestOriginalSystemsAreNormalized(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(ctx, Entry{RepoURL: "https://a", Games: []GameRef{{Game: "A", OriginalSystem: "PS5"}}, Kind: "recomp", OSes: []string{"windows"}}, "@mod:x"); err != nil {
		t.Fatal(err)
	}
	// A row stored before normalization existed is fixed when the store opens.
	if _, err := s.DB.Exec(ctx, `INSERT INTO recomps (repo_url, game, original_system, kind, os, added_by, added_at)
		VALUES ('https://b', 'B', 'Switch2', 'recomp', 'linux', '@mod:x', 0)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for url, want := range map[string]string{"https://a": "PlayStation 5", "https://b": "Nintendo Switch 2"} {
		if e, err := s.GetByRepo(ctx, url); err != nil || e == nil || e.Primary().OriginalSystem != want {
			t.Errorf("GetByRepo(%s) = %+v, %v; want system %q", url, e, err, want)
		}
	}
}

func TestAddIfAbsent(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	mod := Entry{RepoURL: "https://github.com/x/a", Games: []GameRef{{Game: "Real Game", OriginalSystem: "PS2"}}, Kind: "decomp", OSes: []string{"linux"}}
	auto := Entry{RepoURL: mod.RepoURL, Games: []GameRef{{Game: "AI Guess", OriginalSystem: "PS2"}}, Kind: "recomp", OSes: []string{"windows"}}
	if added, err := s.AddIfAbsent(ctx, mod, "@poster:x"); err != nil || !added {
		t.Fatalf("first AddIfAbsent = %v, %v", added, err)
	}
	// A repo that's already listed is left exactly as it is.
	if added, err := s.AddIfAbsent(ctx, auto, "@poster:x"); err != nil || added {
		t.Fatalf("second AddIfAbsent = %v, %v", added, err)
	}
	got, err := s.GetByRepo(ctx, mod.RepoURL)
	if err != nil || got == nil || got.Primary().Game != "Real Game" || got.Kind != "decomp" || !slices.Equal(got.OSes, []string{"linux"}) {
		t.Fatalf("GetByRepo = %+v, %v", got, err)
	}
}

// TestMultiGame stores a repository that ports several games and checks it
// stays one entry with all its games, found by any of them.
func TestMultiGame(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	url := "https://github.com/russian-doom/russian-doom"
	e := Entry{RepoURL: url, Kind: "recomp", OSes: []string{"windows", "linux"}, Games: []GameRef{
		{Game: "Doom", OriginalSystem: "MS-DOS"},
		{Game: "Heretic", OriginalSystem: "MS-DOS"},
		{Game: "Hexen: Beyond Heretic", OriginalSystem: "MS-DOS"},
		{Game: "heretic", OriginalSystem: "MS-DOS"}, // duplicate, dropped
	}}
	if err := s.Add(ctx, e, "@mod:x"); err != nil {
		t.Fatal(err)
	}
	other := Entry{RepoURL: "https://github.com/a/heretic", Games: []GameRef{{Game: "Heretic", OriginalSystem: "MS-DOS"}},
		Kind: "decomp", OSes: []string{"linux"}}
	if err := s.Add(ctx, other, "@mod:x"); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetByRepo(ctx, url)
	want := []GameRef{{"Doom", "MS-DOS"}, {"Heretic", "MS-DOS"}, {"Hexen: Beyond Heretic", "MS-DOS"}}
	if err != nil || got == nil || !slices.Equal(got.Games, want) || !slices.Equal(got.OSes, e.OSes) {
		t.Fatalf("GetByRepo = %+v, %v", got, err)
	}
	all, _ := s.All(ctx)
	if len(all) != 2 {
		t.Fatalf("All = %+v, want one entry per repo", all)
	}
	// Found by any of its games, and returned whole.
	found, _ := s.SearchGames(ctx, "hexen")
	if len(found) != 1 || len(found[0].Games) != 3 {
		t.Fatalf("SearchGames(hexen) = %+v", found)
	}
	found, _ = s.GetByGames(ctx, []string{"Heretic"})
	if len(found) != 2 {
		t.Fatalf("GetByGames(Heretic) = %+v", found)
	}
	games, _ := s.Games(ctx)
	if wantGames := []string{"Doom | MS-DOS", "Heretic | MS-DOS", "Hexen: Beyond Heretic | MS-DOS"}; !slices.Equal(games, wantGames) {
		t.Fatalf("Games = %v, want %v", games, wantGames)
	}

	// Re-adding with fewer games and another platform replaces the games and
	// keeps the platforms.
	e2 := Entry{RepoURL: url, Kind: "recomp", OSes: []string{"macos"}, Games: want[:2]}
	if err := s.Add(ctx, e2, "@mod:x"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetByRepo(ctx, url)
	if !slices.Equal(got.Games, want[:2]) || !slices.Equal(got.OSes, []string{"windows", "linux", "macos"}) {
		t.Fatalf("after re-add = %+v", got)
	}

	// Renaming a title into one the repo already has doesn't fail.
	if err := s.Add(ctx, e, "@mod:x"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RenameGame(ctx, "Hexen: Beyond Heretic", "Heretic", "MS-DOS"); err != nil {
		t.Fatalf("RenameGame into an existing title: %v", err)
	}
	got, _ = s.GetByRepo(ctx, url)
	if !slices.Equal(got.Games, want[:2]) {
		t.Fatalf("after rename = %+v", got.Games)
	}

	// Removing one game keeps the others and the extra text.
	s.SetExtra(ctx, url, "notes", "@mod:x")
	if n, err := s.RemoveGames(ctx, url, []GameRef{{Game: "doom", OriginalSystem: "MS-DOS"}}); err != nil || n != 3 {
		t.Fatalf("RemoveGames = %d, %v", n, err)
	}
	got, _ = s.GetByRepo(ctx, url)
	if got == nil || !slices.Equal(got.Games, []GameRef{{"Heretic", "MS-DOS"}}) || got.Extra != "notes" {
		t.Fatalf("after RemoveGames = %+v", got)
	}
	s.RemoveGames(ctx, url, []GameRef{{Game: "Heretic", OriginalSystem: "MS-DOS"}})
	if got, _ := s.GetByRepo(ctx, url); got != nil {
		t.Fatalf("entry should be gone with its last game: %+v", got)
	}
	var n int
	s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM recomp_extras`).Scan(&n)
	if n != 0 {
		t.Fatal("extra should be deleted with the last game")
	}
}

// TestEntryLegacyJSON decodes a payload saved before entries had several games.
func TestEntryLegacyJSON(t *testing.T) {
	var e Entry
	if err := json.Unmarshal([]byte(`{"repo_url":"https://x/y","game":"G","original_system":"S","kind":"recomp","oses":["linux"]}`), &e); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.Games, []GameRef{{"G", "S"}}) || e.Kind != "recomp" || e.RepoURL != "https://x/y" {
		t.Fatalf("legacy entry = %+v", e)
	}
	b, _ := json.Marshal(e)
	var back Entry
	if err := json.Unmarshal(b, &back); err != nil || !slices.Equal(back.Games, e.Games) {
		t.Fatalf("round trip = %+v (%s), %v", back, b, err)
	}
}

func TestFillDecompOSes(t *testing.T) {
	e := Entry{Kind: KindDecomp}
	e.FillDecompOSes()
	if !slices.Equal(e.OSes, DecompDefaultOSes) {
		t.Errorf("decomp got %v", e.OSes)
	}
	e = Entry{Kind: KindDecomp, OSes: []string{"linux"}}
	if e.FillDecompOSes(); !slices.Equal(e.OSes, []string{"linux"}) {
		t.Errorf("stated platforms replaced: %v", e.OSes)
	}
	e = Entry{Kind: KindRecomp}
	if e.FillDecompOSes(); e.OSes != nil {
		t.Errorf("recomp got %v", e.OSes)
	}
}
