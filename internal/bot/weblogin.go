package bot

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/format"
	"maunium.net/go/mautrix/id"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/oses"
	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
)

// webLoginCommand reports whether text asks for a web page sign-in link.
func webLoginCommand(text string) bool {
	t := strings.Join(strings.Fields(strings.ToLower(strings.Trim(strings.TrimSpace(text), "!?."))), " ")
	return t == "web login" || t == "login" || t == "web sign in" || t == "sign in"
}

// handleWebLogin gives a moderator of the log room a one-time link that signs
// them in to the web page, where they can edit entries. Links are only given
// out in the log room.
func (b *Bot) handleWebLogin(ctx context.Context, evt *event.Event) {
	log := zerolog.Ctx(ctx)
	if !b.cfg.CanEdit() {
		b.reply(ctx, evt, "Editing on the web page isn't configured (set `web.public_url` and `matrix.log_room` in config.yaml).")
		return
	}
	if evt.RoomID != b.logRoom {
		b.reply(ctx, evt, "Sign-in links for the web page are only given out in the log room.")
		return
	}
	if !b.isModerator(ctx, evt.RoomID, evt.Sender) {
		b.reply(ctx, evt, "Only moderators of this room can sign in to edit the web page.")
		return
	}
	token, err := b.store.CreateLoginToken(ctx, evt.Sender.String())
	if err != nil {
		log.Err(err).Msg("Failed to create a web login token")
		markFailed(ctx)
		b.reply(ctx, evt, "Database error, sorry.")
		return
	}
	log.Info().Msg("Gave out a web sign-in link")
	// The token is in the fragment, which browsers never send to a server, so
	// link previews can't use it up.
	b.replyNoPings(ctx, evt, fmt.Sprintf("Your sign-in link for the web page (works once, for %d minutes): %s#login=%s",
		int(store.LoginTokenTTL/time.Minute), b.cfg.Web.PublicURL, token))
}

// WebCanEdit reports whether userID may edit entries on the web page: a
// moderator of the log room, checked on every edit.
func (b *Bot) WebCanEdit(ctx context.Context, userID string) bool {
	if b.client == nil || b.logRoom == "" {
		return false
	}
	return b.isModerator(ctx, b.logRoom, id.UserID(userID))
}

// WebSignedIn tells the log room that userID used a sign-in link.
func (b *Bot) WebSignedIn(ctx context.Context, userID string) {
	b.postLog(ctx, fmt.Sprintf("%s signed in to the web page", userPill(b.userDisplayName(ctx, b.logRoom, id.UserID(userID)), userID)))
}

// WebEdited tells the log room what userID changed on the web page, and has
// the new games linked to IGDB and the archivist sync the list.
func (b *Bot) WebEdited(ctx context.Context, userID string, before, after store.Entry) {
	who := userPill(b.userDisplayName(ctx, b.logRoom, id.UserID(userID)), userID)
	b.postLog(ctx, fmt.Sprintf("Edited %s on the web page by %s: %s", after.RepoURL, who, editSummary(before, after)))
	b.igdb.Kick()
	b.archivist.Kick()
}

// postLog posts a markdown line to the log room.
func (b *Bot) postLog(ctx context.Context, md string) {
	if b.client == nil || b.logRoom == "" {
		return
	}
	content := format.RenderMarkdown(md, true, false)
	content.MsgType = event.MsgNotice
	if _, err := b.client.SendMessageEvent(ctx, b.logRoom, event.EventMessage, &content); err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Failed to post to the log room")
	}
}

// editSummary describes what an edit changed, e.g. "games **A** (_N64_) →
// **B** (_N64_); platforms _Windows_ → _Windows and Linux_".
func editSummary(before, after store.Entry) string {
	games := func(e store.Entry) string {
		if e.Kind == store.KindToolkit {
			return "toolkit for _" + escapeLinkText(strings.Join(e.Systems(), ", ")) + "_"
		}
		return gamesFrom(e.Games, " from ",
			func(g store.GameRef) string { return "**" + escapeLinkText(g.Game) + "**" },
			func(s string) string { return "_" + escapeLinkText(s) + "_" })
	}
	var parts []string
	if !slices.Equal(before.Games, after.Games) || (before.Kind == store.KindToolkit) != (after.Kind == store.KindToolkit) {
		parts = append(parts, "games "+games(before)+" → "+games(after))
	}
	if before.Kind != after.Kind {
		parts = append(parts, "type "+before.Kind+" → "+after.Kind)
	}
	b, a := sortOSes(before.OSes), sortOSes(after.OSes)
	if !slices.Equal(b, a) {
		parts = append(parts, "platforms _"+oses.JoinDisplay(b)+"_ → _"+oses.JoinDisplay(a)+"_")
	}
	if before.Extra != after.Extra {
		switch {
		case after.Extra == "":
			parts = append(parts, "extra info removed")
		case before.Extra == "":
			parts = append(parts, "extra info added")
		default:
			parts = append(parts, "extra info changed")
		}
	}
	if len(parts) == 0 {
		return "nothing changed"
	}
	return strings.Join(parts, "; ")
}
