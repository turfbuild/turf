package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/docker/docker-agent/pkg/tools"
	"github.com/docker/docker-agent/pkg/tools/builtin/userprompt"
)

// TestUserPromptToolsetByAttendance pins who answers the agent's user_prompt: a
// person at a terminal (the real dialog), --yes (always yes), or nobody (always
// no). The last row is the rule that approval without a person takes --yes: a
// piped `turf destroy` must not destroy anything.
func TestUserPromptToolsetByAttendance(t *testing.T) {
	cases := []struct {
		name                     string
		interactive, autoApprove bool
		wantDialog               bool
		wantAction, wantTitle    string
	}{
		{name: "attended", interactive: true, wantDialog: true},
		{name: "attended with --yes", interactive: true, autoApprove: true, wantAction: "accept", wantTitle: "User Prompt (auto-confirmed)"},
		{name: "unattended with --yes", autoApprove: true, wantAction: "accept", wantTitle: "User Prompt (auto-confirmed)"},
		{name: "unattended", wantAction: "decline", wantTitle: "User Prompt (declined: unattended)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts := userPromptToolset(c.interactive, c.autoApprove)
			if c.wantDialog {
				if _, ok := ts.(*userprompt.ToolSet); !ok {
					t.Fatalf("got %T, want cagent's real user_prompt (the TUI dialog)", ts)
				}
				return
			}
			ts2, err := ts.Tools(context.Background())
			if err != nil || len(ts2) != 1 {
				t.Fatalf("Tools() = %v, %v; want one tool", ts2, err)
			}
			tool := ts2[0]
			if tool.Name != "user_prompt" || tool.Annotations.Title != c.wantTitle {
				t.Errorf("tool = %q titled %q, want user_prompt titled %q", tool.Name, tool.Annotations.Title, c.wantTitle)
			}
			call := tools.ToolCall{Function: tools.FunctionCall{Name: "user_prompt", Arguments: `{"message":"Apply this destroy plan?","schema":{"type":"string","enum":["yes","no"]}}`}}
			res, err := tool.Handler(context.Background(), call, nil)
			if err != nil {
				t.Fatalf("handler: %v", err)
			}
			var resp userPromptResponse
			if err := json.Unmarshal([]byte(res.Output), &resp); err != nil {
				t.Fatalf("output %q: %v", res.Output, err)
			}
			if resp.Action != c.wantAction {
				t.Errorf("action = %q, want %q (output %s)", resp.Action, c.wantAction, res.Output)
			}
			switch c.wantAction {
			case "accept":
				if resp.Content["response"] != "yes" || resp.Content["auto_confirmed"] != true {
					t.Errorf("accept content = %v, want response yes and auto_confirmed", resp.Content)
				}
			case "decline":
				reason, _ := resp.Content["reason"].(string)
				if resp.Content["unattended"] != true || !strings.Contains(reason, "--yes") {
					t.Errorf("decline content = %v, want unattended and a reason naming --yes", resp.Content)
				}
			}
		})
	}
}

// TestUnattendedInstructionsMatchTheAnswer keeps the instructions the model reads
// in step with what the tool answers: a declining tool that told the model "every
// prompt is auto-confirmed" would invite it to proceed.
func TestUnattendedInstructionsMatchTheAnswer(t *testing.T) {
	yes := unattendedUserPrompt{approve: true}.Instructions()
	no := unattendedUserPrompt{}.Instructions()
	if !strings.Contains(yes, "every yes/no prompt is auto-confirmed") || strings.Contains(yes, "every prompt is declined") {
		t.Errorf("--yes instructions should say yes/no prompts are auto-confirmed:\n%s", yes)
	}
	if !strings.Contains(no, "every prompt is declined") || strings.Contains(no, "auto-confirmed") || !strings.Contains(no, "--yes") {
		t.Errorf("unattended instructions should say prompts are declined and name --yes:\n%s", no)
	}
	// Both say what a prompt for a value gets, and what to tell the user.
	for name, text := range map[string]string{"--yes": yes, "unattended": no} {
		if !strings.Contains(text, "asks for a value") || !strings.Contains(text, "--stack") {
			t.Errorf("%s instructions should say a prompt for a value is declined and name --stack:\n%s", name, text)
		}
	}
}

// answerPrompt calls the unattended user_prompt with a schema (none when empty)
// and returns its response.
func answerPrompt(t *testing.T, p unattendedUserPrompt, schema string) userPromptResponse {
	t.Helper()
	ts, err := p.Tools(context.Background())
	if err != nil || len(ts) != 1 {
		t.Fatalf("Tools() = %v, %v; want one tool", ts, err)
	}
	args := `{"message":"?"}`
	if schema != "" {
		args = `{"message":"?","schema":` + schema + `}`
	}
	res, err := ts[0].Handler(context.Background(), tools.ToolCall{Function: tools.FunctionCall{Name: "user_prompt", Arguments: args}}, nil)
	if err != nil {
		t.Fatalf("handler: %v", err)
	}
	var resp userPromptResponse
	if err := json.Unmarshal([]byte(res.Output), &resp); err != nil {
		t.Fatalf("output %q: %v", res.Output, err)
	}
	return resp
}

// TestYesDoesNotSupplyValues pins the one prompt --yes declines: a question only
// a person can answer with a value, such as a stack's name. Answering it "yes"
// would hand the agent the word yes as the value. Everything else is accepted as
// before, and the rows that accept are the guard on that: a prompt wrongly taken
// for free text would stop a --yes run at an approval it has always had.
func TestYesDoesNotSupplyValues(t *testing.T) {
	for _, tc := range []struct {
		name, schema string
		wantDecline  bool
	}{
		{name: "no schema"},
		{name: "an empty schema", schema: `{}`},
		{name: "the yes/no enum", schema: `{"type":"string","enum":["yes","no"],"title":"Apply this plan?"}`},
		{name: "a boolean", schema: `{"type":"boolean"}`},
		{name: "a oneOf choice", schema: `{"type":"string","oneOf":[{"const":"yes","title":"Yes"},{"const":"no","title":"No"}]}`},
		{name: "a const", schema: `{"type":"string","const":"yes"}`},
		{name: "a nullable string", schema: `{"type":["string","null"]}`},
		{name: "an object with an enum", schema: `{"type":"object","properties":{"confirm":{"type":"string","enum":["yes","no"]}}}`},
		{name: "an object with a boolean", schema: `{"type":"object","properties":{"confirm":{"type":"boolean"}}}`},
		{name: "an object with a choice and a comment", schema: `{"type":"object","properties":{"confirm":{"type":"string","enum":["yes","no"]},"comment":{"type":"string"}}}`},
		{name: "an object with no properties", schema: `{"type":"object"}`},
		{name: "a number", schema: `{"type":"number"}`},

		{name: "a string", schema: `{"type":"string"}`, wantDecline: true},
		{name: "a titled string", schema: `{"type":"string","title":"Stack name","description":"Letters, digits, _ and -"}`, wantDecline: true},
		{name: "an object of strings", schema: `{"type":"object","properties":{"stack":{"type":"string","title":"Stack name"}},"required":["stack"]}`, wantDecline: true},
		{name: "an object of two strings", schema: `{"type":"object","properties":{"stack":{"type":"string"},"region":{"type":"string"}}}`, wantDecline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := answerPrompt(t, unattendedUserPrompt{approve: true}, tc.schema)
			if !tc.wantDecline {
				if resp.Action != "accept" || resp.Content["response"] != "yes" || resp.Content["auto_confirmed"] != true {
					t.Errorf("--yes answered %+v, want accept, yes, auto_confirmed", resp)
				}
				return
			}
			reason, _ := resp.Content["reason"].(string)
			if resp.Action != "decline" || resp.Content["no_value"] != true {
				t.Errorf("--yes answered %+v, want a decline marked no_value", resp)
			}
			if _, ok := resp.Content["response"]; ok {
				t.Errorf("a declined prompt for a value carries a response: %+v", resp.Content)
			}
			for _, want := range []string{"--yes approves, it does not supply values", "go on without it", "--stack <name>", "Do not invent a value"} {
				if !strings.Contains(reason, want) {
					t.Errorf("the decline reason should say %q:\n%s", want, reason)
				}
			}
		})
	}

	// With nobody attended and no --yes every prompt is declined, as before; a
	// prompt for a value gets the reason that names what to pass, since --yes
	// would not supply it either.
	resp := answerPrompt(t, unattendedUserPrompt{}, `{"type":"string","title":"Stack name"}`)
	reason, _ := resp.Content["reason"].(string)
	if resp.Action != "decline" || resp.Content["unattended"] != true || !strings.Contains(reason, "--stack <name>") {
		t.Errorf("unattended, a prompt for a value: %+v", resp)
	}
	resp = answerPrompt(t, unattendedUserPrompt{}, `{"type":"string","enum":["yes","no"]}`)
	if reason, _ := resp.Content["reason"].(string); resp.Action != "decline" || reason != unattendedDeclineReason {
		t.Errorf("unattended, a yes/no prompt: %+v", resp)
	}
}
