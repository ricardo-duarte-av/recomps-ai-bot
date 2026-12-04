// Package llm wraps the OpenAI API calls used to interpret chat messages and READMEs.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"

	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/oses"
	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/store"
	"github.com/ricardo-duarte-av/recomps-ai-bot/internal/systems"
)

type Client struct {
	api             openai.Client
	model           string
	reasoningEffort string
}

func New(apiKey, model, baseURL, reasoningEffort string) *Client {
	opts := []option.RequestOption{option.WithAPIKey(apiKey)}
	if baseURL != "" {
		opts = append(opts, option.WithBaseURL(baseURL))
	}
	return &Client{api: openai.NewClient(opts...), model: model, reasoningEffort: reasoningEffort}
}

// Intent is what the user wants, as understood from their message.
type Intent struct {
	Intent  string `json:"intent"` // add | remove | query | complex_query | unknown
	RepoURL string `json:"repo_url"`
	// Games are the original games the user names, each with its original
	// system when stated (a system alone, e.g. "N64 recomps", has an empty title).
	Games []store.GameRef `json:"games"`
	Kind  string          `json:"kind"` // recomp | decomp | reimpl | toolkit | "" (unspecified)
	OSes  []string        `json:"oses"`

	// Search filters (query intent only), resolved against what's in the list.
	Titles  []string `json:"titles"`  // exact game titles in the list
	Systems []string `json:"systems"` // exact original systems in the list
	ListAll bool     `json:"list_all"`
	Count   bool     `json:"count"`    // "how many …?"
	GroupBy string   `json:"group_by"` // breakdown: kind | system | platform | game | ""
}

// GroupBy values.
var GroupBys = []string{"kind", "system", "platform", "game"}

// HasFilter reports whether a query narrows the list down in any way.
func (i *Intent) HasFilter() bool {
	return i.RepoURL != "" || len(i.Games) > 0 || i.Kind != "" ||
		len(i.OSes) > 0 || len(i.Titles) > 0 || len(i.Systems) > 0
}

// GameTitles returns the titles of the games the user named.
func (i *Intent) GameTitles() []string {
	return store.Entry{Games: i.Games}.Titles()
}

// System returns the first original system the user named, or "".
func (i *Intent) System() string {
	for _, g := range i.Games {
		if g.OriginalSystem != "" {
			return g.OriginalSystem
		}
	}
	return ""
}

// fillSystems gives games without an original system the first one named,
// since "a Doom and Heretic recomp from MS-DOS" names it once for both, then
// normalizes them and drops duplicates.
func fillSystems(games []store.GameRef) []store.GameRef {
	system := ""
	for _, g := range games {
		if g.OriginalSystem != "" {
			system = g.OriginalSystem
			break
		}
	}
	out := slices.Clone(games)
	for i := range out {
		if out[i].OriginalSystem == "" {
			out[i].OriginalSystem = system
		}
	}
	return store.NormalizeGames(out)
}

// RepoInfo is what was extracted from a README.
type RepoInfo struct {
	// InScope is false for repos that are neither a recomp/decomp/reimpl/port of a
	// specific game nor a recomp/decomp toolkit for a system (emulators, libraries,
	// mods, unrelated software).
	InScope bool `json:"in_scope"`
	// Games are the original games the repository ports; a toolkit has one
	// with an empty title and the system whose games it works on.
	Games []store.GameRef `json:"games"`
	// OtherGames are further games the README says the repository may also
	// support (sequels or expansions it can run, other games of the same
	// engine, partial or planned support), for a moderator to check.
	OtherGames []store.GameRef `json:"other_games"`
	Kind       string          `json:"kind"`
	OSes       []string        `json:"oses"`
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func enumProp(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}

func osesProp(desc string) map[string]any {
	return map[string]any{"type": "array", "description": desc, "items": map[string]any{"type": "string", "enum": oses.All}}
}

// gamesProp is an array of {game, original_system} objects.
func gamesProp(desc, gameDesc, systemDesc string) map[string]any {
	return map[string]any{"type": "array", "description": desc, "items": objectSchema(map[string]any{
		"game":            strProp(gameDesc),
		"original_system": strProp(systemDesc),
	})}
}

func objectSchema(props map[string]any) map[string]any {
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return map[string]any{"type": "object", "properties": props, "required": keys, "additionalProperties": false}
}

var osRules = `Target platforms can be operating systems or consoles/handhelds (a port from one console to another, e.g. a SNES game recompiled to run on the Nintendo 3DS, targets "3ds"). Canonical platform values: ` + strings.Join(oses.All, ", ") + `.
Map distributions and devices onto them: Steam Deck, SteamOS, Fedora, Ubuntu, Debian, Arch, Mint and any other Linux distro => linux; OSX, OS X, Mac, macOS => macos; Win/PC => windows; Nintendo Switch => switch; New 3DS/2DS => 3ds; DSi => nds; PlayStation Vita => vita; Xbox Series X|S => xboxone; browser/WebAssembly => web.`

const intentPrompt = `You interpret chat messages sent to a Matrix bot that maintains a list of game recompilations ("recomps"), decompilations ("decomps"), reimplementations ("reimpls") and the toolkits used to make them (static recompilers, decompilation tooling and runtimes for a console, e.g. N64Recomp).
Classify the message into exactly one intent:
- "add": the user asks to add a repository to the list.
- "remove": the user asks to remove a repository from the list.
- "query": anything that asks about the list: whether a game, series, system, platform or repository is in it, what's available, what runs where. When in doubt and the message names a game, system, platform or repository, it's a query.
- "complex_query": a question about the list that the query fields below can't express on their own: comparisons ("are there more N64 decomps or recomps?"), set operations and exclusions ("games with both a recomp and a decomp", "what isn't on Windows?", "what runs on both Switch and Linux?"), superlatives that need several lookups, several questions in one message, or open-ended questions about what's in the list. A plain search, count or breakdown with the fields below is a "query", not a "complex_query".
- "unknown": only messages with nothing to look up (greetings, thanks, "what can you do?", unrelated chat).
Extract only what the user explicitly states; use "", [] or false for anything not stated. Do not guess.
- repo_url: the repository URL if present.
- games: the original games the user names, one item per game, each with:
  - game: the original game's title, spelled out in full when the user uses a well-known abbreviation (e.g. "OoT" => "The Legend of Zelda: Ocarina of Time", "SM64" => "Super Mario 64"); "" when only a system is named.
  - original_system: the console/platform the game originally ran on, if stated (e.g. "Nintendo 64", "Game Boy Advance", "PlayStation 2"), using the matching name from the canonical original systems below when one fits.
  A repository can port several games: "a Doom, Heretic and Hexen recomp from MS-DOS" => three items, each with original_system "MS-DOS" (a system stated once applies to every game). Never put several games in one item. "N64 recomps" => one item with game "" and original_system "Nintendo 64". [] if neither is stated.
- kind: "recomp", "decomp" or "reimpl" (reimplementation) if stated; "toolkit" if the user asks about or adds tools for making recomps/decomps rather than games (recompilers, toolkits, frameworks, runtimes, e.g. "which N64 recompilers are there?", "tools to recompile PS3 games"); otherwise "".
- oses: target platforms (operating systems or consoles) the user mentions (for add: platforms the port runs on; for query/remove: platforms the user wants to play on).
Distinguish the original system (where the game came FROM) from target platforms (where the port RUNS): "a SNES recomp for 3DS" => original_system "Super Nintendo Entertainment System", oses ["3ds"].
For remove, games lists only the games the user wants taken off a repository that ports several ("remove Hexen from <repo>"); leave it [] when they want the whole repository removed. In queries, "games from N64" or "N64 recomps" means original_system; "can I play X on my 3DS/Vita/Steam Deck" means oses.
For queries only, you are given the games currently in the list as "Title | Original system" lines. A line titled "` + store.ToolkitTitle + `" means the list has toolkits for that system; it is not a game.
- titles: the exact titles (the part before " | ", copied character-for-character) of the games the user asks about, never "` + store.ToolkitTitle + `". Account for accents, abbreviations, subtitles, numbering and regional names ("Pokemon" == "Pokémon", "OoT" and "Zelda 64" == "Ocarina of Time"). A series name without a specific entry ("Zelda") matches every entry in the series. [] if the user didn't ask about specific games or none match.
- systems: the exact original systems (the part after " | ", copied character-for-character) the user asks about, e.g. "N64 decomps" => every spelling of Nintendo 64 in the list. [] if not asked or none match.
- list_all: true if the user explicitly asks to see every entry, of the whole list or of what matches their filters ("what's in the list?", "list everything", "list all entries for GTA", "show me every N64 decomp", "all repos for Zelda"). False for a plain question about a game or system ("do you have Zelda?").
- count: true if the user asks how many entries match rather than which ones ("how many decomps?", "how many recomps from PS4?", "how many entries support Linux?", "number of N64 games in the list"). Counting questions are queries; put their filters in the fields above as usual ("support Linux" => oses ["linux"], "from PS4" => a games item with that original_system, and systems).
- group_by: if the user asks for a breakdown or a ranking, what to break the results down by: "kind" (recomps vs decomps vs reimpls), "system" (original console, e.g. "per console", "which system has the most recomps?"), "platform" (target platforms, e.g. "by OS", "which platform is best supported?") or "game" ("which game has the most ports?"); otherwise "".
For add/remove, leave titles and systems empty, list_all and count false and group_by "".
` // osRules appended at runtime

const readmePrompt = `You read the README (or, if no README was found, the web page) of a git repository that is a recompilation ("recomp", static recompilation / port of a game binary), a decompilation ("decomp", matching or non-matching source reconstruction) or a reimplementation ("reimpl", new code rebuilt from reverse-engineered behaviour and formats) of a video game, or a toolkit used to make them ("toolkit").
The text may start with the repository's short description from its git host ("Repository description: ..."). Use it together with the README; when the README is terse or only uses internal names (ROM header titles like "DRACULA AGB1", code names), the description usually names the game properly.
Extract:
- games: the original games the repository ports, one item per game. Most repositories port one game; some port several games that share an engine or codebase (e.g. a source port of Doom, Heretic and Hexen => three items). Never join several titles in one item with "&", "and", "/" or commas. A compilation that was released as one product (e.g. "Super Mario All-Stars") is one game. For a toolkit, one item with game "". Each item has:
  - game: the full official title of the original game (e.g. "Pokémon Emerald", "The Legend of Zelda: Majora's Mask"), never an internal ROM/header name or code name. "" for a toolkit.
  - original_system: the original console/platform (e.g. "Game Boy Advance", "Nintendo 64", "Xbox 360"); for a toolkit, the console whose games it works on. Use the matching name from the canonical original systems below, copied exactly; only if none fits, use the full common name. Nintendo Switch 2 (including "Nintendo Switch 2 Edition" releases) is "Nintendo Switch 2", not "Nintendo Switch".
- kind: "recomp" if it is a recompilation/port produced by recompiling the original binary, "decomp" if it is a decompilation project, "reimpl" if it is a reimplementation: the game rebuilt as new code from reverse-engineered behaviour and file formats, without decompiling or recompiling the original binary (e.g. OpenMW, OpenRCT2); "toolkit" if it is not a port of one game but a static recompiler, decompilation tooling or runtime for making recomps/decomps of many games of one console (e.g. N64Recomp, ps3recomp, PS2Recomp, decomp-toolkit).
- oses: platforms (operating systems or consoles/handhelds) on which the resulting game (for a toolkit: the toolkit itself) runs natively, as stated by the README (supported platforms, release downloads, build instructions). For a decomp that only rebuilds the original ROM/executable (a matching decomp, no native port), list the operating systems its build instructions support (e.g. Linux, macOS, Windows/WSL); if they don't say, return [] and the bot will assume all desktop systems.
If the README does not say, use "" or [].
- other_games: other specific games, not already in games, that the README says this repository may also support or run: sequels, expansions or other games of the same engine it can play (e.g. "also runs Doom II and Final Doom", "Heretic support is experimental"), or games it partly supports or plans to support. Same item format as games, each with its own original system. Only games the README ties to this repository's own support; not games mentioned as inspiration, related projects, other ports, credits or tools. [] when none (the usual case), and always [] for a toolkit.
- in_scope: true only if this repository is a recompilation, decompilation, reimplementation or source port of one specific video game or of a set of specific games ported together, or a toolkit as described above. False for emulators, general-purpose libraries, mods/randomizers/romhacks, launchers, game engines not tied to one game, and unrelated software.
` // osRules appended at runtime

// otherGames cleans up the games a repository may also support: titled, with
// the system of its own games when none is given, and not one of games.
func otherGames(games, others []store.GameRef) []store.GameRef {
	system := (&Intent{Games: games}).System()
	var out []store.GameRef
	for _, g := range others {
		if strings.TrimSpace(g.Game) == "" {
			continue
		}
		if strings.TrimSpace(g.OriginalSystem) == "" {
			g.OriginalSystem = system
		}
		out = append(out, g)
	}
	out = store.NormalizeGames(out)
	known := store.Entry{Games: games}
	return slices.DeleteFunc(out, func(g store.GameRef) bool { return known.HasGame(g.Game, g.OriginalSystem) })
}

// ToolkitGames reduces games to a toolkit's single GameRef: no title, and the
// first original system named.
func ToolkitGames(games []store.GameRef) []store.GameRef {
	system := (&Intent{Games: games}).System()
	if system == "" {
		return nil
	}
	return []store.GameRef{{OriginalSystem: system}}
}

// DecompDefaultOSes are the platforms of a decomp whose README names none.
var DecompDefaultOSes = []string{"windows", "linux", "macos"}

var systemRules = "\nCanonical original systems: " + strings.Join(systems.Canonical, "; ") + "."

func (c *Client) complete(ctx context.Context, system, user, schemaName string, schema map[string]any, out any) error {
	params := openai.ChatCompletionNewParams{
		Model: c.model,
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.SystemMessage(system),
			openai.UserMessage(user),
		},
		ResponseFormat: openai.ChatCompletionNewParamsResponseFormatUnion{
			OfJSONSchema: &shared.ResponseFormatJSONSchemaParam{
				JSONSchema: shared.ResponseFormatJSONSchemaJSONSchemaParam{
					Name:   schemaName,
					Strict: openai.Bool(true),
					Schema: schema,
				},
			},
		},
	}
	if c.reasoningEffort != "" {
		params.ReasoningEffort = shared.ReasoningEffort(c.reasoningEffort)
	}
	resp, err := c.api.Chat.Completions.New(ctx, params)
	if err != nil {
		return err
	}
	if len(resp.Choices) == 0 {
		return errors.New("empty response from OpenAI")
	}
	msg := resp.Choices[0].Message
	if msg.Refusal != "" {
		return fmt.Errorf("model refused: %s", msg.Refusal)
	}
	if err := json.Unmarshal([]byte(msg.Content), out); err != nil {
		return fmt.Errorf("decoding model output: %w", err)
	}
	return nil
}

// ParseIntent interprets a chat message (with the bot mention removed). known lists
// the games in the list as "Title | Original system", so a query's game and system
// names can be resolved to exact stored values in the same call.
func (c *Client) ParseIntent(ctx context.Context, message string, known []string) (*Intent, error) {
	schema := objectSchema(map[string]any{
		"intent":   enumProp("What the user wants", "add", "remove", "query", "complex_query", "unknown"),
		"repo_url": strProp("Repository URL, or empty"),
		"games": gamesProp("Original games named, one item per game",
			"Original game title, or empty", "Original console/platform, or empty"),
		"kind":     enumProp("recomp, decomp, reimpl, toolkit, or empty if not stated", append(slices.Clone(store.Kinds), "")...),
		"oses":     osesProp("Target platforms (OSes or consoles) mentioned"),
		"titles":   map[string]any{"type": "array", "description": "Query: exact known titles asked about", "items": map[string]any{"type": "string"}},
		"systems":  map[string]any{"type": "array", "description": "Query: exact known original systems asked about", "items": map[string]any{"type": "string"}},
		"list_all": map[string]any{"type": "boolean", "description": "Query: user explicitly asks to see every matching entry"},
		"count":    map[string]any{"type": "boolean", "description": "Query: user asks how many entries match"},
		"group_by": enumProp("Query: breakdown requested, or empty", append(slices.Clone(GroupBys), "")...),
	})
	user := "Message: " + message + "\n\nGames in the list:\n"
	if len(known) == 0 {
		user += "(the list is empty)"
	} else {
		user += strings.Join(known, "\n")
	}
	var out Intent
	if err := c.complete(ctx, intentPrompt+osRules+systemRules, user, "intent", schema, &out); err != nil {
		return nil, err
	}
	out.OSes, _ = oses.NormalizeList(out.OSes)
	out.Games = fillSystems(out.Games)
	out.Titles, out.Systems = resolveKnown(known, out.Titles, out.Systems)
	return &out, nil
}

// resolveKnown keeps only titles and systems that really exist in known, so the
// model can't invent filters.
func resolveKnown(known, titles, systems []string) (validTitles, validSystems []string) {
	isTitle, isSystem := map[string]bool{}, map[string]bool{}
	for _, k := range known {
		title, system, _ := strings.Cut(k, " | ")
		isTitle[title], isSystem[system] = title != store.ToolkitTitle, true
	}
	for _, t := range titles {
		if isTitle[t] && !slices.Contains(validTitles, t) {
			validTitles = append(validTitles, t)
		}
	}
	for _, sys := range systems {
		if isSystem[sys] && !slices.Contains(validSystems, sys) {
			validSystems = append(validSystems, sys)
		}
	}
	return validTitles, validSystems
}

// ExtractFromReadme determines game/system/kind/OSes from a README.
func (c *Client) ExtractFromReadme(ctx context.Context, repoURL, readme string) (*RepoInfo, error) {
	schema := objectSchema(map[string]any{
		"in_scope": map[string]any{"type": "boolean", "description": "Whether this repository is a recomp/decomp/reimpl/source port of one specific game or a set of specific games, or a recomp/decomp toolkit"},
		"games": gamesProp("Original games the repository ports, one item per game",
			"Original game title, empty for a toolkit", "Original console/platform"),
		"other_games": gamesProp("Other games the README says the repository may also support, or []",
			"Original game title", "Original console/platform"),
		"kind": enumProp("recomp, decomp, reimpl or toolkit", append(slices.Clone(store.Kinds), "")...),
		"oses": osesProp("Platforms (OSes or consoles) the result runs on natively"),
	})
	var out RepoInfo
	user := "Repository: " + repoURL + "\n\n"
	if !strings.HasPrefix(readme, "Repository description: ") {
		user += "README:\n" // otherwise the forge already labelled the parts
	}
	user += readme
	if err := c.complete(ctx, readmePrompt+osRules+systemRules, user, "repo_info", schema, &out); err != nil {
		return nil, err
	}
	out.OSes, _ = oses.NormalizeList(out.OSes)
	out.Games = fillSystems(out.Games)
	out.OtherGames = otherGames(out.Games, out.OtherGames)
	if out.Kind == store.KindToolkit {
		out.Games, out.OtherGames = ToolkitGames(out.Games), nil
	}
	if out.Kind == store.KindDecomp && len(out.OSes) == 0 {
		// Decomps are source code: they build on any desktop system even when the
		// README doesn't say so (e.g. matching decomps that only rebuild the ROM).
		out.OSes = slices.Clone(DecompDefaultOSes)
	}
	return &out, nil
}
