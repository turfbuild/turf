package main

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	"github.com/docker/docker-agent/pkg/app"
	"github.com/docker/docker-agent/pkg/runtime"
	"github.com/docker/docker-agent/pkg/tui/commands"
	"github.com/docker/docker-agent/pkg/tui/core"
	"github.com/docker/docker-agent/pkg/tui/messages"
)

// renderServerPrompt fetches and renders one of the turf MCP server's authored
// prompts ("up"/"destroy") into the initial user message, so the CLI subcommands
// deliver the exact same runbook the TUI's /up and /destroy slash commands do
// (both go through the runtime's ExecuteMCPPrompt → MCP prompts/get path).
//
// config_path is passed explicitly (resolved after any --worktree chdir): the
// server defaults none, and without one its prompt asks; instructions, when
// non-empty, are woven into the prompt's User Instructions section server-side.
// --yes/--auto-approve never reaches the server: the server has no approval
// argument (every round's plan is approved by apply, by its digest), and the
// flag's whole meaning is the agent's user_prompt answering yes (autoconfirm.go).
func renderServerPrompt(ctx context.Context, rt runtime.Runtime, name, configPath, instructions string) (string, error) {
	text, err := rt.ExecuteMCPPrompt(ctx, name, serverPromptArgs(configPath, instructions))
	if err != nil {
		return "", fmt.Errorf("render %q prompt from turf-mcp-server: %w", name, err)
	}
	return text, nil
}

// serverPromptArgs builds the arguments of the server's "up"/"destroy"/"watch"
// prompts, by name: config_path is the directory the CLI runs in, and the user's
// words go to instructions. The subcommands (renderServerPrompt) and the TUI's
// /up, /destroy and /watch (turfPromptCommands) all build them here, so they
// can't drift.
func serverPromptArgs(configPath, instructions string) map[string]string {
	args := map[string]string{"config_path": configPath}
	if instructions = strings.TrimSpace(instructions); instructions != "" {
		args["instructions"] = instructions
	}
	return args
}

// stackEnv is the variable --stack defaults from.
const stackEnv = "TURF_STACK"

// stackNameRE is a stack name's alphabet, as the server's init holds it: letters,
// digits, '_' and '-'. Its length is the server's to refuse, since the limit is on
// <stack>.<workspace name> together.
var stackNameRE = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// addStackFlag registers --stack (default: TURF_STACK) on up or destroy. Each run
// starts a new server, which keeps a stack's name in memory only, so a run on a
// named stack has to say the name again: without it the same state opens as
// another, unnamed workspace, with another identity token subject. chat and exec
// take the name in words and do not read the variable.
func addStackFlag(cmd *cobra.Command) {
	cmd.Flags().String("stack", os.Getenv(stackEnv), "Name of the configuration's stack: letters, digits, '_' and '-'. The agent passes it to init and opens the workspace under it; give the same name on every run of that stack (env: "+stackEnv+")")
}

// stackName reads and checks the stack cmd was given, by --stack or TURF_STACK.
// Empty means no stack. A name outside the alphabet is refused here, before the
// model or the server starts, naming whichever of the two gave it.
func stackName(cmd *cobra.Command) (string, error) {
	stack, err := cmd.Flags().GetString("stack")
	if err != nil || stack == "" {
		return "", err
	}
	if !stackNameRE.MatchString(stack) {
		from := stackEnv
		if cmd.Flags().Changed("stack") {
			from = "--stack"
		}
		return "", fmt.Errorf("%s %q is not a stack name: use letters, digits, '_' and '-'", from, stack)
	}
	return stack, nil
}

// stackInstructions puts a stack's name ahead of the user's words in the
// instructions argument of the server's "up"/"destroy" prompt, so the agent names
// the stack at init and opens the workspace under it. With no stack the user's
// words pass through untouched. The server has no prompt argument for a stack;
// its deployment skill already says what init's stack and open's config_alias do.
func stackInstructions(stack, instructions string) string {
	if stack == "" {
		return instructions
	}
	lead := fmt.Sprintf("The stack is %q (--stack): call init with stack %q, and open with config_alias %q. Use no other name, and do not leave it out.", stack, stack, stack)
	if instructions = strings.TrimSpace(instructions); instructions == "" {
		return lead
	}
	return lead + "\n\n" + instructions
}

// turfPromptCommands builds the TUI's command palette with /up and /destroy
// taking the same arguments as `turf up` and `turf destroy`: the working
// directory as config_path and the typed text as instructions. cagent's stock
// slash command hands the whole text to a prompt's first declared argument,
// which for these is config_path, so "/up use env/staging.tfvars" would name a
// directory that doesn't exist. /watch declares the same two arguments in the
// same order, so it is mapped the same way ("/watch for an hour"). Every other
// prompt (/guide's topic, another server's) keeps the stock mapping.
func turfPromptCommands(a *app.App, wd string) func(context.Context, tea.Model) []commands.Category {
	return func(ctx context.Context, _ tea.Model) []commands.Category {
		return withTurfPromptArgs(commands.BuildCommandCategories(ctx, a), wd)
	}
}

// turfPathPrompts names the server prompts whose arguments are config_path then
// instructions, as the TUI builds them (serverPromptArgs).
var turfPathPrompts = map[string]bool{"up": true, "destroy": true, "watch": true}

// withTurfPromptArgs rewires the up, destroy and watch prompt items of cats in
// place and returns cats.
func withTurfPromptArgs(cats []commands.Category, wd string) []commands.Category {
	for ci := range cats {
		for ii := range cats[ci].Commands {
			item := &cats[ci].Commands[ii]
			name, ok := strings.CutPrefix(item.ID, "mcp.prompt.")
			if !ok || !turfPathPrompts[name] {
				continue
			}
			item.Execute = func(arg string) tea.Cmd {
				return core.CmdHandler(messages.MCPPromptMsg{
					PromptName: name,
					Arguments:  serverPromptArgs(wd, arg),
				})
			}
		}
	}
	return cats
}
