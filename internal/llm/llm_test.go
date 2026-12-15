package llm

import (
	"slices"
	"testing"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

func TestResolveKnown(t *testing.T) {
	known := []string{"(toolkit) | PlayStation 3", "Pokémon Emerald | Game Boy Advance", "Super Mario 64 | Nintendo 64", "Banjo-Kazooie | N64"}
	titles, systems := resolveKnown(known,
		[]string{"Pokémon Emerald", "Pokemon Emerald", "Made Up Game", "Pokémon Emerald", "(toolkit)"},
		[]string{"Nintendo 64", "N64", "Atari 2600", "PlayStation 3"})
	if want := []string{"Pokémon Emerald"}; !slices.Equal(titles, want) {
		t.Errorf("titles = %v, want %v", titles, want)
	}
	if want := []string{"Nintendo 64", "N64", "PlayStation 3"}; !slices.Equal(systems, want) {
		t.Errorf("systems = %v, want %v", systems, want)
	}
}

func TestHasFilter(t *testing.T) {
	if (&Intent{Intent: "query"}).HasFilter() {
		t.Error("empty query should have no filter")
	}
	if !(&Intent{Systems: []string{"N64"}}).HasFilter() {
		t.Error("system should count as a filter")
	}
}

func TestFillSystems(t *testing.T) {
	got := fillSystems([]store.GameRef{{Game: "Doom", OriginalSystem: "MS-DOS"}, {Game: "Heretic"}, {Game: " Hexen "}, {Game: "doom", OriginalSystem: "MS-DOS"}})
	want := []store.GameRef{{Game: "Doom", OriginalSystem: "MS-DOS"}, {Game: "Heretic", OriginalSystem: "MS-DOS"}, {Game: "Hexen", OriginalSystem: "MS-DOS"}}
	if !slices.Equal(got, want) {
		t.Errorf("fillSystems = %+v, want %+v", got, want)
	}
	if got := ToolkitGames([]store.GameRef{{Game: "x", OriginalSystem: "Nintendo 64"}, {OriginalSystem: "Xbox"}, {OriginalSystem: "N64"}}); !slices.Equal(got, []store.GameRef{{OriginalSystem: "Nintendo 64"}, {OriginalSystem: "Xbox"}}) {
		t.Errorf("ToolkitGames = %+v", got)
	}
	in := &Intent{Games: []store.GameRef{{OriginalSystem: "PlayStation 2"}}}
	if in.System() != "PlayStation 2" || len(in.GameTitles()) != 0 || !in.HasFilter() {
		t.Errorf("system-only intent: %+v", in)
	}
}

func TestOtherGames(t *testing.T) {
	games := []store.GameRef{{Game: "Doom", OriginalSystem: "MS-DOS"}}
	got := otherGames(games, []store.GameRef{{Game: "Doom II"}, {Game: "doom", OriginalSystem: "MS-DOS"}, {Game: " "}, {Game: "Doom 64", OriginalSystem: "N64"}})
	want := []store.GameRef{{Game: "Doom II", OriginalSystem: "MS-DOS"}, {Game: "Doom 64", OriginalSystem: "Nintendo 64"}}
	if !slices.Equal(got, want) {
		t.Errorf("otherGames = %+v, want %+v", got, want)
	}
}
