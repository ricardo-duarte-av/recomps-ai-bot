package bot

import (
	"slices"
	"strings"
	"testing"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/llm"
	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

var russianDoom = store.Entry{RepoURL: "https://github.com/russian-doom/russian-doom", Kind: store.KindRecomp,
	OSes: []string{"windows"}, Games: []store.GameRef{
		{Game: "Doom", OriginalSystem: "MS-DOS"},
		{Game: "Heretic", OriginalSystem: "MS-DOS"},
		{Game: "Hexen", OriginalSystem: "MS-DOS"},
	}}

func TestMultiGameText(t *testing.T) {
	e := russianDoom
	if got, want := describe(e), "recomp of **Doom**, **Heretic** and **Hexen** from MS-DOS, for Windows"; got != want {
		t.Errorf("describe = %q, want %q", got, want)
	}
	if got, want := subject(e), "games **Doom**, **Heretic** and **Hexen** on MS-DOS"; got != want {
		t.Errorf("subject = %q, want %q", got, want)
	}
	links := igdbURLs{
		store.IGDBGameKey("Heretic", "MS-DOS"): "https://www.igdb.com/games/heretic",
		store.IGDBSystemKey("MS-DOS"):          "https://www.igdb.com/platforms/dos",
	}
	got := announcement(e, links, "auto-added")
	want := "New recompilation added to the DB: **russian-doom**, a recompilation of Doom, [Heretic](https://www.igdb.com/games/heretic) and Hexen from [MS-DOS](https://www.igdb.com/platforms/dos) for Windows - https://github.com/russian-doom/russian-doom , auto-added"
	if got != want {
		t.Errorf("announcement:\ngot  %q\nwant %q", got, want)
	}
	if got, want := suggestionWhat(e, nil), "**Doom**, **Heretic** and **Hexen** from MS-DOS, for Windows"; got != want {
		t.Errorf("suggestionWhat = %q, want %q", got, want)
	}
	if got, want := logLine(e, addLog{By: "@u:x", ByName: "U", Room: "R"}), ", a recomp for **Doom**, **Heretic** and **Hexen** from _MS-DOS_ , for _Windows_"; !strings.HasSuffix(got, want) {
		t.Errorf("logLine = %q, want suffix %q", got, want)
	}

	// Games from different systems each name their own.
	mixed := store.Entry{Kind: store.KindDecomp, OSes: []string{"linux"}, Games: []store.GameRef{
		{Game: "A", OriginalSystem: "SNES"}, {Game: "B", OriginalSystem: "Game Boy Advance"},
	}}
	if got, want := describe(mixed), "decomp of **A** (SNES) and **B** (Game Boy Advance), for Linux"; got != want {
		t.Errorf("describe(mixed) = %q, want %q", got, want)
	}
}

func TestMultiGameSearch(t *testing.T) {
	heretic := store.Entry{RepoURL: "https://github.com/a/heretic", Kind: store.KindDecomp, OSes: []string{"linux"},
		Games: []store.GameRef{{Game: "Heretic", OriginalSystem: "MS-DOS"}}}
	all := []store.Entry{russianDoom, heretic}
	titles := []string{"Heretic"}
	got, _, _ := search(all, titles, &llm.Intent{Titles: titles}, true)
	if len(got) != 2 {
		t.Fatalf("search(Heretic) = %+v", got)
	}
	// Listed under the game asked about only.
	out := formatEntries(got, gameFilter{titles: titles})
	if strings.Contains(out, "**Doom**") || strings.Count(out, "**Heretic** (MS-DOS)") != 1 || strings.Count(out, "https://") != 2 {
		t.Errorf("formatEntries(Heretic):\n%s", out)
	}
	// Without a filter, under each of its games.
	out = formatEntries([]store.Entry{russianDoom}, gameFilter{})
	if strings.Count(out, russianDoom.RepoURL) != 3 {
		t.Errorf("formatEntries(all):\n%s", out)
	}
	if games := titlesOfEntries(all, gameFilter{titles: titles}); !slices.Equal(games, titles) {
		t.Errorf("titlesOfEntries(Heretic) = %v", games)
	}
	if games := titlesOfEntries(all, gameFilter{}); len(games) != 3 {
		t.Errorf("titlesOfEntries = %v", games)
	}
	byGame := groupCounts(all, "game")
	if byGame[0] != (groupCount{"Heretic", 2}) || len(byGame) != 3 {
		t.Errorf("groupCounts(game) = %v", byGame)
	}
	if bySystem := groupCounts(all, "system"); len(bySystem) != 1 || bySystem[0].n != 2 {
		t.Errorf("groupCounts(system) = %v, want each repo counted once", bySystem)
	}
	if got := matchingTitles([]store.Entry{russianDoom}, []string{"heret"}); !slices.Equal(got, titles) {
		t.Errorf("matchingTitles = %v", got)
	}
}

func TestResolveGames(t *testing.T) {
	readme := []store.GameRef{{Game: "Doom", OriginalSystem: "MS-DOS"}}
	stated := []store.GameRef{{Game: "Doom"}, {Game: "Heretic"}, {Game: "Hexen"}}
	got := resolveGames(readme, stated)
	if !store.SameGames(got, russianDoom.Games) {
		t.Errorf("titles without a system take the README's: %+v", got)
	}
	got = resolveGames(russianDoom.Games, []store.GameRef{{OriginalSystem: "PC"}})
	if len(got) != 3 || got[2] != (store.GameRef{Game: "Hexen", OriginalSystem: "PC"}) {
		t.Errorf("a system alone moves every game: %+v", got)
	}
	if got := resolveGames(readme, nil); !slices.Equal(got, readme) {
		t.Errorf("nothing stated keeps the README's: %+v", got)
	}
	if got := resolveGames(nil, []store.GameRef{{OriginalSystem: "Nintendo 64"}}); len(missingInfo(store.Entry{Games: got, Kind: "recomp", OSes: []string{"linux"}})) != 1 {
		t.Errorf("a system alone still needs the game: %+v", got)
	}
	toolkit := []store.GameRef{{OriginalSystem: "Game Boy"}}
	several := []store.GameRef{{OriginalSystem: "Game Boy"}, {OriginalSystem: "NES"}, {OriginalSystem: "Sega Genesis"}}
	if got := resolveGames(toolkit, several); len(got) != 3 || got[1].OriginalSystem != "Nintendo Entertainment System" {
		t.Errorf("several systems for a toolkit are all kept: %+v", got)
	}
	if !addsSomethingNew(&store.Entry{Games: toolkit, Kind: store.KindToolkit}, &llm.Intent{Games: several}) {
		t.Error("more systems for a toolkit are new")
	}

	existing := &russianDoom
	if addsSomethingNew(existing, &llm.Intent{Games: []store.GameRef{{Game: "hexen"}, {Game: "Doom"}, {Game: "Heretic"}}}) {
		t.Error("the same games in another order and case aren't new")
	}
	if !addsSomethingNew(existing, &llm.Intent{Games: []store.GameRef{{Game: "Doom"}, {Game: "Heretic"}}}) {
		t.Error("fewer games are new")
	}
	if !addsSomethingNew(existing, &llm.Intent{Games: append(slices.Clone(stated), store.GameRef{Game: "Strife"})}) {
		t.Error("another game is new")
	}

	if got := missingInfo(store.Entry{Kind: "recomp", OSes: []string{"linux"}, Games: []store.GameRef{{Game: "A", OriginalSystem: "X"}, {Game: "B"}}}); !slices.Equal(got, []string{"the original system"}) {
		t.Errorf("missingInfo with a game lacking its system = %v", got)
	}
}

func TestOtherGamesText(t *testing.T) {
	e := store.Entry{RepoURL: "https://github.com/a/doomport", Kind: store.KindRecomp, OSes: []string{"windows"},
		Games: []store.GameRef{{Game: "Doom", OriginalSystem: "MS-DOS"}},
		OtherGames: []store.GameRef{
			{Game: "Doom II", OriginalSystem: "MS-DOS"},
			{Game: "doom", OriginalSystem: "MS-DOS"}, // already listed
			{Game: "Final Doom", OriginalSystem: "MS-DOS"},
		}}
	got, all := otherGamesText(e)
	if len(all) != 3 || all[0].Game != "Doom" || all[1].Game != "Doom II" || all[2].Game != "Final Doom" {
		t.Errorf("all = %v", all)
	}
	want := "**doomport** (https://github.com/a/doomport) is listed for **Doom** from MS-DOS, but its README suggests it may also support **Doom II** and **Final Doom** from MS-DOS. " +
		"If it does, a moderator can add them with:\n\n```\nadd this repo to the list https://github.com/a/doomport , a recomp of Doom, Doom II and Final Doom from MS-DOS\n```"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	// Nothing to suggest: no others, all already listed, or a toolkit.
	e.OtherGames = []store.GameRef{{Game: "DOOM", OriginalSystem: "MS-DOS"}}
	if got, _ := otherGamesText(e); got != "" {
		t.Errorf("already listed: %q", got)
	}
	e.OtherGames, e.Kind = []store.GameRef{{Game: "Doom II", OriginalSystem: "MS-DOS"}}, store.KindToolkit
	if got, _ := otherGamesText(e); got != "" {
		t.Errorf("toolkit: %q", got)
	}
}
