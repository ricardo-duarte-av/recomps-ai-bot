package bot

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/format"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/forge"
	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

// maxForkDepth caps how far up a chain of forks forkedFromListed looks.
const maxForkDepth = 5

// forkedFromPrefix starts the line of a new entry's extra info naming the listed
// repository it was forked from.
const forkedFromPrefix = "Forked from "

// forkedFromListed returns the closest repository that e's repository was forked
// from, directly or through other forks, and that is itself in the list; "" when
// there is none or the forge can't say. parent is the repository e's was forked
// from directly, when it has one.
func (b *Bot) forkedFromListed(ctx context.Context, e store.Entry) (listed string, parent forge.Repo, isFork bool) {
	log := zerolog.Ctx(ctx)
	r, err := b.forge.ParseRepo(e.RepoURL)
	if err != nil {
		return "", forge.Repo{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	seen := map[string]bool{r.URL(): true}
	for depth := range maxForkDepth {
		p, ok, err := b.forge.ForkParent(ctx, r)
		if err != nil {
			log.Warn().Err(err).Str("repo", r.URL()).Msg("Failed to look up the repository's fork parent")
			return "", parent, isFork
		}
		if !ok || seen[p.URL()] {
			return "", parent, isFork
		}
		if depth == 0 {
			parent, isFork = p, true
		}
		seen[p.URL()] = true
		found, err := b.store.GetByRepo(ctx, p.URL())
		if err != nil {
			log.Err(err).Msg("Failed to look up fork parent")
			return "", parent, isFork
		}
		if found != nil {
			return found.RepoURL, parent, isFork
		}
		r = p
	}
	return "", parent, isFork
}

// noteFork records in a newly added entry's extra info which listed repository it
// was forked from, if any, and returns that repository's URL. When none of the
// repositories it was forked from is listed, the one it was forked from directly
// is checked in the background and, if it's a game port or toolkit, suggested in
// the log room.
func (b *Bot) noteFork(ctx context.Context, e store.Entry) string {
	parent, direct, isFork := b.forkedFromListed(ctx, e)
	if parent == "" {
		if isFork {
			go b.suggestForkParent(e.RepoURL, direct)
		}
		return ""
	}
	zerolog.Ctx(ctx).Info().Str("repo", e.RepoURL).Str("parent", parent).Msg("New entry is a fork of a listed repository")
	b.setForkLine(ctx, e.RepoURL, parent)
	return parent
}

// noteForkChild, for a newly added entry that was suggested as the fork parent of
// a listed repository, names it in that repository's extra info.
func (b *Bot) noteForkChild(ctx context.Context, e store.Entry) {
	if e.ForkedBy != "" {
		b.setForkLine(ctx, e.ForkedBy, e.RepoURL)
	}
}

// setForkLine names parent as the fork parent in repoURL's extra info.
func (b *Bot) setForkLine(ctx context.Context, repoURL, parent string) {
	log := zerolog.Ctx(ctx)
	current, err := b.store.GetByRepo(ctx, repoURL)
	if err != nil || current == nil {
		return
	}
	if text, changed := withForkLine(current.Extra, parent); changed {
		if err := b.store.SetExtra(ctx, repoURL, text, b.userID.String()); err != nil {
			log.Err(err).Msg("Failed to save the fork parent in the extra info")
		}
	}
}

// suggestForkParent checks parent, the unlisted repository that the listed
// child was forked from, like a detected link, and asks the log room's moderators
// whether to add it when it's a fully identified game port or toolkit. Repos that
// were dismissed, checked recently or are already waiting for an answer are
// left alone.
func (b *Bot) suggestForkParent(child string, parent forge.Repo) {
	if b.logRoom == "" {
		return
	}
	url := parent.URL()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ctx = b.log.With().Str("component", "forks").Str("repo", url).Str("fork", child).Logger().WithContext(ctx)
	log := zerolog.Ctx(ctx)

	unlock := b.lockRepo(url)
	defer unlock()
	state, cached := b.detectionState(ctx, url, b.logRoom)
	var entry store.Entry
	switch state {
	case detectAskedElsewhere:
		entry = *cached
	case detectNew:
		log.Info().Msg("Checking the unlisted repository a new entry was forked from")
		readme, err := b.forge.FetchReadme(ctx, parent)
		if err != nil {
			log.Warn().Err(err).Msg("Couldn't fetch the fork parent's README")
			_ = b.store.MarkSeen(ctx, url, store.SeenFailed)
			return
		}
		info, err := b.llm.ExtractFromReadme(ctx, url, readme)
		if err != nil {
			log.Warn().Err(err).Msg("Failed to classify the fork parent")
			_ = b.store.MarkSeen(ctx, url, store.SeenFailed)
			return
		}
		if !info.InScope {
			log.Info().Interface("info", info).Msg("Fork parent is not a game port or toolkit")
			_ = b.store.MarkSeen(ctx, url, store.SeenNotGame)
			return
		}
		entry = store.Entry{RepoURL: url, Games: info.Games, Kind: info.Kind, OSes: info.OSes, OtherGames: info.OtherGames, Detected: true}
	default:
		return
	}
	if missing := missingInfo(entry); len(missing) > 0 {
		log.Info().Interface("entry", entry).Strs("missing", missing).Msg("Not suggesting the fork parent: incomplete info")
		_ = b.store.MarkSeen(ctx, url, store.SeenFailed)
		return
	}
	entry.ForkedBy = child

	pings, mentions := b.suggestionPings(ctx, b.logRoom)
	msg := forkParentPrompt(child, entry, suggestionWhat(entry, b.igdbLinks(ctx, entry)))
	if pings != "" {
		msg += "\n\nPinging " + pings
	}
	content := format.RenderMarkdown(msg, true, false)
	content.Mentions = &event.Mentions{}
	if mentions != nil {
		content.Mentions = mentions
	}
	resp, err := b.client.SendMessageEvent(ctx, b.logRoom, event.EventMessage, withButtons(&content, b.promptButtonsFor(ctx, b.logRoom)))
	if err != nil {
		log.Warn().Err(err).Msg("Failed to suggest the fork parent in the log room")
		return
	}
	log.Info().Interface("entry", entry).Msg("Suggested the fork parent in the log room")
	_ = b.promptSent(ctx, b.logRoom, resp.EventID, b.userID, "add", entry, true)
}

// forkParentPrompt asks whether to add parent, the repository the listed child
// was forked from; what describes it (see suggestionWhat).
func forkParentPrompt(child string, parent store.Entry, what string) string {
	return fmt.Sprintf("**%s** ( %s ), just added to the DB, was forked from %s , which isn't in the DB: a %s, %s. Would you like to add it to the DB?\n\n"+
		"A moderator can react with **%s** to add it or **%s** to dismiss it. If nobody answers within %s, I'll drop it.",
		repoName(child), child, parent.RepoURL, parent.Kind, what, reactOK, reactCancel, formatHours(store.DetectedPendingTTL))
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
