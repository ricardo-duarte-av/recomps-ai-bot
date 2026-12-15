package bot

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/llm"
	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

func TestAddsSomethingNew(t *testing.T) {
	existing := &store.Entry{Games: []store.GameRef{{Game: "Super Mario 64", OriginalSystem: "Nintendo 64"}}, Kind: "decomp", OSes: []string{"windows", "linux"}}
	cases := []struct {
		name   string
		intent llm.Intent
		want   bool
	}{
		{"bare link", llm.Intent{}, false},
		{"same details", llm.Intent{Games: []store.GameRef{{Game: "Super Mario 64"}}, Kind: "decomp", OSes: []string{"linux"}}, false},
		{"new platform", llm.Intent{OSes: []string{"macos"}}, true},
		{"different kind", llm.Intent{Kind: "recomp"}, true},
		{"different game", llm.Intent{Games: []store.GameRef{{Game: "Super Mario 64 DS"}}}, true},
	}
	for _, c := range cases {
		if got := addsSomethingNew(existing, &c.intent); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestNoMatch(t *testing.T) {
	got := noMatch(&llm.Intent{Kind: "decomp", Games: []store.GameRef{{Game: "Halo"}}, OSes: []string{"linux"}})
	if want := "I don't have any decomp in the list for Halo on Linux."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestFormatTitles(t *testing.T) {
	var entries []store.Entry
	for i := range 50 {
		entries = append(entries, store.Entry{Games: []store.GameRef{{Game: string(rune('A'+i%26)) + "game", OriginalSystem: "N64"}}, RepoURL: string(rune('a' + i))})
	}
	out := formatTitles(entries, gameFilter{}, false)
	if !strings.Contains(out, "50 repositories for 26 games") || strings.Contains(out, "more") {
		t.Errorf("unexpected summary:\n%s", out)
	}
}

func TestFormatResultListAll(t *testing.T) {
	gta := func(n int) []store.Entry {
		var out []store.Entry
		for i := range n {
			out = append(out, store.Entry{Games: []store.GameRef{{Game: "Grand Theft Auto VI", OriginalSystem: "Xbox"}}, Kind: "recomp", RepoURL: fmt.Sprintf("https://x/%03d", i)})
		}
		return out
	}
	out := formatResult(gta(22), &llm.Intent{}, true)
	if strings.Contains(out, "https://") || !strings.Contains(out, "Narrow it down by system") || strings.Contains(out, "specific game") {
		t.Errorf("summary without list_all:\n%s", out)
	}
	out = formatResult(gta(22), &llm.Intent{ListAll: true}, true)
	if strings.Count(out, "https://") != 22 || strings.Contains(out, "more") {
		t.Errorf("list_all, 22 entries:\n%s", out)
	}
	out = formatResult(gta(130), &llm.Intent{ListAll: true}, true)
	if strings.Count(out, "https://") != maxListAll || !strings.Contains(out, "…and 30 more of 130") {
		t.Errorf("list_all, 130 entries:\n%s", out)
	}
}

func TestToolkitsHiddenFromSearches(t *testing.T) {
	entries := []store.Entry{
		{Games: []store.GameRef{{Game: "Super Mario 64", OriginalSystem: "Nintendo 64"}}, Kind: "recomp", RepoURL: "a"},
		{Games: []store.GameRef{{OriginalSystem: "Nintendo 64"}}, Kind: store.KindToolkit, RepoURL: "b"},
		{Games: []store.GameRef{{OriginalSystem: "Nintendo 64"}}, Kind: store.KindToolkit, RepoURL: "c"},
	}
	shown, hidden := splitToolkits(slices.Clone(entries), "")
	if len(shown) != 1 || hidden != 2 {
		t.Fatalf("default search: shown %v, hidden %d", shown, hidden)
	}
	if got := toolkitsHint(hidden, true); !strings.Contains(got, "2 toolkits match too") {
		t.Errorf("hint = %q", got)
	}
	shown, hidden = splitToolkits(slices.Clone(entries[1:]), store.KindToolkit)
	if len(shown) != 2 || hidden != 0 {
		t.Fatalf("toolkit search: shown %v, hidden %d", shown, hidden)
	}
	if got, want := formatEntries(shown, gameFilter{}), "**Nintendo 64** toolkits\n- toolkit — "; !strings.HasPrefix(got, want) {
		t.Errorf("formatEntries = %q, want prefix %q", got, want)
	}
	if got := noMatch(&llm.Intent{Kind: store.KindToolkit, Systems: []string{"PlayStation 3"}}); got != "I don't have any toolkit in the list for PlayStation 3." {
		t.Errorf("noMatch = %q", got)
	}
}

func TestDescribe(t *testing.T) {
	tk := store.Entry{Games: []store.GameRef{{OriginalSystem: "PlayStation 3"}}, Kind: store.KindToolkit, OSes: []string{"linux", "windows"}}
	if got, want := describe(tk), "toolkit for **PlayStation 3** games, running on Windows and Linux"; got != want {
		t.Errorf("describe(toolkit) = %q, want %q", got, want)
	}
	tk.Games = append(tk.Games, store.GameRef{OriginalSystem: "Xbox 360"}, store.GameRef{OriginalSystem: "Wii"})
	if got, want := describe(tk), "toolkit for **PlayStation 3, Xbox 360 and Wii** games, running on Windows and Linux"; got != want {
		t.Errorf("describe(multi-system toolkit) = %q, want %q", got, want)
	}
	g := store.Entry{Games: []store.GameRef{{Game: "Halo", OriginalSystem: "Xbox"}}, Kind: "recomp", OSes: []string{"linux"}}
	if got, want := describe(g), "recomp of **Halo** from Xbox, for Linux"; got != want {
		t.Errorf("describe(game) = %q, want %q", got, want)
	}
}

func TestParseExtraCommand(t *testing.T) {
	cmd, ok := parseExtraCommand("add extra https://github.com/papand7/nightfire-recomp\n```\nFile1: https://file1.com\n```")
	if !ok || cmd.clear || strings.TrimSpace(cmd.head) != "https://github.com/papand7/nightfire-recomp" {
		t.Fatalf("got %+v, %v", cmd, ok)
	}
	if cmd, ok := parseExtraCommand("remove extra https://github.com/a/b"); !ok || !cmd.clear {
		t.Fatalf("remove: got %+v, %v", cmd, ok)
	}
	for _, s := range []string{"add this repo https://github.com/a/b", "is there an extra recomp for Halo?", "add extras2 x"} {
		if _, ok := parseExtraCommand(s); ok {
			t.Errorf("%q should not be an extra command", s)
		}
	}
}

func TestExtractCodeBlock(t *testing.T) {
	body := "@recompbot add extra https://github.com/papand7/nightfire-recomp\n```text\nThis is the text\nFile1: https://file1.com\n```\n"
	got, ok := extractCodeBlock(body, "")
	if want := "This is the text\nFile1: https://file1.com"; !ok || got != want {
		t.Fatalf("got %q, %v", got, ok)
	}
	got, ok = extractCodeBlock("add extra x", `add extra x<pre><code class="language-text">a &amp; b
c
</code></pre>`)
	if !ok || got != "a & b\nc" {
		t.Fatalf("html: got %q, %v", got, ok)
	}
	if _, ok := extractCodeBlock("add extra x", "add extra x"); ok {
		t.Fatal("expected no block")
	}
}

func TestFormatEntriesGroupsInterleavedSystems(t *testing.T) {
	game := "Ocarina of Time"
	entries := []store.Entry{
		{RepoURL: "https://a", Games: []store.GameRef{{Game: game, OriginalSystem: "Nintendo Switch 2"}}, Kind: "recomp", OSes: []string{"linux"}},
		{RepoURL: "https://b", Games: []store.GameRef{{Game: game, OriginalSystem: "Nintendo 64"}}, Kind: "decomp", OSes: []string{"linux"}},
		{RepoURL: "https://c", Games: []store.GameRef{{Game: game, OriginalSystem: "Nintendo Switch 2"}}, Kind: "recomp", OSes: []string{"linux"}},
	}
	got := formatEntries(entries, gameFilter{})
	want := "**Ocarina of Time** (Nintendo Switch 2)\n- recomp — Linux — https://a\n- recomp — Linux — https://c\n\n" +
		"**Ocarina of Time** (Nintendo 64)\n- decomp — Linux — https://b\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestSearchFallsBackToOtherKinds(t *testing.T) {
	all := []store.Entry{
		{Games: []store.GameRef{{Game: "Super Smash Bros. Melee", OriginalSystem: "GameCube"}}, Kind: store.KindDecomp, OSes: []string{"linux"}, RepoURL: "a"},
		{Games: []store.GameRef{{OriginalSystem: "GameCube"}}, Kind: store.KindToolkit, OSes: []string{"linux"}, RepoURL: "b"},
		{Games: []store.GameRef{{Game: "Halo", OriginalSystem: "Xbox"}}, Kind: store.KindRecomp, OSes: []string{"windows"}, RepoURL: "c"},
	}
	melee := []string{"Super Smash Bros. Melee"}
	recomp := &llm.Intent{Kind: store.KindRecomp, Games: []store.GameRef{{Game: "Super Smash Bros. Melee"}}, Titles: melee}

	got, _, other := search(all, melee, recomp, true)
	if !other || len(got) != 1 || got[0].RepoURL != "a" {
		t.Errorf("recomp search for Melee = %v (other kinds %v), want the decomp", got, other)
	}
	if got, _, other := search(all, melee, recomp, false); other || len(got) != 0 {
		t.Errorf("counting must not fall back: %v %v", got, other)
	}
	// The other filters still apply: no Melee port runs on Windows.
	winRecomp := &llm.Intent{Kind: store.KindRecomp, Titles: melee, OSes: []string{"windows"}}
	if got, _, other := search(all, melee, winRecomp, true); other || len(got) != 0 {
		t.Errorf("Windows search = %v %v, want nothing", got, other)
	}
	// Toolkit searches never fall back to games.
	tk := &llm.Intent{Kind: store.KindToolkit, Systems: []string{"Xbox"}}
	if got, _, other := search(all, nil, tk, true); other || len(got) != 0 {
		t.Errorf("toolkit search = %v %v, want nothing", got, other)
	}
	if got, _, other := search(all, nil, &llm.Intent{Kind: store.KindRecomp}, true); other || len(got) != 1 || got[0].RepoURL != "c" {
		t.Errorf("plain recomp search = %v %v", got, other)
	}
}
