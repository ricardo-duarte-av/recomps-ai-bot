package bot

import (
	"context"
	"strings"
	"time"

	"github.com/rs/zerolog"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

// maxForkDepth caps how far up a chain of forks forkedFromListed looks.
const maxForkDepth = 5

// forkedFromPrefix starts the line of a new entry's extra info naming the listed
// repository it was forked from.
const forkedFromPrefix = "Forked from "

// forkedFromListed returns the closest repository that e's repository was forked
// from, directly or through other forks, and that is itself in the list; "" when
// there is none or the forge can't say.
func (b *Bot) forkedFromListed(ctx context.Context, e store.Entry) string {
	log := zerolog.Ctx(ctx)
	r, err := b.forge.ParseRepo(e.RepoURL)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	seen := map[string]bool{r.URL(): true}
	for range maxForkDepth {
		parent, ok, err := b.forge.ForkParent(ctx, r)
		if err != nil {
			log.Warn().Err(err).Str("repo", r.URL()).Msg("Failed to look up the repository's fork parent")
			return ""
		}
		if !ok || seen[parent.URL()] {
			return ""
		}
		seen[parent.URL()] = true
		listed, err := b.store.GetByRepo(ctx, parent.URL())
		if err != nil {
			log.Err(err).Msg("Failed to look up fork parent")
			return ""
		}
		if listed != nil {
			return listed.RepoURL
		}
		r = parent
	}
	return ""
}

// noteFork records in a newly added entry's extra info which listed repository it
// was forked from, if any, and returns that repository's URL.
func (b *Bot) noteFork(ctx context.Context, e store.Entry) string {
	parent := b.forkedFromListed(ctx, e)
	if parent == "" {
		return ""
	}
	log := zerolog.Ctx(ctx)
	log.Info().Str("repo", e.RepoURL).Str("parent", parent).Msg("New entry is a fork of a listed repository")
	current, err := b.store.GetByRepo(ctx, e.RepoURL)
	if err != nil || current == nil {
		return parent
	}
	if text, changed := withForkLine(current.Extra, parent); changed {
		if err := b.store.SetExtra(ctx, e.RepoURL, text, b.userID.String()); err != nil {
			log.Err(err).Msg("Failed to save the fork parent in the extra info")
		}
	}
	return parent
}

// withForkLine puts a "Forked from <parent>" line first in extra, unless extra
// already names a fork parent. It reports whether extra changed.
func withForkLine(extra, parent string) (string, bool) {
	for _, line := range strings.Split(extra, "\n") {
		if strings.HasPrefix(line, forkedFromPrefix) {
			return extra, false
		}
	}
	line := forkedFromPrefix + parent
	if text := line + "\n" + extra; len(text) <= store.MaxExtraLen {
		if extra == "" {
			return line, true
		}
		return text, true
	}
	return extra, false
}

// forkCredit is the tail added to an announcement's credit for a fork of a listed
// repository.
func forkCredit(parent string) string {
	if parent == "" {
		return ""
	}
	return ", forked from " + parent
}
