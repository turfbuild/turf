package main

import (
	"encoding/json"
	"fmt"
	"image/color"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/docker/docker-agent/pkg/tui/animation"
	"github.com/docker/docker-agent/pkg/tui/components/spinner"
	"github.com/docker/docker-agent/pkg/tui/components/tool"
	"github.com/docker/docker-agent/pkg/tui/components/toolcommon"
	"github.com/docker/docker-agent/pkg/tui/core/layout"
	"github.com/docker/docker-agent/pkg/tui/service"
	"github.com/docker/docker-agent/pkg/tui/styles"
	"github.com/docker/docker-agent/pkg/tui/types"
)

// Custom TUI renderers for turf's tools. The turf MCP toolset is registered under
// the "turf" name (agent.go), so cagent exposes its tools with a "turf_" prefix —
// that prefixed name is the renderer key (see turfToolRenderers). The tool result
// arrives as JSON in msg.Content (MCP TextContent from turf-mcp-server); we parse
// only the fields we draw into local mirror structs, since the authoritative result
// types in the turf module are unexported.
//
// Design goals (per the experiment): blend into the conversation. Every renderer
// emits a borderless icon + one colored line, matching the default tool line
// (✓ Title …) so turf tools read as first-class conversation entries. The line leads
// with the friendly, English-readable tool title (e.g. "Apply") — resolved via
// toolTitle from the shared turfToolInfo source and styled with the same neutral
// styles.ToolName cagent's built-in renderers use — followed by the target + status.
// Color and the status glyph come from cagent's theme via the styles package and
// toolcommon.Icon, so the whole thing re-themes for free when the user runs /theme.
//
// Two detail levels, switched by cagent's HideToolResults() toggle (Ctrl+O), which
// every renderer receives via SessionStateReader:
//   - hidden  → the compact one-liner.
//   - shown   → the one-liner PLUS a rich, indented "unfold": a convergence's
//     rounds and invocations, a plan document's attribute diffs (before → after,
//     colored +/~/-), state values, outputs — plenty of detail for inspecting a
//     step. This is turf's default (see newSession).
//
// The vocabulary is Terraform's where Terraform has a word for it (the plan glyphs
// in planAction, "(known after apply)", "(sensitive value)"), and the Turf engine
// console's where it is a Turf concept Terraform lacks: a convergence's outcome
// (converged, stalled, exhausted, declined, stale), a round's status, an action
// invocation's verdict. Color stays the CLI theme's own.
//
// Reusing toolcommon.Icon gives us the live spinner, elapsed-time, and exact
// left-margin alignment of the built-in tool lines at no cost.
//
// Entry-point parity with cagent. We plug into cagent's renderer registry through the
// exact hook its own built-ins use — nothing bespoke at the integration layer:
//   - Registration: tui.WithToolRenderers(map[string]tool.Builder) → tool.Register(key,
//     builder), which cagent's tool.New() consults (by exact tool name) before its
//     built-in table — the same path readfile/shell/todo/etc. take.
//   - Shape: tool.Builder + toolcommon.NewBase(msg, ss, render) + toolcommon.Renderer,
//     identical to every built-in component (see cagent pkg/tui/components/tool).
//
// The divergence is one level lower, inside the Renderer bodies, and is deliberate:
//   - We hand-write each Renderer rather than composing cagent's SimpleRenderer /
//     SimpleRendererWithResult + RenderTool helpers. Those model a "one arg + one result
//     string" line; turf's views (attribute diffs, colored tallies, round lists, an
//     expand/collapse detail block) don't fit that shape. This is also why the leading
//     title lives in line() (resolved from turfToolInfo) instead of delegating to
//     RenderTool, which derives its title from msg.ToolDefinition.DisplayName() — not
//     reliably populated on our messages.
//   - We parse msg.Content as JSON rather than reading a typed msg.ToolResult.Meta,
//     because turf's result types live in the separate turf-mcp-server process and cross
//     the MCP boundary as JSON text (the authoritative Go types are unexported).

// registerTurfToolRenderers installs turf's per-tool renderers on cagent's global
// tool-renderer registry. The full TUI does this via tui.WithToolRenderers (in
// runTUI); the lean TUI never calls tui.New, so runLeanTUI registers them directly
// — both paths funnel through the same tool.Register and the same renderer sources
// (turfToolRenderers plus builtinToolRenderers).
func registerTurfToolRenderers() {
	for name, b := range turfToolRenderers() {
		tool.Register(name, b)
	}
	for name, b := range builtinToolRenderers() {
		tool.Register(name, b)
	}
}

// builtinToolRenderers maps cagent *built-in* tool names (bare, not "turf_"-prefixed)
// to turf's overriding renderers. Unlike turfToolRenderers — turf's own MCP tools —
// these replace a view cagent already ships. Registered renderers win over the
// built-in ones (see tool.Register), so this quiets a built-in's default output.
// Currently just the "think" scratchpad, whose result echoes the whole running
// thought log; the default renderer dumps it verbatim, so we suppress it.
func builtinToolRenderers() map[string]tool.Builder {
	return map[string]tool.Builder{
		"think": builder(renderThink),
	}
}

// turfToolRenderers maps turf's "turf_"-prefixed tool names to renderers. Wired
// into the full TUI via tui.WithToolRenderers in tui.go, and into the lean TUI via
// registerTurfToolRenderers.
func turfToolRenderers() map[string]tool.Builder {
	return map[string]tool.Builder{
		"turf_init":              builder(renderInit),
		"turf_open":              builder(renderWorkspaceOpen),
		"turf_close":             builder(renderWorkspaceClose),
		"turf_list":              builder(renderWorkspaceList),
		"turf_status":            builder(renderWorkspaceShow),
		"turf_delete":            builder(renderWorkspaceDelete),
		"turf_drift":             builder(renderDriftConfig),
		"turf_watch":             builder(renderWatch),
		"turf_drift_sources":     builder(renderDriftSources),
		"turf_check":             builder(renderCheck),
		"turf_up":                builder(renderConvergence),
		"turf_destroy":           builder(renderConvergence),
		"turf_refresh":           builder(renderConvergence),
		"turf_import":            builder(renderConvergence),
		"turf_invoke":            builder(renderConvergence),
		"turf_plan":              builder(renderConvergence),
		"turf_apply":             builder(renderConvergence),
		"turf_cancel":            builder(renderConvergence),
		"turf_show":              builder(renderShow),
		"turf_output":            builder(renderOutput),
		"turf_state_list":        builder(renderStateList),
		"turf_taint":             builder(renderTaint),
		"turf_untaint":           builder(renderTaint),
		"turf_provider_search":   builder(renderProviderSearch),
		"turf_provider_describe": builder(renderProviderDescribe),
		"turf_skill_deployment":  builder(renderSkill),
		"turf_skill_authoring":   builder(renderSkill),
		"turf_skill_guide":       builder(renderSkill),
		"turf_read_skill_file":   builder(renderReadSkillFile),
	}
}

// builder adapts a toolcommon.Renderer into a tool.Builder (the map value type
// tui.WithToolRenderers expects). NewBase supplies the spinner/sizing boilerplate.
func builder(render toolcommon.Renderer) tool.Builder {
	return func(ar *animation.Runtime, msg *types.Message, ss service.SessionStateReader) layout.Model {
		return toolcommon.NewBase(ar, msg, ss, render)
	}
}

// --- think (cagent built-in) ------------------------------------------------
//
// The built-in think tool is a pure reasoning scratchpad: each call appends a
// thought and returns the *entire* running log ("Thoughts:\n…"), which cagent's
// default renderer dumps verbatim — increasingly noisy as the log grows. This
// renderer suppresses that body, collapsing every think call to a single quiet
// "Think" line. A framework error is still surfaced (errorLine), since that is
// terse and diagnostic rather than the verbose success output we're hiding.
// Registered under the bare "think" name (builtinToolRenderers), so it overrides
// cagent's built-in view rather than living alongside turf's "turf_" tools.
func renderThink(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if out, ok := errorLine(msg, s, ss, width); ok {
		return out
	}
	content := toolcommon.Icon(msg, s) + styles.ToolName.Render("Think")
	return styles.RenderComposite(styles.ToolMessageStyle.Width(width), content)
}

// --- shared line helpers ----------------------------------------------------

// toolTitle returns the friendly English tool name for a message's tool, resolved
// from turfToolInfo (mcptoolset.go) — the same source the /tools dialog uses. We look
// it up from the tool name here rather than trusting msg.ToolDefinition.DisplayName()
// so the title is present regardless of whether the message carries the decorated
// Annotations.Title.
func toolTitle(msg *types.Message) string {
	return turfToolTitle(strings.TrimPrefix(msg.ToolCall.Function.Name, appName+"_"))
}

// line composes the standard tool line: status glyph + the friendly tool title +
// a one-line body, wrapped to width with the muted tool-message base style (so it
// sits like every other tool). The title leads every turf line — styled with the
// same neutral styles.ToolName cagent's built-in renderers use — so turf tools read
// as first-class conversation entries with a consistent, English-readable name. Each of
// rows goes on a line below it.
func line(msg *types.Message, s spinner.Spinner, body string, width int, rows ...string) string {
	content := toolcommon.Icon(msg, s) + styles.ToolName.Render(toolTitle(msg))
	if body != "" {
		content += " " + body
	}
	content = hang(content, width)
	for _, r := range rows {
		content += "\n" + hang("    "+r, width)
	}
	return styles.RenderComposite(styles.ToolMessageStyle.Width(width), content)
}

// lineWithDetail renders the one-liner, plus an indented detail block when the user
// has expanded tool output (Ctrl+O). detail lines are already styled strings; a
// line may carry leading spaces to nest beneath a section header.
func lineWithDetail(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, summary string, detail []string, width int) string {
	if ss.HideToolResults() {
		detail = nil
	}
	return line(msg, s, summary, width, detail...)
}

// errorLine renders a failed tool call, surfacing the framework's error text
// (msg.Content, populated from cagent's ToolCallResult.Output on ToolStatusError). It
// leads with the request's target (errorTarget) — the resource/provider/workspace the
// call acted on — styled like a successful line's target (addr + " · "), so a failure is
// as scannable as a success and doesn't drop the context the error text often omits.
// It follows the same detail toggle (Ctrl+O) as every other turf line: expanded, the
// full error wraps across as many lines as it needs; compact, it collapses to a single
// line truncated (with an ellipsis) to fit beside the title and target. ok is false when
// the message isn't an error, so callers fall through to their normal render.
func errorLine(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width int) (string, bool) {
	if msg.ToolStatus != types.ToolStatusError {
		return "", false
	}
	var targetSeg string
	if t := errorTarget(msg); t != "" {
		targetSeg = addr(t) + dot()
	}
	text := strings.TrimSpace(cleanText(msg.Content))
	if text == "" {
		return line(msg, s, targetSeg+styles.ErrorStyle.Render("failed"), width), true
	}
	if ss.HideToolResults() {
		// Compact: one line. Flatten any newlines and truncate the error to the width
		// left beside the title, target, and the space line() inserts before the body —
		// so the target stays visible and only the error text is clipped.
		flat := strings.Join(strings.Fields(text), " ")
		prefix := ansi.StringWidth(toolcommon.Icon(msg, s) + styles.ToolName.Render(toolTitle(msg)) + " " + targetSeg)
		if budget := width - prefix; budget > 0 {
			flat = ansi.Truncate(flat, budget, "…")
		}
		return line(msg, s, targetSeg+styles.ToolErrorMessageStyle.Render(flat), width), true
	}
	// Expanded: the full error, wrapped across lines by line()'s width styling.
	return line(msg, s, targetSeg+message(styles.ToolErrorMessageStyle, text), width), true
}

// fallbackLine is the standard post-parseContent fallback: the framework's error
// detail on a failed call, else the bare title — unchanged behavior for a completed
// result whose JSON didn't match (e.g. TestRenderers_BadJSONFallsBack).
func fallbackLine(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width int) string {
	if out, ok := errorLine(msg, s, ss, width); ok {
		return out
	}
	return line(msg, s, "", width)
}

// targetBody renders a tool's primary target (a resource/provider/workspace address)
// as a one-line body, or "" when there is none — so the line degrades to the title
// alone rather than rendering an empty highlighted string. Handy for running/fallback
// branches where the target is the only thing worth showing beside the title.
func targetBody(target string) string {
	if target == "" {
		return ""
	}
	return addr(target)
}

// running reports whether the tool hasn't produced its result yet (in-flight).
func running(msg *types.Message) bool {
	return msg.ToolStatus != types.ToolStatusCompleted && msg.ToolStatus != types.ToolStatusError
}

// parseContent unmarshals msg.Content into v; ok is false while in-flight or when
// the content isn't the expected JSON (callers fall back to a raw/args view).
func parseContent[T any](msg *types.Message, v *T) bool {
	if running(msg) || msg.Content == "" {
		return false
	}
	if json.Unmarshal([]byte(msg.Content), v) != nil {
		return false
	}
	cleanStrings(reflect.ValueOf(v))
	return true
}

// argString reads one request argument as display text. A list of strings (taint's
// addrs) reads as its comma-joined elements; any other non-string value reads as "".
func argString(msg *types.Message, key string) string {
	var m map[string]any
	if json.Unmarshal([]byte(msg.ToolCall.Function.Arguments), &m) != nil {
		return ""
	}
	switch v := m[key].(type) {
	case string:
		return printable(v)
	case []any:
		parts := make([]string, 0, len(v))
		for _, e := range v {
			str, ok := e.(string)
			if !ok {
				return ""
			}
			parts = append(parts, printable(str))
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

// argInt reads one numeric request argument (show's round); 0 when absent.
func argInt(msg *types.Message, key string) int {
	var m map[string]any
	if json.Unmarshal([]byte(msg.ToolCall.Function.Arguments), &m) != nil {
		return 0
	}
	if f, ok := m[key].(float64); ok {
		return int(f)
	}
	return 0
}

// turfToolTargetArgs maps a bare turf tool name to its request's target argument(s), in
// priority order — the identifier that names what the call operates on (a resource,
// provider, convergence, workspace, …). It mirrors the target each renderer already
// picks in its running(msg) branch; errorTarget uses it to give a failed line the same
// lead context a successful one has. Tools absent here (up, destroy, refresh, import,
// state_list, skills) fall back to the workspace alias (or nothing, for zero-arg skills).
// init leads with the stack it was asked to name (1.7): a named stack's line leads
// with that name once init succeeds (config_alias defaults to it), and a refused
// name is then the first thing on the error line.
// Arg names track the server tool structs in turf-mcp-server's internal/tools package,
// and TestTurfToolTargetArgsMatchServerSchemas holds them to the live input schemas.
var turfToolTargetArgs = map[string][]string{
	"init":              {"stack", "path", "source", "config_alias"},
	"open":              {"workspace_name", "config_alias"},
	"close":             {"workspace_alias"},
	"delete":            {"workspace_name"},
	"invoke":            {"action_addr"},
	"plan":              {"convergence_id"},
	"apply":             {"convergence_id", "planfile"},
	"show":              {"convergence_id", "planfile"},
	"output":            {"name"},
	"taint":             {"addrs"},
	"untaint":           {"addrs"},
	"provider_search":   {"query"},
	"provider_describe": {"resource_type", "datasource_type", "action_type", "provider"},
	"read_skill_file":   {"path"},
	"check":             {"names"},
}

// errorTarget resolves the request's primary target from the tool-call args, so a failed
// line names WHAT was operated on rather than only the error. Falls back to
// workspace_alias — present on nearly every turf tool — so even target-less tools carry
// workspace context; returns "" for zero-arg tools (skills) and unknown tools that took
// no workspace_alias.
func errorTarget(msg *types.Message) string {
	bare := strings.TrimPrefix(msg.ToolCall.Function.Name, appName+"_")
	for _, key := range turfToolTargetArgs[bare] {
		if v := argString(msg, key); v != "" {
			return v
		}
	}
	return argString(msg, "workspace_alias")
}

func bold(s string, c color.Color) string { return styles.BoldStyle.Foreground(c).Render(s) }
func colored(s string, c color.Color) string {
	return styles.BaseStyle.Foreground(c).Render(s)
}
func muted(s string) string   { return styles.MutedStyle.Render(s) }
func addr(s string) string    { return bold(printable(s), styles.Highlight) }
func keyword(s string) string { return bold(printable(s), styles.Accent) }
func dot() string             { return muted(" · ") }

// providerName styles a provider name or alias identifier — Highlight-colored but
// non-bold, so it reads as target-related metadata without competing with addr()
// (bold Highlight) on the same line.
func providerName(s string) string { return colored(printable(s), styles.Highlight) }

// section returns a muted "<label>:" header line for the detail unfold.
func section(label string) string { return muted(label + ":") }

// --- attribute diff ---------------------------------------------------------
//
// The heart of the expanded view: a colored before→after diff, mirroring how
// `tofu plan` reads. Used by each resource change in a plan document (show).
// before==nil (a create) renders every attr as an addition; after==nil (a destroy)
// renders every attr as a removal.

const maxDiffLines = 60

func attrDiff(before, after map[string]any, beforeMask, afterMask any, indent string) []string {
	return attrDiffNoted(before, after, beforeMask, afterMask, sensitivityMoves(before, after, beforeMask, afterMask, nil), false, indent)
}

// attrDiffNoted is attrDiff for a change whose moves of sensitivity are already known:
// the server's own account of them, which can say that a value it withheld is unchanged.
func attrDiffNoted(before, after map[string]any, beforeMask, afterMask any, moves []sensitivityMove, bothShapes bool, indent string) []string {
	movesOf := map[string][]sensitivityMove{}
	for _, m := range moves {
		if len(m.Path) == 0 {
			// The object is marked as a whole: there is no attribute of it to print.
			return []string{indent + bold("~", styles.Accent) + " " + colored(sensitiveLeaf, styles.Accent) + m.note()}
		}
		if k, ok := m.Path[0].(string); ok {
			movesOf[k] = append(movesOf[k], m)
		}
	}
	keys := unionKeys(before, after)
	sort.Strings(keys)
	// First pass: keep only keys that actually change, so the = alignment is computed
	// over exactly the rendered rows (not the skipped, unchanged attrs). A redacted
	// sensitive attribute is identical on both sides (the same sentinel string), so it
	// drops out here, since we genuinely cannot tell whether it changed, unless its
	// sensitivity itself is what changes.
	changed := make([]string, 0, len(keys))
	for _, k := range keys {
		bv, av := before[k], after[k]
		if len(movesOf[k]) == 0 && (bv == nil && av == nil || bv != nil && av != nil && jsonEqual(bv, av)) {
			continue
		}
		changed = append(changed, k)
	}
	heads := keyHeads(changed)
	var out []string
	for i, k := range changed {
		if len(out) >= maxDiffLines {
			out = append(out, indent+muted(fmt.Sprintf("…(+%d more attrs)", len(changed)-i)))
			break
		}
		bv, av := before[k], after[k]
		// What either side calls sensitive is printed on neither. Where the two
		// disagree the values may well be the same one.
		bm, am := joinMasks(bv, av, maskKey(beforeMask, k), maskKey(afterMask, k))
		head := heads[i]
		inside := movesOf[k]
		if len(inside) == 1 && len(inside[0].Path) == 1 && maskSensitive(am) {
			// The attribute as a whole becomes sensitive, or stops being so.
			out = append(out, indent+bold("~", styles.Accent)+" "+head+colored(sensitiveLeaf, styles.Accent)+inside[0].note())
			continue
		}
		switch {
		case len(inside) > 0 && jsonEqual(bv, av):
			// Nothing in the collection changes but the sensitivity of parts of it,
			// which the lines below name.
		case bv == nil:
			// A create: the whole subtree is new, so every line carries a + marker.
			out = append(out, renderValue(bold("+", styles.Success), head, av, am, indent, styles.Success)...)
		case av == nil:
			// A destroy: the whole subtree is gone, so every line carries a - marker.
			out = append(out, renderValue(bold("-", styles.Error), head, bv, bm, indent, styles.Error)...)
		case maskSensitive(am), isScalar(bv) && isScalar(av):
			// A scalar change reads best inline as old → new. A sensitive one takes the
			// same shape with neither half printed: the equality pass above kept the
			// key, so these are two different values and the change is real. That is
			// only reachable where the values came in the clear, under show_sensitive:
			// redacted, the two sides are the same sentinel and drop out above. A
			// sensitive *collection* reads so too, rather than expanding and losing
			// the arrow.
			out = append(out, indent+bold("~", styles.Accent)+" "+head+muted(maskedVal(bv, bm))+muted(" → ")+colored(maskedVal(av, am), styles.Accent))
		case bothShapes && anotherShape(bv, av):
			out = append(out, renderValue(bold("-", styles.Error), head, bv, bm, indent, styles.Error)...)
			out = append(out, renderValue(bold("+", styles.Success), head, av, am, indent, styles.Success)...)
		default:
			// A collection changed: mark the header and expand the new value. A full
			// per-line recursive sub-diff (mixed +/-/~ inside the block) is a deliberate
			// non-goal; showing the new value already avoids the raw-JSON dump.
			out = append(out, renderValue("", bold("~", styles.Accent)+" "+head, av, am, indent, styles.Accent)...)
		}
		for _, m := range inside {
			where := pathString(m.Path)
			if len(m.Path) == 1 {
				// A list whose length changes: the move is of something in its elements.
				where += "[*]"
			}
			out = append(out, indent+bold("~", styles.Accent)+" "+muted(where+" = ")+colored(sensitiveLeaf, styles.Accent)+m.note())
		}
	}
	return out
}

// kvLines renders a map as aligned "key = value" detail lines (state values, outputs,
// an action request's inputs, …), expanding nested maps/lists via
// renderValue. Null leaves are skipped; max caps the number of rendered lines. This is
// the unmarked (no +/-) value view; diffs pass a marker through renderValue instead.
func kvLines(m map[string]any, indent string, max int) []string {
	return kvLinesMasked(m, nil, indent, max)
}

// kvLinesMasked is kvLines for a value that came with a sensitive_values mask alongside
// it (a state resource's values, a state document's). A nil mask is the plain view.
func kvLinesMasked(m map[string]any, mask any, indent string, max int) []string {
	keys := nonNilKeys(m)
	heads := keyHeads(keys)
	var out []string
	for i, k := range keys {
		out = append(out, renderValue("", heads[i], m[k], maskKey(mask, k), indent, styles.Highlight)...)
	}
	return capLines(out, indent, max)
}

// --- shared value renderer (tofu-plan idiom) --------------------------------
//
// renderValue is the single place turf turns a JSON-decoded OpenTofu value into
// timeline lines. Scalars (and turf's masked sentinels) format via fmtVal on one line;
// non-empty maps and lists expand across indented, =-aligned lines the way `tofu plan`
// reads. Every value site funnels through here (kvLines for plain state/config/outputs,
// attrDiff for before→after diffs), so nested values never fall through to fmtVal's raw
// JSON.
//
// head is the already-styled text between the marker and the value (e.g. muted("tags =
// ")); c colors the scalar leaves and inline elements (Highlight for plain views;
// Success/Error/Accent for a diff side). Structural punctuation ({}, [], commas) stays
// muted so the colored leaves carry the signal.
//
// marker is the styled +/- glyph a create/destroy diff prepends to *every* line of the
// value, or "" for the plain unmarked view (kvLines, and the header-only ~ case). When a
// marker is present each line reserves two columns for it, so children indent by 4 and a
// closing brace sits two in from the marker — matching how `tofu plan` lays out a
// wholly-added or wholly-removed block.
const inlineListWidth = 60

// markerPrefix is the per-line "<marker> " a diff prepends, or "" for the unmarked view.
func markerPrefix(marker string) string {
	if marker == "" {
		return ""
	}
	return marker + " "
}

// childIndent / closeIndent place a block's child rows and its closing brace. A marked
// block reserves two columns for the marker (children indent by 4, close sits two in); an
// unmarked block uses the plain 2-space step and closes flush with its opener.
func childIndent(indent, marker string) string {
	if marker == "" {
		return indent + "  "
	}
	return indent + "    "
}

func closeIndent(indent, marker string) string {
	if marker == "" {
		return indent
	}
	return indent + "  "
}

func renderValue(marker, head string, v any, mask any, indent string, c color.Color) []string {
	// The mask wins before the type switch: a sensitive node collapses its whole
	// subtree, so we never descend into (and never print) what it covers. This is the
	// one place that has to hold — every value site funnels through here — and it is
	// what makes show_sensitive mean "into the agent's context", not "onto the screen".
	if maskSensitive(mask) {
		return []string{indent + markerPrefix(marker) + head + colored(sensitiveLeaf, c)}
	}
	switch x := v.(type) {
	case map[string]any:
		return renderMap(marker, head, x, mask, indent, c)
	case []any:
		return renderList(marker, head, x, mask, indent, c)
	default:
		return []string{indent + markerPrefix(marker) + head + colored(fmtVal(v), c)}
	}
}

// renderMap expands a map to "<head>{ … }" with each non-nil entry on its own aligned,
// deeper-indented line (the marker propagating to each). An empty (or all-null) map
// renders inline as "<head>{}".
func renderMap(marker, head string, m map[string]any, mask any, indent string, c color.Color) []string {
	keys := nonNilKeys(m)
	if len(keys) == 0 {
		return []string{indent + markerPrefix(marker) + head + muted("{}")}
	}
	heads := keyHeads(keys)
	child := childIndent(indent, marker)
	out := []string{indent + markerPrefix(marker) + head + muted("{")}
	for i, k := range keys {
		out = append(out, renderValue(marker, heads[i], m[k], maskKey(mask, k), child, c)...)
	}
	return append(out, closeIndent(indent, marker)+muted("}"))
}

// renderList renders a list inline ("<head>[a, b, c]") when it holds only scalars and its
// unstyled form is short; otherwise it expands one element per line with a trailing comma
// (recursing for nested collections, the marker propagating to each). An empty list
// renders as "<head>[]".
func renderList(marker, head string, s []any, mask any, indent string, c color.Color) []string {
	if len(s) == 0 {
		return []string{indent + markerPrefix(marker) + head + muted("[]")}
	}
	if scalarList(s) {
		raw := make([]string, len(s))
		styled := make([]string, len(s))
		for i, e := range s {
			raw[i] = maskedVal(e, maskIndex(mask, i))
			styled[i] = colored(raw[i], c)
		}
		if len([]rune("["+strings.Join(raw, ", ")+"]")) <= inlineListWidth {
			return []string{indent + markerPrefix(marker) + head + muted("[") + strings.Join(styled, muted(", ")) + muted("]")}
		}
	}
	child := childIndent(indent, marker)
	out := []string{indent + markerPrefix(marker) + head + muted("[")}
	for i, e := range s {
		lines := renderValue(marker, "", e, maskIndex(mask, i), child, c)
		lines[len(lines)-1] += muted(",")
		out = append(out, lines...)
	}
	return append(out, closeIndent(indent, marker)+muted("]"))
}

// capLines truncates rendered detail lines to max, appending a muted "…(+N more)" so a
// large or deeply nested value can't flood the timeline. max<=0 means no cap.
func capLines(lines []string, indent string, max int) []string {
	if max <= 0 || len(lines) <= max {
		return lines
	}
	out := append([]string{}, lines[:max]...)
	return append(out, indent+muted(fmt.Sprintf("…(+%d more)", len(lines)-max)))
}

// nonNilKeys returns m's keys with null-valued leaves dropped, sorted for stable output.
func nonNilKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if v == nil {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// keyHeads is what each key's line leads with, "key = ", =-aligned within the block.
func keyHeads(keys []string) []string {
	heads, w := make([]string, len(keys)), 0
	for i, k := range keys {
		heads[i] = keyName(k)
		w = max(w, len(heads[i]))
	}
	for i, k := range heads {
		heads[i] = muted(padRight(k, w) + " = ")
	}
	return heads
}

// padRight pads s with trailing spaces to width (for =-alignment within a block).
func padRight(s string, width int) string {
	if len(s) >= width {
		return s
	}
	return s + strings.Repeat(" ", width-len(s))
}

// scalarList reports whether s holds no nested maps or lists.
func scalarList(s []any) bool {
	for _, e := range s {
		if !isScalar(e) {
			return false
		}
	}
	return true
}

// isScalar reports whether v is a leaf (not a map or list).
func isScalar(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return false
	}
	return true
}

func unionKeys(a, b map[string]any) []string {
	seen := map[string]struct{}{}
	for k := range a {
		seen[k] = struct{}{}
	}
	for k := range b {
		seen[k] = struct{}{}
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	return keys
}

// --- sensitivity masks ------------------------------------------------------
//
// Every value-bearing turf tool that can reveal a secret returns OpenTofu's
// sensitive_values shape alongside the values (a plan document's change carries the
// same shape as before_sensitive/after_sensitive): `true` at a sensitive node (covering
// its whole subtree), an object with the non-sensitive keys omitted, a positional
// array for lists/sets/tuples with null at the non-sensitive elements, and the field
// absent entirely when nothing is sensitive. See objchange.SensitiveValuesFromMarked.
//
// The mask matters because show_sensitive (show, output, state_list) puts the real
// secret on the wire. The
// server hands it to the model deliberately; the timeline is a different surface — it
// is also terminal scrollback and the persisted session — so turf redacts at display
// time from the mask, whatever arrived. In the ordinary (unrevealed) case the values
// are already the __cty_sensitive__ sentinel and the mask agrees with them, so the
// rendered bytes are the same either way.

// sensitiveLeaf stands in for a value we are not allowed to print. It is exactly what
// fmtVal renders the __cty_sensitive__ sentinel as, so a mask-redacted value and a
// pre-redacted one read identically — one form on every surface, including both halves
// of a diff between two unprintable values. The words are Terraform's own.
const sensitiveLeaf = "(sensitive value)"

// maskSensitive reports whether a mask node marks its whole subtree sensitive.
func maskSensitive(mask any) bool {
	b, ok := mask.(bool)
	return ok && b
}

// maskKey descends an object/map mask by attribute name; nil when the mask says
// nothing about that key (or is not an object at all). A sensitive node covers its
// whole subtree, so descending from one stays sensitive — which is what keeps a mask
// that marks a whole value (a bare `true` at the root) from leaking its attributes.
func maskKey(mask any, k string) any {
	if maskSensitive(mask) {
		return true
	}
	m, ok := mask.(map[string]any)
	if !ok {
		return nil
	}
	return m[k]
}

// maskIndex descends a list/set/tuple mask by position; nil when out of range (or the
// mask is not positional). Like maskKey, a sensitive node stays sensitive below.
func maskIndex(mask any, i int) any {
	if maskSensitive(mask) {
		return true
	}
	s, ok := mask.([]any)
	if !ok || i < 0 || i >= len(s) {
		return nil
	}
	return s[i]
}

// maskedVal is fmtVal for a scalar leaf that may be covered by a mask — the inline
// forms (a scalar diff, a short all-scalar list) that format a value without going
// through renderValue's own mask guard.
func maskedVal(v any, mask any) string {
	if maskSensitive(mask) {
		return sensitiveLeaf
	}
	return fmtVal(v)
}

// The two placeholders fmtVal prints in Terraform's words. The server redacts a
// sensitive value to sensitiveSentinel; unknownSentinel is turf's own, overlaid from a
// plan document's after_unknown mask by withUnknowns.
const (
	sensitiveSentinel = "__cty_sensitive__"
	unknownSentinel   = "__cty_unknown__"
)

// fmtVal renders a JSON-decoded value compactly. The placeholders are masked:
// unknownSentinel (a value known only after apply) and sensitiveSentinel (a sensitive
// value whose real content stayed server-side and never reached us — the masks above
// cover the case where it did).
func fmtVal(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		switch x {
		case unknownSentinel:
			return "(known after apply)"
		case sensitiveSentinel:
			return sensitiveLeaf
		}
		return strconv.Quote(x)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		b, _ := json.Marshal(x)
		return truncateStr(printable(string(b)), 160)
	}
}

// withUnknowns overlays a plan document's after_unknown mask onto after, putting
// unknownSentinel at every node the mask marks unknown. The mask has the shape of the
// sensitive masks — `true` covering a whole subtree, an object of the keys it says
// anything about, a positional array — and OpenTofu leaves an unknown value out of (or
// null in) `after`, so without the overlay a pending attribute would not render at all.
// With it, attrDiff and fmtVal print "(known after apply)" with no unknown-aware code of
// their own.
func withUnknowns(v any, unknown any) any {
	switch u := unknown.(type) {
	case bool:
		if u {
			return unknownSentinel
		}
	case map[string]any:
		if len(u) == 0 {
			return v
		}
		m, _ := v.(map[string]any)
		out := make(map[string]any, len(m)+len(u))
		for k, x := range m {
			out[k] = x
		}
		for k, uk := range u {
			out[k] = withUnknowns(m[k], uk)
		}
		return out
	case []any:
		if len(u) == 0 {
			return v
		}
		s, _ := v.([]any)
		out := make([]any, max(len(s), len(u)))
		for i := range out {
			var x, ui any
			if i < len(s) {
				x = s[i]
			}
			if i < len(u) {
				ui = u[i]
			}
			out[i] = withUnknowns(x, ui)
		}
		return out
	}
	return v
}

func truncateStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// importingInfoView is a plan document change's `importing` object: the locator the
// import carried. Exactly one of ID / Identity is set — a provider-specific id
// string, or a provider-declared resource identity object (Terraform 1.12+).
type importingInfoView struct {
	ID       string         `json:"id,omitempty"`
	Identity map[string]any `json:"identity,omitempty"`
}

// adoptNote renders the locator as a one-line note for a plan row header. An
// identity is a whole object, so it is named rather than spelled out.
func (i *importingInfoView) adoptNote() string {
	switch {
	case i == nil:
		return ""
	case i.ID != "":
		return "adopt id=" + printable(i.ID)
	case len(i.Identity) > 0:
		return "adopt identity"
	default:
		return "adopt"
	}
}

// planRowAddr renders a plan row's address the way Terraform names it, so a
// deposed destroy is distinguishable from the ordinary destroy of the object
// living at the same address.
func planRowAddr(address, deposedKey string) string {
	if deposedKey == "" {
		return address
	}
	return address + " (deposed " + deposedKey + ")"
}

// --- turf_up / destroy / refresh / import / invoke / apply / cancel ---------
//
// Every convergence tool returns the same result (turf-mcp-server's
// convergence.Result): up and its siblings start a convergence and stop at round
// 1's approval point; apply approves the vended plan (or answers turf actions) and
// stops at the next one, or at the end; cancel ends one. So one renderer serves all
// seven, and the line reads the same whichever call produced it.
//
// The result carries counts, not resource changes: the per-resource plan is the
// round's plan resource (plan.uri), which the timeline does not read. show reads
// that document and renders its rows. An apply's progress is by address.
//
// A convergence that ended any way but converged (failed, stalled, exhausted,
// declined, stale, cancelled, error, detached) arrives as an MCP error that still carries
// the whole result, so the renderer parses before it defers to errorLine. A refusal —
// a stale digest, a busy workspace — is plain text and falls through to errorLine.

type convergenceView struct {
	ConvergenceID  string `json:"convergence_id"`
	WorkspaceAlias string `json:"workspace_alias"`
	// WorkspaceID is a named stack's workspace as the engine knows it (1.7),
	// <stack>.<workspace name>; absent for a workspace of no stack.
	WorkspaceID string `json:"workspace_id,omitempty"`
	// Kind is up, destroy, refresh, import or invoke: what started the convergence.
	// apply and cancel report the kind of the convergence they act on.
	Kind string `json:"kind"`
	// Outcome is awaiting_plan (a round waits at its plan gate for turf_plan),
	// awaiting_approval or awaiting_actions while paused; planning or applying when
	// the call returned with the convergence still running (at the server's deadline,
	// or in an apply sooner, with what landed); otherwise how it ended (converged,
	// stalled, exhausted, failed, declined, stale, cancelled, error, detached). A
	// cancel of a convergence nobody follows reports the driver's word.
	Outcome string `json:"outcome"`
	// Round is the round at the gate, or the one running; Plan and ExpiresAt are
	// set at an approval point. Planfile is set on a planned ending (a start verb
	// with plan_only): the plan the engine keeps for turf_apply with planfile, with
	// Plan vended beside it.
	Round     int             `json:"round,omitempty"`
	Plan      *vendedPlanView `json:"plan,omitempty"`
	ExpiresAt string          `json:"expires_at,omitempty"`
	Planfile  *planfileView   `json:"planfile,omitempty"`
	// Ended says the convergence is over.
	Ended bool `json:"ended"`
	// Cancelling says a cancel was asked and the convergence is still running
	// (planning or applying): the result came back at the deadline before the
	// cancel landed.
	Cancelling bool `json:"cancelling,omitempty"`
	// ActionRequests are the turf actions waiting on the agent at awaiting_actions,
	// which its next apply answers by key; Refused names the answers an apply sent
	// that were not taken, each request still open.
	ActionRequests []actionRequestView `json:"action_requests,omitempty"`
	Refused        map[string]string   `json:"refused,omitempty" text:"lines"`
	// Progress is how a round's apply is going, or in the first result after it, how
	// it went (1.8). Rounds counts it too, live.
	Progress *progressView           `json:"progress,omitempty"`
	Rounds   []roundView             `json:"rounds"`
	Outputs  *convergenceOutputsView `json:"outputs,omitempty"`
	Error    string                  `json:"error,omitempty" text:"lines"`
	// ConsoleURL is the round's page in the Turf console (the workspace's once
	// the convergence is over), when the server knows a console: the one link
	// in the result that is the reader's, so the expansion shows it first.
	ConsoleURL string `json:"console_url,omitempty"`
	// The result's note and next are not read: they are the server's guidance
	// to the agent (what to call next, and with what), not the user's to read.
}

// progressView is a round's apply by address, a replacement being one and an action
// counted in Done and Total alone. Landed is what finished since the last result: each
// address is in one result, so printing it repeats nothing. Running and Failed are as
// they stand. The server names some of each list and counts the rest.
type progressView struct {
	Round          int      `json:"round"`
	Done           int      `json:"done"`
	Total          int      `json:"total"`
	Landed         []string `json:"landed,omitempty"`
	LandedOmitted  int      `json:"landed_omitted,omitempty"`
	Running        []string `json:"running,omitempty"`
	RunningOmitted int      `json:"running_omitted,omitempty"`
	Failed         []string `json:"failed,omitempty"`
	FailedOmitted  int      `json:"failed_omitted,omitempty"`
	Skipped        int      `json:"skipped,omitempty"`
}

// planfileView is a planfile as a planned result names it: its ref (the planned
// round's id, which turf_apply and turf_show take), the digest of its document
// (what turf_apply names as the approval; it equals plan.digest) and its expiry.
type planfileView struct {
	Ref       string `json:"ref"`
	Digest    string `json:"digest"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// planfileFactView is a planfile a workspace holds, as turf_open and turf_status
// list them: what a plan_only run left for turf_apply with planfile — the
// planfile as a planned result names it, with the kind of plan, its row counts
// and whether a convergence is applying it.
type planfileFactView struct {
	planfileView
	Kind     string `json:"kind"`
	Planned  int    `json:"planned"`
	Deferred int    `json:"deferred,omitempty"`
	Applying bool   `json:"applying,omitempty"`
}

// row renders the planfile: its ref, then mid (empty segments skipped), then
// its digest — when withDigest; a planned result's expansion shows it under
// plan: already — and its expiry. The one shape a planned result's planfile:
// row and a workspace's listing share.
func (p planfileView) row(withDigest bool, mid ...string) string {
	out := addr(p.Ref)
	for _, m := range mid {
		if m != "" {
			out += dot() + m
		}
	}
	if withDigest && p.Digest != "" {
		out += dot() + muted(shortDigest(p.Digest))
	}
	if p.ExpiresAt != "" {
		out += dot() + muted("expires "+p.ExpiresAt)
	}
	return out
}

// planfileFactLine renders one held planfile: its ref, the kind of plan, its row
// counts, its digest and its expiry, and whether a convergence is applying it.
func planfileFactLine(p planfileFactView) string {
	kind, deferred := "", ""
	if w := runKindWord(p.Kind); w != "" {
		kind = muted(w)
	}
	if p.Deferred > 0 {
		deferred = styles.WarningStyle.Render(fmt.Sprintf("%d deferred", p.Deferred))
	}
	out := muted("planfile ") + p.row(true, kind, muted(fmt.Sprintf("%d planned", p.Planned)), deferred)
	if p.Applying {
		out += dot() + bold("applying", styles.Warning)
	}
	return out
}

// vendedPlanView is a round's plan as the result reports it: the resource that
// serves the document, its digest (the approval), and the counts OpenTofu's plan summary prints. A
// replace is counted inside both Add and Destroy, as Terraform counts it.
type vendedPlanView struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Add    int    `json:"add"`
	Change int    `json:"change"`
	// SensitivityOnly counts the updates in Change that change what is sensitive and
	// no value. Absent where there are none.
	SensitivityOnly int              `json:"sensitivity_only,omitempty"`
	Destroy         int              `json:"destroy"`
	Replace         int              `json:"replace,omitempty"`
	Import          int              `json:"import,omitempty"`
	Forget          int              `json:"forget,omitempty"`
	Read            int              `json:"read,omitempty"`
	Deferred        int              `json:"deferred,omitempty"`
	Drift           int              `json:"drift,omitempty"`
	Outputs         int              `json:"outputs,omitempty"`
	Invocations     []invocationView `json:"invocations,omitempty"`
	Errored         bool             `json:"errored,omitempty"`
	// Moved counts the objects a move gives another address: show's compact view alone
	// has it.
	Moved int `json:"moved,omitempty"`

	// unlisted counts the invocations that are not among Invocations.
	unlisted int
}

// invocationView is one action invocation a plan schedules. Caller and Event are
// empty for an action run directly (invoke); Event is spelled as the configuration
// writes it (before_create).
type invocationView struct {
	Address   string `json:"address"`
	Type      string `json:"type"`
	Caller    string `json:"caller,omitempty"`
	Event     string `json:"event,omitempty"`
	OnFailure string `json:"on_failure,omitempty"`
}

// actionRequestView is one turf action waiting on the agent. Prompt says what to do
// and what counts as failure; IfFailed says what a failed answer will do; Inputs are
// the configuration's values for the step.
type actionRequestView struct {
	Key        string          `json:"key"`
	Round      int             `json:"round"`
	Action     string          `json:"action"`
	Invocation string          `json:"invocation"`
	Caller     string          `json:"caller,omitempty"`
	Event      string          `json:"event"`
	OnFailure  string          `json:"on_failure"`
	IfFailed   string          `json:"if_failed" text:"lines"`
	Prompt     string          `json:"prompt" text:"lines"`
	Inputs     json.RawMessage `json:"inputs,omitempty"`
}

// roundView is one round of a convergence: its status (awaiting_plan, planning,
// awaiting_approval and applying while it runs; then applied, failed, partial,
// cancelled or error), how its plan was approved (asked, auto, unneeded), and what
// its apply did.
type roundView struct {
	Round     int                `json:"round"`
	Status    string             `json:"status"`
	Approval  string             `json:"approval,omitempty"`
	Planned   int                `json:"planned"`
	Deferred  int                `json:"deferred"`
	Applied   int                `json:"applied"`
	Drift     int                `json:"drift,omitempty"`
	Failed    int                `json:"failed,omitempty"`
	Skipped   int                `json:"skipped,omitempty"`
	Cancelled int                `json:"cancelled,omitempty"`
	Invoked   int                `json:"invoked,omitempty"`
	Failures  []roundFailureView `json:"failures,omitempty"`
	// Actions are the invocations that did not simply succeed (a plain success is
	// only counted, in Invoked); ActionsOmitted counts the ones past the engine's
	// bound.
	Actions        []actionOutcomeView `json:"actions,omitempty"`
	ActionsOmitted int                 `json:"actions_omitted,omitempty"`
	Diagnostics    []string            `json:"diagnostics,omitempty" text:"lines"`
	Warnings       []string            `json:"warnings,omitempty" text:"lines"`
	// CheckFailures are the rules that failed the run. Checks is what every check
	// said, a false check block included, which fails nothing: the plan's reading
	// until the round applies, then the round's.
	CheckFailures []string    `json:"check_failures,omitempty" text:"lines"`
	Checks        *checksView `json:"checks,omitempty"`
	CancelCause   string      `json:"cancel_cause,omitempty" text:"lines"`
	// DeclineReason is why the round's plan was declined at its approval point, in
	// the words of whoever declined it (the convergence ends declined).
	DeclineReason string `json:"decline_reason,omitempty" text:"lines"`
	// StaleReason says how the configuration moved after the round's plan, which
	// is why its approved plan was never applied (the convergence ends stale).
	StaleReason string `json:"stale_reason,omitempty" text:"lines"`
	Error       string `json:"error,omitempty" text:"lines"`

	progress *progressView // the result's, on the round it is of
}

type roundFailureView struct {
	Address string `json:"address"`
	Error   string `json:"error" text:"lines"`
}

// checksView is a round's check results: the counts, and the objects that did not
// pass, failed then unreadable then undecided. Omitted counts the ones past the
// server's bound, so one that is not listed passed when nothing is omitted. At is
// "plan" when this is the plan's reading, against the values it planned, with
// nothing applied since.
type checksView struct {
	At        string             `json:"at,omitempty"`
	Passed    int                `json:"passed,omitempty"`
	Failed    int                `json:"failed,omitempty"`
	Errored   int                `json:"errored,omitempty"`
	Unknown   int                `json:"unknown,omitempty"`
	NotPassed []checkOutcomeView `json:"not_passed,omitempty"`
	Omitted   int                `json:"omitted,omitempty"`
}

// checkOutcomeView is one object that did not pass: fail, error (its condition could
// not be read) or unknown. A sensitive message is withheld, so there may be none.
// Reason is why an unknown one is unknown, in words (the check tool's; a round's
// reading carries none).
type checkOutcomeView struct {
	Address         string   `json:"address"`
	Status          string   `json:"status"`
	Messages        []string `json:"messages,omitempty" text:"lines"`
	MessagesOmitted int      `json:"messages_omitted,omitempty"`
	Reason          string   `json:"reason,omitempty"`
}

// actionOutcomeView is one invocation a round settled: invoked, failed, or skipped
// (its trigger's condition was false at apply).
type actionOutcomeView struct {
	Invocation    string   `json:"invocation"`
	Action        string   `json:"action,omitempty"`
	Type          string   `json:"type"`
	Caller        string   `json:"caller,omitempty"`
	Event         string   `json:"event,omitempty"`
	Status        string   `json:"status"`
	OnFailure     string   `json:"on_failure,omitempty"`
	Detail        string   `json:"detail,omitempty" text:"lines"`
	Warnings      []string `json:"warnings,omitempty" text:"lines"`
	CallerTainted bool     `json:"caller_tainted,omitempty"`
}

// convergenceOutputsView names the root outputs the last round finalized, and the
// ones it carried forward because what they read is still deferred. The values are
// the output tool's to read.
type convergenceOutputsView struct {
	Finalized []string `json:"finalized,omitempty"`
	Carried   []string `json:"carried,omitempty"`
}

func renderConvergence(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, appendDot(targetBody(errorTarget(msg)), muted(convergenceRunningWord(msg))), width)
	}
	var c convergenceView
	if !parseContent(msg, &c) || c.Outcome == "" {
		return fallbackLine(msg, s, ss, width)
	}
	return lineWithDetail(msg, s, ss, convergenceSummary(msg, c), convergenceDetail(c), width)
}

// convergenceRunningWord is what an in-flight convergence call is doing. The server
// relays progress only as MCP progress notifications, which cagent does not
// surface, so the word is inferred from the call itself.
func convergenceRunningWord(msg *types.Message) string {
	switch strings.TrimPrefix(msg.ToolCall.Function.Name, appName+"_") {
	case "apply":
		// The arguments decide what the apply does; parse them, so a reason that
		// happens to mention a decline does not read as one.
		var args struct {
			Decline       bool            `json:"decline"`
			ActionResults json.RawMessage `json:"action_results"`
		}
		_ = json.Unmarshal([]byte(msg.ToolCall.Function.Arguments), &args)
		if len(args.ActionResults) > 0 && string(args.ActionResults) != "null" {
			return "answering actions…"
		}
		if args.Decline {
			return "declining…"
		}
		return "applying…"
	case "cancel":
		return "cancelling…"
	case "plan":
		return "planning…"
	default:
		// A start verb submits the convergence and stops at its plan gate.
		return "starting…"
	}
}

// convergenceSummary composes the one-liner: which convergence, then where it
// stands — a round's plan awaiting approval, turf actions awaiting answers, or how
// it ended.
func convergenceSummary(msg *types.Message, c convergenceView) string {
	var summary string
	// The alias is set only when several workspaces are open, so the default is noise
	// here — the same rule the session title applies (see sessionLabel). A named
	// stack's workspace has an id that says more than "default", and leads in its
	// place (workspaceName).
	if lead := workspaceName(c.WorkspaceAlias, "", c.WorkspaceID); lead != "" && lead != defaultWorkspaceName {
		summary = addr(lead)
	}
	if c.ConvergenceID != "" {
		summary = appendDot(summary, addr(c.ConvergenceID))
	}
	// up and its siblings are titled by their kind already ("Up", "Destroy");
	// plan, apply and cancel act on a convergence some earlier call started, so
	// they name it.
	if bare := strings.TrimPrefix(msg.ToolCall.Function.Name, appName+"_"); bare == "plan" || bare == "apply" || bare == "cancel" {
		if w := runKindWord(c.Kind); w != "" {
			summary = appendDot(summary, muted(w))
		}
	}
	switch c.Outcome {
	case "awaiting_plan":
		if c.Round > 0 {
			summary = appendDot(summary, muted(fmt.Sprintf("round %d", c.Round)))
		}
		return appendDot(summary, bold("awaiting plan", styles.Warning)) + refusedSegment(c)
	case "planning", "applying":
		if c.Round > 0 {
			summary = appendDot(summary, muted(fmt.Sprintf("round %d", c.Round)))
		}
		summary = appendDot(summary, bold(c.Outcome+"…", styles.Warning))
		if c.Cancelling {
			summary = appendDot(summary, muted("cancelling"))
		}
		return summary + progressSegment(c) + refusedSegment(c)
	case "awaiting_approval":
		if c.Round > 0 {
			summary = appendDot(summary, muted(fmt.Sprintf("round %d", c.Round)))
		}
		if c.Plan != nil {
			summary = appendDot(summary, planCountsTally(*c.Plan))
		}
		return appendDot(summary, bold("awaiting approval", styles.Warning)) + refusedSegment(c)
	case "awaiting_actions":
		if c.Round > 0 {
			summary = appendDot(summary, muted(fmt.Sprintf("round %d", c.Round)))
		}
		summary = appendDot(summary, bold(fmt.Sprintf("awaiting %d action(s)", len(c.ActionRequests)), styles.Warning))
		return summary + progressSegment(c) + refusedSegment(c)
	}
	// Past the gates and the running stages named above, the result's own
	// word on whether the convergence ended decides the shape: a stage this
	// renderer does not know (a newer server's) is drawn as the convergence
	// still going, with no totals to claim; an ending with its word and
	// totals. A failure, an engine error or a lost hold (detached) reads as
	// the error it is whatever the flag says.
	if !c.Ended && !slices.Contains([]string{"failed", "error", "detached"}, c.Outcome) {
		if c.Round > 0 {
			summary = appendDot(summary, muted(fmt.Sprintf("round %d", c.Round)))
		}
		return appendDot(summary, bold(roundStatusWord(c.Outcome)+"…", styles.Warning)) + refusedSegment(c)
	}
	word, col := outcomeWord(c.Kind, c.Outcome)
	summary = appendDot(summary, bold(word, col))
	t := roundTotals(c.Rounds)
	switch c.Outcome {
	case "converged":
		if n := len(c.Rounds); n > 1 {
			summary += dot() + muted(fmt.Sprintf("%d rounds", n))
		}
		if t.applied == 0 && t.invoked == 0 {
			summary += dot() + muted("no changes")
		}
	case "stalled", "exhausted":
		if n := lastRound(c.Rounds).Deferred; n > 0 {
			summary += dot() + styles.WarningStyle.Render(fmt.Sprintf("%d deferred", n))
		}
	case "planned":
		// The plan's tally, as an approval point shows it, and the planfile
		// the engine keeps it as: nothing was applied, so no totals follow.
		if c.Plan != nil {
			summary += dot() + planCountsTally(*c.Plan)
		}
		if c.Planfile != nil && c.Planfile.Digest != "" {
			summary += dot() + muted("planfile "+shortDigest(c.Planfile.Digest))
		}
		return summary + refusedSegment(c)
	}
	if t.applied > 0 {
		summary += dot() + muted(fmt.Sprintf("%d applied", t.applied))
	}
	if t.invoked > 0 {
		summary += dot() + muted(fmt.Sprintf("%d invoked", t.invoked))
	}
	if t.failed > 0 {
		summary += dot() + styles.ErrorStyle.Render(fmt.Sprintf("%d failed", t.failed))
	}
	return summary + refusedSegment(c)
}

// progressSegment counts how far the round at hand's apply is.
func progressSegment(c convergenceView) string {
	p := c.Progress
	if p == nil || p.Round != c.Round {
		return ""
	}
	out := dot() + muted(fmt.Sprintf("%d of %d done", p.Done, p.Total))
	if n := len(p.Failed) + p.FailedOmitted; n > 0 {
		out += dot() + styles.ErrorStyle.Render(fmt.Sprintf("%d failed", n))
	}
	if p.Skipped > 0 {
		out += dot() + muted(fmt.Sprintf("%d skipped", p.Skipped))
	}
	return out
}

// progressLines names what landed since the last result, what is running, and what
// failed and is not already printed with its message.
func progressLines(p progressView, printed []roundFailureView) []string {
	var out []string
	named := func(label string, addresses []string, omitted int) {
		if len(addresses)+omitted == 0 {
			return
		}
		row := "    " + muted(label+" ") + addr(strings.Join(addresses, ", "))
		if omitted > 0 {
			row += muted(fmt.Sprintf(" …(+%d more)", omitted))
		}
		out = append(out, row)
	}
	said := map[string]bool{}
	for _, f := range printed {
		said[f.Address] = true
	}
	more := len(p.Failed) + p.FailedOmitted - len(said)
	for _, a := range p.Failed {
		if !said[a] {
			more--
			out = append(out, "    "+styles.ErrorStyle.Render("✗ ")+addr(a))
		}
	}
	if more > 0 {
		out = append(out, "    "+styles.ErrorStyle.Render("✗ ")+muted(fmt.Sprintf("…(+%d more)", more)))
	}
	named("landed", p.Landed, p.LandedOmitted)
	named("running", p.Running, p.RunningOmitted)
	return out
}

// refusedSegment counts the action results the last apply sent that were not taken.
// Any outcome can carry them — an answer sent to a convergence that has already
// ended is refused too — so every summary appends it.
func refusedSegment(c convergenceView) string {
	if n := len(c.Refused); n > 0 {
		return dot() + styles.ErrorStyle.Render(fmt.Sprintf("%d refused", n))
	}
	return ""
}

// convergenceDetail is the expansion: the vended plan, its invocations, the turf
// actions waiting, each round, and the outputs — the order a reader asks about them.
func convergenceDetail(c convergenceView) []string {
	var detail []string
	if c.ConsoleURL != "" {
		detail = append(detail, section("console"), "  "+muted(c.ConsoleURL))
	}
	if p := c.Plan; p != nil {
		// The URI on a row of its own: it is long enough to wrap the facts
		// beside it mid-word.
		detail = append(detail, section("plan"), "  "+muted(p.URI))
		facts := ""
		if p.Digest != "" {
			facts = appendDot(facts, muted(shortDigest(p.Digest)))
		}
		if c.ExpiresAt != "" {
			facts = appendDot(facts, muted("expires "+c.ExpiresAt))
		}
		if facts != "" {
			detail = append(detail, "  "+facts)
		}
		if n := len(p.Invocations); n > 0 {
			detail = append(detail, section(fmt.Sprintf("%d to invoke", n)))
			for _, inv := range p.Invocations {
				detail = append(detail, "  "+invocationLine(inv.Address, inv.Event, inv.Caller, inv.OnFailure))
			}
		}
	}
	if pf := c.Planfile; pf != nil {
		// What turf_apply with planfile names: the ref, and the digest the
		// approver reads from the document, never pre-filled in next. The
		// digest is the plan's, already under plan: when the plan is here.
		withDigest := c.Plan == nil || c.Plan.Digest != pf.Digest
		detail = append(detail, section("planfile"), "  "+pf.row(withDigest))
	}
	if n := len(c.ActionRequests); n > 0 {
		detail = append(detail, section(fmt.Sprintf("%d action(s) waiting", n)))
		for _, r := range c.ActionRequests {
			detail = append(detail, actionRequestLines(r, c.Refused[r.Key])...)
		}
	}
	// A refused answer with no open request beside it (the convergence ended, or the
	// key named nothing) has no request row to sit under, so it gets its own.
	if orphans := orphanRefusals(c); len(orphans) > 0 {
		detail = append(detail, section("refused"))
		for _, key := range orphans {
			detail = append(detail, "  "+addr(key)+muted(": ")+message(styles.ErrorStyle, c.Refused[key]))
		}
	}
	if len(c.Rounds) > 0 {
		detail = append(detail, section("rounds"))
		for _, r := range c.Rounds {
			if p := c.Progress; p != nil && p.Round == r.Round {
				r.progress = p
			}
			detail = append(detail, roundLines(r)...)
		}
	}
	if o := c.Outputs; o != nil && (len(o.Finalized) > 0 || len(o.Carried) > 0) {
		detail = append(detail, section("outputs"))
		if len(o.Finalized) > 0 {
			detail = append(detail, "  "+muted("finalized ")+addr(strings.Join(o.Finalized, ", ")))
		}
		if len(o.Carried) > 0 {
			detail = append(detail, "  "+muted("carried ")+addr(strings.Join(o.Carried, ", "))+muted(" (still deferred)"))
		}
	}
	if c.Error != "" {
		detail = append(detail, message(styles.ToolErrorMessageStyle, c.Error))
	}
	return detail
}

// orphanRefusals lists, sorted, the refused keys no open action request carries.
func orphanRefusals(c convergenceView) []string {
	open := make(map[string]bool, len(c.ActionRequests))
	for _, r := range c.ActionRequests {
		open[r.Key] = true
	}
	var keys []string
	for k := range c.Refused {
		if !open[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// actionRequestLines renders one turf action waiting on an answer: which request
// (its key is what the answer is filed under), what it asks, what a failed answer
// does, and the values it was handed.
func actionRequestLines(r actionRequestView, refused string) []string {
	head := "  " + addr(r.Key)
	if r.Action != "" && r.Action != r.Key {
		head += dot() + keyword(r.Action)
	}
	if t := triggerPhrase(r.Event, r.Caller); t != "" {
		head += dot() + muted(t)
	}
	out := []string{head}
	if r.Prompt != "" {
		out = append(out, "    "+message(styles.NoStyle, r.Prompt))
	}
	if r.IfFailed != "" {
		out = append(out, "    "+muted("if it fails: ")+message(styles.MutedStyle, r.IfFailed))
	}
	var inputs map[string]any
	if len(r.Inputs) > 0 && json.Unmarshal(r.Inputs, &inputs) == nil && len(inputs) > 0 {
		out = append(out, kvLines(inputs, "    ", 12)...)
	}
	if refused != "" {
		out = append(out, "    "+styles.ErrorStyle.Render("refused: ")+message(styles.ErrorStyle, refused))
	}
	return out
}

// roundLines renders one round: its status and counts, then what failed, how its apply
// is going (progressLines), and what else went wrong or warned in it.
func roundLines(r roundView) []string {
	row := "  " + muted(fmt.Sprintf("round %d", r.Round)) + dot() + bold(roundStatusWord(r.Status), roundStatusColor(r.Status))
	counts := []string{}
	if r.Applied > 0 {
		counts = append(counts, fmt.Sprintf("%d applied", r.Applied))
	} else if r.Planned > 0 {
		counts = append(counts, fmt.Sprintf("%d planned", r.Planned))
	}
	if r.Deferred > 0 {
		counts = append(counts, fmt.Sprintf("%d deferred", r.Deferred))
	}
	if r.Drift > 0 {
		counts = append(counts, fmt.Sprintf("%d drifted", r.Drift))
	}
	if r.Invoked > 0 {
		counts = append(counts, fmt.Sprintf("%d invoked", r.Invoked))
	}
	if r.Skipped > 0 {
		counts = append(counts, fmt.Sprintf("%d skipped", r.Skipped))
	}
	if r.Cancelled > 0 {
		counts = append(counts, fmt.Sprintf("%d cancelled", r.Cancelled))
	}
	if len(counts) > 0 {
		row += dot() + muted(strings.Join(counts, " · "))
	}
	if r.Failed > 0 {
		row += dot() + styles.ErrorStyle.Render(fmt.Sprintf("%d failed", r.Failed))
	}
	if w := approvalWord(r); w != "" {
		row += dot() + muted(w)
	}
	out := []string{row}
	for _, f := range r.Failures {
		out = append(out, "    "+styles.ErrorStyle.Render("✗ ")+addr(f.Address)+muted(": ")+message(styles.ToolErrorMessageStyle, f.Error))
	}
	if r.progress != nil {
		out = append(out, progressLines(*r.progress, r.Failures)...)
	}
	for _, a := range r.Actions {
		word, col := actionVerdict(a)
		name := a.Action
		if name == "" {
			name = a.Invocation
		}
		row := "    " + keyword(name)
		if t := triggerPhrase(a.Event, a.Caller); t != "" {
			row += dot() + muted(t)
		}
		row += dot() + bold(word, col)
		if a.Detail != "" {
			row += muted(": ") + message(styles.ToolErrorMessageStyle, a.Detail)
		}
		out = append(out, row)
		for _, w := range a.Warnings {
			out = append(out, "      "+warning(w))
		}
	}
	if r.ActionsOmitted > 0 {
		out = append(out, "    "+muted(fmt.Sprintf("…(+%d more actions)", r.ActionsOmitted)))
	}
	for _, f := range r.CheckFailures {
		out = append(out, "    "+styles.ErrorStyle.Render("failed the run: ")+message(styles.ErrorStyle, f))
	}
	out = append(out, checkLines(r.Checks)...)
	for _, w := range sameReading(r.Warnings, r.Checks) {
		out = append(out, "    "+warning(w))
	}
	for _, d := range planLines(r.Diagnostics, r.Checks) {
		out = append(out, "    "+message(styles.MutedStyle, d))
	}
	if r.CancelCause != "" {
		out = append(out, "    "+muted("cancelled: ")+message(styles.MutedStyle, r.CancelCause))
	}
	if r.DeclineReason != "" {
		out = append(out, "    "+muted("declined: ")+message(styles.MutedStyle, r.DeclineReason))
	}
	if r.StaleReason != "" {
		out = append(out, "    "+muted("stale: ")+message(styles.MutedStyle, r.StaleReason))
	}
	if r.Error != "" {
		out = append(out, "    "+message(styles.ToolErrorMessageStyle, r.Error))
	}
	return out
}

// checkLines renders a round's checks: the counts, then each object that did not
// pass with its messages. A false check block fails nothing, so they read as warnings.
func checkLines(c *checksView) []string {
	if c == nil {
		return nil
	}
	row := "    " + muted("checks")
	if c.At == "plan" {
		row = "    " + muted("checks at plan")
	}
	if t := checkCountsTally(c); t != "" {
		row += dot() + t
	}
	return append([]string{row}, checkOutcomeRows(c, "      ")...)
}

// checkCountsTally renders checks' counts: "3 passed · 1 failed · 1 unreadable · 1
// unknown", zero counts left out. A false check block fails nothing, so a failure
// reads as a warning.
func checkCountsTally(c *checksView) string {
	var parts []string
	if c.Passed > 0 {
		parts = append(parts, muted(fmt.Sprintf("%d passed", c.Passed)))
	}
	if c.Failed > 0 {
		parts = append(parts, styles.WarningStyle.Render(fmt.Sprintf("%d failed", c.Failed)))
	}
	if c.Errored > 0 {
		parts = append(parts, styles.WarningStyle.Render(fmt.Sprintf("%d unreadable", c.Errored)))
	}
	if c.Unknown > 0 {
		parts = append(parts, muted(fmt.Sprintf("%d unknown", c.Unknown)))
	}
	return strings.Join(parts, dot())
}

// checkOutcomeRows renders each object that did not pass, one row each: its
// address, its verdict, its messages ("addr · failed: msg; msg") and, for an
// unknown one, why; then the count past the server's bound.
func checkOutcomeRows(c *checksView, indent string) []string {
	var out []string
	for _, o := range c.NotPassed {
		verdict := "failed"
		switch o.Status {
		case "error":
			verdict = "unreadable"
		case "unknown":
			verdict = "unknown"
		}
		line := indent + addr(o.Address) + dot() + styles.WarningStyle.Render(verdict) +
			messagesWords(o.Messages, o.MessagesOmitted)
		if o.Reason != "" {
			line += dot() + muted(o.Reason)
		}
		out = append(out, line)
	}
	if c.Omitted > 0 {
		out = append(out, indent+muted(fmt.Sprintf("…(+%d more checks)", c.Omitted)))
	}
	return out
}

// messagesWords is a check's messages as a row's tail: ": msg; msg (+2 more)", or
// " (+2 more)" when every one was left out for size; "" when there are none (a
// sensitive message is withheld).
func messagesWords(messages []string, omitted int) string {
	var out string
	if len(messages) > 0 {
		out = muted(": ") + message(styles.NoStyle, strings.Join(messages, "; "))
	}
	if omitted > 0 {
		out += muted(fmt.Sprintf(" (+%d more)", omitted))
	}
	return out
}

// checkReading matches what a plan or an apply read of a check block: an assert that
// was false or undecided, or the check's own data source refused. The check's address,
// in whatever module, leads the line, and where it was read ends it.
var checkReading = regexp.MustCompile(`(?s)^((?:module\..+\.)?check\.[^ .:]+): ` +
	`(?:Check block assertion (known after apply)|Check block assertion failed: (.*) \(checked by the .*\)$|(.*) \(read by the data source at .*\)$)`)

// conditionReading matches a condition decided false: a resource's or a data source's
// precondition or postcondition, or an output's precondition.
var conditionReading = regexp.MustCompile(`(?s)^(.+?): (?:Resource precondition|Resource postcondition|Module output value precondition) ` +
	`failed: (.*) \(checked by the (?:precondition|postcondition) at [^()]*\)$`)

// checkLineReading is what a line says of one checked object: its address, whether it
// says the object is undecided, and otherwise its message.
func checkLineReading(l string) (address string, undecided bool, message string, ok bool) {
	if m := checkReading.FindStringSubmatch(l); m != nil {
		return m[1], m[2] != "", m[3] + m[4], true
	}
	if m := conditionReading.FindStringSubmatch(l); m != nil {
		return m[1], false, m[2], true
	}
	return "", false, "", false
}

// saysMessage reports whether o carries message, whole or cut for size (its start and
// an ellipsis).
func (o checkOutcomeView) saysMessage(message string) bool {
	return slices.ContainsFunc(o.Messages, func(m string) bool {
		if m == message {
			return true
		}
		cut, ok := strings.CutSuffix(m, "…")
		return ok && strings.HasPrefix(message, cut)
	})
}

// A round says a check twice: in its lines and in its checks. The plan's lines are
// the round's diagnostics; the apply's, from the finalizer that read the checks
// again, are among its warnings. A current server leaves out the repeats itself;
// these keep an older one's results from saying them twice.

// planLines is a round's diagnostics without the plan's readings its checks make
// redundant. While the checks are the plan's reading too, that is what they say
// (sameReading). Once the round filed its own, the plan's reading of every check is
// superseded, whatever its message: a check the apply put right would still fail
// among them. Past the bounds too, where a plan line cannot be told current from
// stale and the omitted count says what the list leaves out.
func planLines(lines []string, c *checksView) []string {
	if c == nil || c.At == "plan" {
		return sameReading(lines, c)
	}
	return slices.DeleteFunc(slices.Clone(lines), func(l string) bool {
		_, _, _, ok := checkLineReading(l)
		return ok
	})
}

// sameReading is lines without what c says of the same reading: a false assert or
// condition, or a refused data source, where its message is listed, and an undecided
// assert where its check is listed unknown. Every other line stays: a withheld
// message's, an undecided assert's of a check that failed, a check's past the bounds,
// a passing check's warnings.
func sameReading(lines []string, c *checksView) []string {
	if c == nil {
		return lines
	}
	listed := listedChecks(c)
	return slices.DeleteFunc(slices.Clone(lines), func(l string) bool {
		address, undecided, message, ok := checkLineReading(l)
		if !ok {
			return false
		}
		o, found := listed[address]
		return found && (undecided && o.Status == "unknown" || !undecided && o.saysMessage(message))
	})
}

func listedChecks(c *checksView) map[string]checkOutcomeView {
	listed := make(map[string]checkOutcomeView, len(c.NotPassed))
	for _, o := range c.NotPassed {
		listed[o.Address] = o
	}
	return listed
}

// planCountsTally renders a plan's counts as "+A ~C -D" (zero buckets omitted, a
// replace inside both + and -, as Terraform's plan summary counts it) followed by the
// segments OpenTofu's summary would add — import, forget — and the convergence's own:
// deferred work, drift, output changes, invocations. "no changes" when nothing moves.
func planCountsTally(p vendedPlanView) string { return planTally(p, "no changes") }

// planTally is planCountsTally with the words for a plan that moves nothing.
func planTally(p vendedPlanView, none string) string {
	var buckets []string
	if p.Add > 0 {
		buckets = append(buckets, bold(fmt.Sprintf("+%d", p.Add), styles.Success))
	}
	if p.Change > 0 {
		buckets = append(buckets, bold(fmt.Sprintf("~%d", p.Change), styles.Accent))
	}
	if p.Destroy > 0 {
		buckets = append(buckets, bold(fmt.Sprintf("-%d", p.Destroy), styles.Error))
	}
	out := strings.Join(buckets, " ")
	if p.SensitivityOnly > 0 {
		out = appendDot(out, muted(fmt.Sprintf("%d sensitivity only", p.SensitivityOnly)))
	}
	if p.Replace > 0 {
		out = appendDot(out, colored(fmt.Sprintf("%d replaced", p.Replace), styles.Warning))
	}
	if p.Import > 0 {
		out = appendDot(out, colored(fmt.Sprintf("%d to import", p.Import), styles.Accent))
	}
	if p.Forget > 0 {
		out = appendDot(out, colored(fmt.Sprintf("%d to forget", p.Forget), styles.Highlight))
	}
	if p.Moved > 0 {
		out = appendDot(out, colored(fmt.Sprintf("%d to move", p.Moved), styles.Highlight))
	}
	if p.Read > 0 {
		out = appendDot(out, muted(fmt.Sprintf("%d to read", p.Read)))
	}
	if n := len(p.Invocations) + p.unlisted; n > 0 {
		out = appendDot(out, colored(fmt.Sprintf("%d to invoke", n), styles.Accent))
	}
	if out == "" && none != "" {
		out = muted(none)
	}
	if p.Deferred > 0 {
		out = appendDot(out, styles.WarningStyle.Render(fmt.Sprintf("%d deferred", p.Deferred)))
	}
	if p.Drift > 0 {
		out = appendDot(out, styles.WarningStyle.Render(fmt.Sprintf("%d drifted", p.Drift)))
	}
	if p.Outputs > 0 {
		out = appendDot(out, muted(fmt.Sprintf("%d output change(s)", p.Outputs)))
	}
	if p.Errored {
		out = appendDot(out, styles.ErrorStyle.Render("errored"))
	}
	return out
}

// runKindWord names a convergence's kind the way the engine console's run rail
// does: "deploy" for up, "refresh-only" for a refresh.
func runKindWord(kind string) string {
	switch kind {
	case "up":
		return "deploy"
	case "refresh":
		return "refresh-only"
	default:
		return kind
	}
}

// outcomeWord names how a convergence ended, in the engine console's words: a deploy
// converges, every other kind is done; stalled, exhausted, declined, stale and cancelled are
// neutral, because red is for failure and nothing else.
func outcomeWord(kind, outcome string) (string, color.Color) {
	switch outcome {
	case "converged":
		if kind == "up" || kind == "" {
			return "converged", styles.Success
		}
		return "done", styles.Success
	case "planned":
		// A plan-only run ended as it meant to: the plan kept as a planfile.
		return "planned", styles.Success
	case "failed", "error":
		return outcome, styles.Error
	default:
		return outcome, styles.TextMuted
	}
}

func roundStatusWord(status string) string {
	return strings.ReplaceAll(status, "_", " ")
}

func roundStatusColor(status string) color.Color {
	switch status {
	case "applied", "planned":
		return styles.Success
	case "failed", "error":
		return styles.Error
	case "awaiting_plan", "planning", "awaiting_approval", "applying":
		return styles.Warning
	default:
		return styles.TextMuted
	}
}

// approvalWord says how a settled round's plan came to be applied, in the console's
// words; a round still waiting says so in its status instead.
func approvalWord(r roundView) string {
	switch r.Approval {
	case "auto":
		return "auto-approved"
	case "unneeded":
		return "nothing to approve"
	case "planfile":
		// The round applied a planfile: the apply that named its digest was
		// the approval.
		return "approved by planfile"
	case "asked":
		switch {
		case r.Status == "applied", r.Status == "failed", r.Status == "partial":
			return "approved"
		case r.StaleReason != "":
			// Approved, then never applied: the staleness gate comes after
			// the approval.
			return "approved"
		}
	}
	return ""
}

// actionVerdict names how a round settled an invocation, in the console's words.
func actionVerdict(a actionOutcomeView) (string, color.Color) {
	switch {
	case a.Status == "skipped":
		return "skipped — its condition was false", styles.TextMuted
	case a.Status == "failed" && a.CallerTainted:
		return "failed · tainted its caller", styles.Error
	case a.Status == "failed" && a.OnFailure == "continue":
		return "failed · continued", styles.Warning
	case a.Status == "failed":
		return "failed", styles.Error
	case a.Status == "invoked":
		return "invoked", styles.Success
	default:
		return a.Status, styles.TextMuted
	}
}

// triggerPhrase says what fired an invocation: "<event> of <caller>" for a trigger,
// "invoked directly" for an action run on its own (invoke).
func triggerPhrase(event, caller string) string {
	caller = printable(caller)
	switch {
	case event == "" || event == "invoke":
		if caller != "" {
			return "invoked, called from " + caller
		}
		return "invoked directly"
	case caller == "":
		return event
	default:
		return event + " of " + caller
	}
}

// invocationLine renders one scheduled invocation. on_failure is shown only when it
// is not the default halt, as the console shows it.
func invocationLine(address, event, caller, onFailure string) string {
	row := keyword(address) + dot() + muted(triggerPhrase(event, caller))
	if onFailure != "" && onFailure != "halt" {
		row += dot() + muted("on failure: "+onFailure)
	}
	return row
}

type roundTally struct{ applied, invoked, failed int }

func roundTotals(rounds []roundView) roundTally {
	var t roundTally
	for _, r := range rounds {
		t.applied += r.Applied
		t.invoked += r.Invoked
		t.failed += r.Failed
	}
	return t
}

func lastRound(rounds []roundView) roundView {
	if len(rounds) == 0 {
		return roundView{}
	}
	return rounds[len(rounds)-1]
}

// shortDigest trims a "sha256:<hex>" digest to a recognizable prefix.
func shortDigest(d string) string {
	algo, hex, ok := strings.Cut(d, ":")
	if !ok || len(hex) <= 12 {
		return d
	}
	return algo + ":" + hex[:12]
}

// --- turf_show ----------------------------------------------------------------
//
// show returns a round's plan or the workspace's state, redacted by the server
// (sensitive values read "__cty_sensitive__"). A plan is OpenTofu's own json-format
// document, exactly as `tofu show -json` prints it, with full: true and from a server
// before 1.8; by default it is the server's compact view of one, and with address the
// document's rows there (compactplan.go renders those two, to the same look). It is the
// one surface that carries the per-resource plan, so this renderer is where the attribute
// diffs live: each change as a header in Terraform's glyph idiom, then its before → after
// diff, with the document's own after_unknown overlaid so a pending attribute reads
// "(known after apply)".

type showView struct {
	// View names a view of a plan that is not the document; absent on the document.
	View string `json:"view,omitempty"`
	// PlannedValues is present on every plan document, changes or not; a state
	// document has Values instead.
	PlannedValues     json.RawMessage       `json:"planned_values,omitempty"`
	ResourceChanges   []resourceChangeView  `json:"resource_changes,omitempty"`
	ResourceDrift     []resourceChangeView  `json:"resource_drift,omitempty"`
	DeferredChanges   []deferredChangeView  `json:"deferred_changes,omitempty"`
	OutputChanges     map[string]changeView `json:"output_changes,omitempty"`
	ActionInvocations []planInvocationView  `json:"action_invocations,omitempty"`
	Errored           bool                  `json:"errored,omitempty"`
	Values            *stateValuesView      `json:"values,omitempty"`
}

type resourceChangeView struct {
	Address         string `json:"address"`
	PreviousAddress string `json:"previous_address,omitempty"`
	// Deposed is the key of a deposed object this change is about, rather than the
	// object living at Address.
	Deposed      string     `json:"deposed,omitempty"`
	ActionReason string     `json:"action_reason,omitempty"`
	Change       changeView `json:"change"`
	// Sensitive is, on a row of show's address view asked for with show_sensitive, the
	// paths of the secrets in the change's two sides (markSensitive).
	Sensitive []string `json:"sensitive,omitempty" text:"raw"`
}

type changeView struct {
	Actions         []string           `json:"actions"`
	Before          any                `json:"before"`
	After           any                `json:"after"`
	AfterUnknown    any                `json:"after_unknown,omitempty"`
	BeforeSensitive any                `json:"before_sensitive,omitempty"`
	AfterSensitive  any                `json:"after_sensitive,omitempty"`
	ReplacePaths    [][]any            `json:"replace_paths,omitempty"`
	Importing       *importingInfoView `json:"importing,omitempty"`
	// SensitivityChanges and SensitivityOnly are the server's account of a change of
	// what is sensitive: each path it moves, and whether the update does nothing else.
	// A document read with show_sensitive has neither.
	SensitivityChanges []sensitivityMove `json:"sensitivity_changes,omitempty"`
	SensitivityOnly    bool              `json:"sensitivity_only,omitempty"`

	// The two sides of the resource's identity, read for a row of the address view.
	BeforeIdentity any `json:"before_identity,omitempty"`
	AfterIdentity  any `json:"after_identity,omitempty"`

	// annotated is a row of the address view: without SensitivityChanges it has none.
	annotated bool
}

// moves is the change's moves of sensitivity: the document's account, or what its masks
// say. after is the change's After with its unknowns overlaid.
func (ch changeView) moves(after any) []sensitivityMove {
	if len(ch.SensitivityChanges) > 0 || ch.annotated {
		return ch.SensitivityChanges
	}
	return sensitivityMoves(ch.Before, after, ch.BeforeSensitive, ch.AfterSensitive, nil)
}

// movesIdentity reports whether an update of a row at an address changes the resource's
// identity, by the compact view's own rule.
func (ch changeView) movesIdentity() bool {
	return ch.annotated && ch.AfterIdentity != nil && strings.Join(ch.Actions, ",") == "update" && !jsonEqual(ch.BeforeIdentity, ch.AfterIdentity)
}

// sensitivityOnly reports whether an update changes what is sensitive and no value.
func (ch changeView) sensitivityOnly() bool {
	if len(ch.SensitivityChanges) > 0 || ch.annotated {
		return ch.SensitivityOnly
	}
	after := withUnknowns(ch.After, ch.AfterUnknown)
	return !withheld(ch.Before) && !withheld(after) && jsonEqual(ch.Before, after) && len(ch.moves(after)) > 0
}

type deferredChangeView struct {
	Reason         string             `json:"reason"`
	ResourceChange resourceChangeView `json:"resource_change"`
}

// planInvocationView is an action invocation as the plan document spells it. The
// engine's document writes the trigger event and on_failure as Terraform's binary
// prints them (BeforeCreate, ActionOnFailureHalt); configSpelling turns both back into
// the configuration's words, as the server's own summary does.
type planInvocationView struct {
	Address   string `json:"address"`
	Type      string `json:"type"`
	Lifecycle *struct {
		TriggeringResourceAddress string `json:"triggering_resource_address"`
		ActionTriggerEvent        string `json:"action_trigger_event"`
		OnFailure                 string `json:"on_failure"`
	} `json:"lifecycle_action_trigger,omitempty"`
}

type stateValuesView struct {
	Outputs    map[string]outputValueView `json:"outputs,omitempty"`
	RootModule stateModuleView            `json:"root_module"`
}

type stateModuleView struct {
	Resources    []stateDocResourceView `json:"resources,omitempty"`
	ChildModules []stateModuleView      `json:"child_modules,omitempty"`
}

type stateDocResourceView struct {
	Address         string         `json:"address"`
	Values          map[string]any `json:"values,omitempty"`
	SensitiveValues any            `json:"sensitive_values,omitempty"`
	Tainted         bool           `json:"tainted,omitempty"`
	DeposedKey      string         `json:"deposed_key,omitempty"`
}

func renderShow(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	head := showHead(msg)
	if running(msg) {
		return line(msg, s, head, width)
	}
	var v showView
	if !parseContent(msg, &v) {
		return fallbackLine(msg, s, ss, width)
	}
	if argString(msg, "what") == "state" || (v.Values != nil && v.PlannedValues == nil) {
		return renderStateDoc(msg, s, ss, width, head, v)
	}
	switch v.View {
	case "":
	case "compact":
		return renderCompactPlan(msg, s, ss, width, head)
	case "address":
		return renderPlanRows(msg, s, ss, width, head)
	default:
		// A newer server's view: read as the document it would say "no changes".
		return line(msg, s, head, width)
	}
	p := summarizePlanDoc(v)
	summary := appendDot(head, planCountsTally(p))
	return lineWithDetail(msg, s, ss, summary, planDocDetail(v), width)
}

// showHead names which document a show call asked for: the plan of a convergence's
// round (the one awaiting approval, else the latest, when no round is named), or the
// state.
func showHead(msg *types.Message) string {
	if argString(msg, "what") == "state" {
		return keyword("state")
	}
	head := keyword("plan")
	if pf := argString(msg, "planfile"); pf != "" {
		// A planfile is the planned round, named by its ref; convergence_id
		// and round are not read beside it.
		head += dot() + muted("planfile ") + addr(pf)
	} else {
		if id := argString(msg, "convergence_id"); id != "" {
			head += dot() + addr(id)
		}
		if n := argInt(msg, "round"); n > 0 {
			head += dot() + muted(fmt.Sprintf("round %d", n))
		}
	}
	if a := argString(msg, "address"); a != "" {
		head += dot() + addr(truncateStr(a, 80))
	}
	return head
}

// summarizePlanDoc counts a plan document the way the server's plan summary does, so
// a show line and the up/apply line that vended the same plan read the same.
func summarizePlanDoc(v showView) vendedPlanView {
	var p vendedPlanView
	for _, rc := range v.ResourceChanges {
		if rc.Change.Importing != nil {
			p.Import++
		}
		switch strings.Join(rc.Change.Actions, ",") {
		case "create":
			p.Add++
		case "update":
			p.Change++
			if rc.Change.sensitivityOnly() && rc.Change.Importing == nil && (rc.PreviousAddress == "" || rc.PreviousAddress == rc.Address) {
				p.SensitivityOnly++
			}
		case "delete":
			p.Destroy++
		case "delete,create", "create,delete":
			p.Replace++
			p.Add++
			p.Destroy++
		case "forget,create":
			p.Forget++
			p.Add++
		case "forget":
			p.Forget++
		case "read":
			p.Read++
		}
	}
	for _, oc := range v.OutputChanges {
		if strings.Join(oc.Actions, ",") != "no-op" {
			p.Outputs++
		}
	}
	p.Deferred = len(v.DeferredChanges)
	p.Drift = len(v.ResourceDrift)
	p.Errored = v.Errored
	for _, ai := range v.ActionInvocations {
		p.Invocations = append(p.Invocations, ai.view())
	}
	return p
}

func (ai planInvocationView) view() invocationView {
	inv := invocationView{Address: ai.Address, Type: ai.Type}
	if t := ai.Lifecycle; t != nil {
		inv.Caller = t.TriggeringResourceAddress
		inv.Event = configSpelling(t.ActionTriggerEvent)
		inv.OnFailure = configSpelling(strings.TrimPrefix(t.OnFailure, "ActionOnFailure"))
	}
	return inv
}

// configSpelling spells an event or an on_failure value the way the configuration
// language writes it ("before_create", "halt"), whatever spelling the document
// carries ("BeforeCreate", "Halt").
func configSpelling(s string) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// planDocDetail renders a plan document's expansion: the resource changes (each a
// header and its attribute diff), what changed outside Turf, what was deferred, the
// output changes, and the actions to invoke.
func planDocDetail(v showView) []string {
	var detail []string
	var rows []resourceChangeView
	for _, rc := range v.ResourceChanges {
		if worthARow(rc) {
			rows = append(rows, rc)
		}
	}
	detail = append(detail, resourceChangeRows(rows)...)
	if len(v.ResourceDrift) > 0 {
		detail = append(detail, section("changed outside Turf"))
		for _, rc := range v.ResourceDrift {
			header := driftHeader(rc.Address, rc.Deposed, rc.Change.After == nil)
			if rc.Change.movesIdentity() {
				header += identityNote()
			}
			detail = append(detail, "  "+header)
			detail = append(detail, resourceChangeDiff(rc.Change, "    ")...)
		}
	}
	if len(v.DeferredChanges) > 0 {
		detail = append(detail, section("deferred"))
		for _, d := range v.DeferredChanges {
			detail = append(detail, "  "+deferredRow(d.ResourceChange, d.Reason))
		}
	}
	if lines := outputChangeLines(v.OutputChanges); len(lines) > 0 {
		detail = append(detail, section("outputs"))
		detail = append(detail, lines...)
	}
	if len(v.ActionInvocations) > 0 {
		detail = append(detail, section(fmt.Sprintf("%d to invoke", len(v.ActionInvocations))))
		for _, ai := range v.ActionInvocations {
			inv := ai.view()
			detail = append(detail, "  "+invocationLine(inv.Address, inv.Event, inv.Caller, inv.OnFailure))
		}
	}
	return detail
}

// maxPlanRows is how many of a plan's resource changes the expansion prints.
const maxPlanRows = 25

func moreChanges(n int) string {
	return muted(fmt.Sprintf("…(+%d more resource changes)", n))
}

// resourceChangeRows renders resource changes, each a header and its attribute diff. One
// that does nothing, which only a show of its address lists, says so.
func resourceChangeRows(rows []resourceChangeView) []string {
	var out []string
	for i, rc := range rows {
		if i == maxPlanRows {
			if !rc.Change.annotated {
				return append(out, moreChanges(len(rows)-i))
			}
			return append(out, moreChangesByKind(rows[i:], func(rc resourceChangeView) string {
				if !worthARow(rc) {
					return "" // asked for by its address
				}
				return changeKind(rc.Change.Actions)
			}))
		}
		header, diff := resourceChangeHeader(rc, ""), resourceChangeDiff(rc.Change, "  ")
		if rc.Change.movesIdentity() {
			header += identityNote()
		}
		if !worthARow(rc) && len(diff) == 0 {
			header += dot() + muted("no changes")
		}
		out = append(append(out, header), diff...)
	}
	return out
}

// driftHeader is the header of an object that changed outside Turf, or that is gone.
func driftHeader(address, deposed string, gone bool) string {
	note := styles.WarningStyle.Render("drifted")
	if gone {
		note = styles.ErrorStyle.Render("gone")
	}
	return addr(planRowAddr(address, deposed)) + dot() + note
}

// deferredRow is a change left to a later round, and why.
func deferredRow(rc resourceChangeView, reason string) string {
	row := resourceChangeHeader(rc, "")
	if reason != "" {
		row += dot() + styles.WarningStyle.Render(reason)
	}
	return row
}

// worthARow reports whether a resource change belongs in the expansion. Terraform
// lists no no-ops; the exceptions are an adoption (an import that plans as a no-op
// because the remote object already matches) and a move, both of which apply
// something.
func worthARow(rc resourceChangeView) bool {
	if strings.Join(rc.Change.Actions, ",") != "no-op" {
		return true
	}
	return rc.Change.Importing != nil || (rc.PreviousAddress != "" && rc.PreviousAddress != rc.Address)
}

// resourceChangeHeader renders a change's header: Terraform's glyph, the address,
// then what explains it — an adoption, a move, the paths forcing a replace, and
// OpenTofu's action reason.
func resourceChangeHeader(rc resourceChangeView, indent string) string {
	_, c, glyph := planAction(rc.Change.Actions)
	header := indent
	if glyph != "" {
		header += bold(glyph, c) + " "
	}
	header += addr(planRowAddr(rc.Address, rc.Deposed))
	if note := rc.Change.Importing.adoptNote(); note != "" {
		header += dot() + colored(note, styles.Accent)
	}
	if rc.PreviousAddress != "" && rc.PreviousAddress != rc.Address {
		header += dot() + muted("moved from "+printable(rc.PreviousAddress))
	}
	if paths := replacePaths(rc.Change.ReplacePaths); paths != "" {
		header += dot() + styles.WarningStyle.Render("forces replacement: "+paths)
	}
	if rc.ActionReason != "" {
		header += dot() + muted(strings.ReplaceAll(rc.ActionReason, "_", " "))
	}
	return header
}

// resourceChangeDiff renders a change's before → after attribute diff, with the
// unknown parts of after overlaid so they read "(known after apply)". An after that
// is unknown as a whole has no attributes to diff, and must not read as a destroy.
func resourceChangeDiff(ch changeView, indent string) []string {
	before, _ := ch.Before.(map[string]any)
	overlaid := withUnknowns(ch.After, ch.AfterUnknown)
	if overlaid == unknownSentinel {
		return []string{indent + muted("(known after apply)")}
	}
	after, _ := overlaid.(map[string]any)
	return attrDiffNoted(before, after, ch.BeforeSensitive, ch.AfterSensitive, ch.moves(overlaid), ch.annotated, indent)
}

// outputChangeLines renders the plan's output changes as one aligned diff: each
// output is a key of the same before/after pair, so a create, a destroy and an update
// all read as attrDiff rows, masked by each output's own sensitivity.
func outputChangeLines(changes map[string]changeView) []string {
	before, after := map[string]any{}, map[string]any{}
	beforeMask, afterMask := map[string]any{}, map[string]any{}
	var moves []sensitivityMove
	for name, oc := range changes {
		if strings.Join(oc.Actions, ",") == "no-op" {
			continue
		}
		before[name] = oc.Before
		after[name] = withUnknowns(oc.After, oc.AfterUnknown)
		beforeMask[name] = oc.BeforeSensitive
		afterMask[name] = oc.AfterSensitive
		for _, m := range oc.moves(after[name]) {
			m.Path = append([]any{name}, m.Path...)
			moves = append(moves, m)
		}
	}
	if len(after) == 0 {
		return nil
	}
	return attrDiffNoted(before, after, beforeMask, afterMask, moves, false, "  ")
}

// replacePaths renders a change's replace_paths as "a.b, c[0]".
func replacePaths(paths [][]any) string {
	var out []string
	for _, p := range paths {
		if words := pathString(p); words != "" {
			out = append(out, words)
		}
	}
	return strings.Join(out, ", ")
}

// pathString renders a plan document's path, a list of steps, attribute names and
// element keys, as "a.b[0]".
func pathString(path []any) string {
	var b strings.Builder
	for _, step := range path {
		switch x := step.(type) {
		case string:
			if b.Len() > 0 {
				b.WriteByte('.')
			}
			b.WriteString(keyName(x))
		case float64:
			fmt.Fprintf(&b, "[%s]", strconv.FormatFloat(x, 'f', -1, 64))
		}
	}
	return b.String()
}

// renderStateDoc renders a state document: a resource count and, expanded, each
// resource with its values (masked by its sensitive_values) and the root outputs.
func renderStateDoc(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width int, head string, v showView) string {
	var resources []stateDocResourceView
	var outputs map[string]outputValueView
	if v.Values != nil {
		resources = flattenStateModule(v.Values.RootModule)
		outputs = v.Values.Outputs
	}
	summary := appendDot(head, muted(fmt.Sprintf("%d resource(s)", len(resources))))
	if n := len(outputs); n > 0 {
		summary += dot() + muted(fmt.Sprintf("%d output(s)", n))
	}
	var detail []string
	const maxRows = 25
	for i, r := range resources {
		if i == maxRows {
			detail = append(detail, muted(fmt.Sprintf("…(+%d more resources)", len(resources)-maxRows)))
			break
		}
		row := addr(planRowAddr(r.Address, r.DeposedKey))
		if r.Tainted {
			row += dot() + styles.WarningStyle.Render("tainted")
		}
		detail = append(detail, row)
		detail = append(detail, kvLinesMasked(r.Values, r.SensitiveValues, "  ", 12)...)
	}
	if len(outputs) > 0 {
		detail = append(detail, section("outputs"))
		flat, mask := outputsMask(outputs)
		detail = append(detail, kvLinesMasked(flat, mask, "  ", 20)...)
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// flattenStateModule lists a state document's resources, root module first, then
// each child module's in document order.
func flattenStateModule(m stateModuleView) []stateDocResourceView {
	out := append([]stateDocResourceView{}, m.Resources...)
	for _, c := range m.ChildModules {
		out = append(out, flattenStateModule(c)...)
	}
	return out
}

// --- turf_output ------------------------------------------------------------
//
// output reads a workspace's root outputs (name → {value, sensitive, type}). The
// server masks sensitive values with the "__cty_sensitive__" sentinel unless the
// caller opted in to reveal them (show_sensitive), so the per-output `sensitive` flag
// is this tool's form of a sensitivity mask — the renderer redacts from it either way,
// and never prints a revealed output value.

type outputsView struct {
	WorkspaceAlias string                     `json:"workspace_alias"`
	Outputs        map[string]outputValueView `json:"outputs"`
}

// outputValueView is one root output, the {value, sensitive, type} shape the server
// returns from output and state_list, and that a state document's outputs carry. The
// sensitive flag IS the mask here — it never rides along as a parallel
// sensitive_values structure — so outputsMask carries it across rather than
// flattening it away, which would leak a revealed secret into the timeline.
type outputValueView struct {
	Value     any             `json:"value"`
	Sensitive bool            `json:"sensitive"`
	Type      json.RawMessage `json:"type,omitempty"`
}

// outputsMask flattens name→output into the name→value map the value renderers
// take, plus the parallel mask kvLinesMasked descends. Shared by every renderer
// that shows outputs in this shape.
func outputsMask(outputs map[string]outputValueView) (flat, mask map[string]any) {
	flat = make(map[string]any, len(outputs))
	mask = map[string]any{}
	for k, o := range outputs {
		flat[k] = o.Value
		if o.Sensitive {
			mask[k] = true
		}
	}
	return flat, mask
}

// sensitiveOutputs counts the outputs carrying the sensitive flag.
func sensitiveOutputs(outputs map[string]outputValueView) int {
	n := 0
	for _, o := range outputs {
		if o.Sensitive {
			n++
		}
	}
	return n
}

func renderOutput(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	name := argString(msg, "name")
	if running(msg) {
		return line(msg, s, targetBody(name), width)
	}
	var r outputsView
	if !parseContent(msg, &r) {
		return fallbackLine(msg, s, ss, width)
	}

	summary := targetBody(name)
	switch {
	case name != "":
	case len(r.Outputs) == 0:
		summary = muted("none")
	default:
		summary = muted(fmt.Sprintf("%d output(s)", len(r.Outputs)))
	}
	if sens := sensitiveOutputs(r.Outputs); sens > 0 {
		summary = appendDot(summary, muted(fmt.Sprintf("%d sensitive", sens)))
	}

	flat, mask := outputsMask(r.Outputs)
	detail := kvLinesMasked(flat, mask, "  ", 30)
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// --- turf_open / turf_close -------------------------------------------------

// A workspace is opened *against a configuration*, and that binding is the call's
// most consequential result: it fixes the backend and what every later plan
// projects. The open also reports the convergence already holding the workspace, if
// any — which is what makes a re-attach after a restart legible: the paused round is
// still there, waiting on an apply.
type workspaceOpenView struct {
	WorkspaceAlias string `json:"workspace_alias"`
	ConfigAlias    string `json:"config_alias"`
	ConfigPath     string `json:"config_path"`
	WorkspaceName  string `json:"workspace_name"`
	BackendType    string `json:"backend_type,omitempty"`
	// StatePath is where this workspace's state actually lives, resolved for the
	// workspace name. Empty for backends that key their state some other way.
	StatePath string `json:"state_path,omitempty"`
	// Lineage and Serial identify the statefile; absent until one exists.
	Lineage string `json:"lineage,omitempty"`
	// WorkspaceID is a named stack's workspace as the engine knows it (1.7),
	// <stack>.<workspace name>, in place of the lineage; absent for a workspace
	// of no stack. Identity is the workspace's identity token bindings.
	WorkspaceID string        `json:"workspace_id,omitempty"`
	Identity    *identityView `json:"identity,omitempty"`
	// ConsoleURL is the workspace's page in the Turf console, when the server
	// knows a console and a statefile exists.
	ConsoleURL    string               `json:"console_url,omitempty"`
	Serial        uint64               `json:"serial,omitempty"`
	ResourceCount int                  `json:"resource_count"`
	Convergence   *convergenceFactView `json:"convergence,omitempty"`
	// Planfiles are the plans plan_only runs left on this workspace.
	Planfiles []planfileFactView `json:"planfiles,omitempty"`
	// Warnings carries informational notes — a backend type diverging from the
	// declared one, or state recording a provider the configuration no longer
	// declares.
	Warnings []string `json:"warnings,omitempty" text:"lines"`
}

// convergenceFactView is the convergence holding a workspace, as turf_open and
// turf_status report it. Stage is awaiting_approval, awaiting_actions, planning
// or applying while it runs, else how it ended; Followed says whether this server is
// following it (a convergence lives in the engine and outlasts the server).
type convergenceFactView struct {
	ID            string `json:"id"`
	Kind          string `json:"kind,omitempty"`
	Stage         string `json:"stage"`
	Round         int    `json:"round,omitempty"`
	OpenQuestions int    `json:"open_questions,omitempty"`
	Followed      bool   `json:"followed"`
}

// convergenceFactLine renders the holding convergence as a one-line segment: its id,
// its kind, and where it stands.
func convergenceFactLine(f *convergenceFactView) string {
	if f == nil || f.ID == "" {
		return ""
	}
	out := muted("holds ") + addr(f.ID)
	if w := runKindWord(f.Kind); w != "" {
		out += dot() + muted(w)
	}
	switch f.Stage {
	case "awaiting_plan":
		out += dot() + bold("awaiting plan", styles.Warning)
	case "awaiting_approval":
		out += dot() + bold("awaiting approval", styles.Warning)
	case "awaiting_actions":
		out += dot() + bold(fmt.Sprintf("awaiting %d action(s)", f.OpenQuestions), styles.Warning)
	case "planning", "applying":
		out += dot() + bold(f.Stage, styles.Warning)
	case "":
	default:
		word, c := outcomeWord(f.Kind, f.Stage)
		out += dot() + bold(word, c)
	}
	if f.Round > 0 {
		out += dot() + muted(fmt.Sprintf("round %d", f.Round))
	}
	return out
}

func renderWorkspaceOpen(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, targetBody(errorTarget(msg)), width)
	}
	var w workspaceOpenView
	if !parseContent(msg, &w) {
		return fallbackLine(msg, s, ss, width)
	}

	summary := workspaceLead(w.WorkspaceAlias, w.WorkspaceName, w.WorkspaceID)
	if w.BackendType != "" {
		summary += dot() + keyword(w.BackendType)
	}
	// The configuration this workspace is bound to — the binding fixes the
	// backend and what every plan projects, so it belongs on the compact line.
	if w.ConfigPath != "" {
		summary = appendDot(summary, muted(w.ConfigPath))
	}
	summary = appendDot(summary, muted(fmt.Sprintf("%d resource(s)", w.ResourceCount)))
	if fact := convergenceFactLine(w.Convergence); fact != "" {
		summary += dot() + fact
	}

	var detail []string
	if w.StatePath != "" {
		row := "  " + muted(w.StatePath)
		if w.Lineage != "" {
			row += dot() + muted(fmt.Sprintf("serial %d · lineage %s", w.Serial, w.Lineage))
		}
		detail = append(detail, section("state"), row)
	}
	if w.ConsoleURL != "" {
		detail = append(detail, section("console"), "  "+muted(w.ConsoleURL))
	}
	detail = append(detail, identityLines(w.Identity, "")...)
	if len(w.Planfiles) > 0 {
		detail = append(detail, section("planfiles"))
		for _, p := range w.Planfiles {
			detail = append(detail, "  "+planfileFactLine(p))
		}
	}
	detail = append(detail, warningLines(w.Warnings)...)
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// workspaceCloseView is a close's result. Detached names the convergence the server
// stopped following: closing never cancels one, so it goes on in the engine and a
// later turf_open re-attaches to it.
type workspaceCloseView struct {
	WorkspaceAlias string `json:"workspace_alias"`
	Detached       string `json:"detached,omitempty"`
}

func renderWorkspaceClose(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, targetBody(argString(msg, "workspace_alias")), width)
	}
	var w workspaceCloseView
	if !parseContent(msg, &w) {
		return fallbackLine(msg, s, ss, width)
	}

	name := w.WorkspaceAlias
	if name == "" {
		name = defaultWorkspaceName
	}
	summary := addr(name) + dot() + bold("closed", styles.Success)
	if w.Detached != "" {
		summary += dot() + muted("left ") + addr(w.Detached) + muted(" running in the engine")
	}
	return line(msg, s, summary, width)
}

// --- turf_list / turf_status ------------------------------------------------

type workspaceListView struct {
	Workspaces []string `json:"workspaces"`
}

func renderWorkspaceList(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, "", width)
	}
	var r workspaceListView
	if !parseContent(msg, &r) {
		return fallbackLine(msg, s, ss, width)
	}
	summary := muted("none")
	if len(r.Workspaces) > 0 {
		summary = muted(fmt.Sprintf("%d found", len(r.Workspaces)))
	}
	if bt := argString(msg, "backend_type"); bt != "" {
		summary += dot() + muted(bt)
	}

	var detail []string
	const maxRows = 30
	for i, w := range r.Workspaces {
		if i == maxRows {
			detail = append(detail, muted(fmt.Sprintf("…(+%d more)", len(r.Workspaces)-maxRows)))
			break
		}
		detail = append(detail, addr(w))
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// workspaceShowView lists the workspaces open in this server, each with its
// binding and the convergence holding it, if any.
type workspaceShowView struct {
	Workspaces []struct {
		WorkspaceAlias string               `json:"workspace_alias"`
		ConfigAlias    string               `json:"config_alias"`
		ConfigPath     string               `json:"config_path"`
		WorkspaceName  string               `json:"workspace_name"`
		BackendType    string               `json:"backend_type,omitempty"`
		StatePath      string               `json:"state_path,omitempty"`
		WorkspaceID    string               `json:"workspace_id,omitempty"`
		Identity       *identityView        `json:"identity,omitempty"`
		OpenedAt       string               `json:"opened_at"`
		Convergence    *convergenceFactView `json:"convergence,omitempty"`
		Planfiles      []planfileFactView   `json:"planfiles,omitempty"`
		Drift          *driftBlockView      `json:"drift,omitempty"`
		Warning        string               `json:"warning,omitempty" text:"lines"`
	} `json:"workspaces"`
}

func renderWorkspaceShow(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, "", width)
	}
	var r workspaceShowView
	if !parseContent(msg, &r) {
		return fallbackLine(msg, s, ss, width)
	}

	var summary string
	switch len(r.Workspaces) {
	case 0:
		summary = muted("none open")
	case 1:
		w := r.Workspaces[0]
		summary = workspaceLead(w.WorkspaceAlias, w.WorkspaceName, w.WorkspaceID)
		if w.ConfigPath != "" {
			summary += dot() + muted(w.ConfigPath)
		}
		if fact := convergenceFactLine(w.Convergence); fact != "" {
			summary += dot() + fact
		}
	default:
		summary = muted(fmt.Sprintf("%d open", len(r.Workspaces)))
	}

	var detail []string
	for _, w := range r.Workspaces {
		row := workspaceLead(w.WorkspaceAlias, w.WorkspaceName, w.WorkspaceID)
		if w.BackendType != "" {
			row += dot() + muted(w.BackendType)
		}
		if w.ConfigPath != "" {
			row += dot() + muted(w.ConfigPath)
		}
		if w.OpenedAt != "" {
			row += dot() + muted("opened "+w.OpenedAt)
		}
		detail = append(detail, row)
		if fact := convergenceFactLine(w.Convergence); fact != "" {
			detail = append(detail, "  "+fact)
		}
		for _, p := range w.Planfiles {
			detail = append(detail, "  "+planfileFactLine(p))
		}
		detail = append(detail, identityLines(w.Identity, "  ")...)
		if d := driftBlockLine(w.Drift); d != "" {
			detail = append(detail, "  "+d)
			detail = append(detail, driftNoticeLines(w.Drift, "    ")...)
		}
		if w.Warning != "" {
			detail = append(detail, "  "+warning(w.Warning))
		}
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// workspaceName is the one rule for naming a workspace on the timeline: prefer the
// SESSION ALIAS, fall back to the OpenTofu workspace name.
//
// The alias is what the user passes to every later tool call, and it is set exactly
// when several workspaces are open — the case where naming them apart matters. The
// workspace name is a state slot inside the backend and is usually the literal
// "default" even then (the server steers callers toward vars over workspace names),
// so preferring it would label every open workspace identically.
//
// Unlike the session title's sessionLabel, "default" is kept here: a workspace line
// reports one specific call, and the default workspace really is what it opened.
//
// A named stack's workspace (1.7) also has an id, <stack>.<workspace name>, which
// is how the engine, the console and an identity token's subject know it. An alias
// the caller chose still leads. The unnamed alias "default" gives way to the id:
// "network.production" tells two stacks' default workspaces apart, and "default"
// does not. A workspace of no stack has no id and is named as before.
func workspaceName(alias, name, id string) string {
	if alias != "" && alias != defaultAlias {
		return alias
	}
	if id != "" {
		return id
	}
	if alias != "" {
		return alias
	}
	return name
}

// workspaceLead opens an open or status line with the workspace's name
// (workspaceName). When an alias the caller chose leads and the workspace is a
// named stack's, the id follows it, muted, so the line still says which stack.
func workspaceLead(alias, name, id string) string {
	lead := workspaceName(alias, name, id)
	out := addr(lead)
	if id != "" && id != lead {
		out += dot() + muted(id)
	}
	return out
}

// identityView is a workspace's identity token bindings as open and status report
// them (1.7): each root variable bound to a token the configuration declares, and
// what the engine will mint for them — its issuer URL, and the subject of a plan's
// token and an apply's. Note stands in for the issuer or the subjects when they
// are not known yet (the engine is not running, it issues no tokens, or the stack
// is unnamed and nothing is applied). Never a token.
type identityView struct {
	Bindings []struct {
		Variable string   `json:"variable"`
		Token    string   `json:"token"`
		Audience []string `json:"audience,omitempty"`
	} `json:"bindings"`
	Issuer       string `json:"issuer,omitempty"`
	PlanSubject  string `json:"plan_subject,omitempty"`
	ApplySubject string `json:"apply_subject,omitempty"`
	Note         string `json:"note,omitempty" text:"lines"`
}

// identityLines is the identity block of an open or status expansion: one row per
// binding (variable ← token label · its audience), then the issuer and the two
// subjects, then the server's note, muted. It is everything a cloud's trust policy
// names, which is why it is drawn in full: people copy the issuer and the subjects
// from here. Each is the last thing on a row of its own, so when a narrow terminal
// wraps the row the value continues on the next line and is never cut (line()
// wraps to width, it does not truncate; TestIdentity_WholeAtNarrowWidth).
func identityLines(id *identityView, indent string) []string {
	if id == nil {
		return nil
	}
	out := []string{indent + section("identity")}
	for _, b := range id.Bindings {
		row := indent + "  " + addr(b.Variable) + muted(" ← ") + bold(b.Token, styles.Accent)
		if len(b.Audience) > 0 {
			row += dot() + muted("audience "+strings.Join(b.Audience, ", "))
		}
		out = append(out, row)
	}
	for _, fact := range []struct{ label, value string }{
		{"issuer", id.Issuer},
		{"plan subject", id.PlanSubject},
		{"apply subject", id.ApplySubject},
	} {
		if fact.value != "" {
			out = append(out, indent+"  "+muted(fact.label+" ")+fact.value)
		}
	}
	if id.Note != "" {
		out = append(out, indent+"  "+message(styles.MutedStyle, id.Note))
	}
	return out
}

// --- turf_state_list --------------------------------------------------------

type stateListView struct {
	WorkspaceAlias string `json:"workspace_alias"`
	// Lineage and Serial identify the statefile the listing read.
	Lineage   string              `json:"lineage,omitempty"`
	Serial    uint64              `json:"serial,omitempty"`
	Resources []stateResourceView `json:"resources"`
	// Outputs are the root outputs ({} when there are none).
	Outputs  map[string]outputValueView `json:"outputs,omitempty"`
	Warnings []string                   `json:"warnings,omitempty" text:"lines"`
}

type stateResourceView struct {
	Address string `json:"address"`
	Mode    string `json:"mode"`
	Type    string `json:"type"`
	// Tainted marks an object the next plan replaces: one a failed apply left
	// half-created, or one taint marked. Invisible in a plain address listing
	// otherwise.
	Tainted bool `json:"tainted,omitempty"`
	// Deposed are the keys of objects stranded under this address by an interrupted
	// create-before-destroy replace. They are still real infrastructure and still cost
	// money, so a state listing has to admit they exist.
	Deposed []string `json:"deposed,omitempty"`
	// ProviderName, ProviderAlias and ProviderKey name the provider instance the
	// resource is bound to when its provider block has for_each (1.7): the
	// provider, the block's alias and the instance's key
	// (kubernetes.cluster["east"]). No key means an ordinary provider block, which
	// the listing does not name.
	ProviderName  string  `json:"provider_name,omitempty"`
	ProviderAlias string  `json:"provider_alias,omitempty"`
	ProviderKey   *string `json:"provider_key,omitempty"`
	// Values and SensitiveValues are set only when the call asked for include_values.
	Values          map[string]any `json:"values,omitempty"`
	SensitiveValues any            `json:"sensitive_values,omitempty"`
	Identity        map[string]any `json:"identity,omitempty"`
}

func renderStateList(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, targetBody(argString(msg, "workspace_alias")), width)
	}
	var st stateListView
	if !parseContent(msg, &st) {
		return fallbackLine(msg, s, ss, width)
	}
	summary := muted(fmt.Sprintf("%d resource(s)", len(st.Resources)))
	var tainted, deposed int
	for _, r := range st.Resources {
		if r.Tainted {
			tainted++
		}
		deposed += len(r.Deposed)
	}
	if tainted > 0 {
		summary += dot() + styles.WarningStyle.Render(fmt.Sprintf("%d tainted", tainted))
	}
	if deposed > 0 {
		summary += dot() + styles.WarningStyle.Render(fmt.Sprintf("%d deposed", deposed))
	}
	if n := len(st.Outputs); n > 0 {
		summary += dot() + muted(fmt.Sprintf("%d output(s)", n))
	}
	if st.Serial > 0 {
		summary += dot() + muted(fmt.Sprintf("serial %d", st.Serial))
	}

	var detail []string
	const maxRows = 40
	for i, r := range st.Resources {
		if i == maxRows {
			detail = append(detail, muted(fmt.Sprintf("…(+%d more)", len(st.Resources)-maxRows)))
			break
		}
		row := addr(r.Address)
		if r.Mode == "data" {
			row += dot() + muted("data")
		}
		if r.Tainted {
			row += dot() + styles.WarningStyle.Render("tainted")
		}
		for _, key := range r.Deposed {
			row += dot() + styles.WarningStyle.Render("deposed "+key)
		}
		if len(r.Identity) > 0 {
			row += dot() + muted("identity")
		}
		if r.ProviderKey != nil {
			row += dot() + muted(fmt.Sprintf("provider %s.%s[%q]", r.ProviderName[strings.LastIndex(r.ProviderName, "/")+1:], r.ProviderAlias, *r.ProviderKey))
		}
		detail = append(detail, row)
		detail = append(detail, kvLinesMasked(r.Values, r.SensitiveValues, "  ", 12)...)
	}
	if len(st.Outputs) > 0 {
		detail = append(detail, section("outputs"))
		flat, mask := outputsMask(st.Outputs)
		detail = append(detail, kvLinesMasked(flat, mask, "  ", 20)...)
	}
	detail = append(detail, warningLines(st.Warnings)...)
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// --- turf_taint / turf_untaint ----------------------------------------------
//
// taint marks resource instances for replacement by the next plan; untaint lifts the
// mark. Either is a state edit that applies nothing by itself: the replace shows up in
// the next up's plan, which is approved like any other.

type taintView struct {
	WorkspaceAlias string   `json:"workspace_alias"`
	Addrs          []string `json:"addrs"`
	Status         string   `json:"status"`
	Serial         uint64   `json:"serial"`
}

func renderTaint(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	target := argString(msg, "addrs")
	if running(msg) {
		return line(msg, s, targetBody(target), width)
	}
	var t taintView
	if !parseContent(msg, &t) {
		return fallbackLine(msg, s, ss, width)
	}
	if len(t.Addrs) > 0 {
		target = strings.Join(t.Addrs, ", ")
	}
	summary := targetBody(target)
	if t.Status != "" {
		c := styles.Accent
		switch t.Status {
		case "tainted":
			c = styles.Warning
		case "untainted":
			c = styles.Success
		}
		summary = appendDot(summary, bold(t.Status, c))
	}
	if t.Serial > 0 {
		summary = appendDot(summary, muted(fmt.Sprintf("serial %d", t.Serial)))
	}
	return line(msg, s, summary, width)
}

// --- turf_provider_describe -------------------------------------------------
//
// provider_describe returns a TypeDescription (turf-engine tofu/provider/
// schema_converter.go): one resource, data source or action type's schema as {type,
// description, properties{name:{usage, type, sensitive, deprecated, description,…}},
// required, identity_schema}. Asked for the builtin turf provider with no type, it
// returns that provider's whole ProviderSchema instead ({resources, data_sources,
// actions}), which lists Turf's own actions. The default renderer dumps either; we
// summarize the type and, on expand, list its attributes with type + usage flags.

type providerDescribeView struct {
	Type           string         `json:"type"`
	Description    string         `json:"description" text:"lines"`
	Properties     map[string]any `json:"properties"`
	Required       []string       `json:"required"`
	IdentitySchema map[string]any `json:"identity_schema,omitempty"`
	// The ProviderSchema form: type name → description, per kind.
	Resources   map[string]json.RawMessage `json:"resources,omitempty"`
	DataSources map[string]json.RawMessage `json:"data_sources,omitempty"`
	Actions     map[string]json.RawMessage `json:"actions,omitempty"`
}

func renderProviderDescribe(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	target := errorTarget(msg)
	if running(msg) {
		return line(msg, s, targetBody(target), width)
	}
	var d providerDescribeView
	if !parseContent(msg, &d) {
		return fallbackLine(msg, s, ss, width)
	}
	if d.Type == "" && (len(d.Resources) > 0 || len(d.DataSources) > 0 || len(d.Actions) > 0) {
		return renderProviderSchema(msg, s, ss, width, target, d)
	}

	typ := d.Type
	if typ == "" {
		typ = target
	}
	summary := addr(typ)
	if n := len(d.Properties); n > 0 {
		summary += dot() + muted(fmt.Sprintf("%d attr(s)", n))
	}
	if len(d.IdentitySchema) > 0 {
		summary += dot() + muted("identity")
	}
	if prov := argString(msg, "provider"); prov != "" && prov != typ {
		summary += dot() + providerName(prov)
	}

	var detail []string
	if d.Description != "" {
		detail = append(detail, message(styles.MutedStyle, firstLine(d.Description)))
	}
	if len(d.Properties) > 0 {
		detail = append(detail, section("attributes"))
		req := map[string]bool{}
		for _, r := range d.Required {
			req[r] = true
		}
		names := make([]string, 0, len(d.Properties))
		for n := range d.Properties {
			names = append(names, n)
		}
		sort.Strings(names)
		const maxAttrs = 40
		for i, n := range names {
			if i == maxAttrs {
				detail = append(detail, "  "+muted(fmt.Sprintf("…(+%d more)", len(names)-maxAttrs)))
				break
			}
			detail = append(detail, "  "+attrSchemaLine(n, d.Properties[n], req[n]))
		}
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// renderProviderSchema renders the whole-provider form: how many types of each kind,
// and their names on expand.
func renderProviderSchema(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width int, target string, d providerDescribeView) string {
	summary := targetBody(target)
	kinds := []struct {
		label string
		types map[string]json.RawMessage
	}{
		{"resource type(s)", d.Resources},
		{"data source(s)", d.DataSources},
		{"action(s)", d.Actions},
	}
	var detail []string
	for _, k := range kinds {
		if len(k.types) == 0 {
			continue
		}
		summary = appendDot(summary, muted(fmt.Sprintf("%d %s", len(k.types), k.label)))
		names := make([]string, 0, len(k.types))
		for n := range k.types {
			names = append(names, n)
		}
		sort.Strings(names)
		detail = append(detail, section(strings.TrimSuffix(k.label, "(s)")+"s"))
		for _, n := range names {
			detail = append(detail, "  "+addr(n))
		}
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// attrSchemaLine renders one schema attribute: name + type + usage/required flag,
// with sensitive/deprecated markers. prop is the per-attribute info map.
func attrSchemaLine(name string, prop any, required bool) string {
	m, _ := prop.(map[string]any)
	out := addr(name)
	if t, ok := m["type"].(string); ok && t != "" {
		out += muted("  " + printable(t))
	}
	usage, _ := m["usage"].(string)
	if required {
		usage = "required"
	}
	if usage != "" {
		out += muted("  " + usage)
	}
	if b, _ := m["sensitive"].(bool); b {
		out += " " + styles.WarningStyle.Render("sensitive")
	}
	if b, _ := m["deprecated"].(bool); b {
		out += " " + styles.WarningStyle.Render("deprecated")
	}
	return out
}

// --- turf_provider_search ---------------------------------------------------
//
// provider_search queries the registry; the default renderer dumps the whole
// {providers:[…]} array. We show the query + a match count, and on expand list
// each provider as name · version · description.

type providerSearchView struct {
	Providers []struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description" text:"lines"`
	} `json:"providers"`
}

func renderProviderSearch(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, targetBody(argString(msg, "query")), width)
	}
	var r providerSearchView
	if !parseContent(msg, &r) {
		return fallbackLine(msg, s, ss, width)
	}
	var summary string
	if q := argString(msg, "query"); q != "" {
		summary = addr(q) + dot()
	}
	summary += muted(fmt.Sprintf("%d result(s)", len(r.Providers)))

	var detail []string
	const maxRows = 20
	for i, p := range r.Providers {
		if i == maxRows {
			detail = append(detail, muted(fmt.Sprintf("…(+%d more)", len(r.Providers)-maxRows)))
			break
		}
		row := addr(p.Name)
		if p.Version != "" {
			row += dot() + muted("v"+p.Version)
		}
		if p.Description != "" {
			row += dot() + message(styles.MutedStyle, truncateStr(p.Description, 60))
		}
		detail = append(detail, row)
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// --- turf_skill_* / turf_read_skill_file ------------------------------------
//
// Skill tools are lazy-loaded how-to guides: a zero-arg skill_<slug> call returns
// the guide's SKILL.md markdown, which is too long to dump in the timeline. We
// render a clean single "skill <slug> loaded (N lines)" line — the size inline —
// with no expand detail; the leading title already names which skill this is.

func renderSkill(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	// The title (e.g. "Deployment Skill") already names which skill this is, so the body
	// just carries load status — no need to repeat the slug.
	if running(msg) {
		return line(msg, s, "", width)
	}
	if out, ok := errorLine(msg, s, ss, width); ok {
		return out
	}
	summary := muted("loaded")
	if n := lineCount(msg.Content); n > 0 {
		summary += muted(fmt.Sprintf(" (%d lines)", n))
	}
	return line(msg, s, summary, width)
}

func renderReadSkillFile(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	path := argString(msg, "path")
	if running(msg) {
		return line(msg, s, targetBody(path), width)
	}
	if out, ok := errorLine(msg, s, ss, width); ok {
		return out
	}
	summary := addr(path)
	if skill := argString(msg, "skill_name"); skill != "" {
		summary += dot() + muted(skill)
	}
	if n := lineCount(msg.Content); n > 0 {
		summary += muted(fmt.Sprintf(" (%d lines)", n))
	}
	return line(msg, s, summary, width)
}

// --- turf_delete ------------------------------------------------------------

type workspaceDeleteView struct {
	WorkspaceName string `json:"workspace_name"`
	ResourceCount int    `json:"resource_count"`
	Deleted       bool   `json:"deleted"`
}

func renderWorkspaceDelete(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, targetBody(argString(msg, "workspace_name")), width)
	}
	var w workspaceDeleteView
	if !parseContent(msg, &w) {
		return fallbackLine(msg, s, ss, width)
	}
	name := w.WorkspaceName
	if name == "" {
		name = argString(msg, "workspace_name")
	}
	status := bold("deleted", styles.Success)
	if !w.Deleted {
		status = styles.WarningStyle.Render("not deleted")
	}
	summary := addr(name) + dot() + status
	if w.ResourceCount > 0 {
		summary += dot() + styles.WarningStyle.Render(fmt.Sprintf("%d orphaned resource(s)", w.ResourceCount))
	}
	return line(msg, s, summary, width)
}

// --- turf_drift / turf_watch ------------------------------------------------
//
// Drift detection is the engine watching a workspace between convergences for
// changes made outside Turf. drift turns it on or off and changes its settings;
// watch waits for the drift notices it raises. Both lines lead with the workspace
// and say where detection stands; a watch that found drift lists each notice
// (address, class, changed attribute paths — never a value) on expand, the same
// rows status shows for a workspace's open drift. Like a convergence's note and
// next, the results' note and next are the agent's guidance and are not drawn,
// except for the one reason an unwatched workspace gives, which nothing else says.

// driftSettingsView is the settings as a drift result shows them: settle in
// seconds, the sweep's cycle in seconds or "off", confirm only when off.
type driftSettingsView struct {
	Settle  float64 `json:"settle"`
	Sweep   any     `json:"sweep"`
	Confirm string  `json:"confirm,omitempty"`
	// Checks is the seconds between evaluations of the check blocks between runs;
	// absent when the interval is off.
	Checks float64 `json:"checks,omitempty"`
	// Sources is the drift sources the workspace binds (1.6), one per provider
	// configuration.
	Sources []driftBindingView `json:"sources,omitempty"`
}

// driftBindingView is one binding as a drift result shows it: the workspace's
// provider configuration, the drift source it is bound to, and when the engine
// last heard that source ("not registered" once the operator removed it). The
// watcher's paths (post, watch_set) are the operator's, not drawn.
type driftBindingView struct {
	Source      string `json:"source"`
	Provider    string `json:"provider"`
	Description string `json:"description,omitempty" text:"lines"`
	Heard       string `json:"heard,omitempty"`
}

type driftConfigView struct {
	Outcome        string             `json:"outcome"`
	WorkspaceAlias string             `json:"workspace_alias"`
	Settings       *driftSettingsView `json:"settings,omitempty"`
}

// driftNoticeView is one open drift notice: an address, its class and the changed
// attribute paths, as the engine capped and redacted them. A check_failed notice
// names a check block and carries its messages instead (the check's author's text,
// a sensitive one withheld), and why it is unknown when it is.
type driftNoticeView struct {
	Address         string   `json:"address"`
	Class           string   `json:"class"`
	Paths           []string `json:"paths,omitempty"`
	Source          string   `json:"source,omitempty"`
	FirstSeen       string   `json:"first_seen,omitempty"`
	Messages        []string `json:"messages,omitempty" text:"lines"`
	MessagesOmitted int      `json:"messages_omitted,omitempty"`
	Reason          string   `json:"reason,omitempty"`
	New             bool     `json:"new,omitempty"`
}

// driftBlockView is a workspace's open drift as status and watch report it: the
// count per class, the notices (most severe first, capped, the rest in omitted),
// and the coverage in a line.
type driftBlockView struct {
	Counts   map[string]int    `json:"counts,omitempty"`
	Notices  []driftNoticeView `json:"notices,omitempty"`
	Omitted  int               `json:"omitted,omitempty"`
	Coverage string            `json:"coverage,omitempty"`
}

type watchView struct {
	Outcome        string          `json:"outcome"`
	WorkspaceAlias string          `json:"workspace_alias,omitempty"`
	Drift          *driftBlockView `json:"drift,omitempty"`
	Note           string          `json:"note,omitempty" text:"lines"`
}

// driftClasses is the notice classes in the server's severity order, each with the
// color its count and rows take: a check block failing between runs leads and is
// red, as on the console, and so is gone (the object is not there); a change the
// configuration makes or reads is a warning, and a signal nothing has read yet is
// neutral.
var driftClasses = []struct {
	name string
	c    color.Color
}{
	{"check_failed", styles.Error},
	{"gone", styles.Error},
	{"configured", styles.Warning},
	{"referenced", styles.Warning},
	{"contended", styles.Warning},
	{"unconfirmed", styles.TextMuted},
	{"uncovered", styles.TextMuted},
}

func driftClassColor(class string) color.Color {
	for _, k := range driftClasses {
		if k.name == class {
			return k.c
		}
	}
	return styles.TextMuted
}

// driftCountsTally renders the per-class counts in severity order ("1 gone · 2
// configured"); a class the CLI does not know (a newer server's) follows, neutral.
func driftCountsTally(counts map[string]int) string {
	var parts []string
	known := map[string]bool{}
	for _, k := range driftClasses {
		known[k.name] = true
		if n := counts[k.name]; n > 0 {
			parts = append(parts, colored(fmt.Sprintf("%d %s", n, k.name), k.c))
		}
	}
	var rest []string
	for class, n := range counts {
		if !known[class] && n > 0 {
			rest = append(rest, fmt.Sprintf("%d %s", n, class))
		}
	}
	sort.Strings(rest)
	for _, r := range rest {
		parts = append(parts, muted(r))
	}
	return strings.Join(parts, dot())
}

// driftNoticeLines renders a drift block's notices, one row each, then the count
// left out and the coverage.
func driftNoticeLines(b *driftBlockView, indent string) []string {
	if b == nil {
		return nil
	}
	var out []string
	for _, n := range b.Notices {
		row := indent
		if n.New {
			row += keyword("new") + " "
		}
		row += addr(n.Address) + dot() + colored(n.Class, driftClassColor(n.Class)) +
			messagesWords(n.Messages, n.MessagesOmitted)
		if n.Reason != "" {
			row += dot() + muted(n.Reason)
		}
		if len(n.Paths) > 0 {
			row += dot() + muted(strings.Join(n.Paths, ", "))
		}
		if n.Source != "" {
			row += dot() + muted("via "+n.Source)
		}
		if n.FirstSeen != "" {
			row += dot() + muted("first seen "+n.FirstSeen)
		}
		out = append(out, row)
	}
	if b.Omitted > 0 {
		out = append(out, indent+muted(fmt.Sprintf("…(+%d more)", b.Omitted)))
	}
	if b.Coverage != "" {
		out = append(out, indent+muted("coverage: "+b.Coverage))
	}
	return out
}

// driftBlockLine is a drift block as one segment: the counts, or the coverage
// alone when nothing is open.
func driftBlockLine(b *driftBlockView) string {
	if b == nil {
		return ""
	}
	if t := driftCountsTally(b.Counts); t != "" {
		return section("drift") + " " + t
	}
	if b.Coverage != "" {
		return section("drift") + " " + muted("nothing open")
	}
	return ""
}

// secondsWords is a drift setting in seconds as a short duration: 30s, 5m, 2h, 1d,
// exact where it is whole, else in seconds.
func secondsWords(sec float64) string {
	s := int64(sec)
	switch {
	case float64(s) != sec:
		return strconv.FormatFloat(sec, 'f', -1, 64) + "s"
	case s >= 86400 && s%86400 == 0:
		return fmt.Sprintf("%dd", s/86400)
	case s >= 3600 && s%3600 == 0:
		return fmt.Sprintf("%dh", s/3600)
	case s >= 60 && s%60 == 0:
		return fmt.Sprintf("%dm", s/60)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

// driftSettingsWords renders the settings: "settle 30s · sweep 1h · checks 5m",
// confirm only when it is off (why every notice stays unconfirmed), the checks
// interval only when it is on.
func driftSettingsWords(st *driftSettingsView) string {
	if st == nil {
		return ""
	}
	out := muted("settle " + secondsWords(st.Settle))
	switch v := st.Sweep.(type) {
	case float64:
		out += dot() + muted("sweep "+secondsWords(v))
	case string:
		out += dot() + muted("sweep "+v)
	}
	if st.Confirm != "" {
		out += dot() + muted("confirm "+st.Confirm)
	}
	if st.Checks > 0 {
		out += dot() + muted("checks "+secondsWords(st.Checks))
	}
	return out
}

// workspaceOrDefault is the workspace a drift or watch call acted on: the result's
// alias, else the request's, else the default workspace (both tools default to it).
func workspaceOrDefault(msg *types.Message, alias string) string {
	if alias != "" {
		return alias
	}
	if a := argString(msg, "workspace_alias"); a != "" {
		return a
	}
	return defaultWorkspaceName
}

// driftRunningWord says what a drift call in flight is doing, from its request.
func driftRunningWord(msg *types.Message) string {
	var m map[string]any
	_ = json.Unmarshal([]byte(msg.ToolCall.Function.Arguments), &m)
	switch m["enabled"] {
	case true:
		return "turning detection on…"
	case false:
		return "turning detection off…"
	}
	return "changing settings…"
}

func renderDriftConfig(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, addr(workspaceOrDefault(msg, ""))+dot()+muted(driftRunningWord(msg)), width)
	}
	var d driftConfigView
	if !parseContent(msg, &d) {
		return fallbackLine(msg, s, ss, width)
	}
	summary := addr(workspaceOrDefault(msg, d.WorkspaceAlias))
	switch d.Outcome {
	case "configured":
		summary += dot() + bold("detection on", styles.Success)
	case "stored":
		summary += dot() + bold("settings stored", styles.Warning) + dot() + muted("detection off")
	case "disabled":
		summary += dot() + bold("detection off", styles.TextMuted)
	case "":
	default:
		summary += dot() + bold(d.Outcome, styles.TextMuted)
	}
	if w := driftSettingsWords(d.Settings); w != "" {
		summary += dot() + w
	}
	var detail []string
	if d.Settings != nil && len(d.Settings.Sources) > 0 {
		summary += dot() + muted(plural(len(d.Settings.Sources), "source", "sources"))
		for _, b := range d.Settings.Sources {
			detail = append(detail, driftBindingRow(b))
		}
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// plural is "1 source" or "3 sources".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// driftBindingRow is one binding: provider → source, what the register says of
// the source, and when it was last heard.
func driftBindingRow(b driftBindingView) string {
	row := addr(b.Provider) + muted(" → ") + bold(b.Source, styles.Accent)
	if b.Description != "" {
		row += dot() + message(styles.MutedStyle, b.Description)
	}
	if b.Heard != "" {
		row += dot() + driftHeardWord(b.Heard)
	}
	return row
}

// driftHeardWord colors when a source was last heard, in the server's words: a
// source the operator removed is an error, one no watcher has posted for yet is a
// warning, any other ("heard 4m ago") is muted.
func driftHeardWord(heard string) string {
	switch heard {
	case "not registered":
		return colored(heard, styles.Error)
	case "never heard":
		return colored(heard, styles.Warning)
	}
	return muted(heard)
}

// --- turf_drift_sources -----------------------------------------------------
//
// drift_sources lists the drift sources the engine's operator registered: the
// clusters, or accounts and regions, a watcher reports changes for. The line
// counts them; expanded, one row per source with the provider types it covers,
// when each was last heard, and how many workspaces bind it. The watcher's paths
// and the note are the operator's and the agent's, not drawn.

type driftSourcesView struct {
	Sources []struct {
		Name        string `json:"name"`
		Description string `json:"description,omitempty" text:"lines"`
		Providers   []struct {
			Provider string `json:"provider"`
			Heard    string `json:"heard"`
		} `json:"providers"`
		Workspaces int `json:"workspaces"`
	} `json:"sources"`
}

func renderDriftSources(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, targetBody(argString(msg, "provider")), width)
	}
	var v driftSourcesView
	if !parseContent(msg, &v) {
		return fallbackLine(msg, s, ss, width)
	}
	summary := muted("none registered")
	if n := len(v.Sources); n > 0 {
		summary = muted(plural(n, "source", "sources"))
	}
	if p := argString(msg, "provider"); p != "" {
		summary = addr(p) + dot() + summary
	}
	var detail []string
	for _, src := range v.Sources {
		row := bold(src.Name, styles.Accent)
		if src.Description != "" {
			row += dot() + message(styles.MutedStyle, src.Description)
		}
		row += dot() + muted(plural(src.Workspaces, "workspace", "workspaces"))
		detail = append(detail, row)
		for _, p := range src.Providers {
			detail = append(detail, "  "+addr(p.Provider)+dot()+driftHeardWord(p.Heard))
		}
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// --- turf_check -------------------------------------------------------------
//
// check evaluates a workspace's check blocks now, against the providers. The line
// leads with the workspace and counts the checks by status, as a round's checks
// row does; expanded, one row per check that did not pass (its messages, and why
// an unknown one is unknown), then when they were evaluated. A pass is counted,
// not listed. held (a run holds the workspace and evaluates the checks itself) and
// pending (the engine did not answer in time; the evaluation goes on there) say
// so; a pending answer with an evaluation id shows it, since check with that id
// continues the evaluation. The note and next are the agent's.

type checkView struct {
	Outcome        string      `json:"outcome"`
	WorkspaceAlias string      `json:"workspace_alias"`
	Evaluated      string      `json:"evaluated,omitempty"`
	Checks         *checksView `json:"checks,omitempty"`
	Uncounted      int         `json:"uncounted,omitempty"`
	EvaluationID   string      `json:"evaluation_id,omitempty"`
	Note           string      `json:"note,omitempty" text:"lines"`
}

// checkTarget is the workspace a check call acts on, and the checks it names.
func checkTarget(msg *types.Message, alias string) string {
	out := addr(workspaceOrDefault(msg, alias))
	if names := argString(msg, "names"); names != "" {
		out += dot() + muted(names)
	}
	return out
}

func renderCheck(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, checkTarget(msg, "")+dot()+muted("evaluating…"), width)
	}
	var c checkView
	if !parseContent(msg, &c) {
		return fallbackLine(msg, s, ss, width)
	}
	summary := checkTarget(msg, c.WorkspaceAlias)
	var detail []string
	switch c.Outcome {
	case "evaluated":
		switch {
		case c.Checks == nil:
			summary += dot() + muted("no checks declared")
		case c.Checks.Failed+c.Checks.Errored+c.Checks.Unknown == 0:
			summary += dot() + bold("passing", styles.Success) + dot() + checkCountsTally(c.Checks)
		default:
			summary += dot() + checkCountsTally(c.Checks)
		}
		if c.Checks != nil {
			detail = checkOutcomeRows(c.Checks, "")
		}
		if c.Uncounted > 0 {
			detail = append(detail, muted(fmt.Sprintf("…(+%d uncounted)", c.Uncounted)))
		}
		if c.Evaluated != "" {
			detail = append(detail, muted("evaluated "+c.Evaluated))
		}
	case "held":
		summary += dot() + bold("held", styles.TextMuted)
		summary += dot() + muted("a run evaluates them")
	case "pending":
		summary += dot() + bold("pending", styles.Warning)
		if c.EvaluationID != "" {
			summary += dot() + muted("evaluation "+c.EvaluationID) + dot() + muted("continue with check")
		} else {
			summary += dot() + muted("still evaluating in the engine")
		}
	case "":
	default:
		summary += dot() + bold(c.Outcome, styles.TextMuted)
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// unwatchedReason is why nothing watches a workspace, cut from an unwatched
// result's note ("Drift detection has never been turned on for this workspace,
// so nothing watches …"); "" when the note does not read that way.
func unwatchedReason(note string) string {
	reason, _, ok := strings.Cut(note, ", so nothing watches")
	if !ok {
		return ""
	}
	return reason
}

func renderWatch(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, addr(workspaceOrDefault(msg, ""))+dot()+muted("watching…"), width)
	}
	var w watchView
	if !parseContent(msg, &w) {
		return fallbackLine(msg, s, ss, width)
	}
	summary := addr(workspaceOrDefault(msg, w.WorkspaceAlias))
	var detail []string
	switch w.Outcome {
	case "drift":
		fresh := 0
		if w.Drift != nil {
			for _, n := range w.Drift.Notices {
				if n.New {
					fresh++
				}
			}
		}
		word := "drift"
		if fresh > 0 {
			word = fmt.Sprintf("%d new drift notice(s)", fresh)
		}
		summary += dot() + bold(word, styles.Warning)
		if w.Drift != nil {
			if t := driftCountsTally(w.Drift.Counts); t != "" {
				summary += dot() + t
			}
		}
		detail = driftNoticeLines(w.Drift, "")
	case "waiting":
		summary += dot() + muted("nothing new yet · still watching")
	case "quiet":
		summary += dot() + bold("quiet", styles.Success)
		if f := argInt(msg, "for"); f > 0 {
			summary += dot() + muted("nothing new in "+secondsWords(float64(f)))
		} else {
			summary += dot() + muted("nothing new")
		}
	case "unwatched":
		summary += dot() + bold("not watched", styles.TextMuted)
		if r := unwatchedReason(w.Note); r != "" {
			detail = append(detail, message(styles.MutedStyle, r))
		}
	case "":
	default:
		summary += dot() + bold(w.Outcome, styles.TextMuted)
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// --- turf_init --------------------------------------------------------------
//
// init is `tofu init`: it registers a configuration directory, installs its modules
// and providers, writes the dependency lock file, and reports what the directory
// declares. We show the configuration + a "N providers · N variables · N outputs"
// tally, and on expand list each, the providers with the version init installed.

// initProviderView is one provider the configuration requires, as the dependency
// lock file records it: its address, the version init selected, and the
// constraints every module put on it — none means nothing pins it, worth showing
// as the difference between a pin the configuration made and one nobody wrote
// down. Error says why it did not install. Built-in providers are never listed.
type initProviderView struct {
	Provider    string `json:"provider"`
	Version     string `json:"version,omitempty"`
	Constraints string `json:"constraints,omitempty"`
	Error       string `json:"error,omitempty" text:"lines"`
}

type initVariableView struct {
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Required  bool   `json:"required"`
	Sensitive bool   `json:"sensitive,omitempty"`
	// Ephemeral is Terraform's `ephemeral = true`: the value may reach provider
	// configuration, an ephemeral module input, or a write-only attribute, and
	// nothing else — never state, never a stored plan.
	Ephemeral bool `json:"ephemeral,omitempty"`
}

type initOutputView struct {
	Name      string `json:"name"`
	Sensitive bool   `json:"sensitive,omitempty"`
}

type initView struct {
	// ConfigAlias is the handle this configuration was registered under — the
	// configuration's own name, and what the session title labels the work with.
	// "default" for the unnamed configuration (defaultAlias).
	ConfigAlias string `json:"config_alias"`
	// Stack is the stack's name, when init gave the configuration one (1.7).
	// config_alias defaults to it, so it usually leads the line already.
	// IdentityTokens are the identity_token blocks the configuration's deployment
	// files (*.tfdeploy.hcl) declare, each with the audience a trust policy names;
	// open binds one to a root variable.
	Stack          string `json:"stack,omitempty"`
	IdentityTokens []struct {
		Label    string   `json:"label"`
		Audience []string `json:"audience,omitempty"`
	} `json:"identity_tokens,omitempty"`
	Path string `json:"path"`
	// ConfigSource is the configuration taken by reference (1.6): the OCI
	// package, its tag pinned to a digest. Such a configuration has no Path.
	ConfigSource string `json:"config_source,omitempty"`
	// Scratch marks a turf-allocated temporary directory (no path was given), so
	// nothing here outlives the session.
	Scratch bool `json:"scratch,omitempty"`
	Backend *struct {
		Type string `json:"type"`
		// Defaulted marks the SYNTHESIZED local default — the entry describing
		// something the directory does not actually contain. The server states it
		// positively and omits the false, so ABSENCE means "declared".
		Defaulted bool `json:"defaulted,omitempty"`
	} `json:"backend"`
	// Workspace is the OpenTofu workspace selected in the directory, "default"
	// unless someone ran `tofu workspace select`.
	Workspace string             `json:"workspace"`
	Providers []initProviderView `json:"providers,omitempty"`
	LockFile  *struct {
		Path string `json:"path"`
		// Status is created, updated, unchanged or not_updated.
		Status string `json:"status"`
		// Warning is tofu init's for a lock file Terraform wrote (1.7): the
		// entries init rewrote for the OpenTofu registry's providers.
		Warning string `json:"warning,omitempty" text:"lines"`
	} `json:"lock_file,omitempty"`
	Variables []initVariableView `json:"variables,omitempty"`
	Outputs   []initOutputView   `json:"outputs,omitempty"`
	// Imports are the configuration's import {} blocks, which the next up adopts.
	Imports []struct {
		To       string `json:"to"`
		ID       string `json:"id,omitempty"`
		Identity string `json:"identity,omitempty"`
	} `json:"imports,omitempty"`
	ModulesInstalled bool `json:"modules_installed,omitempty"`
}

func renderInit(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width, _ int) string {
	if running(msg) {
		return line(msg, s, targetBody(errorTarget(msg)), width)
	}
	var c initView
	if !parseContent(msg, &c) {
		return fallbackLine(msg, s, ss, width)
	}
	target := c.ConfigAlias
	if target == "" || target == defaultAlias {
		target = c.Path
	}
	if target == "" {
		target = c.ConfigSource
	}
	if target == "" {
		target = argString(msg, "path")
	}
	if target == "" {
		target = argString(msg, "source")
	}
	summary := targetBody(target)
	// A stack's name, when the line did not lead with it: the alias is another
	// name, or the unnamed "default" gave way to the path.
	if c.Stack != "" && c.Stack != target {
		summary = appendDot(summary, muted("stack ")+addr(c.Stack))
	}
	// Surface the configuration directory, or the package a configuration taken
	// by reference came from — the workflow's durable identity — when the alias
	// led the line.
	if c.Path != "" && c.Path != target {
		summary = appendDot(summary, muted(c.Path))
	}
	if c.ConfigSource != "" && c.ConfigSource != target {
		summary = appendDot(summary, muted(c.ConfigSource))
	}
	if c.Scratch {
		summary = appendDot(summary, muted("scratch"))
	}
	if c.Backend != nil && c.Backend.Type != "" {
		backend := "backend " + c.Backend.Type
		if c.Backend.Defaulted {
			backend += " (default)"
		}
		summary = appendDot(summary, muted(backend))
	}
	if parts := initCountParts(len(c.Providers), len(c.Variables), len(c.Outputs)); parts != "" {
		summary = appendDot(summary, muted(parts))
	}
	if n := len(c.IdentityTokens); n > 0 {
		summary = appendDot(summary, muted(fmt.Sprintf("%d identity token(s)", n)))
	}
	if n := len(c.Imports); n > 0 {
		summary = appendDot(summary, colored(fmt.Sprintf("%d to import", n), styles.Accent))
	}
	if n := initProviderErrors(c.Providers); n > 0 {
		summary = appendDot(summary, styles.ErrorStyle.Render(fmt.Sprintf("%d provider(s) failed to install", n)))
	}

	detail := initDetail(c.Providers, c.Variables, c.Outputs)
	if len(c.IdentityTokens) > 0 {
		detail = append(detail, section("identity tokens"))
		for _, tok := range c.IdentityTokens {
			row := "  " + bold(tok.Label, styles.Accent)
			if len(tok.Audience) > 0 {
				row += dot() + muted("audience "+strings.Join(tok.Audience, ", "))
			}
			detail = append(detail, row)
		}
	}
	if len(c.Imports) > 0 {
		detail = append(detail, section("imports"))
		for _, im := range c.Imports {
			note := "id=" + im.ID
			if im.ID == "" {
				note = "identity"
			}
			detail = append(detail, "  "+addr(im.To)+dot()+colored(note, styles.Accent))
		}
	}
	var notes []string
	if c.ModulesInstalled {
		notes = append(notes, "modules installed")
	}
	if lf := c.LockFile; lf != nil && lf.Status != "" {
		notes = append(notes, "lock file "+strings.ReplaceAll(lf.Status, "_", " "))
	}
	if len(notes) > 0 {
		detail = append(detail, muted(strings.Join(notes, " · ")))
	}
	if lf := c.LockFile; lf != nil && lf.Warning != "" {
		detail = append(detail, warningLines([]string{lf.Warning})...)
	}
	return lineWithDetail(msg, s, ss, summary, detail, width)
}

// initProviderErrors counts the providers init could not install.
func initProviderErrors(installed []initProviderView) int {
	n := 0
	for _, p := range installed {
		if p.Error != "" {
			n++
		}
	}
	return n
}

// initCountParts renders the "N provider(s) · N variable(s) · N output(s)" tally,
// omitting empty buckets; returns "" when everything is zero.
func initCountParts(nProviders, nVars, nOutputs int) string {
	var parts []string
	if nProviders > 0 {
		parts = append(parts, fmt.Sprintf("%d provider(s)", nProviders))
	}
	if nVars > 0 {
		parts = append(parts, fmt.Sprintf("%d variable(s)", nVars))
	}
	if nOutputs > 0 {
		parts = append(parts, fmt.Sprintf("%d output(s)", nOutputs))
	}
	return strings.Join(parts, " · ")
}

// providerForDisplay is a provider address as OpenTofu prints it: the default
// registry's host left off (registry.opentofu.org/hashicorp/random is
// hashicorp/random), any other host kept.
func providerForDisplay(fqn string) string {
	return strings.TrimPrefix(fqn, "registry.opentofu.org/")
}

// initDetail renders init's expanded provider/variable/output sections. Each
// provider carries the constraints it was selected under ("unpinned" when nothing
// pins it) and the version init installed — or why it failed.
func initDetail(providers []initProviderView, vars []initVariableView, outs []initOutputView) []string {
	var detail []string
	if len(providers) > 0 {
		detail = append(detail, section("providers"))
		for _, p := range providers {
			row := "  " + addr(providerForDisplay(p.Provider))
			if p.Constraints != "" {
				row += muted("  " + p.Constraints)
			} else {
				row += " " + muted("unpinned")
			}
			switch {
			case p.Error != "":
				row += " " + message(styles.ErrorStyle, p.Error)
			case p.Version != "":
				row += muted(" → ") + colored("v"+p.Version, styles.Success)
			}
			detail = append(detail, row)
		}
	}
	if len(vars) > 0 {
		detail = append(detail, section("variables"))
		for _, v := range vars {
			row := "  " + addr(v.Name)
			if v.Type != "" {
				row += muted("  " + v.Type)
			}
			if v.Required {
				row += muted("  required")
			}
			if v.Sensitive {
				row += " " + styles.WarningStyle.Render("sensitive")
			}
			if v.Ephemeral {
				row += " " + styles.WarningStyle.Render("ephemeral")
			}
			detail = append(detail, row)
		}
	}
	if len(outs) > 0 {
		detail = append(detail, section("outputs"))
		for _, o := range outs {
			row := "  " + addr(o.Name)
			if o.Sensitive {
				row += " " + styles.WarningStyle.Render("sensitive")
			}
			detail = append(detail, row)
		}
	}
	return detail
}

// appendDot joins a trailing segment onto a summary with the " · " separator,
// or returns the segment alone when the summary is still empty (so a line never
// opens with a stray separator).
func appendDot(summary, add string) string {
	if summary == "" {
		return add
	}
	return summary + dot() + add
}

// firstLine returns the first non-empty line of markdown, stripped of any leading
// '#'/spaces (so a "# Title" heading reads as "Title"), truncated for the timeline.
func firstLine(md string) string {
	for _, ln := range strings.Split(md, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		return truncateStr(strings.TrimSpace(strings.TrimLeft(t, "# ")), 80)
	}
	return ""
}

func lineCount(s string) int {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// --- action symbol / theme color mapping ------------------------------------

// planAction maps a plan document change's actions — OpenTofu's json-format list,
// ["create"], ["delete","create"], … — to a human label, a theme color, and the glyph
// `tofu plan` prints for it (DiffActionSymbol in OpenTofu's jsonformat renderers):
//
//   - create            -/+  delete then create (the default replace)
//     ~  update            +/-  create then delete (create_before_destroy)
//   - delete            ./+  forget then create (a replace under destroy = false)
//     <= read              .    forget
//
// A no-op has no glyph, as in `tofu plan`. The colors are the CLI theme's own, so
// /theme keeps owning the look.
func planAction(actions []string) (label string, c color.Color, glyph string) {
	switch strings.Join(actions, ",") {
	case "create":
		return "create", styles.Success, "+"
	case "update":
		return "update", styles.Accent, "~"
	case "delete":
		return "destroy", styles.Error, "-"
	case "delete,create":
		return "replace", styles.Warning, "-/+"
	case "create,delete":
		return "replace", styles.Warning, "+/-"
	case "forget,create":
		return "replace", styles.Warning, "./+"
	case "read":
		return "read", styles.Accent, "<="
	case "forget":
		return "forget", styles.Highlight, "."
	case "no-op":
		return "no-op", styles.Highlight, ""
	default:
		return "change", styles.Accent, "?"
	}
}

// warningLines renders a result's non-fatal diagnostics as ⚠-prefixed detail rows.
// Every turf tool that reports warnings reports them the same way, so the shape is
// shared rather than repeated per renderer.
func warning(text string) string {
	return styles.WarningStyle.Render("⚠ ") + message(styles.WarningStyle, text)
}

func warningLines(warnings []string) []string {
	lines := make([]string, 0, len(warnings))
	for _, w := range warnings {
		lines = append(lines, warning(w))
	}
	return lines
}

func jsonEqual(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ab) == string(bb)
}
