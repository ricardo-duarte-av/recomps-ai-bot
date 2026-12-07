package bot

import (
	"testing"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

func TestWebLoginCommand(t *testing.T) {
	for text, want := range map[string]bool{"web login": true, "Web  Login!": true, "login": true, "sign in": true, "login to github": false, "": false} {
		if got := webLoginCommand(text); got != want {
			t.Errorf("webLoginCommand(%q) = %v", text, got)
		}
	}
}

func TestEditSummary(t *testing.T) {
	before := store.Entry{RepoURL: "u", Games: []store.GameRef{{Game: "Zelda", OriginalSystem: "Nintendo 64"}}, Kind: "recomp", OSes: []string{"linux", "windows"}, Extra: "x"}
	after := store.Entry{RepoURL: "u", Games: []store.GameRef{{Game: "Zelda OoT", OriginalSystem: "Nintendo 64"}}, Kind: "decomp", OSes: []string{"windows"}}
	want := "games **Zelda** from _Nintendo 64_ → **Zelda OoT** from _Nintendo 64_; type recomp → decomp; platforms _Windows and Linux_ → _Windows_; extra info removed"
	if got := editSummary(before, after); got != want {
		t.Errorf("editSummary =\n%s\nwant\n%s", got, want)
	}
	if got := editSummary(before, before); got != "nothing changed" {
		t.Errorf("no change: %q", got)
	}
}
