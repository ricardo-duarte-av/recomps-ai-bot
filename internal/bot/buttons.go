package bot

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// Buttons in messages, MSC4604 (unstable prefixes): prompts get OK/Cancel buttons
// and help requests a button copying a fill-in add request. Clients without
// MSC4604 ignore the extra field and show the text, which still asks for
// reactions, so reactions keep working everywhere.
const (
	buttonsKey     = "com.beeper.msc4604.buttons"
	buttonPressKey = "com.beeper.msc4604.button_press"
	botCommandKey  = "org.matrix.msc4391.command"
)

// eventCommandInvocation is the event a client sends for a pressed command
// button with hide_invocation set (MSC4391's hidden command invocation).
var eventCommandInvocation = event.Type{Type: "org.matrix.msc4391.command_invocation", Class: event.MessageEventType}

// IDs of the prompt buttons, also used as their MSC4391 command names.
const (
	buttonOK     = "ok"
	buttonCancel = "cancel"
	buttonCopy   = "copy"
)

type button struct {
	ID          string        `json:"id"`
	Label       string        `json:"label"`
	Style       string        `json:"style,omitempty"`
	Action      *buttonAction `json:"action,omitempty"` // nil: disabled
	TargetUsers []id.UserID   `json:"target_users,omitempty"`
}

type buttonAction struct {
	Type           string `json:"type"`
	Command        string `json:"command,omitempty"`
	HideInvocation bool   `json:"hide_invocation,omitempty"`
	Text           string `json:"text,omitempty"`
}

// promptButtons are a prompt's OK and Cancel buttons. Pressing one sends a hidden
// command invocation, so the room doesn't fill up with "Clicked OK" messages.
// mods, when known, limits who the client offers the buttons to; the press is
// checked against the moderator level either way.
func promptButtons(mods []id.UserID) []button {
	cmd := func(name string) *buttonAction {
		return &buttonAction{Type: "command", Command: name, HideInvocation: true}
	}
	return []button{
		{ID: buttonOK, Label: reactOK, Style: "success", Action: cmd(buttonOK), TargetUsers: mods},
		{ID: buttonCancel, Label: reactCancel, Style: "danger", Action: cmd(buttonCancel), TargetUsers: mods},
	}
}

// copyButton copies text to the clipboard; no event is sent when it's pressed.
func copyButton(label, text string) button {
	return button{ID: buttonCopy, Label: label, Style: "primary", Action: &buttonAction{Type: "copy", Text: text}}
}

// withButtons wraps content with buttons for sending.
func withButtons(content *event.MessageEventContent, buttons []button) *event.Content {
	if len(buttons) == 0 {
		return &event.Content{Parsed: content}
	}
	return &event.Content{Parsed: content, Raw: map[string]any{buttonsKey: buttons}}
}

// promptButtonsFor is promptButtons offered to room's moderators. Without the
// moderator list (or with nobody in it) the buttons are offered to everyone.
func (b *Bot) promptButtonsFor(ctx context.Context, room id.RoomID) []button {
	mods, err := b.roomModerators(ctx, room)
	if err != nil {
		zerolog.Ctx(ctx).Warn().Err(err).Msg("Couldn't list moderators for the prompt buttons; offering them to everyone")
		mods = nil
	}
	return promptButtons(mods)
}

// buttonPress is the press of a button, from a hidden command invocation or a
// visible message.
type buttonPress struct {
	EventID  id.EventID `json:"event_id"`
	ButtonID string     `json:"button_id"`
}

// parseButtonPress reads the pressed button from an event's content, and the
// MSC4391 command it ran. ok is false when the content isn't a button press.
func parseButtonPress(evt *event.Event) (press buttonPress, command string, ok bool) {
	var content struct {
		Press   *buttonPress `json:"com.beeper.msc4604.button_press"`
		Command *struct {
			Command string `json:"command"`
		} `json:"org.matrix.msc4391.command"`
	}
	if len(evt.Content.VeryRaw) > 0 {
		if json.Unmarshal(evt.Content.VeryRaw, &content) != nil {
			return press, "", false
		}
	} else if evt.Content.Raw != nil {
		raw, err := json.Marshal(evt.Content.Raw)
		if err != nil || json.Unmarshal(raw, &content) != nil {
			return press, "", false
		}
	}
	if content.Press == nil || content.Press.EventID == "" || content.Press.ButtonID == "" {
		return press, "", false
	}
	if content.Command != nil {
		command = content.Command.Command
	}
	return *content.Press, command, true
}

// isButtonPress reports whether a message is a (visible) button press.
func isButtonPress(evt *event.Event) bool {
	_, _, ok := parseButtonPress(evt)
	return ok
}

// classifyButton maps a pressed prompt button to confirm or cancel, by its ID,
// or by the command it ran when the ID isn't one of ours.
func classifyButton(buttonID, command string) (confirm, cancel bool) {
	for _, k := range []string{buttonID, command} {
		switch strings.ToLower(k) {
		case buttonOK:
			return true, false
		case buttonCancel:
			return false, true
		}
	}
	return false, false
}

// onButtonPress handles a pressed OK/Cancel button like the matching reaction.
// Like reactions, presses aren't filtered by timestamp: a moderator may answer
// while the bot is offline.
func (b *Bot) onButtonPress(ctx context.Context, evt *event.Event) {
	if evt.Sender == b.userID || b.ignored[evt.Sender] || (!b.commandRoom(evt.RoomID) && (b.logRoom == "" || evt.RoomID != b.logRoom)) {
		return
	}
	press, command, ok := parseButtonPress(evt)
	if !ok {
		return
	}
	confirm, cancel := classifyButton(press.ButtonID, command)
	if !confirm && !cancel {
		return
	}
	go func() {
		ctx, cancelCtx := context.WithTimeout(context.Background(), time.Minute)
		defer cancelCtx()
		log := b.log.With().Stringer("room", evt.RoomID).Stringer("sender", evt.Sender).
			Stringer("prompt", press.EventID).Str("button", press.ButtonID).Logger()
		ctx = log.WithContext(ctx)
		b.handleAnswer(ctx, evt, press.EventID, confirm, "")
	}()
}

// removeButtons edits the bot's message promptID to drop its buttons, keeping the
// text. Messages without buttons (prompts from before buttons were added) are
// left alone.
func (b *Bot) removeButtons(ctx context.Context, roomID id.RoomID, promptID id.EventID) {
	log := zerolog.Ctx(ctx).With().Stringer("room", roomID).Stringer("prompt", promptID).Logger()
	evt, err := b.client.GetEvent(ctx, roomID, promptID)
	if err != nil {
		log.Warn().Err(err).Msg("Failed to fetch the prompt to remove its buttons")
		return
	}
	if evt.Type == event.EventEncrypted {
		if err := evt.Content.ParseRaw(evt.Type); err != nil {
			log.Warn().Err(err).Msg("Failed to parse the encrypted prompt")
			return
		}
		if evt, err = b.crypto.Decrypt(ctx, evt); err != nil {
			log.Warn().Err(err).Msg("Failed to decrypt the prompt to remove its buttons")
			return
		}
	} else if err := evt.Content.ParseRaw(evt.Type); err != nil {
		log.Warn().Err(err).Msg("Failed to parse the prompt")
		return
	}
	if _, has := evt.Content.Raw[buttonsKey]; !has {
		return
	}
	edit := buttonlessEdit(evt.Content.AsMessage(), promptID)
	if _, err := b.client.SendMessageEvent(ctx, roomID, event.EventMessage, edit); err != nil {
		log.Warn().Err(err).Msg("Failed to edit the buttons out of the prompt")
	}
}

// buttonlessEdit is an edit of the message original (with content) carrying the
// same text and no buttons. Nobody is pinged again.
func buttonlessEdit(content *event.MessageEventContent, original id.EventID) *event.MessageEventContent {
	c := *content
	c.RelatesTo = nil // the reply relation isn't part of the new content
	c.NewContent = nil
	c.SetEdit(original)
	return &c
}
