package bot

import (
	"encoding/json"
	"strings"
	"testing"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

func TestWithButtonsJSON(t *testing.T) {
	content := &event.MessageEventContent{MsgType: event.MsgText, Body: "Adding x"}
	raw, err := json.Marshal(withButtons(content, promptButtons([]id.UserID{"@mod:example.org"})))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["body"] != "Adding x" || got["msgtype"] != "m.text" {
		t.Errorf("message fields lost: %s", raw)
	}
	buttons, _ := got[buttonsKey].([]any)
	if len(buttons) != 2 {
		t.Fatalf("buttons = %s", raw)
	}
	ok := buttons[0].(map[string]any)
	action := ok["action"].(map[string]any)
	if ok["id"] != "ok" || ok["label"] != "OK" || ok["style"] != "success" ||
		action["type"] != "command" || action["command"] != "ok" || action["hide_invocation"] != true {
		t.Errorf("OK button = %v", ok)
	}
	if users, _ := ok["target_users"].([]any); len(users) != 1 || users[0] != "@mod:example.org" {
		t.Errorf("target_users = %v", ok["target_users"])
	}
	raw, _ = json.Marshal(promptButtons(nil)[0])
	if strings.Contains(string(raw), "target_users") {
		t.Errorf("no moderators known should offer the button to everyone: %s", raw)
	}
	raw, _ = json.Marshal(withButtons(content, nil))
	if strings.Contains(string(raw), buttonsKey) {
		t.Errorf("no buttons should add no field: %s", raw)
	}
}

func TestCopyButtonJSON(t *testing.T) {
	b := testBot()
	raw, _ := json.Marshal(b.addTemplateButton("https://github.com/o/r"))
	want := `{"id":"copy","label":"Copy add request","style":"primary","action":{"type":"copy","text":"@recompbot:example.org add this repo to the list https://github.com/o/r , a [Game Name] [Kind] for [Original System], for [Platforms]"}}`
	if string(raw) != want {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
}

func TestParseButtonPress(t *testing.T) {
	hidden := &event.Event{Type: eventCommandInvocation, Content: event.Content{VeryRaw: json.RawMessage(`{
		"m.mentions": {"user_ids": ["@recompbot:example.org"]},
		"com.beeper.msc4604.button_press": {"event_id": "$prompt", "button_id": "cancel"},
		"org.matrix.msc4391.command": {"command": "cancel"}
	}`)}}
	press, cmd, ok := parseButtonPress(hidden)
	if !ok || press.EventID != "$prompt" || press.ButtonID != "cancel" || cmd != "cancel" {
		t.Errorf("hidden: %+v %q %v", press, cmd, ok)
	}
	// A visible invocation as the syncer hands it over: parsed, with Raw set.
	visible := &event.Event{Type: event.EventMessage, Content: event.Content{VeryRaw: json.RawMessage(`{
		"msgtype": "m.text", "body": "Clicked \"OK\"",
		"com.beeper.msc4604.button_press": {"event_id": "$prompt", "button_id": "ok"}
	}`)}}
	if err := visible.Content.ParseRaw(visible.Type); err != nil {
		t.Fatal(err)
	}
	if !isButtonPress(visible) {
		t.Error("visible press not recognized")
	}
	plain := &event.Event{Type: event.EventMessage, Content: event.Content{VeryRaw: json.RawMessage(`{"msgtype":"m.text","body":"hi"}`)}}
	if isButtonPress(plain) {
		t.Error("plain message taken for a press")
	}
	half := &event.Event{Content: event.Content{VeryRaw: json.RawMessage(`{"com.beeper.msc4604.button_press":{"event_id":"$p"}}`)}}
	if isButtonPress(half) {
		t.Error("press without a button ID accepted")
	}
}

func TestClassifyButton(t *testing.T) {
	for _, c := range []struct {
		id, cmd        string
		confirm, abort bool
	}{
		{"ok", "", true, false},
		{"cancel", "", false, true},
		{"other", "ok", true, false},
		{"other", "meow", false, false},
	} {
		if confirm, cancel := classifyButton(c.id, c.cmd); confirm != c.confirm || cancel != c.abort {
			t.Errorf("classifyButton(%q, %q) = %v, %v", c.id, c.cmd, confirm, cancel)
		}
	}
}

func TestButtonlessEdit(t *testing.T) {
	orig := &event.MessageEventContent{
		MsgType: event.MsgText, Body: "Adding x", Format: event.FormatHTML, FormattedBody: "<b>Adding</b> x",
		Mentions:  &event.Mentions{UserIDs: []id.UserID{"@mod:example.org"}},
		RelatesTo: (&event.RelatesTo{}).SetReplyTo("$request"),
	}
	edit := buttonlessEdit(orig, "$prompt")
	raw, _ := json.Marshal(edit)
	var got map[string]any
	_ = json.Unmarshal(raw, &got)
	rel := got["m.relates_to"].(map[string]any)
	if rel["rel_type"] != "m.replace" || rel["event_id"] != "$prompt" {
		t.Errorf("relation = %v", rel)
	}
	if m := got["m.mentions"].(map[string]any); len(m) != 0 {
		t.Errorf("edit pings again: %v", m)
	}
	nc := got["m.new_content"].(map[string]any)
	if nc["body"] != "Adding x" || nc["formatted_body"] != "<b>Adding</b> x" || nc["m.relates_to"] != nil || nc[buttonsKey] != nil {
		t.Errorf("new content = %v", nc)
	}
	if orig.RelatesTo == nil || orig.NewContent != nil {
		t.Error("original content modified")
	}
}

func TestHasPlaceholder(t *testing.T) {
	if !hasPlaceholder(addTemplate("https://github.com/o/r")) {
		t.Error("intact template not caught")
	}
	if !hasPlaceholder("add this repo to the list https://github.com/o/r , a Chorensha recomp for Neo Geo, for [platforms]") {
		t.Error("half-filled template not caught")
	}
	if hasPlaceholder("add this repo to the list https://github.com/o/r , a Chorensha recomp for Neo Geo, for windows") {
		t.Error("filled template caught")
	}
}

func TestOtherGamesButtons(t *testing.T) {
	b := otherGamesButtons(nil)
	if b[0].ID != buttonOK || b[0].Label != "Add" || b[1].ID != buttonCancel || b[1].Label != "Dismiss" {
		t.Errorf("buttons = %+v", b)
	}
	if p := promptButtons(nil); p[0].Label != reactOK || p[1].Label != reactCancel {
		t.Error("relabeling changed the prompt buttons")
	}
}
