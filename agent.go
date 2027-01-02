package main

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/docker/docker-agent/pkg/agent"
	"github.com/docker/docker-agent/pkg/config/latest"
	"github.com/docker/docker-agent/pkg/environment"
	"github.com/docker/docker-agent/pkg/memory/database/sqlite"
	"github.com/docker/docker-agent/pkg/model/provider/providers"
	"github.com/docker/docker-agent/pkg/permissions"
	"github.com/docker/docker-agent/pkg/runtime"
	"github.com/docker/docker-agent/pkg/session"
	"github.com/docker/docker-agent/pkg/session/sqlitestore"
	"github.com/docker/docker-agent/pkg/team"
	"github.com/docker/docker-agent/pkg/tools"
	"github.com/docker/docker-agent/pkg/tools/builtin/filesystem"
	"github.com/docker/docker-agent/pkg/tools/builtin/memory"
	skillstool "github.com/docker/docker-agent/pkg/tools/builtin/skills"
	"github.com/docker/docker-agent/pkg/tools/builtin/think"
	"github.com/docker/docker-agent/pkg/tools/builtin/todo"
	"github.com/docker/docker-agent/pkg/tools/mcp"
)

const mcpServerBinaryName = "turf-mcp-server"

// workflowInstructions is the agent persona for this CLI. The turf MCP server
// vends its own instructions (a short orientation) plus lazy-loaded skill tools
// (skill_deployment, skill_authoring, skill_guide) containing the detailed workflow
// guidance, so we do not duplicate that material here.
//
// The turf MCP toolset is registered under the "turf" name (see
// createAgentRuntime), so cagent exposes every one of its tools to the model
// with a "turf_" prefix. The server's own instructions still name its tools
// bare (e.g. skill_deployment), so the persona spells out the prefix mapping to keep
// the model from calling the unprefixed name.
const workflowInstructions = `You are turf, an infrastructure management agent powered by OpenTofu providers.

The turf MCP server's tools are exposed to you with a turf_ prefix. When the server's instructions name a tool without it (e.g. skill_deployment, apply), call the prefixed form (turf_skill_deployment, turf_apply).

Follow the MCP server's instructions and call the turf_skill_* tools when the user's request matches one. Load turf_skill_deployment at the start of any session, before any other turf tool: it runs a configuration, including the /up and /destroy runbooks. Load turf_skill_authoring before you write or change a .tf or *.turf.hcl file with write_file/edit_file — a configuration you write from a natural-language request (which you then plan with turf_up and turf_plan), or an edit to the user's.

Tool calls you make in a single turn execute one at a time, in the order you emit them. Turf's tools are stateful and order-dependent — turf_plan reads the .tf files as they stand on disk when the round plans (variable values, var files and overlays are the start verb's, captured when turf_up submits), and turf_up needs a registered configuration and an open workspace — so order dependent calls correctly within a batch: turf_init before turf_open before turf_up; finish the file edits (write_file/edit_file) before calling turf_plan, so the plan sees the whole change; after adding a module or a provider, re-run turf_init before planning. If a call's arguments need a previous call's result (not just its effects), do not batch them — wait for that result first. turf_plan and turf_apply are always such calls: turf_plan takes the convergence_id from the result that stopped at the plan gate, and turf_apply the convergence_id and plan.digest from the result that vended the plan it approves.

If the user types /guide, asks to get started, or asks what Turf is for, call turf_skill_guide and follow its use-case walkthrough on the turf-examples checkout, loading a journey with turf_read_skill_file as its hub directs. When the guide content names read_skill_file (bare), always call turf_read_skill_file — the bare read_skill_file is the user-skills loader (different tool, different arguments).

Confirmation is your responsibility, not the tooling's: turf's tools run without a separate permission prompt, so when the user must decide, obtain an explicit yes/no with the user_prompt tool (named user_prompt, no turf_ prefix), passing an enum schema {"type": "string", "enum": ["yes", "no"], "title": "..."} so they pick rather than free-type. Proceed only on "yes"; treat "no" — or a decline/cancel action in the response — as a refusal and stop, asking how they would like to adjust. There are four shapes:

- Configuration edits — confirm before you change the user's files. Files you CREATE in a new or empty configuration directory for a natural-language request need no separate confirmation; the plan approval below covers them. Before you edit PRE-EXISTING .tf/.tfvars files — the user's own — with write_file/edit_file, obtain one confirmation with message set to a summary of the edits you intend (what you will add, change, or remove, and in which files). Proceed only on "yes", then make that whole set of edits without prompting again; start a fresh confirmation only for a later, materially different change. This precedes and is separate from plan approval — editing configuration is not applying it.

- Plan approval — every round is its own approval point. turf_up (and turf_destroy, turf_refresh, turf_import, turf_invoke) starts a convergence and stops at round 1's plan gate (awaiting_plan) with nothing planned; turf_plan plans that round and stops at its approval point with the plan; each turf_apply that applies a round stops at the next round's plan gate (awaiting_plan: call turf_plan again) or ends the convergence. A result whose outcome is planning or applying means the run goes on: when it carries progress, say in one line what landed, what is running and what failed; then call the tool its next names to follow it. Before each turf_apply that carries a plan_digest, follow the server's approval rule (its instructions say what counts as low-risk): you may approve a low-risk round yourself; for any other round, and always for a destroy plan, an import plan and an invoke plan, first obtain a user_prompt yes/no with message set to the round's counts and the changes that make it consequential. A refresh-only plan (turf_refresh) changes nothing in the world — it records drift in state — and may be approved without asking. Never carry a "yes" over from an earlier round to a later one. When the user declines a plan, call turf_apply with decline and their reason. A "no" from the User Prompt tool that says nobody was at the terminal to answer is not the user's decision: leave the plan waiting at its approval point, say what waits and how it can be approved, and call nothing further on that convergence. To change course: edit the .tf files, then call turf_up again (it supersedes, and its round 1 plans the files as they then stand) — also the way to change variable values, var files or overlays, which belong to the start verb — or call turf_cancel.

- Turf actions — when a result is awaiting_actions, perform each requested step as its prompt says; when a step's prompt asks the user to decide or confirm, ask with user_prompt. Then answer every request in one turf_apply with action_results.

- Workspace deletion and unlocking — turf_delete gets its own targeted user_prompt immediately before the call: say which workspace, and warn it destroys the state irreversibly — it cannot be undone; require an explicit "yes" and never infer approval from a plan approval. So does turf_open with force_unlock or lock_id: say which workspace and lock, and warn that releasing a lock another process still holds lets two runs write the same state; an ordinary turf_open needs no confirmation. turf_cancel, turf_taint and turf_untaint need no confirmation: they apply nothing by themselves (a taint's replace shows up in the next plan, which is approved like any other). turf_destroy needs none of its own: start it only on the user's explicit words, and its destroy plan is always confirmed before turf_apply.

When you need a value only the user can give, such as a stack's name, ask for it with user_prompt and a free-text schema ({"type": "string", "title": "..."}), not the yes/no enum, and never invent one. If the prompt is declined, go on without the value when the task allows, otherwise stop and say what the user should pass (for a stack's name, --stack).

Separately, the user may provide their own SKILL.md files (shown in <available_skills>). Those are loaded with read_skill (no turf_ prefix), not the turf_skill_* tools — use them when a request matches a user skill's description. The turf_skill_* tools are turf's built-in infrastructure workflows; read_skill loads the user's personal skills.`

const welcomeMessage = `Welcome to Turf — your infrastructure management agent.

I can help you create, update, and delete cloud infrastructure resources
using OpenTofu providers. I support AWS, GCP, Azure, Kubernetes, and
hundreds of other providers from the OpenTofu registry.

New to Turf? Type /guide to see what Turf is for, hands-on: deploy the NVIDIA
AI Cluster Runtime on a cluster, run day 2 with actions, promote across
environments, work with your TACO, put policy and guardrails in the loop.

What infrastructure would you like to manage?
`

type agentOpts struct {
	model          string
	baseURL        string
	tmpDir         string
	pluginCacheDir string
	welcomeMessage string
	memoryPath     string
	noMemory       bool
	// sessionDBPath is the SQLite session-history database path. Empty resolves
	// to .turf/sessions.db in the session directory (see sessionDBDir). noSession
	// disables persistence entirely, leaving the runtime on its ephemeral
	// in-memory store.
	sessionDBPath string
	noSession     bool
	// sessionDBDir anchors the default session db to a directory other than cwd.
	// It is set to the launch/--chdir dir when a --worktree redirected cwd, so
	// session history lives with the real project rather than inside the
	// throwaway worktree (memory and the recorded WorkingDir still follow cwd
	// into the worktree). Empty means "use cwd" — the no-worktree default, and
	// also ignored when sessionDBPath is set explicitly.
	sessionDBDir string
	logFile      string
	logLevel     string
	logFormat    string
	// allowPaths are extra directories (from --allow-path) the filesystem toolset
	// may access beyond cwd and tmpDir. Because the filesystem tools are
	// pre-approved by name (see permissions.go), widening this sandbox also widens
	// the auto-approved area. Relative entries resolve against the effective cwd.
	allowPaths []string
	// interactive reports whether a human is at the terminal (TTY). It gates
	// tools that elicit input from the user — chiefly user_prompt, which can
	// only function when the TUI is up to render the dialog; without one (and
	// without --yes) every user_prompt is declined.
	interactive bool
	// autoApprove reports whether the run was launched with --auto-approve/--yes.
	// When true, the persona's user_prompt confirmations are auto-accepted,
	// attended or not — the whole point of the flag is to proceed without the
	// plan-confirmation dialog (see userPromptToolset). It is the only way an
	// unattended run approves anything that needs the user's yes.
	autoApprove bool
	// observers are added to the runtime's event observers, after the session
	// title curator. up and destroy pass a runFailure here (see runfailure.go).
	observers []runtime.EventObserver
}

// resolveMCPServer locates the turf-mcp-server binary. Resolution order:
//  1. explicit --mcp-server flag / TURF_MCP_SERVER env var
//  2. lookup on PATH
//
// Returns a clear, actionable error if the binary cannot be found.
func resolveMCPServer() (string, error) {
	if flagMCPServer != "" {
		if _, err := os.Stat(flagMCPServer); err != nil {
			return "", fmt.Errorf("turf-mcp-server not found at %q: %w", flagMCPServer, err)
		}
		return flagMCPServer, nil
	}
	path, err := exec.LookPath(mcpServerBinaryName)
	if err != nil {
		return "", fmt.Errorf("%s not found on PATH. Install it and ensure it is on PATH, or set TURF_MCP_SERVER / --mcp-server", mcpServerBinaryName)
	}
	return path, nil
}

// createAgentRuntime constructs a cagent agent, team, and runtime that talks to
// the turf MCP server over stdio. It also opens the session-history store (unless
// disabled via opts.noSession) and returns it so callers can resolve a resume
// reference before building the session. The returned cleanup function must be
// called to stop the MCP subprocess and close the session store.
func createAgentRuntime(ctx context.Context, opts agentOpts) (runtime.Runtime, session.Store, *sessionTitleCurator, func(), error) {
	mcpServerPath, err := resolveMCPServer()
	if err != nil {
		return nil, nil, nil, nil, err
	}

	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("getting working directory: %w", err)
	}

	// Resolve the model before starting the subprocess (so a model failure never
	// leaves an orphaned server). Merge turf.yaml (global + project), pick the
	// reference (--model/TURF_MODEL > config `model:` > "auto"), then construct
	// the provider via cagent's first-available / auto selection. One provider
	// registry is created here and shared with the /model switcher below, so
	// runtime model switching instantiates providers the same way.
	turfCfg, err := loadTurfConfig(cwd)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	// Publish the co-branding overlay for the rest of the run. This must happen
	// before the theme is applied and before either TUI is built — both read it
	// through the package-level accessors (see branding.go) — which holds because
	// every run command calls createAgentRuntime before runTUI.
	setBranding(turfCfg.Branding)
	modelRegistry := providers.NewDefaultRegistry()
	modelPick := pickModel(opts.model, turfCfg)
	llm, resolved, err := resolveModel(ctx, turfCfg, modelPick, opts.baseURL, modelRegistry)
	if err != nil {
		return nil, nil, nil, nil, modelProviderError(modelPick, err)
	}
	slog.Debug("turf: resolved model", "pick", modelPick, "provider", resolved.Provider, "model", resolved.Model)

	// The server bounds every convergence call by a deadline (55 s by default,
	// under the MCP TypeScript SDK's request timeout); the CLI has no request
	// cap of its own, so it gives the server five minutes, and a call that still
	// outlasts it returns the stage the convergence is at for the next call to
	// follow. The server reads TURF_DEADLINE too, and its flag would win over the
	// variable, so the CLI sends the flag only when the user set nothing: a
	// TURF_DEADLINE in the environment is honored as it stands.
	serveArgs := []string{"--transport", "stdio"}
	sendsDeadline := os.Getenv("TURF_DEADLINE") == ""
	if sendsDeadline {
		serveArgs = append(serveArgs, "--deadline", "5m")
	}
	if opts.tmpDir != "" {
		serveArgs = append(serveArgs, "--tmp-dir", opts.tmpDir)
	}
	// Forward the shared provider plugin cache when the user overrides it;
	// otherwise the server applies its own default (<user cache>/turf/plugins),
	// so repeated CLI runs reuse downloaded providers without configuration.
	if opts.pluginCacheDir != "" {
		serveArgs = append(serveArgs, "--plugin-cache-dir", opts.pluginCacheDir)
	}
	if opts.logFile != "" {
		serveArgs = append(serveArgs, "--log-file", opts.logFile)
	}
	if opts.logLevel != "" {
		serveArgs = append(serveArgs, "--log-level", opts.logLevel)
	}
	if opts.logFormat != "" {
		serveArgs = append(serveArgs, "--log-format", opts.logFormat)
	}
	// Register the MCP toolset under the "turf" name so cagent prefixes every
	// exposed tool with "turf_" (skill_deployment → turf_skill_deployment, read_skill_file
	// → turf_read_skill_file, …). This namespaces the server's tools and is what
	// prevents a fatal collision: cagent's user-skills toolset (wired below when
	// the user has SKILL.md files) also exposes a read_skill_file, and two tools
	// sharing a name make the provider reject the whole request — Gemini returns
	// 400 "Duplicate function declaration found". The prefix is model-facing
	// only: cagent strips it before dispatching, so the MCP server still sees the
	// bare tool name. The turf-facing label and tool grouping are refined by the
	// turfMCPToolset wrapper below (see mcptoolset.go). The concrete reference is
	// kept for lifecycle calls (Start/Stop); the wrapper goes into the toolsets
	// slice.
	mcpToolset := mcp.NewToolsetCommand("turf", mcpServerPath, serveArgs, os.Environ(), "")

	if err := mcpToolset.Start(ctx); err != nil {
		// The flags above are the current server's; an older turf-mcp-server
		// rejects --deadline and exits before the handshake, which surfaces here
		// as a start failure with no word about why. The hint goes with the
		// flag: a start that sent none failed for some other reason.
		hint := ""
		if sendsDeadline {
			hint = fmt.Sprintf("\n\nIf it exited at once, it may be an older %s that rejects --deadline: turf needs one of its own release; point TURF_MCP_SERVER or --mcp-server at it", mcpServerBinaryName)
		}
		return nil, nil, nil, nil, fmt.Errorf("starting %s (%s): %w%s", mcpServerBinaryName, mcpServerPath, err, hint)
	}

	// Sandbox the agent's own file access to the directories turf legitimately
	// works in: the working directory (HCL configs, plan/state, memory db) and
	// the provider cache dir when one is set. The allow-list is symlink-hardened
	// (I/O is routed through *os.Root), so a symlink inside an allowed root
	// cannot escape it. This governs only the agent's filesystem tool — the
	// turf-mcp-server subprocess does its own I/O outside this boundary.
	allow := []string{cwd}
	if opts.tmpDir != "" {
		allow = append(allow, opts.tmpDir)
	}
	// --allow-path adds extra roots the file tools may reach (and, since those
	// tools are pre-approved by name, that turf auto-approves). Resolve each to an
	// absolute path — relative entries resolve against the effective cwd (post
	// --chdir / --worktree, which both run before this) — and skip empties/dupes.
	seenAllow := map[string]struct{}{}
	for _, a := range allow {
		seenAllow[a] = struct{}{}
	}
	for _, p := range opts.allowPaths {
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			_ = mcpToolset.Stop(ctx)
			return nil, nil, nil, nil, fmt.Errorf("resolving --allow-path %q: %w", p, err)
		}
		if _, dup := seenAllow[abs]; dup {
			continue
		}
		seenAllow[abs] = struct{}{}
		allow = append(allow, abs)
	}
	fsToolset := filesystem.New(cwd, filesystem.WithAllowList(allow))

	// Wrap each directly-constructed builtin with tools.WithName so status
	// surfaces (the /tools dialog, error messages) show a stable label
	// instead of the Go type fallback (fmt.Sprintf("%T", ts) → "*think.ToolSet").
	// cagent only applies this naming inside its teamloader registry, which
	// turf bypasses by constructing toolsets in code; the names below match the
	// registry's canonical toolset `type:` keys. (mcp and memory advertise
	// Name() natively, so WithName is a no-op for them.)
	toolsets := []tools.ToolSet{
		newTurfMCPToolset(mcpToolset),
		tools.WithName(fsToolset, "filesystem"),
		tools.WithName(think.New(), "think"),
		tools.WithName(todo.New(), "todo"),
	}

	// External MCP servers from the turf.yaml `mcps:` overlay. Each is wired as
	// an additional toolset under its config name; cagent prefixes that server's
	// tools with "<name>_" (scalr_list_variables, opa_rego_eval, …) — the same
	// namespacing that gives the built-in server its turf_ prefix — so the three
	// servers' tools stay collision-free. Sorted for deterministic tool ordering.
	// On success, ownership of each started server passes to the returned cleanup;
	// the defer stops any we started if a later setup step fails first.
	var extToolsets []*mcp.Toolset
	extSuccess := false
	defer func() {
		if !extSuccess {
			for _, ts := range extToolsets {
				_ = ts.Stop(context.WithoutCancel(ctx))
			}
		}
	}()
	// ${VAR} / ${env.VAR} in mcps: values expand with the same default provider
	// turf uses for models: (models.go) — keeps env-expansion uniform across
	// turf.yaml and matches cagent's own MCP config loader (pkg/tools/mcp/mcp.go).
	mcpEnv := environment.NewDefaultProvider()
	for _, name := range slices.Sorted(maps.Keys(turfCfg.MCPs)) {
		m := turfCfg.MCPs[name]
		var ts *mcp.Toolset
		switch {
		case m.Command != "":
			// Declared env: first, ambient os.Environ() last — ambient wins on a
			// key collision (cmd.Env is last-wins), matching cagent. This is also
			// what lets `docker run --env NAME` (no value) forward NAME from
			// turf's env into the container, so a token like SCALR_API_TOKEN never
			// lives in turf.yaml. The stdio client replaces the process env
			// (cmd.Env = env), so os.Environ() must be included.
			env, err := mcpStdioEnv(ctx, m, mcpEnv, os.Environ())
			if err != nil {
				_ = mcpToolset.Stop(ctx)
				return nil, nil, nil, nil, fmt.Errorf("mcps.%s: expanding env: %w", name, err)
			}
			ts = mcp.NewToolsetCommand(name, m.Command, m.Args, env, cwd)
		case m.URL != "":
			// Expand ${VAR} in the URL and header values up front, as cagent does.
			// (Unlike cagent, the public NewRemoteToolset can't re-expand headers
			// per request, so a rotating-token header is fixed at startup here —
			// fine for a static token.)
			remoteURL, err := environment.Expand(ctx, m.URL, mcpEnv)
			if err != nil {
				_ = mcpToolset.Stop(ctx)
				return nil, nil, nil, nil, fmt.Errorf("mcps.%s: expanding url: %w", name, err)
			}
			var headers map[string]string
			if len(m.Headers) > 0 {
				headers = make(map[string]string, len(m.Headers))
				for k, v := range m.Headers {
					hv, err := environment.Expand(ctx, v, mcpEnv)
					if err != nil {
						_ = mcpToolset.Stop(ctx)
						return nil, nil, nil, nil, fmt.Errorf("mcps.%s: expanding header %q: %w", name, k, err)
					}
					headers[k] = hv
				}
			}
			transport := m.Transport
			if transport == "" {
				transport = "streamable"
			}
			ts = mcp.NewRemoteToolset(name, remoteURL, transport, headers, nil)
		default:
			_ = mcpToolset.Stop(ctx)
			return nil, nil, nil, nil, fmt.Errorf("mcps.%s: set either 'command' (stdio) or 'url' (remote)", name)
		}
		if err := ts.Start(ctx); err != nil {
			_ = mcpToolset.Stop(ctx)
			return nil, nil, nil, nil, fmt.Errorf("starting mcp server %q: %w", name, err)
		}
		extToolsets = append(extToolsets, ts)
		toolsets = append(toolsets, ts)
	}

	// user_prompt lets the agent pause and ask the user a structured question
	// (free-text, enum, or object schema) — useful for agent-driven remediation
	// decisions where the model needs a choice the MCP workflow can't anticipate.
	// An attended interactive run gets cagent's real tool: the runtime auto-wires
	// the elicitation handler and the TUI renders a dialog. A run with --yes gets
	// a synthetic one that answers yes, and an unattended run without --yes one
	// that answers no — approval without a person takes --yes (see
	// userPromptToolset in autoconfirm.go). (ToolsApproved/yolo only bypasses the
	// tool PERMISSION gate; it does nothing to a model-invoked user_prompt.)
	toolsets = append(toolsets, tools.WithName(userPromptToolset(opts.interactive, opts.autoApprove), "user_prompt"))

	// User-authored SKILL.md files, discovered from turf-owned locations only
	// (<TURF_HOME>/skills and <cwd>/.turf/skills) — see loadTurfSkills. This
	// exposes the read_skill / read_skill_file tools (plus run_skill for
	// context:fork skills) — a separate namespace from the turf MCP server's
	// skill_* tools, so the two never collide. Wired only when the user
	// actually has skills; with none, the toolset injects no instructions, so
	// there is zero cost.
	if userSkills := loadTurfSkills(cwd); len(userSkills) > 0 {
		toolsets = append(toolsets, tools.WithName(skillstool.New(userSkills, cwd), "skills"))
	}

	if !opts.noMemory {
		memPath := opts.memoryPath
		if memPath == "" {
			// Default under the turf-owned .turf/ dir (alongside skills and the
			// session db), not the project root. Follows cwd — so it lands inside
			// a --worktree, unlike the anchored session store.
			memPath = filepath.Join(cwd, ".turf", "memory.db")
		}
		// The memory opener (ensureDB → sqliteutil.OpenDB) does not create parent
		// dirs and SQLite won't make the .turf/ subdir, so ensure it exists —
		// matters for the default path and any --memory-path outside cwd.
		if err := os.MkdirAll(filepath.Dir(memPath), 0o750); err != nil {
			_ = mcpToolset.Stop(ctx)
			return nil, nil, nil, nil, fmt.Errorf("creating memory database directory: %w", err)
		}
		memDB, err := sqlite.NewMemoryDatabase(memPath)
		if err != nil {
			_ = mcpToolset.Stop(ctx)
			return nil, nil, nil, nil, fmt.Errorf("opening memory database: %w", err)
		}
		toolsets = append(toolsets, memory.New(memDB))
	}

	agentOptsList := []agent.Opt{
		agent.WithModel(llm),
		agent.WithToolSets(toolsets...),
		agent.WithDescription("Infrastructure management agent"),
		agent.WithAddDate(true),
		// Explicitly opt OUT of cagent's pattern-based redact_secrets. cagent
		// only defaults this ON through the YAML/teamloader path, which turf
		// bypasses by constructing the agent in code — so the field is already
		// false by default. We set it explicitly to record the decision: secret
		// handling belongs in the turf MCP server via OpenTofu-native
		// sensitivity ("sensitive" marks / after_sensitive metadata), which is
		// authoritative and shape-aware, not a regex backstop whose effects on
		// infra workflows are an unknown we don't want to take on here. See the
		// "Secret handling" note in CLAUDE.md.
		agent.WithRedactSecrets(false),
	}
	// Only commands that already show a welcome pass one (chat does; up/destroy
	// don't), so branding replaces the text without changing where it appears.
	if opts.welcomeMessage != "" {
		agentOptsList = append(agentOptsList, agent.WithWelcomeMessage(brandWelcomeMessage(opts.welcomeMessage)))
	}
	// The agent name is turf's own and is not brandable (see brandingConfig): it
	// renders as the badge above each reply and in the lean status bar, so a
	// co-branded turf still identifies itself as turf. Keep it in lock-step with
	// turfAgentName (models.go), which keys the model-switcher's per-agent default
	// and scopes first_available resolution. Only the instructions are branded.
	a := agent.New(turfAgentName, brandInstructions(), agentOptsList...)

	// Open the SQLite session-history store (unless disabled) and wire it into
	// the runtime. cagent auto-registers a PersistenceObserver for a configured
	// store, so the conversation is persisted (lazily, on first content) with no
	// further plumbing, and the full TUI's /sessions browser lights up for free.
	// The store must exist before runtime.New so WithSessionStore can take it;
	// callers then resolve any resume reference against it (see resolveTurfSession).
	// The default file is .turf/sessions.db in the session directory: cwd, unless
	// opts.sessionDBDir anchors it elsewhere (the launch/--chdir dir under
	// --worktree, so history lives with the real project — unlike the memory db,
	// which follows cwd into the worktree). An explicit --session-db wins over both.
	var sessStore session.Store
	if !opts.noSession {
		sessPath := opts.sessionDBPath
		if sessPath == "" {
			sessDir := opts.sessionDBDir
			if sessDir == "" {
				sessDir = cwd
			}
			sessPath = filepath.Join(sessDir, ".turf", "sessions.db")
		}
		// Ensure the parent dir exists — creates the default .turf/ dir, and
		// matters when --session-db points outside cwd; sqlitestore.New
		// can't create a missing directory.
		if err := os.MkdirAll(filepath.Dir(sessPath), 0o750); err != nil {
			_ = mcpToolset.Stop(ctx)
			return nil, nil, nil, nil, fmt.Errorf("creating session database directory: %w", err)
		}
		sessStore, err = sqlitestore.New(ctx, sessPath)
		if err != nil {
			_ = mcpToolset.Stop(ctx)
			return nil, nil, nil, nil, fmt.Errorf("opening session database: %w", err)
		}
	}

	// Pre-approve turf's tools (and the builtin memory tools) at the TEAM level.
	// The dispatcher consults session-level then team-level permission checkers
	// (see runtime.tool_dispatch), and the team checker is a property of the
	// runtime, not of any single session — so this pre-approval survives session
	// replacement (/clear, /new, /fork) and resume without per-session re-stamping.
	// Ask/Deny are left empty: any tool absent from Allow (an unknown or
	// third-party MCP tool) still falls to a prompt (fail-safe). --auto-approve
	// (session ToolsApproved) is evaluated first and still overrides everything.
	t := team.New(
		team.WithAgents(a),
		team.WithPermissions(permissions.NewChecker(&latest.PermissionsConfig{
			Allow: preApprovedTools(),
		})),
	)
	// Serialize each model batch's tool calls in emission order (a fork patch;
	// upstream cagent fans batches out in parallel, unconditionally). Turf's
	// tools are stateful and order-dependent — a plan needs an open workspace
	// and reads the configuration directory as it stands, and apply approves
	// the plan an earlier call vended — so concurrent execution of a batch races
	// dependent calls into ordering errors. The model still batches calls in
	// one turn; only execution is serialized, so this costs no extra LLM
	// round-trips (unlike parallel_tool_calls=false, which only the
	// OpenAI/DMR providers honor — Gemini, turf's default, ignores it).
	rtOpts := []runtime.Opt{runtime.WithSequentialToolCalls(true)}
	// Enable the TUI /model picker (SupportsModelSwitching): without a switcher
	// config the runtime reports model switching unsupported and /model shows
	// "No models available". The picker lists turf.yaml's named models plus
	// locally-pulled DMR models and the models.dev catalog filtered by available
	// credentials; switching is session-scoped (turf.yaml remains the persistent
	// default). Reuses the same provider registry as the agent's own model.
	rtOpts = append(rtOpts, runtime.WithModelSwitcherConfig(buildModelSwitcherConfig(ctx, turfCfg, modelRegistry, modelPick, resolved)))
	if sessStore != nil {
		rtOpts = append(rtOpts, runtime.WithSessionStore(sessStore))
	}
	// Keep the session title in step with what the agent does: a turf-authored
	// observer that watches turf's tool results and retitles deterministically at
	// each infra milestone (a round's plan, a converged deploy or destroy). It is
	// the only titler (cagent's LLM one is not wired). It persists titles through
	// the session store (durable — browser,
	// resume, headless up/destroy); the interactive TUI additionally installs a
	// live-refresh emitter (see runTUI/runLeanTUI). Returned to callers so the
	// TUI can wire that emitter after the app is built.
	titleCurator := newSessionTitleCurator(sessStore)
	rtOpts = append(rtOpts, runtime.WithEventObserver(titleCurator))
	for _, o := range opts.observers {
		rtOpts = append(rtOpts, runtime.WithEventObserver(o))
	}
	rt, err := runtime.New(ctx, t, rtOpts...)
	if err != nil {
		if sessStore != nil {
			_ = sessStore.Close()
		}
		_ = mcpToolset.Stop(ctx)
		return nil, nil, nil, nil, fmt.Errorf("creating runtime: %w", err)
	}

	// The runtime never closes an embedder-owned session store, so cleanup does.
	cleanup := func() {
		_ = mcpToolset.Stop(context.WithoutCancel(ctx))
		for _, ts := range extToolsets {
			_ = ts.Stop(context.WithoutCancel(ctx))
		}
		if sessStore != nil {
			_ = sessStore.Close()
		}
	}
	extSuccess = true // ownership of the external servers now belongs to cleanup

	if sessStore == nil {
		return storelessRuntime{rt}, nil, titleCurator, cleanup, nil
	}
	return rt, sessStore, titleCurator, cleanup, nil
}

// storelessRuntime is the runtime of a --no-session run. The runtime always
// holds a session store (an in-memory one when it is given none, which its run
// loop writes to), so the TUI's session commands saw a store under --no-session:
// /sessions said "No previous sessions found", or opened an empty browser once
// a message was sent. Reporting no store to the TUI is what makes them say "No
// session store configured", as they are written to; the runtime goes on using
// its in-memory store inside.
type storelessRuntime struct {
	runtime.Runtime
}

func (storelessRuntime) SessionStore() session.Store { return nil }

// RefreshModelsCatalog forwards the local runtime's optional capability, which
// the embedded interface does not carry (the TUI finds it by type assertion).
func (r storelessRuntime) RefreshModelsCatalog(ctx context.Context) error {
	refresher, ok := r.Runtime.(interface {
		RefreshModelsCatalog(ctx context.Context) error
	})
	if !ok {
		return runtime.ErrUnsupported
	}
	return refresher.RefreshModelsCatalog(ctx)
}

// modelProviderError wraps a model-provider construction failure with actionable
// guidance. The most common cause at launch is a missing API key for the
// selected provider, so the hint names the model, then points at two ways
// forward — set a key, or (featured) run a keyless local model — plus the Docker
// docs that enumerate every provider.
//
// The local-model hint deliberately shows the turf.yaml form rather than a bare
// --model dmr/…: a local model needs a context_size large enough for turf's own
// ~27k-token prompt, and context_size is a per-model provider_opts setting an
// inline model reference cannot carry (docker-agent takes no position on it —
// there is no flag and no default, so an unconfigured runner uses its own small
// window and rejects turf's first request).
func modelProviderError(modelRef string, err error) error {
	return fmt.Errorf(`could not start the model %q: %w

turf needs an LLM to run. Either:
  • set your provider's API key, e.g. export ANTHROPIC_API_KEY=… (or OPENAI_API_KEY, GEMINI_API_KEY, …), or
  • run a local model with Docker Model Runner — no API key, no cost. After
    "docker model pull ai/qwen3", declare it in ~/.turf/turf.yaml so it gets a
    context window big enough for turf's prompt:

        model: local
        models:
          local:
            provider: dmr
            model: ai/qwen3
            provider_opts:
              context_size: 65536

Choosing a provider: https://docs.docker.com/ai/docker-agent/providers/overview/`, modelRef, err)
}

// applyTurfSessionPolicy stamps turf's session-level display and approval flags
// onto a session. It runs both on a freshly created session (newSession) and on
// one loaded from the store on resume (resolveTurfSession); cagent's own resume
// path re-applies only tools-approved and hide-tool-results, so re-stamping them
// here keeps a resumed session consistent with the current --auto-approve flag.
//
// Tool PRE-APPROVAL no longer lives here: it is installed once at the team
// (process) level in createAgentRuntime (see preApprovedTools / the team's
// permission checker), which — unlike a per-session Allow list — survives session
// replacement (/clear, /new, /fork) and resume by construction.
func applyTurfSessionPolicy(sess *session.Session, autoApprove bool) {
	session.WithToolsApproved(autoApprove)(sess)
	// Default to the detailed tool views: turf's custom renderers read
	// HideToolResults() and show the full panels (and raw results for un-painted
	// tools) when it's false. Ctrl+O flips it to collapse each tool to a single
	// colored line. Starting detailed makes tool activity visible without an
	// extra keystroke.
	session.WithHideToolResults(false)(sess)
}

// newSession builds an empty session with turf's permission policy. The active
// user turn is not seeded here; it is delivered by the caller — the TUI via its
// first-message mechanism, the headless path via cli.Run's user messages (see
// runExecWith) — so the prompt is sent exactly once.
//
// The session is stamped with the current working directory (WithWorkingDir).
// cagent leaves Session.WorkingDir empty unless the embedder sets it, and the
// TUI's /sessions browser groups entries by that field ("This workspace" vs
// elsewhere) — so without it, turf's own sessions never group under the dir they
// were created in. turf runs entirely in cwd (after any --chdir / --worktree
// redirect), so os.Getwd() is the right value.
func newSession(autoApprove bool) *session.Session {
	opts := []session.Opt{}
	if cwd, err := os.Getwd(); err == nil {
		opts = append(opts, session.WithWorkingDir(cwd))
	}
	sess := session.New(opts...)
	applyTurfSessionPolicy(sess, autoApprove)
	return sess
}
