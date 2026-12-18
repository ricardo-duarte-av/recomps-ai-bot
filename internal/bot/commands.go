package bot

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/forge"
	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/llm"
	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/oses"
	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

const (
	reactOK     = "OK"
	reactCancel = "Cancel"
)

const helpText = "I keep a list of game recomps, decomps and reimplementations, and of the toolkits used to make them. Try:\n\n" +
	"- `is there any recomp for Pokemon Emerald?`\n" +
	"- `which toolkits are there for N64?`\n" +
	"- `how many decomps are there for PS2?` or `how many entries per console?`\n" +
	"- `which games have both a recomp and a decomp?`\n" +
	"- `add this repo to the list https://github.com/owner/repo` (moderators)\n" +
	"- `remove repo https://github.com/owner/repo from the list` (moderators)\n" +
	"- `add extra https://github.com/owner/repo` followed by a ``` code block with notes or links (moderators; `remove extra <repo>` clears it)\n" +
	"- `web login` in the log room, for a link that signs you in to edit entries on the web page (moderators)\n" +
	"- `stop auto-adding in this room` / `start auto-adding in this room` (moderators; `auto-adding status` shows the setting)"

func (b *Bot) handleCommand(ctx context.Context, evt *event.Event, text string) {
	log := zerolog.Ctx(ctx)
	if releasesCommand(text) {
		b.handleReleasesCommand(ctx, evt)
		return
	}
	if webLoginCommand(text) {
		b.handleWebLogin(ctx, evt)
		return
	}
	if cmd, ok := parseExtraCommand(text); ok {
		b.handleExtra(ctx, evt, cmd)
		return
	}
	if enable, ok := autoAddCommand(text); ok {
		b.handleAutoAddCommand(ctx, evt, enable)
		return
	}
	known, err := b.store.Games(ctx)
	if err != nil {
		log.Err(err).Msg("Failed to list games")
		markFailed(ctx)
		b.reply(ctx, evt, "Database error, sorry.")
		return
	}
	intent, err := b.llm.ParseIntent(ctx, text, known)
	if err != nil {
		log.Err(err).Msg("Failed to parse intent")
		markFailed(ctx)
		b.reply(ctx, evt, "Sorry, I couldn't understand that right now (AI request failed).")
		return
	}
	log.Debug().Interface("intent", intent).Str("text", text).Msg("Parsed intent")
	b.dispatch(ctx, evt, text, intent)
}

// reactNotRequest marks a keyword message the bot didn't take as a request.
const reactNotRequest = "❓️"

// reactAIFail marks a keyword message the AI couldn't be asked about.
const reactAIFail = "🇦🇮"

// handleKeyword handles a message that contains one of matrix.keywords without
// mentioning the bot. Unlike a mention, it's only answered (and marked with the
// progress reactions) when it's a real request; otherwise it gets a ❓ reaction
// (🇦🇮 when the AI call fails) and is only checked for repository links, like any other message.
func (b *Bot) handleKeyword(ctx context.Context, evt *event.Event, text string) {
	log := zerolog.Ctx(ctx)
	if cmd, ok := parseExtraCommand(text); ok {
		ctx, prog := b.startWork(ctx, evt)
		defer prog.finish(ctx)
		b.handleExtra(ctx, evt, cmd)
		return
	}
	if enable, ok := autoAddCommand(text); ok {
		ctx, prog := b.startWork(ctx, evt)
		defer prog.finish(ctx)
		b.handleAutoAddCommand(ctx, evt, enable)
		return
	}
	known, err := b.store.Games(ctx)
	if err != nil {
		log.Err(err).Msg("Failed to list games")
		return
	}
	intent, err := b.llm.ParseIntent(ctx, text, known)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to parse intent of keyword message; reacting with 🇦🇮")
		if _, err := b.client.SendReaction(ctx, evt.RoomID, evt.ID, reactAIFail); err != nil {
			log.Warn().Err(err).Msg("Failed to react to keyword message")
		}
		return
	}
	log.Debug().Interface("intent", intent).Str("text", text).Msg("Parsed intent of keyword message")
	if !isRequest(intent) {
		// Not a request the bot understood: ask with ❓ instead of answering.
		log.Info().Str("intent", intent.Intent).Msg("Keyword message isn't a request; reacting with ❓")
		if _, err := b.client.SendReaction(ctx, evt.RoomID, evt.ID, reactNotRequest); err != nil {
			log.Warn().Err(err).Msg("Failed to react to keyword message")
		}
		if b.cfg.Detect.IsEnabled() && b.rooms[evt.RoomID] {
			b.detectLinks(evt, text)
		}
		return
	}
	log.Info().Str("intent", intent.Intent).Msg("Acting on keyword message")
	ctx, prog := b.startWork(ctx, evt)
	defer prog.finish(ctx)
	b.dispatch(ctx, evt, text, intent)
}

// isRequest reports whether intent asks the bot to do something, rather than
// being chatter that would only get the help text.
func isRequest(intent *llm.Intent) bool {
	switch intent.Intent {
	case "add", "remove", "complex_query":
		return true
	case "query":
		return intent.RepoURL != "" || intent.HasFilter() || intent.ListAll || intent.Count || intent.GroupBy != ""
	}
	return false
}

// dispatch carries out a parsed request.
func (b *Bot) dispatch(ctx context.Context, evt *event.Event, text string, intent *llm.Intent) {
	switch intent.Intent {
	case "add":
		b.handleAdd(ctx, evt, text, intent)
	case "remove":
		b.handleRemove(ctx, evt, text, intent)
	case "query":
		if repo, ok := b.repoFromIntent(text, intent); ok {
			b.handleRepoQuery(ctx, evt, repo)
		} else if intent.HasFilter() || intent.ListAll || intent.Count || intent.GroupBy != "" {
			b.handleQuery(ctx, evt, intent)
		} else {
			b.reply(ctx, evt, helpText)
		}
	case "complex_query":
		b.handleAsk(ctx, evt, text)
	default:
		b.reply(ctx, evt, helpText)
	}
}

// repoFromIntent prefers a URL literally present in the message over the LLM's copy of it.
func (b *Bot) repoFromIntent(text string, intent *llm.Intent) (forge.Repo, bool) {
	if r, ok := b.forge.FindRepo(text); ok {
		return r, true
	}
	if r, err := b.forge.ParseRepo(intent.RepoURL); err == nil {
		return r, true
	}
	return forge.Repo{}, false
}

func (b *Bot) handleAdd(ctx context.Context, evt *event.Event, text string, intent *llm.Intent) {
	log := zerolog.Ctx(ctx)
	if !b.isModerator(ctx, evt.RoomID, evt.Sender) {
		b.reply(ctx, evt, "Only moderators can add entries to the list.")
		return
	}
	repo, ok := b.repoFromIntent(text, intent)
	if !ok {
		b.reply(ctx, evt, "I need a repository URL to add (GitHub, GitLab, Gitea, Forgejo or any other git host), e.g. `add this repo to the list https://github.com/owner/repo`.")
		return
	}

	// Check the list before spending a README fetch and an AI call: a repo that's
	// already there only needs work if the moderator stated something new about it.
	existing, err := b.store.GetByRepo(ctx, repo.URL())
	if err != nil {
		log.Err(err).Msg("Failed to look up repo")
		markFailed(ctx)
		b.reply(ctx, evt, "Database error, sorry.")
		return
	}
	if existing != nil && !addsSomethingNew(existing, intent) {
		b.reply(ctx, evt, fmt.Sprintf("%s is already in the list: %s.", existing.RepoURL, describe(*existing)))
		return
	}
	// A repo already in the list starts from what's stored; a new one from its README.
	entry := store.Entry{RepoURL: repo.URL()}
	var readme string
	if existing != nil {
		entry.Games, entry.Kind, entry.OSes = existing.Games, existing.Kind, existing.OSes
	} else if readme, err = b.forge.FetchReadme(ctx, repo); err != nil {
		log.Warn().Err(err).Str("repo", repo.URL()).Msg("Failed to fetch README")
	} else if info, err := b.llm.ExtractFromReadme(ctx, repo.URL(), readme); err != nil {
		log.Err(err).Msg("Failed to extract info from README")
	} else {
		entry.Games, entry.Kind, entry.OSes, entry.OtherGames = info.Games, info.Kind, info.OSes, info.OtherGames
	}
	// Whatever the moderator stated explicitly wins over the README.
	entry.Games = resolveGames(entry.Games, intent.Games)
	if intent.Kind != "" {
		entry.Kind = intent.Kind
	}
	if len(intent.OSes) > 0 {
		if existing != nil {
			// Store.Add keeps the platforms already listed; say so in the prompt.
			entry.OSes = slices.Clone(existing.OSes)
			for _, os := range intent.OSes {
				if !slices.Contains(entry.OSes, os) {
					entry.OSes = append(entry.OSes, os)
				}
			}
		} else {
			entry.OSes = intent.OSes
		}
	}
	if entry.Kind == store.KindToolkit {
		entry.Games = llm.ToolkitGames(entry.Games) // toolkits aren't tied to games
	}
	// The moderator may have called it a decomp when the README didn't, or the
	// README couldn't be read: a decomp needs no platforms.
	entry.FillDecompOSes()

	if missing := missingInfo(entry); len(missing) > 0 {
		markFailed(ctx)
		b.sendButtons(ctx, evt, missingInfoText(repo.URL(), missing, err), nil, []button{b.addTemplateButton(repo.URL())})
		return
	}

	if existing != nil && store.SameGames(existing.Games, entry.Games) && existing.Kind == entry.Kind &&
		containsAll(existing.OSes, entry.OSes) {
		b.reply(ctx, evt, fmt.Sprintf("%s is already in the list for %s.", entry.RepoURL, oses.JoinDisplay(existing.OSes)))
		return
	}

	msg := fmt.Sprintf("Adding %s , a %s.\n\nA moderator can react with **%s** to confirm or **%s** to cancel.",
		entry.RepoURL, describeLinked(entry, b.igdbLinks(ctx, entry)), reactOK, reactCancel)
	b.prompt(ctx, evt, "add", entry, msg, nil)
}

// missingInfo lists what an entry still needs before it can be added.
func missingInfo(e store.Entry) []string {
	var missing []string
	if e.Kind != store.KindToolkit &&
		(len(e.Games) == 0 || slices.ContainsFunc(e.Games, func(g store.GameRef) bool { return g.Game == "" })) {
		missing = append(missing, "the game")
	}
	if len(e.Games) == 0 || slices.ContainsFunc(e.Games, func(g store.GameRef) bool { return g.OriginalSystem == "" }) {
		missing = append(missing, "the original system")
	}
	if e.Kind == "" {
		missing = append(missing, "whether it's a recomp, a decomp, a reimpl or a toolkit")
	}
	if len(e.OSes) == 0 {
		missing = append(missing, "the supported platforms")
	}
	return missing
}

// missingInfoText asks for the missing parts of repoURL's entry, with an
// example add request. readErr, when set, says why the README wasn't read.
func missingInfoText(repoURL string, missing []string, readErr error) string {
	var why string
	if readErr != nil {
		why = fmt.Sprintf(" (couldn't read the README: %v)", readErr)
	}
	return fmt.Sprintf(
		"I couldn't work out %s for %s%s. Please tell me, e.g. `%s`, where %s is recomp, decomp, reimplementation or toolkit (name every game if it ports several, e.g. `a Doom, Heretic and Hexen recomp from MS-DOS`).",
		joinAnd(missing), repoURL, why, addTemplate(repoURL), placeholderKind)
}

// Placeholders in the example add request of missingInfoText, for the moderator
// to fill in. A request still containing one is ignored (see hasPlaceholder).
const (
	placeholderGame      = "[Game Name]"
	placeholderKind      = "[Kind]"
	placeholderSystem    = "[Original System]"
	placeholderPlatforms = "[Platforms]"
)

// addTemplate is an add request for repoURL with placeholders for its details.
func addTemplate(repoURL string) string {
	return fmt.Sprintf("add this repo to the list %s , a %s %s for %s, for %s",
		repoURL, placeholderGame, placeholderKind, placeholderSystem, placeholderPlatforms)
}

// hasPlaceholder reports whether text still contains one of addTemplate's
// placeholders: the example was sent without filling it in.
func hasPlaceholder(text string) bool {
	lower := strings.ToLower(text)
	for _, p := range []string{placeholderGame, placeholderKind, placeholderSystem, placeholderPlatforms} {
		if strings.Contains(lower, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

// addTemplateButton copies addTemplate for repoURL, addressed to the bot so it
// can be pasted as is in a room the bot takes commands in.
func (b *Bot) addTemplateButton(repoURL string) button {
	return copyButton("Copy add request", b.userID.String()+" "+addTemplate(repoURL))
}

func (b *Bot) handleRemove(ctx context.Context, evt *event.Event, text string, intent *llm.Intent) {
	if !b.isModerator(ctx, evt.RoomID, evt.Sender) {
		b.reply(ctx, evt, "Only moderators can remove entries from the list.")
		return
	}
	repo, ok := b.repoFromIntent(text, intent)
	if !ok {
		b.reply(ctx, evt, "Which repository? e.g. `remove repo https://github.com/owner/repo from the list`.")
		return
	}
	existing, err := b.store.GetByRepo(ctx, repo.URL())
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to look up repo")
		markFailed(ctx)
		b.reply(ctx, evt, "Database error, sorry.")
		return
	} else if existing == nil {
		b.reply(ctx, evt, fmt.Sprintf("%s isn't in the list.", repo.URL()))
		return
	}
	entry := *existing
	// Optionally only remove some of a multi-game repo's games ("remove Hexen from repo X").
	if titles := intent.GameTitles(); len(titles) > 0 && len(existing.Games) > 1 {
		var games []store.GameRef
		for _, g := range existing.Games {
			if slices.ContainsFunc(titles, func(t string) bool { return strings.EqualFold(t, g.Game) }) {
				games = append(games, g)
			}
		}
		if len(games) == 0 {
			b.reply(ctx, evt, fmt.Sprintf("%s only lists %s.", repo.URL(), gamesFrom(existing.Games, " from ", igdbURLs(nil).bold, plainText)))
			return
		}
		if len(games) < len(existing.Games) {
			entry.Games, entry.GamesOnly = games, true
			msg := fmt.Sprintf("Removing %s from %s (keeping the rest).\n\nA moderator can react with **%s** to confirm or **%s** to cancel.",
				gamesFrom(games, " from ", igdbURLs(nil).bold, plainText), entry.RepoURL, reactOK, reactCancel)
			b.prompt(ctx, evt, "remove", entry, msg, nil)
			return
		}
	}
	// Optionally only remove some OSes ("remove macos for repo X").
	if len(intent.OSes) > 0 {
		var subset []string
		for _, os := range existing.OSes {
			if slices.Contains(intent.OSes, os) {
				subset = append(subset, os)
			}
		}
		if len(subset) == 0 {
			b.reply(ctx, evt, fmt.Sprintf("%s is only listed for %s.", repo.URL(), oses.JoinDisplay(existing.OSes)))
			return
		}
		entry.OSes = subset
	}
	msg := fmt.Sprintf("Removing %s from %s for %s.\n\nA moderator can react with **%s** to confirm or **%s** to cancel.",
		entry.RepoURL, oses.JoinDisplay(entry.OSes), subject(entry), reactOK, reactCancel)
	b.prompt(ctx, evt, "remove", entry, msg, nil)
}

// prompt posts a confirmation message, seeds the OK/Cancel reactions and records the pending action.
func (b *Bot) prompt(ctx context.Context, evt *event.Event, action string, entry store.Entry, msg string, mentions *event.Mentions) {
	promptID := b.sendButtons(ctx, evt, msg, mentions, b.promptButtonsFor(ctx, evt.RoomID))
	if promptID == "" {
		return
	}
	if err := b.promptSent(ctx, evt.RoomID, promptID, evt.Sender, action, entry, true); err != nil {
		markFailed(ctx)
		b.reply(ctx, evt, "Database error, sorry.")
	}
}

// promptSent makes promptID, already sent in room, an OK/Cancel prompt for action
// on entry requested by requestedBy (empty: whoever confirms it): it saves the
// pending action, seeds the reactions (when seedReactions is set) and pins
// link-detection prompts.
func (b *Bot) promptSent(ctx context.Context, room id.RoomID, promptID id.EventID, requestedBy id.UserID, action string, entry store.Entry, seedReactions bool) error {
	log := zerolog.Ctx(ctx)
	// A moderator may answer (here, or in another room asking about the same repo)
	// while the reactions and pin below are still being sent. Registered before the
	// pending action is saved, so closePrompt can wait for them instead of racing:
	// otherwise the pin could land after the unpin, or a seeded reaction after the redactions.
	done := make(chan struct{})
	b.promptSetup.Store(promptID, done)
	defer func() {
		close(done)
		b.promptSetup.Delete(promptID)
	}()
	err := b.store.SavePending(ctx, store.Pending{
		EventID: promptID.String(), RoomID: room.String(), Action: action,
		Entry: entry, RequestedBy: requestedBy.String(),
	})
	if err != nil {
		log.Err(err).Msg("Failed to save pending action")
		return err
	}
	if seedReactions {
		for _, key := range []string{reactOK, reactCancel} {
			if _, err := b.client.SendReaction(ctx, room, promptID, key); err != nil {
				log.Warn().Err(err).Str("key", key).Msg("Failed to add reaction")
			}
		}
	}
	// Pinning open link-detection prompts makes them easy to find from the room's pinned events.
	if action == "add" && entry.Detected {
		b.setPinned(ctx, room, promptID, true)
	}
	return nil
}

// addsSomethingNew reports whether an add request states details that differ from
// what's already stored for the repo (so it's an update rather than a duplicate).
func addsSomethingNew(existing *store.Entry, intent *llm.Intent) bool {
	return !store.SameGames(resolveGames(existing.Games, intent.Games), existing.Games) ||
		(intent.Kind != "" && intent.Kind != existing.Kind) ||
		!containsAll(existing.OSes, intent.OSes)
}

// handleRepoQuery answers "is <repo> in the list?".
func (b *Bot) handleRepoQuery(ctx context.Context, evt *event.Event, repo forge.Repo) {
	existing, err := b.store.GetByRepo(ctx, repo.URL())
	if err != nil {
		zerolog.Ctx(ctx).Err(err).Msg("Failed to look up repo")
		markFailed(ctx)
		b.reply(ctx, evt, "Database error, sorry.")
		return
	}
	if existing == nil {
		msg := fmt.Sprintf("%s isn't in the list.", repo.URL())
		if pending, err := b.store.HasPendingAddForRepo(ctx, repo.URL()); err == nil && pending {
			msg += " It's waiting for a moderator to confirm adding it."
		}
		b.reply(ctx, evt, msg)
		return
	}
	msg := fmt.Sprintf("Yes, %s is in the list: %s.", existing.RepoURL, describe(*existing))
	if existing.Extra != "" {
		msg += formatExtra(existing.Extra)
	}
	b.reply(ctx, evt, msg)
}

// maxListed is how many repositories one reply may list with links; beyond that the
// bot lists just the game titles so it doesn't flood the room.
const maxListed = 15

// maxListAll is how many repositories a reply lists with links when the user
// explicitly asks for all of them.
const maxListAll = 100

// maxTitles caps the titles-only summary.
const maxTitles = 40

// handleQuery runs a search: every filter the user stated (games, original systems,
// kind, target platforms) narrows the list, resolved by the intent call. Toolkits
// only show up when asked for; otherwise the reply just mentions how many matched.
func (b *Bot) handleQuery(ctx context.Context, evt *event.Event, intent *llm.Intent) {
	log := zerolog.Ctx(ctx)
	all, err := b.store.All(ctx)
	if err != nil {
		log.Err(err).Msg("Query failed")
		markFailed(ctx)
		b.reply(ctx, evt, "Database error, sorry.")
		return
	}
	if len(all) == 0 {
		b.reply(ctx, evt, "The list is empty so far.")
		return
	}

	titles := intent.Titles
	if named := intent.GameTitles(); len(titles) == 0 && len(named) > 0 {
		// The model found no match; a plain substring search catches anything it missed.
		for _, name := range named {
			if found, err := b.store.SearchGames(ctx, name); err == nil {
				for _, t := range matchingTitles(found, []string{name}) {
					if !slices.Contains(titles, t) {
						titles = append(titles, t)
					}
				}
			}
		}
		if len(titles) == 0 {
			b.reply(ctx, evt, noMatch(intent))
			return
		}
	}
	intent.Titles = titles // so results show the games asked about
	if len(intent.Systems) == 0 && intent.System() != "" && len(titles) == 0 {
		// A system the list doesn't have at all.
		b.reply(ctx, evt, noMatch(intent))
		return
	}

	countOnly := intent.Count || intent.GroupBy != ""
	entries, toolkits, otherKinds := search(all, titles, intent, !countOnly)
	if countOnly {
		b.reply(ctx, evt, formatCount(entries, toolkits, intent))
		return
	}
	msg := formatResult(entries, intent, len(titles) > 0)
	if otherKinds {
		msg = strings.TrimSuffix(noMatch(intent), ".") + ", but there's this:\n\n" + msg
	}
	b.reply(ctx, evt, msg+toolkitsHint(toolkits, len(entries) > 0))
}

// formatResult renders a search result: links for a small result, or for up to
// maxListAll entries when the user asked for all of them; otherwise just the titles.
func formatResult(entries []store.Entry, intent *llm.Intent, namedGames bool) string {
	f := gameFilter{intent.Titles, intent.Systems}
	switch {
	case len(entries) == 0:
		return noMatch(intent)
	case intent.ListAll && len(entries) > maxListAll:
		return formatEntries(entries[:maxListAll], f) + fmt.Sprintf(
			"\n…and %d more of %d. Narrow it down by system, kind or platform to see the rest.", len(entries)-maxListAll, len(entries))
	case !intent.ListAll && len(entries) > maxListed:
		return formatTitles(entries, f, namedGames)
	default:
		return formatEntries(entries, f)
	}
}

// search applies a query's filters (titles, original systems, kind, target
// platforms) to the list and hides toolkits unless they were asked for.
// People say "recomp" loosely for any port, so when fallback is set and the
// kind filter alone leaves nothing, search drops it and returns the other
// kinds' matches with otherKinds set ("where's the Melee recomp?" finds the decomp).
func search(all []store.Entry, titles []string, intent *llm.Intent, fallback bool) (entries []store.Entry, toolkits int, otherKinds bool) {
	filter := func(kind string) []store.Entry {
		out := slices.DeleteFunc(slices.Clone(all), func(e store.Entry) bool {
			return (len(titles) > 0 && !hasAnyTitle(e, titles)) ||
				(len(intent.Systems) > 0 && !hasAnySystem(e, intent.Systems)) ||
				(kind != "" && e.Kind != kind)
		})
		if len(intent.OSes) > 0 {
			out = filterOSes(out, intent.OSes)
		}
		return out
	}
	entries, toolkits = splitToolkits(filter(intent.Kind), intent.Kind)
	if len(entries) > 0 || !fallback || intent.Kind == "" || intent.Kind == store.KindToolkit {
		return entries, toolkits, false
	}
	if alt, _ := splitToolkits(filter(""), ""); len(alt) > 0 {
		return alt, toolkits, true
	}
	return entries, toolkits, false
}

// splitToolkits removes toolkits from a search result unless the user asked for
// them (kind), returning how many were removed.
func splitToolkits(entries []store.Entry, kind string) ([]store.Entry, int) {
	if kind == store.KindToolkit {
		return entries, 0
	}
	n := len(entries)
	entries = slices.DeleteFunc(entries, func(e store.Entry) bool { return e.Kind == store.KindToolkit })
	return entries, n - len(entries)
}

// toolkitsHint mentions toolkits that a search matched but didn't show.
func toolkitsHint(n int, shown bool) string {
	if n == 0 {
		return ""
	}
	what := "a toolkit matches"
	if n > 1 {
		what = fmt.Sprintf("%d toolkits match", n)
	}
	if shown {
		return fmt.Sprintf("\n\n(%s too; ask for toolkits to see them.)", what)
	}
	return fmt.Sprintf(" However, %s; ask for toolkits to see them.", what)
}

// noMatch describes an empty search result in terms of what the user asked.
func noMatch(intent *llm.Intent) string {
	what := "anything"
	if intent.Kind != "" {
		what = "any " + intent.Kind
	}
	msg := "I don't have " + what + " in the list"
	from := " from "
	if intent.Kind == store.KindToolkit {
		from = " for "
	}
	switch {
	case len(intent.GameTitles()) > 0:
		msg += " for " + joinAnd(intent.GameTitles())
	case len(intent.Titles) > 0:
		msg += " for " + joinAnd(intent.Titles)
	}
	switch {
	case intent.System() != "":
		msg += from + intent.System()
	case len(intent.Systems) > 0:
		msg += from + joinAnd(intent.Systems)
	}
	if len(intent.OSes) > 0 {
		msg += " on " + oses.JoinDisplay(intent.OSes)
	}
	return msg + "."
}

// formatTitles summarizes a large result as game titles (or toolkit systems) only.
// namedGames says the user already asked about specific games, so the hint
// suggests other ways to narrow the result instead of naming a game.
func formatTitles(entries []store.Entry, f gameFilter, namedGames bool) string {
	var groups []string
	for _, e := range entries {
		for _, h := range headings(e, f) {
			if !slices.Contains(groups, h) {
				groups = append(groups, h)
			}
		}
	}
	var sb strings.Builder
	what, ask := "games", "game"
	if entries[0].Kind == store.KindToolkit {
		what, ask = "systems", "system" // a large result is all toolkits or none
	}
	hint := fmt.Sprintf("Ask about a specific %s for the links, or ask me to list all of them.", ask)
	if namedGames {
		hint = "Narrow it down by system, kind or platform for the links, or ask me to list all of them."
	}
	fmt.Fprintf(&sb, "%d repositories for %d %s match. %s\n\n", len(entries), len(groups), what, hint)
	for i, g := range groups {
		if i == maxTitles {
			fmt.Fprintf(&sb, "- …and %d more\n", len(groups)-maxTitles)
			break
		}
		fmt.Fprintf(&sb, "- %s\n", g)
	}
	return sb.String()
}

// titlesOfEntries returns the distinct titles of entries' games that f is about.
func titlesOfEntries(entries []store.Entry, f gameFilter) []string {
	var out []string
	for _, e := range entries {
		for _, g := range f.games(e) {
			if !slices.Contains(out, g.Game) {
				out = append(out, g.Game)
			}
		}
	}
	return out
}

// formatEntries lists entries under one heading per game and system, in the
// order each heading first appears. Entries arrive sorted by game and URL, so
// one game's systems interleave and must be regrouped here; otherwise a
// heading would repeat and read as if it described the line before it. A
// repository that ports several games is listed under each game f is about.
func formatEntries(entries []store.Entry, f gameFilter) string {
	var order []string
	groups := map[string][]store.Entry{}
	for _, e := range entries {
		for _, h := range headings(e, f) {
			if _, ok := groups[h]; !ok {
				order = append(order, h)
			}
			groups[h] = append(groups[h], e)
		}
	}
	var sb strings.Builder
	for i, h := range order {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(h + "\n")
		for _, e := range groups[h] {
			fmt.Fprintf(&sb, "- %s — %s — %s\n", e.Kind, oses.JoinDisplay(sortOSes(e.OSes)), e.RepoURL)
		}
	}
	return sb.String()
}

// headings group search results: "**Game** (System)" for each game f is
// about, or "**System** toolkits".
func headings(e store.Entry, f gameFilter) []string {
	if e.Kind == store.KindToolkit {
		var out []string
		for _, g := range f.games(e) {
			out = append(out, fmt.Sprintf("**%s** toolkits", g.OriginalSystem))
		}
		return out
	}
	var out []string
	for _, g := range f.games(e) {
		out = append(out, fmt.Sprintf("**%s** (%s)", g.Game, g.OriginalSystem))
	}
	return out
}

// describe says what an entry is, e.g. "recomp of **Game** from System, for
// Windows and Linux" or "toolkit for **System** games, running on Linux".
func describe(e store.Entry) string { return describeLinked(e, nil) }

// describeLinked is describe with the games and systems linked to their IGDB
// pages when links has them.
func describeLinked(e store.Entry, links igdbURLs) string {
	platforms := oses.JoinDisplay(sortOSes(e.OSes))
	if e.Kind == store.KindToolkit {
		return fmt.Sprintf("toolkit for **%s** games, running on %s", toolkitSystems(e, links.linkedSystem), platforms)
	}
	return fmt.Sprintf("%s of %s, for %s", e.Kind, gamesFrom(e.Games, " from ", links.bold, links.linkedSystem), platforms)
}

// subject names what an entry is for: "game **Game** on System", "games
// **A** and **B** on System" or "the **System** toolkit".
func subject(e store.Entry) string {
	if e.Kind == store.KindToolkit {
		return fmt.Sprintf("the **%s** toolkit", toolkitSystems(e, plainText))
	}
	what := "game "
	if len(e.Games) > 1 {
		what = "games "
	}
	return what + gamesFrom(e.Games, " on ", igdbURLs(nil).bold, plainText)
}

func filterOSes(entries []store.Entry, want []string) []store.Entry {
	var out []store.Entry
	for _, e := range entries {
		var keep []string
		for _, os := range e.OSes {
			if slices.Contains(want, os) {
				keep = append(keep, os)
			}
		}
		if len(keep) > 0 {
			e.OSes = keep
			out = append(out, e)
		}
	}
	return out
}

func sortOSes(list []string) []string {
	out := slices.Clone(list)
	slices.SortFunc(out, func(a, b string) int { return slices.Index(oses.All, a) - slices.Index(oses.All, b) })
	return out
}

func containsAll(have, want []string) bool {
	for _, w := range want {
		if !slices.Contains(have, w) {
			return false
		}
	}
	return true
}

func joinAnd(items []string) string {
	if len(items) <= 1 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// mention renders a user mention for messages.
func mention(userID id.UserID) string {
	return fmt.Sprintf("[%s](%s)", userID.String(), matrixToURL(userID))
}
