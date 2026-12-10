package bot

import (
	"testing"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

func TestAnnouncement(t *testing.T) {
	e := store.Entry{RepoURL: "https://github.com/n64decomp/sm64", Games: []store.GameRef{{Game: "Super Mario 64", OriginalSystem: "Nintendo 64"}},
		Kind: store.KindDecomp, OSes: []string{"linux", "windows"}}
	got := announcement(e, nil, creditBy("Mod [x]", "@mod:example.org"))
	want := "New decompilation added to the DB: **sm64**, a decompilation of Super Mario 64 from Nintendo 64 for Windows and Linux - https://github.com/n64decomp/sm64 , by [Mod \\[x\\]](https://matrix.to/#/%40mod%3Aexample.org)"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	tk := store.Entry{RepoURL: "https://github.com/n64recomp/n64recomp", Games: []store.GameRef{{OriginalSystem: "Nintendo 64"}}, Kind: store.KindToolkit, OSes: []string{"linux"}}
	got = announcement(tk, nil, creditBy("Mod", "@mod:example.org"))
	want = "New toolkit added to the DB: **n64recomp**, a toolkit for Nintendo 64 games, running on Linux - https://github.com/n64recomp/n64recomp , by [Mod](https://matrix.to/#/%40mod%3Aexample.org)"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	e = store.Entry{RepoURL: "https://github.com/rickow/hsfa", Games: []store.GameRef{{Game: "Street Fighter Alpha Anthology", OriginalSystem: "PlayStation 2"}},
		Kind: store.KindDecomp, OSes: []string{"windows", "linux", "android"}}
	got = announcement(e, igdbURLs{store.IGDBGameKey("Street Fighter Alpha Anthology", "PlayStation 2"): "https://www.igdb.com/games/street-fighter-alpha-anthology", store.IGDBSystemKey("PlayStation 2"): "https://www.igdb.com/platforms/ps2"}, creditBy("Mod", "@mod:example.org"))
	want = "New decompilation added to the DB: **hsfa**, a decompilation of [Street Fighter Alpha Anthology](https://www.igdb.com/games/street-fighter-alpha-anthology) from [PlayStation 2](https://www.igdb.com/platforms/ps2) for Windows, Linux and Android - https://github.com/rickow/hsfa , by [Mod](https://matrix.to/#/%40mod%3Aexample.org)"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	got = announcement(tk, nil, "auto-added")
	want = "New toolkit added to the DB: **n64recomp**, a toolkit for Nintendo 64 games, running on Linux - https://github.com/n64recomp/n64recomp , auto-added"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestForkCredit(t *testing.T) {
	e := store.Entry{RepoURL: "https://github.com/lunarlaurus/adams-ant-farm-recomp", Games: []store.GameRef{{Game: "Body Harvest", OriginalSystem: "Nintendo 64"}},
		Kind: store.KindRecomp, OSes: []string{"windows", "linux"}}
	got := announcement(e, nil, "auto-added"+forkCredit("https://github.com/original/repo"))
	want := "New recompilation added to the DB: **adams-ant-farm-recomp**, a recompilation of Body Harvest from Nintendo 64 for Windows and Linux - https://github.com/lunarlaurus/adams-ant-farm-recomp , auto-added, forked from https://github.com/original/repo"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if forkCredit("") != "" {
		t.Error("no parent, no credit")
	}
}

func TestWithForkLine(t *testing.T) {
	for _, c := range []struct{ extra, want string }{
		{"", "Forked from https://github.com/o/r"},
		{"File1: https://example.org/f", "Forked from https://github.com/o/r\nFile1: https://example.org/f"},
		{"Forked from https://github.com/x/y", "Forked from https://github.com/x/y"},
	} {
		if got, _ := withForkLine(c.extra, "https://github.com/o/r"); got != c.want {
			t.Errorf("withForkLine(%q) = %q, want %q", c.extra, got, c.want)
		}
	}
}

func TestForkParentPrompt(t *testing.T) {
	parent := store.Entry{RepoURL: "https://github.com/original/repo", Games: []store.GameRef{{Game: "Body Harvest", OriginalSystem: "Nintendo 64"}},
		Kind: store.KindRecomp, OSes: []string{"windows"}}
	got := forkParentPrompt("https://github.com/lunarlaurus/adams-ant-farm-recomp", parent, suggestionWhat(parent, nil))
	want := "**adams-ant-farm-recomp** ( https://github.com/lunarlaurus/adams-ant-farm-recomp ), just added to the DB, was forked from https://github.com/original/repo , which isn't in the DB: a recomp, **Body Harvest** from Nintendo 64, for Windows. Would you like to add it to the DB?\n\n" +
		"A moderator can react with **" + reactOK + "** to add it or **" + reactCancel + "** to dismiss it. If nobody answers within 6 hours, I'll drop it."
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
