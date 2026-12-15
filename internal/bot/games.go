package bot

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

// igdbURLs holds IGDB pages by store.IGDBGameKey and store.IGDBSystemKey. A nil
// or partial map just leaves names unlinked.
type igdbURLs map[string]string

func (u igdbURLs) game(g store.GameRef) string { return u[store.IGDBGameKey(g.Game, g.OriginalSystem)] }
func (u igdbURLs) system(s string) string      { return u[store.IGDBSystemKey(s)] }

// igdbLinks returns the IGDB pages of e's games and original systems (none when
// unknown or IGDB isn't configured), waiting at most 15 seconds for IGDB in all.
func (b *Bot) igdbLinks(ctx context.Context, e store.Entry) igdbURLs {
	out := igdbURLs{}
	if b.igdb == nil {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, g := range e.Games {
		game := g.Game
		if e.Kind == store.KindToolkit {
			game = ""
		}
		gameURL, systemURL := b.igdb.Links(ctx, game, g.OriginalSystem)
		if gameURL != "" {
			out[store.IGDBGameKey(g.Game, g.OriginalSystem)] = gameURL
		}
		if systemURL != "" {
			out[store.IGDBSystemKey(g.OriginalSystem)] = systemURL
		}
	}
	return out
}

// gamesFrom names games with their original systems, each title rendered by
// title and each system by system: "**Doom**, **Heretic** and **Hexen** from
// MS-DOS" (sep is " from " there), or "**A** (SNES) and **B** (GBA)" when the
// systems differ.
func gamesFrom(games []store.GameRef, sep string, title func(store.GameRef) string, system func(string) string) string {
	var systems []string
	var titles []string
	for _, g := range games {
		if !slices.Contains(systems, g.OriginalSystem) {
			systems = append(systems, g.OriginalSystem)
		}
		titles = append(titles, title(g))
	}
	if len(systems) <= 1 {
		s := joinAnd(titles)
		if len(systems) == 1 {
			s += sep + system(systems[0])
		}
		return s
	}
	parts := make([]string, len(games))
	for i, g := range games {
		parts[i] = title(g) + " (" + system(g.OriginalSystem) + ")"
	}
	return joinAnd(parts)
}

// bold renders a game title in bold, linked to its IGDB page when known.
func (u igdbURLs) bold(g store.GameRef) string { return "**" + mdLink(g.Game, u.game(g)) + "**" }

// linkedSystem renders a system linked to its IGDB page when known.
func (u igdbURLs) linkedSystem(s string) string { return mdLink(s, u.system(s)) }

// plainText leaves a name as it is.
func plainText(s string) string { return s }

// gameFilter is what a search asked about: exact titles and original systems
// in the list (either may be empty).
type gameFilter struct {
	titles, systems []string
}

// games returns the games of e that the search is about: all of them when it
// names no titles or systems, or when none of e's games match.
func (f gameFilter) games(e store.Entry) []store.GameRef {
	if len(f.titles) == 0 && len(f.systems) == 0 {
		return e.Games
	}
	out := slices.DeleteFunc(slices.Clone(e.Games), func(g store.GameRef) bool {
		return (len(f.titles) > 0 && !slices.Contains(f.titles, g.Game)) ||
			(len(f.systems) > 0 && !slices.Contains(f.systems, g.OriginalSystem))
	})
	if len(out) == 0 {
		return e.Games
	}
	return out
}

// hasAnyTitle reports whether e lists one of titles.
func hasAnyTitle(e store.Entry, titles []string) bool {
	return slices.ContainsFunc(e.Games, func(g store.GameRef) bool { return slices.Contains(titles, g.Game) })
}

// hasAnySystem reports whether one of e's games comes from one of systems.
func hasAnySystem(e store.Entry, systems []string) bool {
	return slices.ContainsFunc(e.Games, func(g store.GameRef) bool { return slices.Contains(systems, g.OriginalSystem) })
}

// matchingTitles returns the titles of entries' games that contain one of
// terms, case- and accent-insensitively.
func matchingTitles(entries []store.Entry, terms []string) []string {
	var out []string
	for _, e := range entries {
		for _, t := range e.Titles() {
			if slices.Contains(out, t) {
				continue
			}
			if slices.ContainsFunc(terms, func(term string) bool { return strings.Contains(fold(t), fold(term)) }) {
				out = append(out, t)
			}
		}
	}
	return out
}

// toolkitSystems names a toolkit's systems, e.g. "NES, SNES and Genesis",
// each rendered by system.
func toolkitSystems(e store.Entry, system func(string) string) string {
	names := e.Systems()
	for i, s := range names {
		names[i] = system(s)
	}
	return joinAnd(names)
}

// entryName names an entry briefly: its titles, or "System toolkit".
func entryName(e store.Entry) string {
	if e.Kind == store.KindToolkit {
		return toolkitSystems(e, plainText) + " toolkit"
	}
	return strings.Join(e.Titles(), ", ")
}

// resolveGames applies the games a moderator stated to base (what the README or
// the list says). Named titles replace base's games, taking base's original
// system when the moderator named none; a system alone moves every game of
// base to it, and systems alone given for a toolkit replace its systems.
func resolveGames(base, stated []store.GameRef) []store.GameRef {
	titles := store.Entry{Games: stated}.Titles()
	system := ""
	for _, g := range stated {
		if g.OriginalSystem != "" {
			system = g.OriginalSystem
			break
		}
	}
	if len(titles) > 0 {
		var out []store.GameRef
		for _, g := range stated {
			if g.Game == "" {
				continue
			}
			if g.OriginalSystem == "" {
				g.OriginalSystem = store.Entry{Games: base}.Primary().OriginalSystem
			}
			out = append(out, g)
		}
		return store.NormalizeGames(out)
	}
	if system == "" {
		return base
	}
	// Systems alone for a toolkit (or nothing known yet): every system named.
	if len(store.Entry{Games: base}.Titles()) == 0 {
		var out []store.GameRef
		for _, g := range stated {
			if g.OriginalSystem != "" {
				out = append(out, store.GameRef{OriginalSystem: g.OriginalSystem})
			}
		}
		return store.NormalizeGames(out)
	}
	out := slices.Clone(base)
	for i := range out {
		out[i].OriginalSystem = system
	}
	return store.NormalizeGames(out)
}
