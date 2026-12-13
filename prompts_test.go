package main

import (
	"maps"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/docker/docker-agent/pkg/tui/commands"
	"github.com/docker/docker-agent/pkg/tui/messages"
)

func TestServerPromptArgs(t *testing.T) {
	// --yes never reaches the server: approval is the agent's, per plan, and the
	// flag only auto-confirms its user_prompt (autoconfirm.go).
	for _, tc := range []struct {
		name         string
		instructions string
		want         map[string]string
	}{
		{"path only", "", map[string]string{"config_path": "/w"}},
		{"blank instructions dropped", "  \t", map[string]string{"config_path": "/w"}},
		{"instructions trimmed", " use env/staging.tfvars ", map[string]string{"config_path": "/w", "instructions": "use env/staging.tfvars"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := serverPromptArgs("/w", tc.instructions); !maps.Equal(got, tc.want) {
				t.Errorf("serverPromptArgs = %v, want %v", got, tc.want)
			}
		})
	}
}

// --stack reaches the agent in the prompt's instructions argument, ahead of the
// user's words: the server has no argument for it, and its deployment skill says
// what init's stack and open's config_alias do. The text is pinned: it is the only
// thing that carries the name from one run to the next.
func TestStackInstructions(t *testing.T) {
	const lead = `The stack is "network" (--stack): call init with stack "network", and open with config_alias "network". Use no other name, and do not leave it out.`
	for _, tc := range []struct {
		name, stack, words, want string
	}{
		{"no stack, no words", "", "", ""},
		{"no stack leaves the words alone", "", " use env/staging.tfvars ", " use env/staging.tfvars "},
		{"a stack alone", "network", "", lead},
		{"a stack and blank words", "network", " \t", lead},
		{"a stack leads the words", "network", "use env/staging.tfvars", lead + "\n\nuse env/staging.tfvars"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := stackInstructions(tc.stack, tc.words); got != tc.want {
				t.Errorf("stackInstructions(%q, %q) =\n%q, want\n%q", tc.stack, tc.words, got, tc.want)
			}
		})
	}

	// As the subcommands build the prompt's arguments: with no stack they are what
	// the TUI's /up builds (TestWithTurfPromptArgs), and config_path is untouched.
	want := map[string]string{"config_path": "/w", "instructions": lead + "\n\nreplace the vpc"}
	if got := serverPromptArgs("/w", stackInstructions("network", "replace the vpc")); !maps.Equal(got, want) {
		t.Errorf("serverPromptArgs with a stack = %v, want %v", got, want)
	}
	if got := serverPromptArgs("/w", stackInstructions("", "")); !maps.Equal(got, map[string]string{"config_path": "/w"}) {
		t.Errorf("serverPromptArgs with no stack = %v, want config_path alone", got)
	}
}

// F9 (rc.1 acceptance): the stock slash command handed "/destroy staging: use
// env/staging.tfvars" to config_path. The TUI's /up and /destroy must build the
// same arguments `turf up` and `turf destroy` do, and leave other prompts alone.
// The server's /watch (1.5) declares the same two arguments, so it maps the same way.
func TestWithTurfPromptArgs(t *testing.T) {
	stock := func(name string) commands.Item {
		return commands.Item{
			ID:           "mcp.prompt." + name,
			SlashCommand: "/" + name,
			Execute: func(arg string) tea.Cmd {
				return func() tea.Msg { return "stock " + name + " " + arg }
			},
		}
	}
	cats := withTurfPromptArgs([]commands.Category{
		{Name: "Session", Commands: []commands.Item{{ID: "session.clear", Execute: func(string) tea.Cmd {
			return func() tea.Msg { return "clear" }
		}}}},
		{Name: "MCP Prompts", Commands: []commands.Item{stock("up"), stock("destroy"), stock("watch"), stock("guide")}},
	}, "/work/env")

	run := func(id, arg string) tea.Msg {
		t.Helper()
		for _, c := range cats {
			for _, it := range c.Commands {
				if it.ID == id {
					return it.Execute(arg)()
				}
			}
		}
		t.Fatalf("no item %s", id)
		return nil
	}

	for _, tc := range []struct {
		id, arg string
		want    messages.MCPPromptMsg
	}{
		{"mcp.prompt.up", "staging: use env/staging.tfvars", messages.MCPPromptMsg{
			PromptName: "up",
			Arguments:  map[string]string{"config_path": "/work/env", "instructions": "staging: use env/staging.tfvars"},
		}},
		{"mcp.prompt.up", "", messages.MCPPromptMsg{
			PromptName: "up",
			Arguments:  map[string]string{"config_path": "/work/env"},
		}},
		{"mcp.prompt.destroy", "only module.staging", messages.MCPPromptMsg{
			PromptName: "destroy",
			Arguments:  map[string]string{"config_path": "/work/env", "instructions": "only module.staging"},
		}},
		{"mcp.prompt.watch", "wait 10 minutes of quiet before acting", messages.MCPPromptMsg{
			PromptName: "watch",
			Arguments:  map[string]string{"config_path": "/work/env", "instructions": "wait 10 minutes of quiet before acting"},
		}},
	} {
		got, ok := run(tc.id, tc.arg).(messages.MCPPromptMsg)
		if !ok || got.PromptName != tc.want.PromptName || !maps.Equal(got.Arguments, tc.want.Arguments) {
			t.Errorf("%s %q = %#v, want %#v", tc.id, tc.arg, got, tc.want)
		}
	}

	if got := run("mcp.prompt.guide", "aicr"); got != "stock guide aicr" {
		t.Errorf("/guide = %v, want the stock mapping", got)
	}
	if got := run("session.clear", ""); got != "clear" {
		t.Errorf("session.clear = %v, want it untouched", got)
	}
}
