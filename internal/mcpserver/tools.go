package mcpserver

import (
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Class is what a tool may do. The caller maps it to the scope of each run.
type Class int

const (
	// Read tools only read.
	Read Class = iota
	// Write runs writes that need no review hash.
	Write
	// Reviewed runs writes that need a review hash, such as deletions and merges.
	Reviewed
)

// arguments holds every tool's arguments; each tool's schema admits only its own.
type arguments struct {
	Text         string   `json:"text"`
	Types        []string `json:"types"`
	Limit        int      `json:"limit"`
	Type         string   `json:"type"`
	IDs          []string `json:"ids"`
	Repositories bool     `json:"repositories"`
	People       []string `json:"people"`
	Person       string   `json:"person"`
	Direction    string   `json:"direction"`
	Generations  int      `json:"generations"`
	First        string   `json:"first"`
	Second       string   `json:"second"`
	Relatives    bool     `json:"relatives"`
	Media        string   `json:"media"`
	Region       string   `json:"region"`
	Size         int      `json:"size"`
	Command      []string `json:"command"`
	Args         []string `json:"args"`
	Input        string   `json:"input"`
	DryRun       bool     `json:"dry_run"`
	Expect       string   `json:"expect"`
}

// call is one tool call: its runner, already bound to the call's context and
// the tool's class, the orientation gramps_help returns and the record types
// whose show command takes --evidence.
type call struct {
	run          func(args []string, input string) Output
	instructions string
	showEvidence []string
}

type tool struct {
	name, description string
	class             Class
	params            []param
	handle            func(call, arguments) *mcp.CallToolResult
}

var recordTypes = []string{"people", "families", "events", "places", "citations", "sources", "repositories", "media", "notes", "tags"}

var searchTypes = []string{"person", "family", "event", "place", "citation", "source", "repository", "media", "note", "tag"}

const commandWords = "Command words without grmps"

var tools = []tool{
	{
		name: "gramps_search", class: Read,
		description: "Search every record by text; returns a table of matches with Gramps IDs.",
		params:      []param{str("text", "Words to find").need(), list("types", "Record types to include").oneOf(searchTypes...), num("limit", "Most results, 1 to 200").atLeast(1).atMost(200).or(20)},
		handle: command(func(a arguments) []string {
			line := []string{"search", "--format=text", "--limit=" + strconv.Itoa(a.Limit)}
			if len(a.Types) > 0 {
				line = append(line, "--type="+strings.Join(a.Types, ","))
			}
			return append(line, "--", a.Text)
		}),
	},
	{
		name: "gramps_show", class: Read,
		description: "Show records as readable views that name linked records by Gramps ID.",
		params: []param{
			str("type", "Record type").need().oneOf(recordTypes...),
			list("ids", "Gramps IDs or handles, such as I0001").need(),
			flag("repositories", "Include repository details for linked sources. Source records show their own repositories by default."),
		},
		handle: func(c call, a arguments) *mcp.CallToolResult {
			line := []string{a.Type, "show", "--format=text"}
			// Linked sources stop short of their repositories unless asked;
			// a source keeps the default, which shows its own.
			if a.Type != "sources" && slices.Contains(c.showEvidence, a.Type) {
				evidence := "sources"
				if a.Repositories {
					evidence = "repositories"
				}
				line = append(line, "--evidence="+evidence)
			}
			return textResult(c.run(append(append(line, "--"), a.IDs...), ""))
		},
	},
	{
		name: "gramps_review", class: Read,
		description: "Digest people: names, events with citation counts, families, note excerpts, open tasks and audit findings.",
		params:      []param{list("people", "Gramps IDs or handles of people").need()},
		handle: command(func(a arguments) []string {
			return slices.Concat([]string{"people", "review", "--format=text", "--"}, a.People)
		}),
	},
	{
		name: "gramps_relatives", class: Read,
		description: "List a person's recorded ancestors or descendants.",
		params:      []param{str("person", "Gramps ID or handle").need(), str("direction", "Which line to follow").need().oneOf("ancestors", "descendants"), num("generations", "Generations to follow, 1 to 20").atLeast(1).atMost(20).or(4)},
		handle: command(func(a arguments) []string {
			return []string{"people", a.Direction, "--format=text", "--generations=" + strconv.Itoa(a.Generations), "--", a.Person}
		}),
	},
	{
		name: "gramps_kinship", class: Read,
		description: "Name how two people are related, such as second cousin, with their common ancestors.",
		params:      []param{str("first", "Gramps ID or handle").need(), str("second", "Gramps ID or handle").need()},
		handle: command(func(a arguments) []string {
			return []string{"people", "kinship", "--format=text", "--", a.First, a.Second}
		}),
	},
	{
		name: "gramps_timeline", class: Read,
		description: "List a person's and their families' events in date order; relatives adds relatives' births, deaths and milestones.",
		params:      []param{str("person", "Gramps ID or handle").need(), flag("relatives", "Include relatives' events")},
		handle: command(func(a arguments) []string {
			name := "timeline"
			if a.Relatives {
				name = "relative-timeline"
			}
			return []string{"people", name, "--format=text", "--", a.Person}
		}),
	},
	{
		name: "gramps_image", class: Read,
		description: "Show a media record's image, or a region of it, as a picture to read or transcribe.",
		params:      []param{str("media", "Gramps ID or handle, such as O0001").need(), str("region", "Crop X1,Y1,X2,Y2 in percentages, such as 0,50,100,100"), num("size", "Longest side in pixels, at most 1568").atLeast(1).or(maxPictureSide)},
		handle:      picture,
	},
	{
		name: "gramps_help", class: Read,
		description: "Help for a command or topic, such as [\"people\",\"edit\"] or [\"writes\"]; without command, the orientation and command list. Read a command's help before first using it.",
		params:      []param{list("command", commandWords)},
		handle:      help,
	},
	{
		name: "gramps_read", class: Read,
		description: "Run any grmps read command, such as [\"people\",\"list\",\"--limit\",\"10\"]. Output is JSON unless --format text. It saves no file; use gramps_write for that.",
		params:      []param{list("args", commandWords).need()},
		handle:      command(func(a arguments) []string { return a.Args }),
	},
	{
		name: "gramps_write", class: Write,
		description: "Run a grmps write that needs no review hash, such as create, edit, attach, add-child or history undo, or a command that saves a file, such as backup or one with --save. Preview a write with dry_run first. A write that needs review is refused here; use gramps_reviewed_write.",
		params:      []param{list("args", commandWords).need(), str("input", "Standard input, read where the command takes @-"), flag("dry_run", "Preview without writing")},
		handle: command(func(a arguments) []string {
			if a.DryRun {
				return slices.Concat([]string{"--dry-run=true"}, a.Args)
			}
			return a.Args
		}),
	},
	{
		name: "gramps_reviewed_write", class: Reviewed,
		description: "Run a write that needs a review hash, such as a deletion or merge. Without expect it previews; apply with expect set to the preview's review_hash.",
		params:      []param{list("args", commandWords).need(), str("input", "Standard input, read where the command takes @-"), str("expect", "review_hash from the preview")},
		handle: command(func(a arguments) []string {
			if a.Expect == "" {
				return slices.Concat([]string{"--dry-run=true"}, a.Args)
			}
			return slices.Concat([]string{"--expect=" + a.Expect}, a.Args)
		}),
	},
}

// command is a tool that runs the one command line its arguments give.
func command(line func(arguments) []string) func(call, arguments) *mcp.CallToolResult {
	return func(c call, a arguments) *mcp.CallToolResult { return textResult(c.run(line(a), a.Input)) }
}

// help without words follows the orientation with root help, which lists the
// commands and topics this tool's scope reaches.
func help(c call, a arguments) *mcp.CallToolResult {
	out := c.run(append([]string{"help"}, a.Command...), "")
	if len(a.Command) == 0 && out.Exit == 0 {
		lead := c.instructions + "\n\n"
		out.Stdout = Capture{kept: slices.Concat([]byte(lead), out.Stdout.kept), size: len(lead) + out.Stdout.size}
	}
	return textResult(out)
}

// param is one argument in a tool's input schema.
type param struct {
	name, kind, about string
	required          bool
	values            []string
	fallback          any
	minimum, maximum  *int
}

func str(name, about string) param  { return param{name: name, kind: "string", about: about} }
func num(name, about string) param  { return param{name: name, kind: "integer", about: about} }
func flag(name, about string) param { return param{name: name, kind: "boolean", about: about} }
func list(name, about string) param { return param{name: name, kind: "array", about: about} }

func (p param) need() param                  { p.required = true; return p }
func (p param) oneOf(values ...string) param { p.values = values; return p }
func (p param) or(value any) param           { p.fallback = value; return p }
func (p param) atLeast(n int) param          { p.minimum = &n; return p }
func (p param) atMost(n int) param           { p.maximum = &n; return p }

// schema is an input schema written out rather than inferred, which would
// make every list nullable.
func schema(params []param) map[string]any {
	properties := map[string]any{}
	required := []string{}
	for _, p := range params {
		property := map[string]any{"type": p.kind, "description": p.about}
		values := property
		if p.kind == "array" {
			values = map[string]any{"type": "string"}
			property["items"] = values
			if p.required {
				property["minItems"] = 1
			}
		}
		if p.values != nil {
			values["enum"] = p.values
		}
		if p.fallback != nil {
			property["default"] = p.fallback
		}
		if p.minimum != nil {
			property["minimum"] = *p.minimum
		}
		if p.maximum != nil {
			property["maximum"] = *p.maximum
		}
		if p.required {
			required = append(required, p.name)
		}
		properties[p.name] = property
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

// annotations mark read tools read-only. Both write tools keep the default
// destructive hint: edits replace and remove values, history undo deletes
// records it created, and some removals need no review hash.
func annotations(class Class) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{ReadOnlyHint: class == Read}
}
