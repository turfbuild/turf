package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/docker/docker-agent/pkg/tools"
	"github.com/docker/docker-agent/pkg/tui/animation"
	"github.com/docker/docker-agent/pkg/tui/service"
	"github.com/docker/docker-agent/pkg/tui/styles"
	"github.com/docker/docker-agent/pkg/tui/types"
)

var (
	ansiRE  = regexp.MustCompile("\x1b\\[[0-9;]*m")
	spaceRE = regexp.MustCompile(`[ \t]+`)
)

// plainNorm strips ANSI styling and collapses runs of spaces/tabs so tests can assert on
// rendered structure without depending on exact =-alignment padding or the ANSI resets
// that sit between adjacent styled runs.
func plainNorm(s string) string {
	return spaceRE.ReplaceAllString(ansiRE.ReplaceAllString(s, ""), " ")
}

// shownState / hiddenState drive the two detail levels. StaticSessionState pins
// HideToolResults() to false (detailed); we embed+override for the compact case.
type hiddenState struct{ service.StaticSessionState }

func (hiddenState) HideToolResults() bool { return true }

func renderFor(name, content string, ss service.SessionStateReader) string {
	return renderWithArgs(name, content, "", ss, 1)
}

func renderWithArgs(name, content, argsJSON string, ss service.SessionStateReader, height int) string {
	return renderAtWidth(name, content, argsJSON, ss, 120, height)
}

// renderAtWidth is renderWithArgs in a terminal width columns wide.
func renderAtWidth(name, content, argsJSON string, ss service.SessionStateReader, width, height int) string {
	msg := &types.Message{
		Content:        content,
		ToolStatus:     types.ToolStatusCompleted,
		ToolCall:       tools.ToolCall{Function: tools.FunctionCall{Name: name, Arguments: argsJSON}},
		ToolDefinition: tools.Tool{Name: name},
	}
	b := turfToolRenderers()[name](animation.NewRuntime(), msg, ss)
	b.SetSize(width, height)
	return b.View()
}

// renderErr renders a failed tool call: ToolStatusError with the framework's error
// text in Content, exactly as cagent delivers a tool error to the renderer.
func renderErr(name, content string, ss service.SessionStateReader) string {
	return renderErrArgs(name, content, "", ss)
}

// renderErrArgs is renderErr with request arguments (the JSON cagent puts in
// ToolCall.Function.Arguments), so tests can exercise the request-target context the
// error line leads with.
func renderErrArgs(name, content, argsJSON string, ss service.SessionStateReader) string {
	msg := &types.Message{
		Content:        content,
		ToolStatus:     types.ToolStatusError,
		ToolCall:       tools.ToolCall{Function: tools.FunctionCall{Name: name, Arguments: argsJSON}},
		ToolDefinition: tools.Tool{Name: name},
	}
	b := turfToolRenderers()[name](animation.NewRuntime(), msg, ss)
	b.SetSize(120, 10)
	return b.View()
}

func TestSkill_LoadedLineNotBody(t *testing.T) {
	const body = "# Deploying with Turf\n\nWorkspace lifecycle, provider load...\nmore guidance\n"
	out := renderFor("turf_skill_deployment", body, hiddenState{})
	if !strings.Contains(out, "Deployment Skill") || !strings.Contains(out, "loaded") {
		t.Fatalf("skill summary wrong: %q", out)
	}
	// The line count rides inline on the compact summary (not just the unfold).
	if !strings.Contains(out, "(4 lines)") {
		t.Fatalf("compact skill should show inline line count: %q", out)
	}
	if strings.Contains(out, "Workspace lifecycle") {
		t.Fatalf("compact skill should not dump the guide body: %q", out)
	}

	// Expanded stays a single line: same title + load status + size, and never the
	// guide title or body — the skill renderer emits no Ctrl+O detail block.
	det := renderFor("turf_skill_deployment", body, service.StaticSessionState{})
	if !strings.Contains(det, "Deployment Skill") || !strings.Contains(det, "loaded") || !strings.Contains(det, "(4 lines)") {
		t.Fatalf("expanded skill summary wrong: %q", det)
	}
	if strings.Contains(det, "Deploying with Turf") {
		t.Fatalf("expanded skill should not add the guide title: %q", det)
	}
	if strings.Contains(det, "more guidance") {
		t.Fatalf("expanded skill should not dump the guide body: %q", det)
	}
	if strings.Contains(strings.TrimRight(det, "\n"), "\n") {
		t.Fatalf("expanded skill should be a single line: %q", det)
	}
}

func TestRenderers_BadJSONFallsBack(t *testing.T) {
	for name := range turfToolRenderers() {
		out := renderFor(name, "not json", service.StaticSessionState{})
		if strings.TrimSpace(out) == "" {
			t.Fatalf("%s produced empty output on bad JSON", name)
		}
	}
}

// TestEveryRendererLeadsWithTitle locks in the "English-readable tool name is
// consistently displayed" invariant: every renderer's output leads with the
// friendly turfToolInfo title, resolved the same way the /tools dialog resolves it.
func TestEveryRendererLeadsWithTitle(t *testing.T) {
	for name := range turfToolRenderers() {
		want := turfToolTitle(strings.TrimPrefix(name, appName+"_"))
		out := renderFor(name, "{}", service.StaticSessionState{})
		if !strings.Contains(out, want) {
			t.Errorf("%s should lead with title %q: %q", name, want, out)
		}
	}
}

// TestEveryTurfToolHasRenderer guards coverage: every turf tool declared in
// turfToolInfo (the /tools-dialog source of truth) must have a custom renderer, so
// no tool silently falls back to a raw JSON dump. A new server tool added to
// turfToolInfo without a renderer fails here.
func TestEveryTurfToolHasRenderer(t *testing.T) {
	renderers := turfToolRenderers()
	for bare := range turfToolInfo {
		name := appName + "_" + bare
		if _, ok := renderers[name]; !ok {
			t.Errorf("turf tool %q has a title but no renderer", name)
		}
	}
}

// TestErrorLine_CompactTruncatedExpandedMultiline locks in the fix and its detail
// toggle: a failed tool call surfaces the framework's error text (msg.Content) instead
// of a bare title, wrapping across lines when expanded and truncating to one line
// (with an ellipsis) when compact.
func TestErrorLine_CompactTruncatedExpandedMultiline(t *testing.T) {
	const tail = "ZZZ_TAIL_TOKEN"
	errText := "Cannot invoke action: configuration has unresolved references. " +
		strings.Repeat("filler word ", 15) + tail
	title := turfToolTitle("invoke")

	// Expanded (turf default): leads with the title, wraps across lines, full text.
	shown := renderErr("turf_invoke", errText, service.StaticSessionState{})
	if !strings.Contains(shown, title) {
		t.Fatalf("errored line should lead with title %q: %q", title, shown)
	}
	if !strings.Contains(strings.TrimRight(shown, " \n"), "\n") {
		t.Fatalf("expanded error should wrap across multiple lines: %q", shown)
	}
	if !strings.Contains(plainNorm(shown), tail) {
		t.Fatalf("expanded error should show the full text incl. tail: %q", shown)
	}

	// Compact (Ctrl+O): single line, truncated before the tail, ellipsis shown.
	compact := renderErr("turf_invoke", errText, hiddenState{})
	if !strings.Contains(compact, title) {
		t.Fatalf("compact errored line should lead with title %q: %q", title, compact)
	}
	if strings.Contains(strings.TrimRight(compact, " \n"), "\n") {
		t.Fatalf("compact error should be a single line: %q", compact)
	}
	if strings.Contains(compact, tail) {
		t.Fatalf("compact error should be truncated before the tail: %q", compact)
	}
	if !strings.Contains(compact, "…") {
		t.Fatalf("compact truncation should show an ellipsis: %q", compact)
	}
}

// TestErrorLine_EmptyContentFallsBackToFailed preserves prior behavior when the
// framework reports a failure with no text: the line still reads "failed".
func TestErrorLine_EmptyContentFallsBackToFailed(t *testing.T) {
	out := renderErr("turf_skill_deployment", "", service.StaticSessionState{})
	if !strings.Contains(out, "failed") {
		t.Fatalf("empty-content error should render \"failed\": %q", out)
	}
}

// TestErrorLine_ShowsRequestTarget locks in the request-context fix: a failed call leads
// with the target it acted on (resolved from the tool-call args), in both the expanded
// and the compact one-line form, so the error is as scannable as a success line.
func TestErrorLine_ShowsRequestTarget(t *testing.T) {
	const addr = "kubernetes_deployment_v1.web"
	errText := "Cannot taint: the workspace is held by convergence p-1"
	args := `{"addrs":["` + addr + `"],"workspace_alias":"k8s"}`

	shown := renderErrArgs("turf_taint", errText, args, service.StaticSessionState{})
	if !strings.Contains(plainNorm(shown), addr) {
		t.Fatalf("expanded error should lead with the request target %q: %q", addr, shown)
	}

	compact := renderErrArgs("turf_taint", errText, args, hiddenState{})
	if !strings.Contains(plainNorm(compact), addr) {
		t.Fatalf("compact error should keep the request target %q visible: %q", addr, compact)
	}
	if strings.Contains(strings.TrimRight(compact, " \n"), "\n") {
		t.Fatalf("compact error should stay a single line: %q", compact)
	}
}

// TestErrorTarget_FallsBackToWorkspaceAlias covers the universal fallback: a tool with no
// specific target arg (up) still surfaces the workspace alias on failure.
func TestErrorTarget_FallsBackToWorkspaceAlias(t *testing.T) {
	// The error text deliberately omits the alias, so a passing test proves the target
	// prefix (not the message) carries it.
	out := renderErrArgs("turf_up", "the workspace is held by another convergence",
		`{"workspace_alias":"prod-db"}`, service.StaticSessionState{})
	if !strings.Contains(plainNorm(out), "prod-db") {
		t.Fatalf("up error should surface the workspace alias: %q", out)
	}
}

// TestEveryRendererReportsErrors guards that the fallback swap reached every renderer
// (including the two skill renderers that don't parse JSON): a failed call always
// surfaces the framework's error text, never a silent bare title.
func TestEveryRendererReportsErrors(t *testing.T) {
	const errText = "boom: something went wrong"
	for name := range turfToolRenderers() {
		out := renderErr(name, errText, service.StaticSessionState{})
		if !strings.Contains(out, errText) {
			t.Errorf("%s should surface the framework error text: %q", name, out)
		}
	}
}

// TestThink_SuppressesThoughtBody locks in the think override: cagent's built-in
// think view dumps the entire running thought log ("Thoughts:\n…"); turf's renderer
// collapses every call to a quiet "Think" line and never echoes the log, in both the
// compact and expanded (Ctrl+O) detail levels. A framework error is still surfaced.
func TestThink_SuppressesThoughtBody(t *testing.T) {
	const content = "Thoughts:\nfirst secret thought\nsecond verbose thought"
	renderThinkFor := func(ss service.SessionStateReader) string {
		msg := &types.Message{
			Content:        content,
			ToolStatus:     types.ToolStatusCompleted,
			ToolCall:       tools.ToolCall{Function: tools.FunctionCall{Name: "think"}},
			ToolDefinition: tools.Tool{Name: "think"},
		}
		b := builtinToolRenderers()["think"](animation.NewRuntime(), msg, ss)
		b.SetSize(120, 10)
		return b.View()
	}

	for _, ss := range []service.SessionStateReader{service.StaticSessionState{}, hiddenState{}} {
		out := renderThinkFor(ss)
		if !strings.Contains(out, "Think") {
			t.Fatalf("think line should show the Think label: %q", out)
		}
		for _, leaked := range []string{"Thoughts", "secret thought", "verbose thought"} {
			if strings.Contains(out, leaked) {
				t.Fatalf("think renderer leaked the thought body %q: %q", leaked, out)
			}
		}
		if strings.Contains(strings.TrimRight(out, " \n"), "\n") {
			t.Fatalf("suppressed think line should be a single line: %q", out)
		}
	}

	// A framework error is terse and diagnostic, so it is still surfaced.
	errMsg := &types.Message{
		Content:        "boom: think failed",
		ToolStatus:     types.ToolStatusError,
		ToolCall:       tools.ToolCall{Function: tools.FunctionCall{Name: "think"}},
		ToolDefinition: tools.Tool{Name: "think"},
	}
	b := builtinToolRenderers()["think"](animation.NewRuntime(), errMsg, service.StaticSessionState{})
	b.SetSize(120, 10)
	if out := b.View(); !strings.Contains(out, "boom: think failed") {
		t.Fatalf("think renderer should surface a framework error: %q", out)
	}
}

// TestRenderValueNesting exercises the shared value renderer directly: nested maps and
// lists expand across =-aligned lines, short scalar lists stay inline, sentinels are
// masked, and no raw JSON leaks — the behavior every kv-based block now inherits.
func TestRenderValueNesting(t *testing.T) {
	m := map[string]any{
		"bucket": "mint-hyena",
		"tags":   map[string]any{"env": "prod", "team": "infra"},
		"ports":  []any{float64(80), float64(443)},
		"arn":    "__cty_unknown__",
		"pw":     "__cty_sensitive__",
		"empty":  map[string]any{},
		"rules":  []any{map[string]any{"id": "r1"}},
	}
	out := plainNorm(strings.Join(kvLines(m, "", 0), "\n"))
	for _, want := range []string{
		`bucket = "mint-hyena"`,
		"tags = {",
		`env = "prod"`,
		`team = "infra"`,
		"ports = [80, 443]", // short scalar list stays inline
		"empty = {}",
		"rules = [", // list holding a map expands
		`id = "r1"`,
		"(known after apply)",
		"(sensitive value)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("nesting missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `{"`) || strings.Contains(out, "[{") {
		t.Fatalf("nesting leaked raw JSON:\n%s", out)
	}
	if strings.Contains(out, "__cty_") {
		t.Fatalf("nesting leaked sentinel:\n%s", out)
	}
}

// TestAttrDiff_MarkersPropagate confirms a create/destroy marks every line (+/-) — not
// just the top-level attr — and that top-level keys are =-aligned, matching tofu plan.
func TestAttrDiff_MarkersPropagate(t *testing.T) {
	after := map[string]any{"id": "x", "tags": map[string]any{"env": "prod"}}
	create := plainNorm(strings.Join(attrDiff(nil, after, nil, nil, ""), "\n"))
	for _, want := range []string{"+ id", "+ tags = {", `+ env = "prod"`} { // nested line carries +
		if !strings.Contains(create, want) {
			t.Fatalf("create diff missing marker %q:\n%s", want, create)
		}
	}

	before := map[string]any{"tags": map[string]any{"env": "prod"}}
	destroy := plainNorm(strings.Join(attrDiff(before, nil, nil, nil, ""), "\n"))
	for _, want := range []string{"- tags = {", `- env = "prod"`} {
		if !strings.Contains(destroy, want) {
			t.Fatalf("destroy diff missing marker %q:\n%s", want, destroy)
		}
	}

	// A scalar change stays inline as old → new (no expansion).
	chg := plainNorm(strings.Join(attrDiff(
		map[string]any{"n": float64(1)}, map[string]any{"n": float64(2)}, nil, nil, ""), "\n"))
	if !strings.Contains(chg, "~ n = 1 → 2") {
		t.Fatalf("scalar change should be inline old → new: %q", chg)
	}
}

// --- sensitivity masks -------------------------------------------------------
//
// The turf server returns OpenTofu's before_sensitive/after_sensitive/sensitive_values
// masks alongside the values, and can be asked (show_sensitive) to put the real secret
// on the wire. These tests pin the property that matters: whatever arrives, no turf
// renderer paints a secret into the timeline.

// secretAbsent mirrors the server's own e2e helper — a redacted attribute is worthless
// if the same value rides along somewhere else in the same line.
func secretAbsent(t *testing.T, out, secret, what string) {
	t.Helper()
	if strings.Contains(out, secret) {
		t.Fatalf("%s leaked the secret %q:\n%s", what, secret, out)
	}
}

// TestAttrDiff_MaskRedactsRevealedValues: with show_sensitive the values arrive in the
// clear, so the mask is the only thing standing between the secret and the screen. It
// has to hold at every shape a mask can take — a scalar attr, a key inside a nested
// object, a list element — and on every diff branch.
func TestAttrDiff_MaskRedactsRevealedValues(t *testing.T) {
	const secret = "hunter2"
	vals := map[string]any{
		"id":      "x",
		"pw":      secret,
		"keepers": map[string]any{"env": "prod", "token": secret},
		"certs":   []any{"public", secret},
	}
	// The OTF shape: true at a sensitive node, non-sensitive entries omitted, lists
	// positional with null where nothing is sensitive.
	mask := map[string]any{
		"pw":      true,
		"keepers": map[string]any{"token": true},
		"certs":   []any{nil, true},
	}

	create := plainNorm(strings.Join(attrDiff(nil, vals, nil, mask, ""), "\n"))
	secretAbsent(t, create, secret, "create diff")
	for _, want := range []string{"+ pw = (sensitive value)", "+ token = (sensitive value)", `+ env = "prod"`} {
		if !strings.Contains(create, want) {
			t.Fatalf("create diff missing %q:\n%s", want, create)
		}
	}

	destroy := plainNorm(strings.Join(attrDiff(vals, nil, mask, nil, ""), "\n"))
	secretAbsent(t, destroy, secret, "destroy diff")
	if !strings.Contains(destroy, "- pw = (sensitive value)") {
		t.Fatalf("destroy diff missing masked scalar:\n%s", destroy)
	}

	// Sensitivity newly applied to an attribute that was in the clear: the row says so,
	// and prints neither side.
	added := plainNorm(strings.Join(attrDiff(
		map[string]any{"pw": "old"}, map[string]any{"pw": secret},
		nil, map[string]any{"pw": true}, ""), "\n"))
	secretAbsent(t, added, secret, "newly-sensitive diff")
	secretAbsent(t, added, "old", "newly-sensitive diff")
	if want := "~ pw = (sensitive value) # will be marked as sensitive"; added != want {
		t.Fatalf("newly-sensitive attr reads %q; want %q", added, want)
	}

	// A changed collection expands the new value, and the mask still bites inside it.
	coll := plainNorm(strings.Join(attrDiff(
		map[string]any{"keepers": map[string]any{"token": "before"}},
		map[string]any{"keepers": map[string]any{"token": secret}},
		map[string]any{"keepers": map[string]any{"token": true}},
		map[string]any{"keepers": map[string]any{"token": true}}, ""), "\n"))
	secretAbsent(t, coll, secret, "collection diff")
}

// TestMasks_WholeValueSensitive: OpenTofu writes a bare `true` when a whole value is
// marked. Every attribute beneath it must collapse, in a diff and in a plain view.
func TestMasks_WholeValueSensitive(t *testing.T) {
	const secret = "hunter2"
	vals := map[string]any{"user": "root", "pass": secret, "nested": map[string]any{"k": secret}}

	create := plainNorm(strings.Join(attrDiff(nil, vals, nil, true, ""), "\n"))
	secretAbsent(t, create, secret, "whole-value create")
	secretAbsent(t, create, "root", "whole-value create")
	if !strings.Contains(create, "+ pass = (sensitive value)") {
		t.Fatalf("whole-value mask should mask each attribute:\n%s", create)
	}

	update := plainNorm(strings.Join(attrDiff(
		map[string]any{"pass": "old-" + secret}, map[string]any{"pass": secret}, true, true, ""), "\n"))
	secretAbsent(t, update, secret, "whole-value update")
	if !strings.Contains(update, "~ pass = (sensitive value) → (sensitive value)") {
		t.Fatalf("whole-value update should read (sensitive value) → (sensitive value):\n%s", update)
	}

	plain := plainNorm(strings.Join(kvLinesMasked(vals, true, "", 0), "\n"))
	secretAbsent(t, plain, secret, "whole-value kvLinesMasked")
	secretAbsent(t, plain, "root", "whole-value kvLinesMasked")
}

// TestAttrDiff_MaskedChange covers the two halves of an unprintable change: redacted,
// the sentinel is identical on both sides and there is nothing to report; revealed, the
// renderer can prove it moved and says so without printing either half.
func TestAttrDiff_MaskedChange(t *testing.T) {
	mask := map[string]any{"pw": true}

	// Redacted (the default): both sides are the same sentinel, so the row drops out —
	// unchanged from before masks existed. The renderer genuinely cannot tell.
	hidden := plainNorm(strings.Join(attrDiff(
		map[string]any{"n": float64(1), "pw": "__cty_sensitive__"},
		map[string]any{"n": float64(2), "pw": "__cty_sensitive__"},
		mask, mask, ""), "\n"))
	if strings.Contains(hidden, "pw") {
		t.Fatalf("an indistinguishable sensitive attr should not render a row: %q", hidden)
	}
	if !strings.Contains(hidden, "~ n = 1 → 2") {
		t.Fatalf("the ordinary attr should still diff: %q", hidden)
	}

	// Revealed: two different plaintexts, so the change is real. Same shape as any
	// other scalar change, both halves masked.
	shown := plainNorm(strings.Join(attrDiff(
		map[string]any{"pw": "old-secret"},
		map[string]any{"pw": "new-secret"},
		mask, mask, ""), "\n"))
	secretAbsent(t, shown, "old-secret", "masked change")
	secretAbsent(t, shown, "new-secret", "masked change")
	if !strings.Contains(shown, "~ pw = (sensitive value) → (sensitive value)") {
		t.Fatalf("a proven change to an unprintable value should read (sensitive value) → (sensitive value): %q", shown)
	}

	// A revealed *collection* takes the same shape rather than expanding and losing
	// the arrow.
	coll := plainNorm(strings.Join(attrDiff(
		map[string]any{"pw": map[string]any{"k": "old-secret"}},
		map[string]any{"pw": map[string]any{"k": "new-secret"}},
		mask, mask, ""), "\n"))
	secretAbsent(t, coll, "old-secret", "masked collection change")
	if !strings.Contains(coll, "~ pw = (sensitive value) → (sensitive value)") {
		t.Fatalf("a masked collection change should take the same shape: %q", coll)
	}
}

// oneLine is rendered output with its styling gone and every run of space, line breaks
// included, a single one.
// oneLine is a rendering without its line breaks, those a message is hung at included.
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(plainNorm(s), "│ ", "")), " ")
}

// TestShow_SensitivityChanges: a change of what is sensitive reads as one placeholder and
// a note, never a value from either side, whether the document says what moves or its
// masks alone do, and whether both sides are withheld, one is, or none (show_sensitive).
func TestShow_SensitivityChanges(t *testing.T) {
	const w = `"__cty_sensitive__"`
	cases := []struct {
		name, change string
		// want is the change's rows below its header, one string a line.
		want    []string
		compact string
	}{
		{"becomes sensitive", `"before": {"pw": ` + w + `, "n": 1}, "after": {"pw": ` + w + `, "n": 1}, "before_sensitive": {}, "after_sensitive": {"pw": true},
			"sensitivity_changes": [{"path": ["pw"], "will_be_sensitive": true, "value_unchanged": true}], "sensitivity_only": true`,
			[]string{"~ pw = (sensitive value) # will be marked as sensitive; its value is unchanged"}, "~1 · 1 sensitivity only"},
		{"stops being sensitive", `"before": {"pw": ` + w + `}, "after": {"pw": ` + w + `}, "before_sensitive": {"pw": true}, "after_sensitive": {},
			"sensitivity_changes": [{"path": ["pw"], "will_be_sensitive": false, "value_unchanged": true}], "sensitivity_only": true`,
			[]string{"~ pw = (sensitive value) # will no longer be marked as sensitive; its value is unchanged"}, "~1 · 1 sensitivity only"},
		{"becomes sensitive with a new value, beside an ordinary change", `"before": {"pw": ` + w + `, "n": 1}, "after": {"pw": ` + w + `, "n": 2},
			"before_sensitive": {}, "after_sensitive": {"pw": true},
			"sensitivity_changes": [{"path": ["pw"], "will_be_sensitive": true, "value_unchanged": false}]`,
			[]string{"~ n = 1 → 2", "~ pw = (sensitive value) # will be marked as sensitive"}, "~1"},
		{"a key of a map", `"before": {"tags": {"a": "plain", "k": ` + w + `}}, "after": {"tags": {"a": "plain", "k": ` + w + `}},
			"before_sensitive": {}, "after_sensitive": {"tags": {"k": true}},
			"sensitivity_changes": [{"path": ["tags", "k"], "will_be_sensitive": true, "value_unchanged": true}], "sensitivity_only": true`,
			[]string{"~ tags.k = (sensitive value) # will be marked as sensitive; its value is unchanged"}, "~1 · 1 sensitivity only"},
		{"the whole object", `"before": ` + w + `, "after": ` + w + `, "before_sensitive": false, "after_sensitive": true,
			"sensitivity_changes": [{"path": [], "will_be_sensitive": true, "value_unchanged": true}], "sensitivity_only": true`,
			[]string{"~ (sensitive value) # will be marked as sensitive; its value is unchanged"}, "~1 · 1 sensitivity only"},

		{"one side withheld: becomes sensitive", `"before": {"pw": "hunter2"}, "after": {"pw": ` + w + `}, "before_sensitive": {}, "after_sensitive": {"pw": true}`,
			[]string{"~ pw = (sensitive value) # will be marked as sensitive"}, "~1"},
		{"one side withheld: stops being sensitive", `"before": {"pw": ` + w + `}, "after": {"pw": "hunter2"}, "before_sensitive": {"pw": true}, "after_sensitive": {}`,
			[]string{"~ pw = (sensitive value) # will no longer be marked as sensitive"}, "~1"},
		{"one side withheld: a key of a map that changes too", `"before": {"tags": {"a": "x", "k": ` + w + `}}, "after": {"tags": {"a": "y", "k": "hunter2"}},
			"before_sensitive": {"tags": {"k": true}}, "after_sensitive": {}`,
			[]string{"~ tags = {", `a = "y"`, "k = (sensitive value)", "}", "~ tags.k = (sensitive value) # will no longer be marked as sensitive"}, "~1"},

		{"both sides withheld, no account: a map no longer marked", `"before": {"tags": {"k": ` + w + `}}, "after": {"tags": {"k": ` + w + `}}, "before_sensitive": {"tags": true}, "after_sensitive": {}`,
			[]string{"~ tags = (sensitive value) # will no longer be marked as sensitive"}, "~1"},
		{"in the clear: becomes sensitive", `"before": {"pw": "hunter2"}, "after": {"pw": "hunter2"}, "before_sensitive": {}, "after_sensitive": {"pw": true}`,
			[]string{"~ pw = (sensitive value) # will be marked as sensitive; its value is unchanged"}, "~1 · 1 sensitivity only"},
		{"in the clear: a value not known until apply", `"before": {"pw": "hunter2"}, "after": {}, "after_unknown": {"pw": true}, "before_sensitive": {}, "after_sensitive": {"pw": true}`,
			[]string{"~ pw = (sensitive value) → (sensitive value)"}, "~1"},
		{"in the clear: a map marked whole where one key was", `"before": {"tags": {"a": "hunter2", "k": "hunter2"}}, "after": {"tags": {"a": "hunter2", "k": "hunter2"}},
			"before_sensitive": {"tags": {"k": true}}, "after_sensitive": {"tags": true}`,
			[]string{"~ tags = (sensitive value) # will be marked as sensitive; its value is unchanged"}, "~1 · 1 sensitivity only"},
		{"in the clear: a list that lost an element and its marks", `"before": {"args": ["x", "hunter2"]}, "after": {"args": ["hunter2"]},
			"before_sensitive": {"args": [false, true]}, "after_sensitive": {}`,
			[]string{"~ args = [(sensitive value)]", "~ args[*] = (sensitive value) # will no longer be marked as sensitive"}, "~1"},
		{"in the clear: one more block, no longer marked", `"before": {"user": [{"name": "ann", "pw": "hunter2"}]}, "after": {"user": [{"name": "bob", "pw": "x"}, {"name": "ann", "pw": "hunter2"}]},
			"before_sensitive": {"user": [{"pw": true}]}, "after_sensitive": {"user": [{}, {}]}`,
			[]string{"~ user = [", "{", `name = "bob"`, "pw = (sensitive value)", "},", "{", `name = "ann"`, "pw = (sensitive value)", "},", "]",
				"~ user[*] = (sensitive value) # will no longer be marked as sensitive"}, "~1"},
		{"in the clear: a map that becomes a string", `"before": {"v": {"k": "hunter2"}}, "after": {"v": "hunter2"}, "before_sensitive": {"v": {"k": true}}, "after_sensitive": {}`,
			[]string{"~ v = (sensitive value) # will no longer be marked as sensitive"}, "~1"},
		{"in the clear: a map marked in part that becomes a string marked whole", `"before": {"v": {"k": "hunter2"}}, "after": {"v": "hunter2"}, "before_sensitive": {"v": {"k": true}}, "after_sensitive": {"v": true}`,
			[]string{"~ v = (sensitive value) → (sensitive value)"}, "~1"},
		{"in the clear: two shapes, each marked in part", `"before": {"v": {"k": "hunter2"}}, "after": {"v": ["hunter2", "x"]}, "before_sensitive": {"v": {"k": true}}, "after_sensitive": {"v": [false, true]}`,
			[]string{"~ v = (sensitive value) → (sensitive value)"}, "~1"},
		{"in the clear: the same marks, the plain element changed", `"before": {"args": ["small", "hunter2"]}, "after": {"args": ["large", "hunter2"]}, "before_sensitive": {"args": [false, true]}, "after_sensitive": {"args": [false, true]}`,
			[]string{`~ args = ["large", (sensitive value)]`}, "~1"},
		{"in the clear: an element added beside a sensitive one", `"before": {"env": [{"name": "A", "value": "plainA"}, {"name": "P", "value": "hunter2"}]}, "after": {"env": [{"name": "A", "value": "plainA"}, {"name": "B", "value": "plainB"}, {"name": "P", "value": "hunter2"}]},
			"before_sensitive": {"env": [{}, {"value": true}]}, "after_sensitive": {"env": [{}, {}, {"value": true}]}`,
			[]string{"~ env = [", "{", `name = "A"`, `value = "plainA"`, "},", "{", `name = "B"`, `value = "plainB"`, "},", "{", `name = "P"`, "value = (sensitive value)", "},", "]"}, "~1"},
		{"in the clear: an element removed beside a sensitive one", `"before": {"args": ["x", "y", "hunter2"]}, "after": {"args": ["x", "hunter2"]}, "before_sensitive": {"args": [false, false, true]}, "after_sensitive": {"args": [false, true]}`,
			[]string{`~ args = ["x", (sensitive value)]`}, "~1"},
		{"in the clear: the sensitive element in another place", `"before": {"args": ["hunter2", "b"]}, "after": {"args": ["c", "hunter2"]}, "before_sensitive": {"args": [true, false]}, "after_sensitive": {"args": [true, false]}`,
			[]string{"~ args = [(sensitive value), (sensitive value)]"}, "~1"},
		{"in the clear: a mark at another index of a list", `"before": {"args": ["hunter2", "x"]}, "after": {"args": ["hunter2", "y"]}, "before_sensitive": {"args": [true]}, "after_sensitive": {}`,
			[]string{`~ args = [(sensitive value), "y"]`, "~ args[0] = (sensitive value) # will no longer be marked as sensitive; its value is unchanged"}, "~1"},
		{"in the clear: a mark over no value", `"before": {"pw": null}, "after": {"pw": null}, "before_sensitive": {}, "after_sensitive": {"pw": true}`,
			[]string{"~ pw = (sensitive value) # will be marked as sensitive"}, "~1 · 1 sensitivity only"},
		{"in the clear, and the document says more than the mark changes", `"before": {"pw": "hunter2"}, "after": {"pw": "hunter2"}, "before_sensitive": {}, "after_sensitive": {"pw": true},
			"sensitivity_changes": [{"path": ["pw"], "will_be_sensitive": true, "value_unchanged": true}]`,
			[]string{"~ pw = (sensitive value) # will be marked as sensitive; its value is unchanged"}, "~1"},
		{"in the clear: the same marks, one more block", `"before": {"user": [{"name": "ann", "pw": "hunter2"}]}, "after": {"user": [{"name": "ann", "pw": "hunter2"}, {"name": "bob", "pw": "hunter2"}]},
			"before_sensitive": {"user": [{"pw": true}]}, "after_sensitive": {"user": [{"pw": true}, {"pw": true}]}`,
			[]string{"~ user = [", "{", `name = "ann"`, "pw = (sensitive value)", "},", "{", `name = "bob"`, "pw = (sensitive value)", "},", "]"}, "~1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := `{"planned_values": {}, "resource_changes": [{"address": "t.x", "change": {"actions": ["update"], ` + tc.change + `}}]}`
			shown := renderFor("turf_show", doc, service.StaticSessionState{})
			secretAbsent(t, shown, "hunter2", "show")
			norm := oneLine(shown)
			if want := oneLine("~ t.x " + strings.Join(tc.want, " ")); !strings.HasSuffix(norm, want) {
				t.Errorf("the change reads\n%s\nwant it to end\n%s", norm, want)
			}
			if compact := oneLine(renderFor("turf_show", doc, hiddenState{})); !strings.HasSuffix(compact, " · "+tc.compact) {
				t.Errorf("the line reads %q; want it to end %q", compact, tc.compact)
			}
		})
	}
}

// TestShow_SensitivityOfAnOutput: an output's row says it as an attribute's does.
func TestShow_SensitivityOfAnOutput(t *testing.T) {
	for name, change := range map[string]string{
		"with the server's account": `"before": "__cty_sensitive__", "after": "__cty_sensitive__", "before_sensitive": false, "after_sensitive": true,
			"sensitivity_changes": [{"path": [], "will_be_sensitive": true, "value_unchanged": true}], "sensitivity_only": true`,
		"in the clear": `"before": "hunter2", "after": "hunter2", "before_sensitive": false, "after_sensitive": true`,
	} {
		t.Run(name, func(t *testing.T) {
			shown := renderFor("turf_show", `{"planned_values": {}, "output_changes": {"conn": {"actions": ["update"], `+change+`}}}`, service.StaticSessionState{})
			secretAbsent(t, shown, "hunter2", "show")
			if want := "outputs: ~ conn = (sensitive value) # will be marked as sensitive; its value is unchanged"; !strings.HasSuffix(oneLine(shown), want) {
				t.Errorf("the outputs read %q; want them to end %q", oneLine(shown), want)
			}
		})
	}
}

// TestPlanTally_SensitivityOnly: the plan a run vends counts the same updates.
func TestPlanTally_SensitivityOnly(t *testing.T) {
	if got, want := plainNorm(planCountsTally(vendedPlanView{Change: 3, SensitivityOnly: 2})), "~3 · 2 sensitivity only"; got != want {
		t.Errorf("the tally reads %q; want %q", got, want)
	}
}

// TestKvLinesMasked_CollapsesSensitiveSubtrees is the plain-view half: a mask covering a
// whole map or list must stop the expansion entirely, not just redact the leaves.
func TestKvLinesMasked_CollapsesSensitiveSubtrees(t *testing.T) {
	const secret = "hunter2"
	m := map[string]any{
		"id":      "x",
		"config":  map[string]any{"user": "root", "pass": secret},
		"whole":   map[string]any{"a": secret, "b": secret},
		"ports":   []any{float64(80), secret},
		"nothing": "plain",
	}
	mask := map[string]any{
		"config": map[string]any{"pass": true},
		"whole":  true,
		"ports":  []any{nil, true},
	}
	out := plainNorm(strings.Join(kvLinesMasked(m, mask, "", 0), "\n"))
	secretAbsent(t, out, secret, "kvLinesMasked")
	for _, want := range []string{
		`id = "x"`,
		"config = {",
		`user = "root"`,
		"pass = (sensitive value)",
		"whole = (sensitive value)", // the whole subtree collapses; no brace, no keys
		"ports = [80, (sensitive value)]",
		`nothing = "plain"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("kvLinesMasked missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "whole = {") {
		t.Fatalf("a wholly-sensitive map must not expand:\n%s", out)
	}
}

// TestTurfToolTargetArgsMatchServerSchemas is the drift guard turfToolTargetArgs
// went without — and it is exactly the map that rotted when the server renamed
// turf_open/turf_delete's `name` argument to `workspace_name`. A stale
// entry here is silent: errorTarget simply finds nothing, and a failed tool call
// loses the lead context that tells the reader WHAT failed.
//
// It asserts every arg name is a real property of that tool's live input schema.
// The reverse direction is deliberately not asserted: a tool may take many args
// and the map names only the one that identifies the target.
//
// Note this guards REQUEST arguments only. The server publishes no result schema
// over MCP, so a renamed RESULT field stays unguarded — parseContent decodes it as
// a zero value and the line quietly degrades. The per-tool renderer tests, whose
// JSON literals are hand-written against the server's structs, are the only cover
// there.
func TestTurfToolTargetArgsMatchServerSchemas(t *testing.T) {
	byName := serverTools(t)

	for bare, args := range turfToolTargetArgs {
		name := "turf_" + bare
		tl, ok := byName[name]
		if !ok {
			t.Errorf("turfToolTargetArgs names %q, which is not a server tool (stale entry)", name)
			continue
		}
		props := schemaProperties(t, tl)
		if props == nil {
			t.Errorf("%s: could not read input schema properties", name)
			continue
		}
		for _, arg := range args {
			if _, ok := props[arg]; !ok {
				t.Errorf("%s: target arg %q is not in the server's input schema (renamed or removed) — known args: %s",
					name, arg, strings.Join(sortedKeys(props), ", "))
			}
		}
	}
}

// schemaProperties pulls the `properties` object out of a tool's JSON input schema.
// Tool.Parameters is an `any` holding whatever the MCP layer decoded, so this goes
// through JSON rather than guessing at a concrete Go type.
func schemaProperties(t *testing.T, tl tools.Tool) map[string]any {
	t.Helper()

	raw, err := json.Marshal(tl.Parameters)
	if err != nil {
		return nil
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	if json.Unmarshal(raw, &schema) != nil {
		return nil
	}
	return schema.Properties
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// --- convergence (up / destroy / refresh / import / invoke / apply / cancel) --
//
// The fixtures below are the v1 server's own results, recorded on the wire during the
// manual suite's smoke run (doof docs/development/testing/manual-mcp-e2e-suite.md,
// Run 1) against fixture `core`, paths shortened. Each tool's line is asserted in both
// detail levels.

// The plan-gate loop on fixture core, as the server returned it against a real engine
// (2026-11-01, turf-mcp-server v1.2.0-7-g6101c5e27d): a start verb stops at round
// 1's plan gate, plan plans the round and stops at its approval point, apply
// applies it and stops at the next round's gate or ends the convergence. The
// notes are the server's own guidance, verbatim.

// upAwaitingPlan is `up` stopping at round 1's plan gate: nothing planned yet.
const upAwaitingPlan = `{"convergence_id":"p-9bc1215f","workspace_alias":"default","kind":"up",
	"outcome":"awaiting_plan","round":1,"expires_at":"2026-11-02T07:31:34Z",
	"rounds":[{"round":1,"status":"awaiting_plan","planned":0,"deferred":0,"applied":0}],
	"note":"Round 1 waits at its plan gate: nothing is planned yet. Call plan with convergence_id p-9bc1215f to plan it (refresh false plans against the state as recorded; replace forces a replace of the addresses named — this round's options alone). The round plans the .tf files as they stand when plan is called; variable values, var files and overlays are the start verb's. To change those, or to start over, call up again, which supersedes this convergence; cancel ends it now.",
	"ended":false,"next":{"tool":"plan","args":{"convergence_id":"p-9bc1215f"}}}`

// planRound1 is `plan` planning round 1 and stopping at its approval point: four
// creates, one resource deferred to round 2 (it reads an id round 1 creates).
const planRound1 = `{"convergence_id":"p-9bc1215f","workspace_alias":"default","kind":"up",
	"outcome":"awaiting_approval","round":1,
	"plan":{"uri":"turf://workspaces/default/convergences/p-9bc1215f/rounds/1/plan",
		"digest":"sha256:88c4c6dea91a1c0bee8b04e9c7b74ec32c04a50d61d7bc75ef1bce2444b402d4",
		"add":4,"change":0,"destroy":0,"deferred":1,"outputs":3},
	"expires_at":"2026-11-02T07:31:41Z",
	"rounds":[{"round":1,"status":"awaiting_approval","approval":"asked","planned":5,"deferred":1,"applied":0}],
	"note":"Review the plan with show (plan.uri: OpenTofu's json-format plan, as ` + "`" + `tofu show -json` + "`" + ` prints it, redacted); hand it to a policy tool if you have one. To approve and apply it, call apply with convergence_id and plan.digest. To decline it, call apply with convergence_id and decline (and a reason): the convergence ends declined. To change course, edit the configuration and call up again, which supersedes this convergence; cancel ends it now.",
	"ended":false,"next":{"tool":"apply","args":{"convergence_id":"p-9bc1215f"}}}`

// applyRound1Gate is the apply of round 1: it applied four and stopped at round 2's
// plan gate.
const applyRound1Gate = `{"convergence_id":"p-9bc1215f","workspace_alias":"default","kind":"up",
	"outcome":"awaiting_plan","round":2,"expires_at":"2026-11-02T07:31:46Z",
	"rounds":[{"round":1,"status":"applied","approval":"asked","planned":5,"deferred":1,"applied":4},
		{"round":2,"status":"awaiting_plan","planned":0,"deferred":0,"applied":0}],
	"note":"Round 2 waits at its plan gate: nothing is planned yet. Call plan with convergence_id p-9bc1215f to plan it (refresh false plans against the state as recorded; replace forces a replace of the addresses named — this round's options alone). The round plans the .tf files as they stand when plan is called; variable values, var files and overlays are the start verb's. To change those, or to start over, call up again, which supersedes this convergence; cancel ends it now.",
	"ended":false,"next":{"tool":"plan","args":{"convergence_id":"p-9bc1215f"}}}`

// planRound2 is `plan` planning round 2: the two creates round 1 deferred.
const planRound2 = `{"convergence_id":"p-9bc1215f","workspace_alias":"default","kind":"up",
	"outcome":"awaiting_approval","round":2,
	"plan":{"uri":"turf://workspaces/default/convergences/p-9bc1215f/rounds/2/plan",
		"digest":"sha256:caaeb8d58b0bed0a2e549200fa702bd14ab4d657cbdb0913686eb56d4e550ab0",
		"add":2,"change":0,"destroy":0,"outputs":1},
	"expires_at":"2026-11-02T07:31:53Z",
	"rounds":[{"round":1,"status":"applied","approval":"asked","planned":5,"deferred":1,"applied":4},
		{"round":2,"status":"awaiting_approval","approval":"asked","planned":6,"deferred":0,"applied":0}],
	"note":"Review the plan with show (plan.uri: OpenTofu's json-format plan, as ` + "`" + `tofu show -json` + "`" + ` prints it, redacted); hand it to a policy tool if you have one. To approve and apply it, call apply with convergence_id and plan.digest. To decline it, call apply with convergence_id and decline (and a reason): the convergence ends declined. To change course, edit the configuration and call up again, which supersedes this convergence; cancel ends it now.",
	"ended":false,"next":{"tool":"apply","args":{"convergence_id":"p-9bc1215f"}}}`

// applyConverged is the apply of round 2: nothing left deferred.
const applyConverged = `{"convergence_id":"p-9bc1215f","workspace_alias":"default","kind":"up",
	"outcome":"converged",
	"rounds":[{"round":1,"status":"applied","approval":"asked","planned":5,"deferred":1,"applied":4},
		{"round":2,"status":"applied","approval":"asked","planned":6,"deferred":0,"applied":2}],
	"outputs":{"finalized":["fan","password","pet"]},
	"note":"Done: nothing is left deferred. Read outputs with output, and state with state_list or show.","ended":true}`

// planNoChange is `plan` on a round with nothing to apply: no approval is needed, so
// the call runs the round through and the convergence converges.
const planNoChange = `{"convergence_id":"p-84881d9a","workspace_alias":"default","kind":"up",
	"outcome":"converged",
	"rounds":[{"round":1,"status":"applied","approval":"unneeded","planned":6,"deferred":0,"applied":0}],
	"outputs":{"finalized":["fan","password","pet"]},
	"note":"Done: nothing is left deferred. Read outputs with output, and state with state_list or show.","ended":true}`

// planPlanning is a `plan` that returned at the server's deadline (one second,
// for the recording) with the round still planning: the convergence goes on, and
// the next plan follows it.
const planPlanning = `{"convergence_id":"p-f28d0184","workspace_alias":"default","kind":"up",
	"outcome":"planning","round":1,
	"rounds":[{"round":1,"status":"planning","planned":0,"deferred":0,"applied":0}],
	"note":"The convergence is still planning: this call returned at its deadline, and the convergence goes on in the engine. Call plan with convergence_id p-f28d0184 to follow it to its approval point; cancel stops it.",
	"ended":false,"next":{"tool":"plan","args":{"convergence_id":"p-f28d0184"}}}`

// planReplace is round 1 of an up with prefix v1b: the pet and the marker replaced,
// three in-place updates.
const planReplace = `{"convergence_id":"p-8cd5c969","workspace_alias":"default","kind":"up",
	"outcome":"awaiting_approval","round":1,
	"plan":{"uri":"turf://workspaces/default/convergences/p-8cd5c969/rounds/1/plan",
		"digest":"sha256:e143bb15d964ef9863896d79a2f01d266224cf19f87778561d134fb516c14915",
		"add":2,"change":3,"destroy":2,"replace":2,"outputs":2},
	"expires_at":"2026-11-02T07:32:15Z",
	"rounds":[{"round":1,"status":"awaiting_approval","approval":"asked","planned":6,"deferred":0,"applied":0}],
	"note":"Review the plan with show (plan.uri: OpenTofu's json-format plan, as ` + "`" + `tofu show -json` + "`" + ` prints it, redacted); hand it to a policy tool if you have one. To approve and apply it, call apply with convergence_id and plan.digest. To decline it, call apply with convergence_id and decline (and a reason): the convergence ends declined. To change course, edit the configuration and call up again, which supersedes this convergence; cancel ends it now.",
	"ended":false,"next":{"tool":"apply","args":{"convergence_id":"p-8cd5c969"}}}`

// applyDeclined is that plan declined: nothing applied, the convergence over.
const applyDeclined = `{"convergence_id":"p-8cd5c969","workspace_alias":"default","kind":"up",
	"outcome":"declined",
	"rounds":[{"round":1,"status":"cancelled","approval":"asked","planned":6,"deferred":0,"applied":0,"decline_reason":"the user said no"}],
	"note":"The convergence's last plan was declined (rounds[].decline_reason says why, when a reason was given); nothing of it was applied. To plan again, run up.","ended":true}`

// cancelAtApproval is `cancel` of a convergence waiting at its approval point.
const cancelAtApproval = `{"convergence_id":"p-f9f726c9","workspace_alias":"default","kind":"up",
	"outcome":"cancelled",
	"rounds":[{"round":1,"status":"cancelled","approval":"asked","planned":6,"deferred":0,"applied":0,"cancel_cause":"the user changed their mind"}],
	"note":"The convergence ended without applying its last plan (anything in flight finished first). To plan again, run up.","ended":true}`

const destroyAwaitingPlan = `{"convergence_id":"d-4d7663e9","workspace_alias":"default","kind":"destroy",
	"outcome":"awaiting_plan","round":1,"expires_at":"2026-11-02T07:32:37Z",
	"rounds":[{"round":1,"status":"awaiting_plan","planned":0,"deferred":0,"applied":0}],
	"note":"Round 1 waits at its plan gate: nothing is planned yet. Call plan with convergence_id d-4d7663e9 to plan it (refresh false plans against the state as recorded; replace forces a replace of the addresses named — this round's options alone). The round plans the .tf files as they stand when plan is called; variable values, var files and overlays are the start verb's. To change those, or to start over, call destroy again, which supersedes this convergence; cancel ends it now.",
	"ended":false,"next":{"tool":"plan","args":{"convergence_id":"d-4d7663e9"}}}`

const planDestroy = `{"convergence_id":"d-4d7663e9","workspace_alias":"default","kind":"destroy",
	"outcome":"awaiting_approval","round":1,
	"plan":{"uri":"turf://workspaces/default/convergences/d-4d7663e9/rounds/1/plan",
		"digest":"sha256:3d8070fd65d99dab84f3c8d2184983f9accf27c33922699d2053a938eff9ff1f",
		"add":0,"change":0,"destroy":6,"outputs":3},
	"expires_at":"2026-11-02T07:32:42Z",
	"rounds":[{"round":1,"status":"awaiting_approval","approval":"asked","planned":6,"deferred":0,"applied":0}],
	"note":"Review the plan with show (plan.uri: OpenTofu's json-format plan, as ` + "`" + `tofu show -json` + "`" + ` prints it, redacted); hand it to a policy tool if you have one. To approve and apply it, call apply with convergence_id and plan.digest. To decline it, call apply with convergence_id and decline (and a reason): the convergence ends declined. To change course, edit the configuration and call up again, which supersedes this convergence; cancel ends it now.",
	"ended":false,"next":{"tool":"apply","args":{"convergence_id":"d-4d7663e9"}}}`

const applyDestroyConverged = `{"convergence_id":"d-4d7663e9","workspace_alias":"default","kind":"destroy",
	"outcome":"converged",
	"rounds":[{"round":1,"status":"applied","approval":"asked","planned":6,"deferred":0,"applied":6}],
	"note":"The destroy is complete.","ended":true}`

// openUnfollowed is `open` from a second server while the first holds the
// workspace at round 1's plan gate; statusHolding is `status` from the first.
const openUnfollowed = `{"workspace_alias":"default","config_alias":"default","config_path":"/work/core","workspace_name":"default",
	"backend_type":"local","state_path":"/work/core/terraform.tfstate","lineage":"e3854ed6-9fec-3ae4-5c48-54bf3586025c","serial":1,"resource_count":0,
	"convergence":{"id":"p-9bc1215f","kind":"up","stage":"awaiting_plan","round":1,"followed":false,
		"next":{"tool":"plan","args":{"convergence_id":"p-9bc1215f"}},
		"note":"Its round 1 waits at its plan gate, and this server is not following it. Call plan with convergence_id p-9bc1215f to take it up and plan the round (refresh and replace are the round's options). up supersedes it; cancel ends it."}}`

const statusHolding = `{"workspaces":[{"workspace_alias":"default","config_alias":"default","config_path":"/work/core","workspace_name":"default",
	"backend_type":"local","state_path":"/work/core/terraform.tfstate","lineage":"e3854ed6-9fec-3ae4-5c48-54bf3586025c","opened_at":"2026-11-01T07:31:32Z",
	"convergence":{"id":"p-9bc1215f","kind":"up","stage":"awaiting_plan","round":1,"followed":true,
		"next":{"tool":"plan","args":{"convergence_id":"p-9bc1215f"}}}}]}`

// A start verb stops at round 1's plan gate: nothing is planned, and the line says
// which call continues.
func TestConvergence_UpStopsAtThePlanGate(t *testing.T) {
	compact := plainNorm(renderFor("turf_up", upAwaitingPlan, hiddenState{}))
	for _, want := range []string{"Up", "p-9bc1215f", "round 1", "awaiting plan"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("up compact missing %q: %q", want, compact)
		}
	}
	// The default workspace is noise on a convergence line; the guidance is the
	// agent's, not the reader's; an up line is titled by its kind already; and
	// nothing is planned, so there is no tally and no approval.
	for _, absent := range []string{"default", "Call plan", "deploy", "+", "awaiting approval"} {
		if strings.Contains(compact, absent) {
			t.Fatalf("up compact should not show %q: %q", absent, compact)
		}
	}
	shown := plainNorm(renderFor("turf_up", upAwaitingPlan, service.StaticSessionState{}))
	for _, want := range []string{"rounds:", "round 1 · awaiting plan"} {
		if !strings.Contains(shown, want) {
			t.Fatalf("up expanded missing %q:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "plan:") {
		t.Fatalf("no plan is vended at the gate:\n%s", shown)
	}
}

// plan plans the round and stops at its approval point with the plan vended; the
// structured next names the apply, never the digest, which is the approver's to add.
func TestConvergence_PlanAwaitingApproval(t *testing.T) {
	compact := plainNorm(renderFor("turf_plan", planRound1, hiddenState{}))
	for _, want := range []string{"Plan", "p-9bc1215f", "deploy", "round 1", "+4", "1 deferred", "3 output change(s)", "awaiting approval"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("plan compact missing %q: %q", want, compact)
		}
	}
	for _, absent := range []string{"default", "Review the plan"} {
		if strings.Contains(compact, absent) {
			t.Fatalf("plan compact should not show %q: %q", absent, compact)
		}
	}
	shown := plainNorm(renderFor("turf_plan", planRound1, service.StaticSessionState{}))
	for _, want := range []string{
		"plan:", "turf://workspaces/default/convergences/p-9bc1215f/rounds/1/plan", "sha256:88c4c6dea91a", "expires 2026-11-02T07:31:41Z",
		"rounds:", "round 1 · awaiting approval · 5 planned · 1 deferred",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("plan expanded missing %q:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "88c4c6dea91a1c0b") {
		t.Fatalf("the digest should be shortened: %s", shown)
	}
	if strings.Contains(shown, "plan_digest=") {
		t.Fatalf("next never carries the digest: %s", shown)
	}
	// A replace counts inside both + and -, and is named.
	replace := plainNorm(renderFor("turf_plan", planReplace, hiddenState{}))
	for _, want := range []string{"+2", "~3", "-2", "2 replaced", "awaiting approval"} {
		if !strings.Contains(replace, want) {
			t.Fatalf("replace plan missing %q: %q", want, replace)
		}
	}
}

// The result's note and next are the server's guidance to the agent; the timeline
// prints neither, expanded or not.
func TestConvergence_GuidanceIsTheAgents(t *testing.T) {
	for _, tc := range []struct{ tool, content string }{
		{"turf_up", upAwaitingPlan},
		{"turf_plan", planRound1},
		{"turf_apply", applyConverged},
		{"turf_plan", planPlanning},
		{"turf_apply", applyDeclined},
	} {
		var v struct {
			Note string `json:"note"`
		}
		if err := json.Unmarshal([]byte(tc.content), &v); err != nil || v.Note == "" {
			t.Fatalf("%s fixture carries no note (%v)", tc.tool, err)
		}
		out := plainNorm(renderFor(tc.tool, tc.content, service.StaticSessionState{}))
		if strings.Contains(out, plainNorm(v.Note)[:40]) {
			t.Fatalf("%s rendered the agent's note:\n%s", tc.tool, out)
		}
		if strings.Contains(out, "next:") || strings.Contains(out, "convergence_id=") {
			t.Fatalf("%s rendered the agent's next call:\n%s", tc.tool, out)
		}
	}
}

// apply applies the round and stops at the next round's plan gate; the next plan
// plans it.
func TestConvergence_ApplyStopsAtTheNextGate(t *testing.T) {
	out := plainNorm(renderFor("turf_apply", applyRound1Gate, service.StaticSessionState{}))
	for _, want := range []string{
		"Apply", "p-9bc1215f · deploy · round 2", "awaiting plan",
		"round 1 · applied · 4 applied · 1 deferred · approved",
		"round 2 · awaiting plan",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("apply (to round 2's gate) missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "awaiting approval") {
		t.Fatalf("nothing awaits approval at a plan gate:\n%s", out)
	}
	next := plainNorm(renderFor("turf_plan", planRound2, service.StaticSessionState{}))
	for _, want := range []string{
		"Plan", "p-9bc1215f · deploy · round 2", "+2", "1 output change(s)", "awaiting approval",
		"round 1 · applied · 4 applied · 1 deferred · approved",
		"round 2 · awaiting approval · 6 planned",
	} {
		if !strings.Contains(next, want) {
			t.Fatalf("plan (round 2) missing %q:\n%s", want, next)
		}
	}
}

func TestConvergence_Converged(t *testing.T) {
	compact := plainNorm(renderFor("turf_apply", applyConverged, hiddenState{}))
	for _, want := range []string{"Apply", "p-9bc1215f", "deploy", "converged", "2 rounds", "6 applied"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("converged compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderFor("turf_apply", applyConverged, service.StaticSessionState{}))
	if !strings.Contains(shown, "finalized fan, password, pet") {
		t.Fatalf("converged expansion should name the finalized outputs:\n%s", shown)
	}
	if strings.Contains(shown, "next:") {
		t.Fatalf("nothing continues a converged deploy:\n%s", shown)
	}

	// A round with nothing to apply needs no approval: plan runs it through, and the
	// convergence converges in that call.
	none := plainNorm(renderFor("turf_plan", planNoChange, service.StaticSessionState{}))
	for _, want := range []string{"Plan", "converged", "no changes", "nothing to approve"} {
		if !strings.Contains(none, want) {
			t.Fatalf("no-change plan missing %q:\n%s", want, none)
		}
	}
}

// A call that returns at the server's deadline reports the running stage, not an
// error: the convergence goes on, and the line names the call that follows it.
func TestConvergence_PlanningAtTheDeadline(t *testing.T) {
	compact := plainNorm(renderFor("turf_plan", planPlanning, hiddenState{}))
	for _, want := range []string{"Plan", "p-f28d0184", "deploy", "round 1", "planning…"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("planning compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderFor("turf_plan", planPlanning, service.StaticSessionState{}))
	for _, want := range []string{"round 1 · planning"} {
		if !strings.Contains(shown, want) {
			t.Fatalf("planning expanded missing %q:\n%s", want, shown)
		}
	}
}

// A call that returned at the deadline after a cancel was asked says the
// convergence is cancelling.
func TestConvergence_Cancelling(t *testing.T) {
	cancelling := `{"convergence_id":"p-1","workspace_alias":"default","kind":"up","outcome":"applying","round":1,"cancelling":true,
		"rounds":[{"round":1,"status":"applying","approval":"asked","planned":4}],
		"ended":false,"next":{"tool":"apply","args":{"convergence_id":"p-1"}}}`
	compact := plainNorm(renderFor("turf_apply", cancelling, hiddenState{}))
	for _, want := range []string{"Apply", "p-1", "round 1", "applying…", "cancelling"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("cancelling compact missing %q: %q", want, compact)
		}
	}
	plain := plainNorm(renderFor("turf_apply", planPlanning, hiddenState{}))
	if strings.Contains(plain, "cancelling") {
		t.Fatalf("nothing is cancelling here: %q", plain)
	}
}

// A declined plan and a cancel are endings, not errors: a neutral word, nothing
// applied, and the reason under the round.
func TestConvergence_DeclinedAndCancelled(t *testing.T) {
	declined := plainNorm(renderFor("turf_apply", applyDeclined, service.StaticSessionState{}))
	for _, want := range []string{"Apply", "p-8cd5c969", "deploy", "declined", "round 1 · cancelled · 6 planned", "declined: the user said no"} {
		if !strings.Contains(declined, want) {
			t.Fatalf("declined missing %q:\n%s", want, declined)
		}
	}
	if strings.Contains(declined, "next:") {
		t.Fatalf("nothing continues a declined convergence by itself:\n%s", declined)
	}
	// No totals on the line: nothing was applied (the note says so in words).
	if compact := plainNorm(renderFor("turf_apply", applyDeclined, hiddenState{})); strings.Contains(compact, "applied") {
		t.Fatalf("declined compact should not count anything applied: %q", compact)
	}
	cancelled := plainNorm(renderFor("turf_cancel", cancelAtApproval, service.StaticSessionState{}))
	for _, want := range []string{"Cancel Run", "p-f9f726c9", "deploy", "cancelled", "cancelled: the user changed their mind"} {
		if !strings.Contains(cancelled, want) {
			t.Fatalf("cancelled missing %q:\n%s", want, cancelled)
		}
	}
}

// A destroy stops at its plan gate like any start verb, its plan is a destroy's,
// and it ends "done", not "converged": converging is a deploy's word.
func TestConvergence_Destroy(t *testing.T) {
	gate := plainNorm(renderFor("turf_destroy", destroyAwaitingPlan, hiddenState{}))
	for _, want := range []string{"Destroy", "d-4d7663e9", "round 1", "awaiting plan"} {
		if !strings.Contains(gate, want) {
			t.Fatalf("destroy at the gate missing %q: %q", want, gate)
		}
	}
	plan := plainNorm(renderFor("turf_plan", planDestroy, hiddenState{}))
	for _, want := range []string{"Plan", "d-4d7663e9", "destroy", "round 1", "-6", "awaiting approval"} {
		if !strings.Contains(plan, want) {
			t.Fatalf("destroy plan missing %q: %q", want, plan)
		}
	}
	done := plainNorm(renderFor("turf_apply", applyDestroyConverged, hiddenState{}))
	for _, want := range []string{"d-4d7663e9", "destroy", "done", "6 applied"} {
		if !strings.Contains(done, want) {
			t.Fatalf("destroy apply missing %q: %q", want, done)
		}
	}
	if strings.Contains(done, "converged") {
		t.Fatalf("a destroy should end \"done\": %q", done)
	}
}

// A convergence that fails arrives as an MCP error that still carries the whole
// result. The line must read it as a convergence, not dump the JSON as error text.
func TestConvergence_FailedArrivesAsAnErrorWithItsBody(t *testing.T) {
	const content = `{"convergence_id":"p-9","workspace_alias":"default","kind":"up","outcome":"failed",
		"rounds":[{"round":1,"status":"failed","approval":"auto","planned":3,"deferred":0,"applied":2,"failed":1,
			"failures":[{"address":"aws_s3_bucket.logs","error":"BucketAlreadyExists: the name is taken"}],
			"warnings":["provider returned a deprecation warning"]}],
		"error":"round 1 failed: 1 effect failed","next":"Fix the configuration and run up again."}`
	compact := plainNorm(renderErr("turf_apply", content, hiddenState{}))
	for _, want := range []string{"p-9", "failed", "2 applied", "1 failed"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("failed compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderErr("turf_apply", content, service.StaticSessionState{}))
	for _, want := range []string{
		"round 1 · failed · 2 applied · 1 failed · auto-approved",
		"✗ aws_s3_bucket.logs: BucketAlreadyExists: the name is taken",
		"⚠ provider returned a deprecation warning",
		"round 1 failed: 1 effect failed",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("failed expansion missing %q:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, `{"`) || strings.Contains(shown, "convergence_id") {
		t.Fatalf("a failed convergence leaked its raw JSON:\n%s", shown)
	}

	// A refusal is plain text and stays an ordinary error line, led by the convergence
	// the call named.
	const refusal = `stale plan digest: plan_digest "sha256:0000" is not the digest of the plan round 1 waits on.`
	ref := plainNorm(renderErrArgs("turf_apply", refusal, `{"convergence_id":"p-5f3d7adf","plan_digest":"sha256:0000"}`, service.StaticSessionState{}))
	for _, want := range []string{"Apply", "p-5f3d7adf", "stale plan digest"} {
		if !strings.Contains(ref, want) {
			t.Fatalf("refusal missing %q: %q", want, ref)
		}
	}
}

// Stalled, exhausted, declined, stale and cancelled are neutral endings that still
// owe an account: a stall names how much was left deferred.
func TestConvergence_StalledNamesWhatIsLeft(t *testing.T) {
	const content = `{"convergence_id":"p-7","workspace_alias":"default","kind":"up","outcome":"stalled","ended":true,
		"rounds":[{"round":1,"status":"applied","approval":"asked","planned":4,"deferred":2,"applied":2},
			{"round":2,"status":"applied","approval":"unneeded","planned":2,"deferred":2,"applied":0}],
		"outputs":{"finalized":["a"],"carried":["b"]},"next":"…"}`
	out := plainNorm(renderErr("turf_apply", content, service.StaticSessionState{}))
	for _, want := range []string{"stalled · 2 deferred", "2 applied", "carried b (still deferred)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stalled missing %q:\n%s", want, out)
		}
	}
}

// A stale plan was approved and never applied, because the configuration moved
// after it: a neutral ending, its round cancelled at its gate, approved, saying how
// the configuration moved.
func TestConvergence_StaleSaysPlanAgain(t *testing.T) {
	const content = `{"convergence_id":"p-8","workspace_alias":"default","kind":"up","outcome":"stale","ended":true,
		"rounds":[{"round":1,"status":"cancelled","approval":"asked","planned":1,"deferred":0,"applied":0,
			"stale_reason":"the configuration changed after it was planned"}],
		"next":"The configuration changed, or no longer loads, after this plan was made (rounds[].stale_reason), so nothing was applied. If it no longer loads, fix what stale_reason names; then run up to plan it again and review the new plan. Don't edit between up and apply."}`
	compact := plainNorm(renderErr("turf_apply", content, hiddenState{}))
	for _, want := range []string{"p-8", "stale"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("stale compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderErr("turf_apply", content, service.StaticSessionState{}))
	for _, want := range []string{"round 1 · cancelled · 1 planned · approved", "stale: the configuration changed after it was planned"} {
		if !strings.Contains(shown, want) {
			t.Fatalf("stale expansion missing %q:\n%s", want, shown)
		}
	}
}

// awaiting_actions lists every open turf action: what it asks, what a failed answer
// does, the values it was handed — and which answers the last apply refused.
func TestConvergence_AwaitingActions(t *testing.T) {
	const content = `{"convergence_id":"p-3","workspace_alias":"default","kind":"up","outcome":"awaiting_actions","round":1,
		"action_requests":[
			{"key":"k1","round":1,"action":"action.turf_action.drain","invocation":"action.turf_action.drain@before_update@aws_instance.web",
			 "caller":"aws_instance.web","event":"before_update","on_failure":"halt","if_failed":"halts aws_instance.web and what waits on it",
			 "prompt":"Drain the node before it is updated.","inputs":{"node":"ip-10-0-0-1","timeout":300}},
			{"key":"k2","round":1,"action":"action.turf_action.ask","invocation":"action.turf_action.ask@invoke",
			 "event":"invoke","on_failure":"continue","if_failed":"is recorded as a warning; the run continues",
			 "prompt":"Ask the user to confirm the maintenance window."}],
		"refused":{"k2":"a result whose verdict and diagnostics disagree"},
		"rounds":[{"round":1,"status":"applying","approval":"asked","planned":2,"deferred":0,"applied":1}],
		"next":"…"}`
	compact := plainNorm(renderFor("turf_apply", content, hiddenState{}))
	for _, want := range []string{"p-3", "round 1", "awaiting 2 action(s)", "1 refused"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("awaiting_actions compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderFor("turf_apply", content, service.StaticSessionState{}))
	for _, want := range []string{
		"2 action(s) waiting:",
		"k1 · action.turf_action.drain · before_update of aws_instance.web",
		"Drain the node before it is updated.",
		"if it fails: halts aws_instance.web and what waits on it",
		`node = "ip-10-0-0-1"`, "timeout = 300",
		"k2 · action.turf_action.ask · invoked directly",
		"refused: a result whose verdict and diagnostics disagree",
		"round 1 · applying · 1 applied",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("awaiting_actions expansion missing %q:\n%s", want, shown)
		}
	}
}

// An answer sent to a convergence that already ended is refused with no open request
// to sit under; the line must still show it, or the misdirected answer vanishes.
func TestConvergence_RefusedAfterTheEnd(t *testing.T) {
	const content = `{"convergence_id":"p-1","workspace_alias":"default","kind":"up","outcome":"converged","ended":true,
		"refused":{"k9":"convergence p-1 is converged: nothing is waiting on a result"},
		"rounds":[{"round":1,"status":"applied","approval":"asked","planned":1,"deferred":0,"applied":1}],"next":"…"}`
	out := plainNorm(renderFor("turf_apply", content, service.StaticSessionState{}))
	for _, want := range []string{"converged", "1 refused", "refused:", "k9: convergence p-1 is converged: nothing is waiting on a result"} {
		if !strings.Contains(out, want) {
			t.Fatalf("refusal after the end missing %q:\n%s", want, out)
		}
	}
}

// A round lists the invocations that did not simply succeed, in the console's words.
func TestConvergence_ActionOutcomes(t *testing.T) {
	const content = `{"convergence_id":"p-4","workspace_alias":"default","kind":"up","outcome":"failed",
		"rounds":[{"round":1,"status":"failed","approval":"asked","planned":3,"deferred":0,"applied":1,"failed":1,"invoked":3,
			"actions":[
				{"invocation":"i1","action":"action.aws_lambda_invoke.migrate","type":"aws_lambda_invoke","caller":"aws_db_instance.main","event":"after_create","status":"failed","on_failure":"taint","detail":"timeout","caller_tainted":true},
				{"invocation":"i2","action":"action.turf_action.notify","type":"turf_action","caller":"aws_db_instance.main","event":"after_create","status":"failed","on_failure":"continue","detail":"slack is down"},
				{"invocation":"i3","action":"action.turf_action.gate","type":"turf_action","caller":"aws_db_instance.main","event":"before_create","status":"skipped"},
				{"invocation":"i4","action":"action.turf_action.log","type":"turf_action","status":"invoked","warnings":["log retention is short"]}],
			"actions_omitted":2}],
		"next":"…"}`
	out := plainNorm(renderErr("turf_apply", content, service.StaticSessionState{}))
	for _, want := range []string{
		"action.aws_lambda_invoke.migrate · after_create of aws_db_instance.main · failed · tainted its caller: timeout",
		"action.turf_action.notify · after_create of aws_db_instance.main · failed · continued: slack is down",
		"action.turf_action.gate · before_create of aws_db_instance.main · skipped — its condition was false",
		"action.turf_action.log · invoked directly · invoked",
		"⚠ log retention is short",
		"…(+2 more actions)",
		"3 invoked",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("action outcomes missing %q:\n%s", want, out)
		}
	}
}

// A round's checks are one line of counts and a line for each object that did not
// pass, with its messages.
func TestConvergence_Checks(t *testing.T) {
	const content = `{"convergence_id":"p-6","workspace_alias":"default","kind":"up","outcome":"converged","ended":true,
		"rounds":[{"round":1,"status":"applied","approval":"asked","planned":1,"deferred":0,"applied":1,
			"diagnostics":["check.web: Check block assertion failed: web answered 502. (checked by the assert at main.tf:7,3-9)",
				"Argument is deprecated: use other"],
			"checks":{"passed":3,"failed":2,"errored":1,"unknown":4,"omitted":7,"not_passed":[
				{"address":"check.web","status":"fail","messages":["web answered 502.","no certificate"],"messages_omitted":2},
				{"address":"module.a[\"x\"].check.secret","status":"fail"},
				{"address":"check.null","status":"error"}]}}]}`
	out := plainNorm(renderFor("turf_apply", content, service.StaticSessionState{}))
	for _, want := range []string{
		"checks · 3 passed · 2 failed · 1 unreadable · 4 unknown",
		"check.web · failed: web answered 502.; no certificate (+2 more)",
		`module.a["x"].check.secret · failed`,
		"check.null · unreadable",
		"…(+7 more checks)",
		"Argument is deprecated: use other",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("checks missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Check block assertion") {
		t.Errorf("a listed message is drawn twice:\n%s", out)
	}
}

func assertFailed(addr, msg string) string {
	return addr + ": Check block assertion failed: " + msg + " (checked by the assert at main.tf:3,5-20)"
}

func assertUndecided(addr string) string {
	return addr + ": Check block assertion known after apply: The condition could not be evaluated at this time"
}

func readRefused(addr, msg string) string {
	return addr + ": " + msg + " (read by the data source at main.tf:9,3-20)"
}

// While the checks are the plan's reading, its lines are left out only where the
// checks say the same.
func TestPlanLinesBesideThePlansChecks(t *testing.T) {
	said := []string{
		assertFailed(`module.m["a: b"].check.leaf`, "low."),
		assertFailed("check.two", "two\nlines."),
		readRefused("check.read", "the provider refused"),
		assertUndecided("check.late"),
	}
	kept := []string{
		// The other assert of a listed check, its message withheld.
		assertFailed(`module.m["a: b"].check.leaf`, "This check failed, but its message is withheld"),
		// A message a listed one only begins.
		readRefused("check.read", "the provider refused again"),
		// An undecided assert of a check another assert failed.
		assertUndecided("check.read"),
		// Not listed: past the bound, or passing, and the line is all there is.
		assertFailed("check.gone", "gone."),
		// A warning about a check that passes.
		"check.api: Error message refers to sensitive values, so it will not be displayed",
		"aws_instance.w: Warning: check.the docs",
	}
	checks := checksView{At: "plan", Passed: 1, Failed: 3, Unknown: 1, NotPassed: []checkOutcomeView{
		{Address: `module.m["a: b"].check.leaf`, Status: "fail", Messages: []string{"low."}},
		{Address: "check.two", Status: "fail", Messages: []string{"two\nlines."}},
		{Address: "check.read", Status: "fail", Messages: []string{"the provider refused"}},
		{Address: "check.late", Status: "unknown"},
	}}
	all := slices.Concat(said, kept)
	if got := planLines(all, &checks); !slices.Equal(got, kept) {
		t.Errorf("kept %q\nwant %q", got, kept)
	}
	if got := planLines(all, nil); !slices.Equal(got, all) {
		t.Errorf("with no checks every line stays: %q", got)
	}
}

// Once the round filed its own reading, the plan's reading of every check is
// superseded, except where the bounds left that check's present reading out.
func TestPlanLinesOnceSuperseded(t *testing.T) {
	plan := []string{
		assertFailed("check.a", "a is down."), // put right by the apply
		assertUndecided("check.b"),            // still undecided
		assertFailed("check.c", "c has 1 replica."),
		readRefused("check.d", "no such host"),
		"aws_instance.w: Argument is deprecated",
	}
	warnings := []string{
		assertFailed("check.c", "c has 2 replicas."),
		"check.c: Error message refers to sensitive values, so it will not be displayed",
	}
	filed := checksView{Passed: 2, Failed: 1, Unknown: 1, NotPassed: []checkOutcomeView{
		{Address: "check.c", Status: "fail", Messages: []string{"c has 2 replicas."}},
		{Address: "check.b", Status: "unknown"},
	}}
	if got, want := planLines(plan, &filed), plan[4:]; !slices.Equal(got, want) {
		t.Errorf("diagnostics %q\nwant %q", got, want)
	}
	if got, want := sameReading(warnings, &filed), warnings[1:]; !slices.Equal(got, want) {
		t.Errorf("warnings %q\nwant %q", got, want)
	}
	// Past the bound too: there a plan line cannot be told current from stale.
	omitted := filed
	omitted.Omitted = 1
	if got, want := planLines(plan, &omitted), plan[4:]; !slices.Equal(got, want) {
		t.Errorf("past the bound %q\nwant %q", got, want)
	}
}

// A condition the checks list is not said again among the warnings, and a message the
// server cut for size still says its line.
func TestSameReadingConditionsAndCutMessages(t *testing.T) {
	post := "aws_instance.w: Resource postcondition failed: w is not ready. (checked by the postcondition at main.tf:9,5-17)"
	out := `module.m["a: b"].output.v: Module output value precondition failed: v is empty. (checked by the precondition at m/main.tf:3,5-16)`
	other := "aws_instance.x: Resource postcondition failed: x is slow. (checked by the postcondition at main.tf:19,5-17)"
	long := assertFailed("check.b", strings.Repeat("m", 1100))
	c := checksView{Failed: 4, NotPassed: []checkOutcomeView{
		{Address: "aws_instance.w", Status: "fail", Messages: []string{"w is not ready."}},
		{Address: `module.m["a: b"].output.v`, Status: "fail", Messages: []string{"v is empty."}},
		{Address: "aws_instance.x", Status: "fail", Messages: []string{"x is slower."}},
		{Address: "check.b", Status: "fail", Messages: []string{strings.Repeat("m", 1000) + "…"}},
	}}
	if got, want := sameReading([]string{post, out, other, long}, &c), []string{other}; !slices.Equal(got, want) {
		t.Errorf("kept %q\nwant %q", got, want)
	}
}

// A reading against planned values says so.
func TestConvergence_ChecksAtPlan(t *testing.T) {
	got := checkLines(&checksView{At: "plan", Passed: 2})
	if len(got) != 1 || strings.TrimSpace(plainNorm(got[0])) != "checks at plan · 2 passed" {
		t.Errorf("at plan: %q", got)
	}
}

// Nothing checked draws no line, and all passed draws the count alone.
func TestConvergence_ChecksWithNothingToSay(t *testing.T) {
	if got := roundLines(roundView{Round: 1, Status: "applied", Diagnostics: []string{"check.a: note"}}); len(got) != 2 {
		t.Errorf("no checks: %q", got)
	}
	got := checkLines(&checksView{Passed: 5})
	if len(got) != 1 || strings.TrimSpace(plainNorm(got[0])) != "checks · 5 passed" {
		t.Errorf("all passed: %q", got)
	}
}

// A rule that failed the run does not read like a check that failed.
func TestConvergence_RuleThatFailedTheRun(t *testing.T) {
	const content = `{"convergence_id":"p-6","workspace_alias":"default","kind":"up","outcome":"failed","ended":true,
		"rounds":[{"round":1,"status":"applied","approval":"asked","planned":1,"deferred":0,"applied":1,
			"check_failures":["var.size: too small"],
			"checks":{"failed":2,"not_passed":[{"address":"check.web","status":"fail","messages":["web answered 502."]},
				{"address":"var.size","status":"fail","messages":["too small"]}]}}]}`
	out := plainNorm(renderErr("turf_apply", content, service.StaticSessionState{}))
	for _, want := range []string{"failed the run: var.size: too small", "check.web · failed: web answered 502."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "check failed:") {
		t.Errorf("the rule still reads as a check:\n%s", out)
	}
}

// The plan tally follows Terraform's summary: a replace counts in both + and -, with
// import, forget and the actions to invoke as words beside it.
func TestConvergence_PlanTallySegments(t *testing.T) {
	const content = `{"convergence_id":"p-5","workspace_alias":"west","kind":"up","outcome":"awaiting_approval","round":1,
		"plan":{"uri":"turf://workspaces/west/convergences/p-5/rounds/1/plan","digest":"sha256:ab","add":2,"change":1,"destroy":1,"replace":1,"import":1,"forget":1,"read":2,
			"drift":1,"invocations":[{"address":"action.turf_action.gate","type":"turf_action","caller":"aws_instance.web","event":"before_create","on_failure":"halt"},
				{"address":"action.aws_lambda_invoke.ping","type":"aws_lambda_invoke","event":"after_update","caller":"aws_instance.web","on_failure":"continue"}]},
		"rounds":[{"round":1,"status":"awaiting_approval","approval":"asked","planned":6,"deferred":0,"applied":0}],"next":"…"}`
	// Long enough to wrap at the test width, so newlines are folded before asserting.
	compact := plainNorm(strings.ReplaceAll(renderFor("turf_up", content, hiddenState{}), "\n", " "))
	for _, want := range []string{"west", "+2 ~1 -1", "1 replaced", "1 to import", "1 to forget", "2 to read", "2 to invoke", "1 drifted"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("tally missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderFor("turf_up", content, service.StaticSessionState{}))
	for _, want := range []string{
		"2 to invoke:",
		"action.turf_action.gate · before_create of aws_instance.web",
		"action.aws_lambda_invoke.ping · after_update of aws_instance.web · on failure: continue",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("invocations missing %q:\n%s", want, shown)
		}
	}
	// halt is the default, so it is not spelled out.
	if strings.Contains(shown, "on failure: halt") {
		t.Fatalf("the default on_failure should not be shown:\n%s", shown)
	}
}

// While a convergence call runs there is no result yet, and cagent does not relay the
// server's progress notifications, so the line says what the call is doing.
func TestConvergence_RunningWords(t *testing.T) {
	run := func(name, args string) string {
		msg := &types.Message{
			ToolStatus:     types.ToolStatusRunning,
			ToolCall:       tools.ToolCall{Function: tools.FunctionCall{Name: name, Arguments: args}},
			ToolDefinition: tools.Tool{Name: name},
		}
		b := turfToolRenderers()[name](animation.NewRuntime(), msg, service.StaticSessionState{})
		b.SetSize(120, 1)
		return plainNorm(b.View())
	}
	cases := []struct{ name, args, want string }{
		{"turf_up", `{}`, "starting…"},
		{"turf_destroy", `{"workspace_alias":"west"}`, "west · starting…"},
		{"turf_plan", `{"convergence_id":"p-1"}`, "p-1 · planning…"},
		{"turf_apply", `{"convergence_id":"p-1","plan_digest":"sha256:ab"}`, "p-1 · applying…"},
		{"turf_apply", `{"convergence_id":"p-1","decline":true,"reason":"too many replaces"}`, "p-1 · declining…"},
		// The arguments are parsed, not pattern-matched: a false decline applies.
		{"turf_apply", `{"convergence_id":"p-1","plan_digest":"sha256:ab","decline":false}`, "p-1 · applying…"},
		{"turf_apply", `{"convergence_id":"p-1","action_results":{"k1":{"succeeded":true}}}`, "answering actions…"},
		{"turf_cancel", `{}`, "cancelling…"},
	}
	for _, c := range cases {
		if out := run(c.name, c.args); !strings.Contains(out, c.want) {
			t.Errorf("%s running line missing %q: %q", c.name, c.want, out)
		}
	}
}

// --- show ---------------------------------------------------------------------

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// applyResult is an apply's result with this progress, invented to the shape of the
// server's (1.8).
func applyResult(outcome, round, progress, rounds string) string {
	return `{"convergence_id":"p-1","workspace_alias":"default","kind":"up","outcome":"` + outcome + `","round":` + round + `,"ended":false,
		"note":"AGENT NOTE","next":{"tool":"apply"}` + progress + `,"rounds":[` + rounds + `]}`
}

// While a round applies, the line says how far it is, and the expansion what landed since
// the last result, what is running and what failed.
func TestConvergence_ProgressWhileApplying(t *testing.T) {
	const round = `{"round":1,"status":"applying","approval":"asked","planned":8,"deferred":2,"applied":4,"failed":2,"skipped":1,
		"failures":[{"address":"acme_app.shop","error":"quota exceeded"}]}`
	result := applyResult("applying", "1", `,"progress":{"round":1,"done":3,"total":8,"landed":["acme_network.main","acme_disk.data[0]"],
		"running":["acme_server.web"],"failed":["acme_app.cart","acme_app.shop"],"skipped":1}`, round)
	line := plainNorm(renderFor("turf_apply", result, hiddenState{}))
	if want := "p-1 · deploy · round 1 · applying… · 3 of 8 done · 2 failed · 1 skipped"; !strings.Contains(line, want) {
		t.Fatalf("the line says how far the apply is:\n%s\nwant %s", line, want)
	}
	out := plainNorm(renderFor("turf_apply", result, service.StaticSessionState{}))
	wantInOrder(t, out, "rounds:", "round 1 · applying · 4 applied", "✗ acme_app.shop: quota exceeded", "✗ acme_app.cart",
		"landed acme_network.main, acme_disk.data[0]", "running acme_server.web")
	if strings.Count(out, "acme_app.shop") != 1 || strings.Contains(out, "more)") || strings.Contains(out, "AGENT NOTE") {
		t.Fatalf("a failure is printed once, no list is cut, and the note is the agent's:\n%s", out)
	}

	// The next result has what landed after it, and only that is printed.
	next := plainNorm(renderFor("turf_apply", applyResult("applying", "1",
		`,"progress":{"round":1,"done":4,"total":8,"landed":["acme_server.web"],"failed":["acme_app.shop"]}`, round), service.StaticSessionState{}))
	wantInOrder(t, next, "4 of 8 done", "landed acme_server.web")
	for _, absent := range []string{"acme_network.main", "running"} {
		if strings.Contains(next, absent) {
			t.Fatalf("should not contain %q:\n%s", absent, next)
		}
	}

	// Nothing landed yet is said too.
	if line := plainNorm(renderFor("turf_apply", applyResult("applying", "1", `,"progress":{"round":1,"done":0,"total":8}`, round), hiddenState{})); !strings.Contains(line, "applying… · 0 of 8 done") {
		t.Fatalf("an apply with nothing done: %s", line)
	}
}

// The lists the server cuts say how many more there are.
func TestConvergence_ProgressSaysHowManyMore(t *testing.T) {
	out := plainNorm(renderFor("turf_apply", applyResult("applying", "1", `,"progress":{"round":1,"done":60,"total":300,
		"landed":["acme_disk.data[0]"],"landed_omitted":40,"running":["acme_server.web[0]"],"running_omitted":5,
		"failed":["acme_app.a","acme_app.b"],"failed_omitted":3}`,
		`{"round":1,"status":"applying","planned":300,"applied":60,"failed":5,"failures":[{"address":"acme_app.a","error":"quota"}]}`), service.StaticSessionState{}))
	wantInOrder(t, out, "60 of 300 done · 5 failed", "✗ acme_app.a: quota", "✗ acme_app.b", "✗ …(+3 more)",
		"landed acme_disk.data[0] …(+40 more)", "running acme_server.web[0] …(+5 more)")
}

func TestConvergence_ProgressAtTurfActions(t *testing.T) {
	const progress = `,"progress":{"round":1,"done":1,"total":3,"landed":["acme_server.web"],"running":["acme_server.db"]},
		"action_requests":[{"key":"check","round":1,"action":"action.turf_action.check","invocation":"i","event":"after_create","on_failure":"halt","if_failed":"the round stops","prompt":"Check the page."}]`
	result := applyResult("awaiting_actions", "1", progress, `{"round":1,"status":"applying","planned":2,"applied":1}`)
	if line := plainNorm(renderFor("turf_apply", result, hiddenState{})); !strings.Contains(line, "round 1 · awaiting 1 action(s) · 1 of 3 done") {
		t.Fatalf("the line says how far the apply is: %s", line)
	}
	out := plainNorm(renderFor("turf_apply", result, service.StaticSessionState{}))
	wantInOrder(t, out, "1 action(s) waiting:", "Check the page.", "round 1 · applying · 1 applied", "landed acme_server.web", "running acme_server.db")
}

// The first result after an apply says what landed last, under the round it was in; its
// line is the ending's, or the next round's gate.
func TestConvergence_ProgressAfterTheApply(t *testing.T) {
	const progress = `,"progress":{"round":1,"done":3,"total":3,"landed":["acme_server.web"]}`
	gate := applyResult("awaiting_plan", "2", progress,
		`{"round":1,"status":"applied","approval":"asked","planned":3,"deferred":1,"applied":3},{"round":2,"status":"awaiting_plan"}`)
	if line := plainNorm(renderFor("turf_apply", gate, hiddenState{})); !strings.Contains(line, "round 2 · awaiting plan") || strings.Contains(line, "done") {
		t.Fatalf("the gate's line is of its own round: %s", line)
	}
	out := plainNorm(renderFor("turf_apply", gate, service.StaticSessionState{}))
	wantInOrder(t, out, "round 1 · applied · 3 applied", "landed acme_server.web", "round 2 · awaiting plan")
	if strings.Count(out, "landed") != 1 {
		t.Fatalf("round 1's progress stands under round 1 alone:\n%s", out)
	}

	planning := applyResult("planning", "2", progress, `{"round":1,"status":"applied","applied":3},{"round":2,"status":"planning"}`)
	if line := plainNorm(renderFor("turf_plan", planning, hiddenState{})); !strings.Contains(line, "round 2 · planning…") || strings.Contains(line, "done") {
		t.Fatalf("round 1's progress is not round 2's: %s", line)
	}

	ended := strings.Replace(applyResult("converged", "1", progress, `{"round":1,"status":"applied","planned":3,"applied":3}`), `"ended":false`, `"ended":true`, 1)
	if line := plainNorm(renderFor("turf_apply", ended, hiddenState{})); !strings.Contains(line, "converged · 3 applied") || strings.Contains(line, "of 3") {
		t.Fatalf("an ending has its totals: %s", line)
	}
	wantInOrder(t, plainNorm(renderFor("turf_apply", ended, service.StaticSessionState{})), "round 1 · applied · 3 applied", "landed acme_server.web")
}

// An older server's result has no progress, and says no more than it did.
func TestConvergence_NoProgress(t *testing.T) {
	for outcome, want := range map[string]string{
		"applying":      "p-1 · deploy · round 1 · applying…",
		"awaiting_plan": "p-1 · deploy · round 1 · awaiting plan",
	} {
		out := oneLine(plainNorm(renderFor("turf_apply", applyResult(outcome, "1", "", `{"round":1,"status":"applying","planned":8}`), service.StaticSessionState{})))
		if got := strings.TrimPrefix(out, "✓ Apply "); got != want+" rounds: round 1 · applying · 8 planned" {
			t.Fatalf("%s without progress: %q", outcome, got)
		}
	}
}

// The recorded round-2 plan of fixture core: two creates whose ids are unknown until
// apply, four no-ops, and one output change.
func TestShow_PlanDocument(t *testing.T) {
	doc := readTestdata(t, "show-plan-core.json")
	compact := plainNorm(renderWithArgs("turf_show", doc, `{"convergence_id":"p-5f3d7adf","round":2}`, hiddenState{}, 1))
	for _, want := range []string{"Show", "plan · p-5f3d7adf · round 2", "+2", "1 output change(s)"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("show compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderWithArgs("turf_show", doc, `{}`, service.StaticSessionState{}, 1))
	for _, want := range []string{
		"+ terraform_data.fan[0]",
		`+ input = "v1-happy-buffalo-0"`,
		"+ id = (known after apply)",
		"+ output = (known after apply)",
		"outputs:",
		"+ fan = [(known after apply), (known after apply)]",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("show expansion missing %q:\n%s", want, shown)
		}
	}
	// Terraform lists no no-ops, and neither does a sentinel reach the screen.
	for _, absent := range []string{"local_file.marker", "random_pet.name", "__cty_", "triggers_replace"} {
		if strings.Contains(shown, absent) {
			t.Fatalf("show expansion should not contain %q:\n%s", absent, shown)
		}
	}
}

// One of every change a plan document can carry, in Terraform's glyphs — and the
// document is NOT redacted (show_sensitive), so its masks are all that stands between
// the secrets and the screen.
func TestShow_EveryActionAndItsMasks(t *testing.T) {
	doc := readTestdata(t, "show-plan-every-action.json")
	compact := plainNorm(renderFor("turf_show", doc, hiddenState{}))
	for _, want := range []string{"+2 ~1 -2", "1 replaced", "1 to import", "1 to forget", "1 to read", "1 to invoke", "1 deferred", "1 drifted", "1 output change(s)"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("every-action compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderFor("turf_show", doc, service.StaticSessionState{}))
	for _, want := range []string{
		"+ aws_db_instance.main",
		"+ password = (sensitive value)",
		"+ port = 5432",
		"~ aws_instance.web",
		`~ tags = {`,
		"- aws_instance.old",
		"-/+ aws_instance.r",
		"aws_s3_bucket.b · adopt id=b",
		"<= data.aws_ami.a",
		". aws_instance.gone",
		"changed outside Turf:",
		"aws_instance.web · drifted",
		"~ secret = (sensitive value) → (sensitive value)",
		"deferred:",
		"+ k8s.x · resource_config_unknown",
		"+ conn = (sensitive value)",
		"1 to invoke:",
		"action.turf_confirm.gate · before_create of aws_db_instance.main",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("every-action expansion missing %q:\n%s", want, shown)
		}
	}
	// t0k is the deferred change's sensitive value; deferred rows render header-only,
	// so its absence is a tripwire for a future body rather than proof of its mask.
	for _, secret := range []string{"hunter2", "t0k"} {
		secretAbsent(t, shown, secret, "show")
	}
}

// A change whose after is unknown as a whole has no attributes to diff: it reads
// "(known after apply)", and an update must not turn into a list of removals.
func TestShow_WhollyUnknownAfter(t *testing.T) {
	const doc = `{"planned_values":{},"resource_changes":[
		{"address":"k8s_manifest.a","change":{"actions":["create"],"before":null,"after":null,"after_unknown":true}},
		{"address":"k8s_manifest.b","change":{"actions":["update"],"before":{"spec":"old"},"after":null,"after_unknown":true}}]}`
	out := plainNorm(renderFor("turf_show", doc, service.StaticSessionState{}))
	if strings.Count(out, "(known after apply)") != 2 {
		t.Fatalf("each wholly-unknown change should read (known after apply) once:\n%s", out)
	}
	if strings.Contains(out, "- spec") {
		t.Fatalf("a wholly-unknown update rendered as a removal:\n%s", out)
	}
}

// An empty state document is a workspace with nothing in it, not an unparseable one.
func TestShow_EmptyStateDocument(t *testing.T) {
	out := plainNorm(renderWithArgs("turf_show", `{"format_version":"1.0"}`, `{"what":"state"}`, hiddenState{}, 1))
	if !strings.Contains(out, "state · 0 resource(s)") {
		t.Fatalf("empty state document: %q", out)
	}
}

// The engine's document spells an invocation's event and on_failure as Terraform's
// binary prints them; the line spells them as the configuration does.
func TestShow_InvocationSpelling(t *testing.T) {
	const doc = `{"format_version":"1.2","planned_values":{},"resource_changes":[],
		"action_invocations":[{"address":"action.turf_action.notify","type":"turf_action",
			"lifecycle_action_trigger":{"triggering_resource_address":"aws_instance.web","action_trigger_event":"AfterUpdate","on_failure":"ActionOnFailureContinue"}}]}`
	out := plainNorm(renderFor("turf_show", doc, service.StaticSessionState{}))
	if !strings.Contains(out, "action.turf_action.notify · after_update of aws_instance.web · on failure: continue") {
		t.Fatalf("invocation not in the configuration's spelling:\n%s", out)
	}
	// Like Terraform's "Actions: 1 to invoke", the invocation is the plan's whole
	// story: no resource bucket, and no "no changes" contradicting it.
	if !strings.Contains(out, "plan · 1 to invoke") || strings.Contains(out, "no changes") {
		t.Fatalf("an actions-only plan should tally its invocations alone: %s", out)
	}
}

func TestShow_StateDocument(t *testing.T) {
	const doc = `{"format_version":"1.0","values":{
		"outputs":{"pw":{"sensitive":true,"value":"hunter2"},"name":{"sensitive":false,"value":"v1-happy-buffalo"}},
		"root_module":{"resources":[
			{"address":"random_pet.name","values":{"id":"v1-happy-buffalo","length":2},"sensitive_values":{}},
			{"address":"random_password.db","values":{"result":"hunter2","length":20},"sensitive_values":{"result":true},"tainted":true}],
		"child_modules":[{"resources":[{"address":"module.net.aws_vpc.this","values":{"cidr_block":"10.0.0.0/16"}}]}]}}}`
	compact := plainNorm(renderWithArgs("turf_show", doc, `{"what":"state"}`, hiddenState{}, 1))
	for _, want := range []string{"Show", "state", "3 resource(s)", "2 output(s)"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("state compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderWithArgs("turf_show", doc, `{"what":"state","show_sensitive":true}`, service.StaticSessionState{}, 1))
	for _, want := range []string{
		"random_password.db · tainted", "result = (sensitive value)", "length = 20",
		"module.net.aws_vpc.this", `cidr_block = "10.0.0.0/16"`,
		"pw = (sensitive value)", `name = "v1-happy-buffalo"`,
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("state expansion missing %q:\n%s", want, shown)
		}
	}
	secretAbsent(t, shown, "hunter2", "show state")
}

func TestPlanAction_TerraformGlyphs(t *testing.T) {
	cases := []struct {
		actions []string
		glyph   string
	}{
		{[]string{"create"}, "+"},
		{[]string{"update"}, "~"},
		{[]string{"delete"}, "-"},
		{[]string{"delete", "create"}, "-/+"},
		{[]string{"create", "delete"}, "+/-"},
		{[]string{"forget", "create"}, "./+"},
		{[]string{"read"}, "<="},
		{[]string{"forget"}, "."},
		{[]string{"no-op"}, ""},
		{[]string{"bogus"}, "?"},
	}
	for _, c := range cases {
		if _, _, g := planAction(c.actions); g != c.glyph {
			t.Errorf("planAction(%v) glyph = %q, want %q", c.actions, g, c.glyph)
		}
	}
}

func TestWithUnknowns(t *testing.T) {
	after := map[string]any{"input": "x", "tags": map[string]any{"a": "1"}, "list": []any{"k", nil}}
	unknown := map[string]any{"id": true, "tags": map[string]any{"b": true}, "list": []any{false, true}, "input": false}
	got := withUnknowns(after, unknown).(map[string]any)
	if got["id"] != unknownSentinel || got["input"] != "x" {
		t.Fatalf("scalar overlay wrong: %#v", got)
	}
	if tags := got["tags"].(map[string]any); tags["a"] != "1" || tags["b"] != unknownSentinel {
		t.Fatalf("nested overlay wrong: %#v", tags)
	}
	if list := got["list"].([]any); list[0] != "k" || list[1] != unknownSentinel {
		t.Fatalf("list overlay wrong: %#v", list)
	}
	// A wholly unknown value, and no mask at all.
	if withUnknowns(nil, true) != unknownSentinel {
		t.Fatal("a wholly unknown value should be the sentinel")
	}
	if v := withUnknowns("x", nil); v != "x" {
		t.Fatalf("no mask should leave the value alone: %#v", v)
	}
	// An empty mask must not turn a destroy's null `after` into an empty object.
	if v := withUnknowns(nil, map[string]any{}); v != nil {
		t.Fatalf("an empty mask should leave null alone: %#v", v)
	}
	if after["id"] != nil {
		t.Fatal("withUnknowns must not mutate its input")
	}
}

// --- init / workspaces / state / outputs ------------------------------------

// initCore is init's result for fixture core, recorded, with the hashes and package
// directories dropped.
const initCore = `{"config_alias":"default","path":"/work/v1-run/core","backend":{"type":"local","defaulted":true},"workspace":"default",
	"providers":[{"provider":"registry.opentofu.org/hashicorp/local","version":"2.9.1","constraints":"~> 2.5"},
		{"provider":"registry.opentofu.org/hashicorp/random","version":"3.9.1","constraints":"~> 3.6"}],
	"lock_file":{"path":"/work/v1-run/core/.terraform.lock.hcl","status":"created"},
	"variables":[{"name":"prefix","type":"string","default":"v1","required":false}],
	"outputs":[{"name":"fan"},{"name":"password","sensitive":true},{"name":"pet"}]}`

// The unnamed configuration ("default") leads with its path, not the sentinel.
func TestInit_Core(t *testing.T) {
	compact := plainNorm(renderFor("turf_init", initCore, hiddenState{}))
	for _, want := range []string{"Init Configuration /work/v1-run/core", "backend local (default)", "2 provider(s) · 1 variable(s) · 3 output(s)"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("init compact missing %q: %q", want, compact)
		}
	}
	if strings.Contains(compact, "default ·") {
		t.Fatalf("the unnamed configuration's alias must not lead the line: %q", compact)
	}
	shown := plainNorm(renderFor("turf_init", initCore, service.StaticSessionState{}))
	for _, want := range []string{
		"hashicorp/local ~> 2.5 → v2.9.1",
		"hashicorp/random ~> 3.6 → v3.9.1",
		"prefix string",
		"password sensitive",
		"lock file created",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("init expansion missing %q:\n%s", want, shown)
		}
	}
}

// A named configuration leads with its alias; a declared backend says nothing about
// defaults; an import block, a failed install and an unpinned provider each show.
func TestInit_AliasImportsAndInstallErrors(t *testing.T) {
	const content = `{"config_alias":"web","path":"infra/web","backend":{"type":"s3"},"workspace":"default",
		"providers":[{"provider":"registry.opentofu.org/hashicorp/aws","constraints":"~> 6.0","error":"no version matches ~> 6.0"},
			{"provider":"example.com/acme/dns","version":"1.2.0"}],
		"imports":[{"to":"aws_s3_bucket.logs","id":"my-logs"}],"modules_installed":true}`
	out := plainNorm(renderFor("turf_init", content, service.StaticSessionState{}))
	for _, want := range []string{
		"web · infra/web · backend s3", "1 to import", "1 provider(s) failed to install",
		"hashicorp/aws ~> 6.0 no version matches ~> 6.0",
		"example.com/acme/dns unpinned → v1.2.0",
		"aws_s3_bucket.logs · id=my-logs", "modules installed",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("init missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "(default)") {
		t.Fatalf("a declared backend must not read as defaulted: %s", out)
	}
}

func TestWorkspaceOpen_Binding(t *testing.T) {
	const content = `{"workspace_alias":"default","config_alias":"default","config_path":"/work/v1-run/core",
		"workspace_name":"default","backend_type":"local","state_path":"/work/v1-run/core/terraform.tfstate",
		"lineage":"fa47e9cf","serial":5,"resource_count":6}`
	compact := plainNorm(renderFor("turf_open", content, hiddenState{}))
	for _, want := range []string{"Open Workspace", "default · local · /work/v1-run/core · 6 resource(s)"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("turf_open compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderFor("turf_open", content, service.StaticSessionState{}))
	if !strings.Contains(shown, "/work/v1-run/core/terraform.tfstate · serial 5 · lineage fa47e9cf") {
		t.Fatalf("turf_open expansion missing the statefile:\n%s", shown)
	}
}

// Reopening a workspace a convergence still holds is how a paused round survives a
// restart; the open line has to say so.
func TestWorkspaceOpen_ReportsTheHoldingConvergence(t *testing.T) {
	const content = `{"workspace_alias":"prod","config_alias":"web","config_path":"infra/web","workspace_name":"default",
		"backend_type":"s3","resource_count":4,
		"convergence":{"id":"p-5f3d7adf","kind":"up","stage":"awaiting_approval","round":2,"followed":true,"next":"…"}}`
	out := plainNorm(renderFor("turf_open", content, hiddenState{}))
	for _, want := range []string{"prod", "holds p-5f3d7adf · deploy · awaiting approval · round 2"} {
		if !strings.Contains(out, want) {
			t.Fatalf("turf_open missing %q: %q", want, out)
		}
	}
	// The alias is the session's handle for the workspace, so it wins over the state
	// slot's name ("default").
	if strings.Contains(out, "default") {
		t.Fatalf("the alias should win over the workspace name: %q", out)
	}

	// A convergence at its plan gate, held by another server (open) or by this one
	// (status), reads the same way, as the server recorded it.
	unfollowed := plainNorm(renderFor("turf_open", openUnfollowed, hiddenState{}))
	if !strings.Contains(unfollowed, "holds p-9bc1215f · deploy · awaiting plan · round 1") {
		t.Fatalf("turf_open at the gate: %q", unfollowed)
	}
	held := plainNorm(renderFor("turf_status", statusHolding, service.StaticSessionState{}))
	if !strings.Contains(held, "holds p-9bc1215f · deploy · awaiting plan · round 1") {
		t.Fatalf("turf_status at the gate:\n%s", held)
	}
}

func TestWorkspaceShow_Entries(t *testing.T) {
	const content = `{"workspaces":[
		{"workspace_alias":"prod","config_alias":"web","config_path":"infra/web","workspace_name":"default","backend_type":"s3",
		 "opened_at":"2026-10-13T10:00:00Z","convergence":{"id":"p-3","kind":"up","stage":"awaiting_actions","round":1,"open_questions":2,"followed":true}},
		{"workspace_alias":"dev","config_alias":"web","config_path":"infra/web","workspace_name":"dev","opened_at":"2026-10-13T10:05:00Z",
		 "warning":"the engine is unreachable"}]}`
	compact := plainNorm(renderFor("turf_status", content, hiddenState{}))
	if !strings.Contains(compact, "2 open") {
		t.Fatalf("turf_status compact: %q", compact)
	}
	shown := plainNorm(renderFor("turf_status", content, service.StaticSessionState{}))
	for _, want := range []string{
		"prod · s3 · infra/web · opened 2026-10-13T10:00:00Z",
		"holds p-3 · deploy · awaiting 2 action(s) · round 1",
		"dev · infra/web",
		"⚠ the engine is unreachable",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("turf_status missing %q:\n%s", want, shown)
		}
	}
	single := plainNorm(renderFor("turf_status", `{"workspaces":[{"workspace_alias":"default","workspace_name":"default","config_path":"/c","opened_at":"t"}]}`, hiddenState{}))
	if !strings.Contains(single, "default · /c") {
		t.Fatalf("a single workspace leads with its name: %q", single)
	}
}

func TestWorkspaceClose_Detached(t *testing.T) {
	plain := plainNorm(renderFor("turf_close", `{"workspace_alias":"default"}`, hiddenState{}))
	if !strings.Contains(plain, "default · closed") || strings.Contains(plain, "engine") {
		t.Fatalf("turf_close: %q", plain)
	}
	det := plainNorm(renderFor("turf_close", `{"workspace_alias":"prod","detached":"p-5f3d7adf"}`, hiddenState{}))
	if !strings.Contains(det, "prod · closed · left p-5f3d7adf running in the engine") {
		t.Fatalf("turf_close should name the convergence it detached from: %q", det)
	}
}

func TestWorkspaceList_Summary(t *testing.T) {
	const content = `{"workspaces": ["default", "staging", "prod"]}`
	out := renderFor("turf_list", content, service.StaticSessionState{})
	for _, want := range []string{"List Workspaces", "3 found", "staging"} {
		if !strings.Contains(out, want) {
			t.Fatalf("turf_list missing %q: %q", want, out)
		}
	}
	empty := renderFor("turf_list", `{"workspaces": []}`, hiddenState{})
	if !strings.Contains(empty, "none") {
		t.Fatalf("empty turf_list should say none: %q", empty)
	}
}

func TestWorkspaceDelete_Summary(t *testing.T) {
	out := plainNorm(renderFor("turf_delete", `{"workspace_name":"staging","resource_count":2,"deleted":true}`, hiddenState{}))
	for _, want := range []string{"Delete Workspace", "staging · deleted · 2 orphaned resource(s)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("turf_delete missing %q: %q", want, out)
		}
	}
}

// The drift fixtures: the v1.5.0 server's own drift and watch results, recorded
// on the wire against a real engine on a one-output configuration (init → open →
// up → plan → apply, then drift and watch; the server ran with --deadline 8s so
// a watch would return waiting). A watch that finds drift needs a drifted object,
// which that run had none of: watchDrift is written as the server's types spell
// it (internal/tools drift.go driftFact, watch.go watchResult). The checks interval
// (driftConfigured's checks, the coverage's "checks every 5m") and watchDrift's
// check_failed notice are written as the server that added the check tool spells
// them.
const (
	driftConfigured = `{"outcome":"configured","workspace_alias":"default","settings":{"settle":30,"sweep":3600,"checks":300},"ended":true,
		"next":{"tool":"watch","args":{"workspace_alias":"default"}},
		"note":"Drift detection is on for workspace default, with the settings named; the rest stand. Call watch to wait for drift."}`
	driftStored = `{"outcome":"stored","workspace_alias":"default","settings":{"settle":30,"sweep":3600},"ended":true,
		"note":"Drift settings on workspace default are stored as named, but drift detection is off, so nothing watches it: the settings take effect when it is turned on, which is the user's choice. drift({ workspace_alias: \"default\", enabled: true }) turns it on."}`
	driftDisabled = `{"outcome":"disabled","workspace_alias":"default","settings":{"settle":30,"sweep":3600},"ended":true,
		"note":"Drift detection is off on workspace default: nothing watches it. Any open drift notices were closed, and an up still running that asked for detection with drift: { … } leaves it off when it converges. The settings stand; drift({ workspace_alias: \"default\", enabled: true }) turns it on."}`
	driftNoState = `workspace default has no state yet (nothing applied): drift watches applied objects. Converge it with up first, then call drift; or, if the user wants detection from the start, pass drift: { … } to that up, which turns detection on when it converges`

	watchQuiet = `{"outcome":"quiet","workspace_alias":"default","cursor":"w2.eyJ2Ijo1LCJiIjoxNzk1NzQwMDQ3NTk5fQ.","ended":true,
		"note":"Nothing new drifted on workspace default in the 2s the watch was given."}`
	watchWaiting = `{"outcome":"waiting","cursor":"w2.eyJ2Ijo1LCJiIjoxNzk1NzQwMDUwOTA3fQ.","ended":false,
		"next":{"tool":"watch","args":{"cursor":"w2.eyJ2Ijo1LCJiIjoxNzk1NzQwMDUwOTA3fQ.","workspace_alias":"default"}},
		"note":"Nothing new. One call waits at most 8s on this server; a longer for spans calls."}`
	watchUnwatchedNeverOn = `{"outcome":"unwatched","workspace_alias":"default","ended":true,
		"note":"Drift detection has never been turned on for this workspace (its settings stand: settle 30s, sweep cycle 60m), so nothing watches workspace default for drift and watch would never wake: do not call watch on it again. A plan reads every object: up, then plan, is the drift report."}`
	watchUnwatchedNoState = `{"outcome":"unwatched","workspace_alias":"default","ended":true,
		"note":"The workspace has no state yet (nothing applied), so nothing watches workspace default for drift and watch would never wake: do not call watch on it again. A plan reads every object: up, then plan, is the drift report."}`

	watchDrift = `{"outcome":"drift","workspace_alias":"prod",
		"drift":{"counts":{"check_failed":1,"gone":1,"configured":2},
			"notices":[
				{"address":"check.api","class":"check_failed","first_seen":"2026-11-26T09:58:00Z","new":true,
					"messages":["api answers 503."],"messages_omitted":1,"reason":"reads aws_instance.web, which has an open drift notice"},
				{"address":"aws_s3_bucket.logs","class":"gone","source":"sweep","first_seen":"2026-11-26T10:00:00Z","new":true},
				{"address":"aws_instance.web","class":"configured","paths":["instance_type","tags.Owner"],"source":"sweep","first_seen":"2026-11-26T10:01:00Z","new":true},
				{"address":"aws_security_group.web","class":"configured","paths":["ingress"],"source":"sweep","first_seen":"2026-11-26T09:00:00Z"}],
			"coverage":"12 swept (each read within 40m); settle 30s, sweep cycle 1h, checks every 5m"},
		"cursor":"w2.eyJ2Ijo5LCJiIjoxNzk1NzQwMDQ3NTk5fQ.AAAAAQ","ended":true,
		"next":{"tool":"up","args":{"workspace_alias":"prod"}},
		"note":"New drift on workspace prod. Call up (next), then, at its plan gate, plan({ convergence_id, refresh_drift: true }), which reads only what drifted and plans every other row from its record. Approve its plan as any plan. Then watch again with this cursor."}`
)

func TestDriftConfig_Outcomes(t *testing.T) {
	for _, tc := range []struct {
		name, content, args, want string
	}{
		{"configured", driftConfigured, `{"enabled":true,"sweep":3600,"checks":300}`, "Configure Drift default · detection on · settle 30s · sweep 1h · checks 5m"},
		{"stored", driftStored, `{"sweep":3600}`, "Configure Drift default · settings stored · detection off · settle 30s · sweep 1h"},
		{"disabled", driftDisabled, `{"enabled":false}`, "Configure Drift default · detection off · settle 30s · sweep 1h"},
		{"disabled before any state", `{"outcome":"disabled","workspace_alias":"default","ended":true}`, `{"enabled":false}`, "Configure Drift default · detection off"},
		{"sweep off, confirm off", `{"outcome":"configured","workspace_alias":"dev","settings":{"settle":45,"sweep":"off","confirm":"off"},"ended":true}`, `{}`, "dev · detection on · settle 45s · sweep off · confirm off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := plainNorm(renderWithArgs("turf_drift", tc.content, tc.args, hiddenState{}, 1))
			if !strings.Contains(out, tc.want) {
				t.Fatalf("turf_drift %s: %q, want %q", tc.name, out, tc.want)
			}
			if strings.Contains(out, "Call watch") || strings.Contains(out, "turns it on") {
				t.Fatalf("the note is the agent's, not the timeline's: %q", out)
			}
		})
	}

	// A refusal (no state yet) arrives as an MCP error and leads with the workspace.
	out := plainNorm(renderErrArgs("turf_drift", driftNoState, `{"workspace_alias":"default","sweep":3600}`, service.StaticSessionState{}))
	if !strings.Contains(out, "Configure Drift default · workspace default has no state yet") {
		t.Fatalf("turf_drift refusal: %q", out)
	}
}

func TestDriftAndWatch_RunningLines(t *testing.T) {
	for _, tc := range []struct{ tool, args, want string }{
		{"turf_drift", `{"workspace_alias":"prod","enabled":true,"sweep":86400}`, "Configure Drift prod · turning detection on…"},
		{"turf_drift", `{"enabled":false}`, "Configure Drift default · turning detection off…"},
		{"turf_drift", `{"settle":60}`, "Configure Drift default · changing settings…"},
		{"turf_watch", `{"workspace_alias":"prod","cursor":"now"}`, "Watch for Drift prod · watching…"},
	} {
		msg := &types.Message{
			ToolStatus: types.ToolStatusRunning,
			ToolCall:   tools.ToolCall{Function: tools.FunctionCall{Name: tc.tool, Arguments: tc.args}},
		}
		b := turfToolRenderers()[tc.tool](animation.NewRuntime(), msg, hiddenState{})
		b.SetSize(120, 1)
		if out := plainNorm(b.View()); !strings.Contains(out, tc.want) {
			t.Errorf("running %s %s: %q, want %q", tc.tool, tc.args, out, tc.want)
		}
	}
}

func TestWatch_Outcomes(t *testing.T) {
	for _, tc := range []struct {
		name, content, args, want string
	}{
		{"quiet", watchQuiet, `{"cursor":"now","for":2}`, "Watch for Drift default · quiet · nothing new in 2s"},
		{"waiting carries no alias", watchWaiting, `{}`, "Watch for Drift default · nothing new yet · still watching"},
		{"waiting on a named workspace", watchWaiting, `{"workspace_alias":"prod"}`, "prod · nothing new yet"},
		{"unwatched", watchUnwatchedNeverOn, `{}`, "Watch for Drift default · not watched"},
		{"drift", watchDrift, `{"workspace_alias":"prod","cursor":"now"}`, "Watch for Drift prod · 3 new drift notice(s) · 1 check_failed · 1 gone · 2 configured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := plainNorm(renderWithArgs("turf_watch", tc.content, tc.args, hiddenState{}, 1))
			if !strings.Contains(out, tc.want) {
				t.Fatalf("turf_watch %s: %q, want %q", tc.name, out, tc.want)
			}
			if strings.Contains(out, "w2.") || strings.Contains(out, "watch again") || strings.Contains(out, "do not call") {
				t.Fatalf("cursor and guidance are the agent's, not the timeline's: %q", out)
			}
		})
	}
}

func TestWatch_DriftListsNotices(t *testing.T) {
	shown := plainNorm(renderWithArgs("turf_watch", watchDrift, `{"workspace_alias":"prod"}`, service.StaticSessionState{}, 10))
	for _, want := range []string{
		"new check.api · check_failed: api answers 503. (+1 more) · reads aws_instance.web, which has an open drift notice ·",
		"first seen 2026-11-26T09:58:00Z",
		"new aws_s3_bucket.logs · gone · via sweep · first seen 2026-11-26T10:00:00Z",
		"new aws_instance.web · configured · instance_type, tags.Owner · via sweep",
		"aws_security_group.web · configured · ingress",
		"coverage: 12 swept (each read within 40m); settle 30s, sweep cycle 1h, checks every 5m",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("turf_watch drift missing %q:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "new aws_security_group.web") {
		t.Fatalf("a notice the cursor had reported is not new:\n%s", shown)
	}
	if strings.Contains(shown, "refresh_drift") {
		t.Fatalf("the note is the agent's:\n%s", shown)
	}
}

func TestWatch_UnwatchedSaysWhy(t *testing.T) {
	for content, want := range map[string]string{
		watchUnwatchedNeverOn: "Drift detection has never been turned on for this workspace (its settings stand: settle 30s, sweep cycle 60m)",
		watchUnwatchedNoState: "The workspace has no state yet (nothing applied)",
	} {
		shown := plainNorm(renderWithArgs("turf_watch", content, `{}`, service.StaticSessionState{}, 4))
		if !strings.Contains(shown, want) || strings.Contains(shown, "would never wake") {
			t.Errorf("turf_watch unwatched: %q, want the reason %q alone", shown, want)
		}
	}
}

// status's drift block (internal/tools workspace.go: workspaceShowEntry.Drift) is
// the same driftFact a watch carries, written as the server's types spell it.
func TestWorkspaceShow_Drift(t *testing.T) {
	const content = `{"workspaces":[{"workspace_alias":"prod","config_path":"infra/web","workspace_name":"default","opened_at":"2026-11-26T09:00:00Z",
		"drift":{"counts":{"check_failed":1,"configured":1,"unconfirmed":1},
			"notices":[{"address":"module.app.check.health","class":"check_failed","messages":["health is 503.","retry later."]},
				{"address":"aws_instance.web","class":"configured","paths":["instance_type"],"source":"sweep"},
				{"address":"aws_s3_bucket.logs","class":"unconfirmed","source":"sweep"}],
			"omitted":3,"coverage":"12 swept","next":{"tool":"up","args":{"workspace_alias":"prod"}},"note":"Drift notices: …"}},
		{"workspace_alias":"dev","workspace_name":"dev","opened_at":"t","drift":{"coverage":"4 swept (first cycle at 1/4)"}}]}`
	shown := plainNorm(renderFor("turf_status", content, service.StaticSessionState{}))
	for _, want := range []string{
		"drift: 1 check_failed · 1 configured · 1 unconfirmed",
		"module.app.check.health · check_failed: health is 503.; retry later.",
		"aws_instance.web · configured · instance_type · via sweep",
		"aws_s3_bucket.logs · unconfirmed · via sweep",
		"…(+3 more)",
		"coverage: 12 swept",
		"drift: nothing open",
		"coverage: 4 swept (first cycle at 1/4)",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("turf_status drift missing %q:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "Drift notices:") {
		t.Fatalf("the drift note is the agent's:\n%s", shown)
	}
}

// The check fixtures are written as the server's check tool spells its result
// (internal/tools check.go checkResult, convergence.ChecksOfStates).
const (
	checkFailing = `{"outcome":"evaluated","workspace_alias":"prod","evaluated":"2026-12-18T20:01:02Z",
		"checks":{"passed":3,"failed":3,"errored":1,"unknown":1,"omitted":2,"not_passed":[
			{"address":"check.api","status":"fail","messages":["api answers 503."],"messages_omitted":1},
			{"address":"module.db.check.backup","status":"error","messages":["no such bucket"]},
			{"address":"check.cert","status":"unknown","reason":"reads aws_acm_certificate.web, which is not yet known"}]},
		"uncounted":4,
		"note":"5 check(s) on workspace prod did not pass: 3 failed. Read each one's messages, follow the operator's runbook for it, then call check with its names to verify."}`
	checkPassing = `{"outcome":"evaluated","workspace_alias":"default","evaluated":"2026-12-18T20:01:02Z","checks":{"passed":2},
		"note":"Every check evaluated on workspace default passes (2)."}`
	checkNoneDeclared = `{"outcome":"evaluated","workspace_alias":"default",
		"note":"No check was evaluated on workspace default: the configuration, as the last converged run left it, declares none."}`
	checkHeld = `{"outcome":"held","workspace_alias":"prod","next":{"tool":"apply","args":{"convergence_id":"p-7f3a"}},
		"note":"Convergence p-7f3a holds workspace prod, and that run evaluates the checks itself: each of its rounds carries them (rounds[].checks). Call check again once it has ended."}`
	checkPending = `{"outcome":"pending","workspace_alias":"prod",
		"note":"The engine did not answer within 5m. The evaluation goes on in the engine: with drift detection on its results are filed. Call check again with fewer names for a quicker answer."}`
	checkPendingWithID = `{"outcome":"pending","workspace_alias":"prod","evaluation_id":"inv_1gAe4Q4fGXAt5tgYZQf1e3eeb5OvJ2wUGL",
		"next":{"tool":"check","args":{"workspace_alias":"prod","evaluation_id":"inv_1gAe4Q4fGXAt5tgYZQf1e3eeb5OvJ2wUGL"}},
		"note":"The engine did not answer within 55 seconds. The evaluation goes on; call check with this evaluation_id to wait for it (kept a day by default)."}`
	checkUndeclared = `check.nope is not a check block the configuration declares; it declares: check.api, check.cert`
)

func TestCheck_Outcomes(t *testing.T) {
	for _, tc := range []struct {
		name, content, args, want string
	}{
		{"failing", checkFailing, `{"workspace_alias":"prod"}`, "Evaluate Checks prod · 3 passed · 3 failed · 1 unreadable · 1 unknown"},
		{"passing", checkPassing, `{}`, "Evaluate Checks default · passing · 2 passed"},
		{"named", checkPassing, `{"names":["check.api","check.db"]}`, "Evaluate Checks default · check.api, check.db · passing · 2 passed"},
		{"none declared", checkNoneDeclared, `{}`, "Evaluate Checks default · no checks declared"},
		{"held", checkHeld, `{"workspace_alias":"prod"}`, "Evaluate Checks prod · held · a run evaluates them"},
		{"held, another note", `{"outcome":"held","workspace_alias":"prod"}`, `{}`, "prod · held · a run evaluates them"},
		{"pending", checkPending, `{"workspace_alias":"prod"}`, "Evaluate Checks prod · pending · still evaluating in the engine"},
		{"pending, continuable", checkPendingWithID, `{"workspace_alias":"prod"}`,
			"Evaluate Checks prod · pending · evaluation inv_1gAe4Q4fGXAt5tgYZQf1e3eeb5OvJ2wUGL · continue with check"},
		{"continued, evaluated", checkPassing, `{"evaluation_id":"inv_1gAe4Q4fGXAt5tgYZQf1e3eeb5OvJ2wUGL"}`,
			"Evaluate Checks default · passing · 2 passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := plainNorm(renderWithArgs("turf_check", tc.content, tc.args, hiddenState{}, 1))
			if !strings.Contains(out, tc.want) {
				t.Fatalf("turf_check %s: %q, want %q", tc.name, out, tc.want)
			}
			if strings.Contains(out, "runbook") || strings.Contains(out, "Call check") || strings.Contains(out, "apply") {
				t.Fatalf("the note and next are the agent's: %q", out)
			}
		})
	}
}

func TestCheck_ListsWhatDidNotPass(t *testing.T) {
	shown := plainNorm(renderWithArgs("turf_check", checkFailing, `{"workspace_alias":"prod"}`, service.StaticSessionState{}, 10))
	for _, want := range []string{
		"check.api · failed: api answers 503. (+1 more)",
		"module.db.check.backup · unreadable: no such bucket",
		"check.cert · unknown · reads aws_acm_certificate.web, which is not yet known",
		"…(+2 more checks)",
		"…(+4 uncounted)",
		"evaluated 2026-12-18T20:01:02Z",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("turf_check missing %q:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "runbook") {
		t.Fatalf("the note is the agent's:\n%s", shown)
	}
}

func TestCheck_RunningAndRefused(t *testing.T) {
	msg := &types.Message{
		ToolStatus: types.ToolStatusRunning,
		ToolCall:   tools.ToolCall{Function: tools.FunctionCall{Name: "turf_check", Arguments: `{"workspace_alias":"prod","names":["check.api"]}`}},
	}
	b := turfToolRenderers()["turf_check"](animation.NewRuntime(), msg, hiddenState{})
	b.SetSize(120, 1)
	if out, want := plainNorm(b.View()), "Evaluate Checks prod · check.api · evaluating…"; !strings.Contains(out, want) {
		t.Errorf("running check: %q, want %q", out, want)
	}

	// A refused name arrives as an MCP error and leads with the names asked for.
	out := plainNorm(renderErrArgs("turf_check", checkUndeclared, `{"workspace_alias":"prod","names":["check.nope"]}`, service.StaticSessionState{}))
	if !strings.Contains(out, "Evaluate Checks check.nope · check.nope is not a check block") {
		t.Fatalf("turf_check refusal: %q", out)
	}
	out = plainNorm(renderErrArgs("turf_check", "workspace prod has no state yet", `{"workspace_alias":"prod"}`, service.StaticSessionState{}))
	if !strings.Contains(out, "Evaluate Checks prod · workspace prod has no state yet") {
		t.Fatalf("turf_check refusal without names: %q", out)
	}
}

func TestDriftClasses_CheckFailedLeadsInRed(t *testing.T) {
	if driftClasses[0].name != "check_failed" || driftClassColor("check_failed") != styles.Error {
		t.Fatalf("check_failed must lead the severity order, red: %+v", driftClasses[0])
	}
}

func TestSecondsWords(t *testing.T) {
	for in, want := range map[float64]string{0: "0s", 30: "30s", 90: "90s", 300: "5m", 3600: "1h", 5400: "90m", 86400: "1d", 0.5: "0.5s"} {
		if got := secondsWords(in); got != want {
			t.Errorf("secondsWords(%v) = %q, want %q", in, got, want)
		}
	}
}

// outputCore is output's result for fixture core, recorded.
const outputCore = `{"outputs":{"fan":{"sensitive":false,"type":["tuple",["string","string"]],"value":["v1-happy-buffalo-0","v1-happy-buffalo-1"]},
	"password":{"sensitive":true,"type":"string","value":"__cty_sensitive__"},
	"pet":{"sensitive":false,"type":"string","value":"v1-happy-buffalo"}},"workspace_alias":"default"}`

func TestOutput_Core(t *testing.T) {
	compact := plainNorm(renderFor("turf_output", outputCore, hiddenState{}))
	for _, want := range []string{"Read Outputs", "3 output(s) · 1 sensitive"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("output compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderFor("turf_output", outputCore, service.StaticSessionState{}))
	for _, want := range []string{`fan = ["v1-happy-buffalo-0", "v1-happy-buffalo-1"]`, "password = (sensitive value)", `pet = "v1-happy-buffalo"`} {
		if !strings.Contains(shown, want) {
			t.Fatalf("output expansion missing %q:\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "__cty_") || strings.Contains(shown, "tuple") {
		t.Fatalf("output leaked a sentinel or a type:\n%s", shown)
	}
	// Asked for one output by name, the line leads with it.
	one := plainNorm(renderWithArgs("turf_output", `{"outputs":{"pet":{"sensitive":false,"value":"x"}},"workspace_alias":"default"}`, `{"name":"pet"}`, hiddenState{}, 1))
	if !strings.Contains(one, "Read Outputs pet") {
		t.Fatalf("a named output should lead the line: %q", one)
	}
}

func TestStateList_ValuesTaintedDeposed(t *testing.T) {
	const content = `{"tofu_version":"1.12.6","workspace_alias":"default","lineage":"fa47e9cf","serial":5,"resources":[
		{"address":"random_password.db","mode":"managed","type":"random_password","name":"db","provider_name":"registry.opentofu.org/hashicorp/random","schema_version":3,
		 "values":{"length":20,"result":"__cty_sensitive__"},"sensitive_values":{"result":true}},
		{"address":"aws_instance.web","mode":"managed","type":"aws_instance","name":"web","provider_name":"registry.opentofu.org/hashicorp/aws","schema_version":1,
		 "tainted":true,"deposed":["00000001"],"identity":{"id":"i-123"}},
		{"address":"data.aws_ami.a","mode":"data","type":"aws_ami","name":"a","provider_name":"registry.opentofu.org/hashicorp/aws","schema_version":0}],
		"outputs":{"pet":{"sensitive":false,"value":"x"}},"warnings":["state records provider null, which the configuration no longer declares"]}`
	compact := plainNorm(renderFor("turf_state_list", content, hiddenState{}))
	for _, want := range []string{"List State", "3 resource(s) · 1 tainted · 1 deposed · 1 output(s) · serial 5"} {
		if !strings.Contains(compact, want) {
			t.Fatalf("state_list compact missing %q: %q", want, compact)
		}
	}
	shown := plainNorm(renderFor("turf_state_list", content, service.StaticSessionState{}))
	for _, want := range []string{
		"random_password.db", "length = 20", "result = (sensitive value)",
		"aws_instance.web · tainted · deposed 00000001 · identity",
		"data.aws_ami.a · data",
		"outputs:", `pet = "x"`,
		"⚠ state records provider null",
	} {
		if !strings.Contains(shown, want) {
			t.Fatalf("state_list expansion missing %q:\n%s", want, shown)
		}
	}
}

func TestTaint_Line(t *testing.T) {
	out := plainNorm(renderWithArgs("turf_taint", `{"workspace_alias":"default","addrs":["aws_instance.web","aws_instance.db"],"status":"tainted","serial":8}`,
		`{"addrs":["aws_instance.web","aws_instance.db"]}`, hiddenState{}, 1))
	if !strings.Contains(out, "Taint Resource aws_instance.web, aws_instance.db · tainted · serial 8") {
		t.Fatalf("taint line: %q", out)
	}
	un := plainNorm(renderFor("turf_untaint", `{"workspace_alias":"default","addrs":["aws_instance.web"],"status":"untainted","serial":9}`, hiddenState{}))
	if !strings.Contains(un, "Untaint Resource aws_instance.web · untainted · serial 9") {
		t.Fatalf("untaint line: %q", un)
	}
}

func TestProviderDescribe_Summary(t *testing.T) {
	const content = `{"schema_version":0,"provider":"registry.opentofu.org/hashicorp/random","type":"random_pet",
		"description": "Generates random pet names.",
		"properties": {"length": {"type": "number", "usage": "optional"},
		"id": {"type": "string", "usage": "computed", "sensitive": false}},
		"required": [], "identity_schema": null}`
	out := renderWithArgs("turf_provider_describe", content, `{"provider":"hashicorp/random","provider_version":"3.6.0","resource_type":"random_pet"}`, service.StaticSessionState{}, 1)
	for _, want := range []string{"Describe Provider", "random_pet", "2 attr(s)", "hashicorp/random", "length", "optional", "Generates random pet names"} {
		if !strings.Contains(out, want) {
			t.Fatalf("provider_describe missing %q: %q", want, out)
		}
	}
	if strings.Contains(plainNorm(out), "identity") {
		t.Fatalf("a type with no identity schema should not claim one: %q", out)
	}
}

// Asked for the builtin turf provider with no type, provider_describe answers with the
// provider's whole schema, which lists Turf's own actions.
func TestProviderDescribe_WholeProvider(t *testing.T) {
	const content = `{"provider":{"type":"","properties":{}},"resources":{},"data_sources":{},
		"actions":{"turf_action":{"type":"turf_action","properties":{"prompt":{"type":"string"}}}},"version":"0.0.0"}`
	out := plainNorm(renderWithArgs("turf_provider_describe", content, `{"provider":"terraform.io/builtin/turf"}`, service.StaticSessionState{}, 1))
	for _, want := range []string{"terraform.io/builtin/turf · 1 action(s)", "actions:", "turf_action"} {
		if !strings.Contains(out, want) {
			t.Fatalf("whole-provider describe missing %q: %q", want, out)
		}
	}
}

func TestProviderSearch_Summary(t *testing.T) {
	const content = `{"providers": [
		{"name": "hashicorp/aws", "version": "6.1.0", "description": "Amazon Web Services", "popularity": 0.98},
		{"name": "hashicorp/awscc", "version": "1.0.0", "description": "AWS Cloud Control", "popularity": 0.5}]}`
	out := renderWithArgs("turf_provider_search", content, `{"query":"aws"}`, service.StaticSessionState{}, 1)
	for _, want := range []string{"Search Providers", "aws", "2 result(s)", "hashicorp/aws", "6.1.0", "Amazon Web Services"} {
		if !strings.Contains(out, want) {
			t.Fatalf("provider_search missing %q: %q", want, out)
		}
	}
}

// TestRenderers_MasksSurviveToTheTimeline drives the real renderers with the payload a
// show_sensitive call produces — plaintext values plus their mask — and asserts nothing
// reaches the rendered line. This is the end the mask plumbing exists for.
func TestRenderers_MasksSurviveToTheTimeline(t *testing.T) {
	const secret = "hunter2"
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"turf_show", `{"planned_values":{},"resource_changes":[{
			"address": "random_password.pw", "change": {"actions": ["create"],
			"before": null, "after": {"result": "` + secret + `", "length": 16},
			"after_unknown": {}, "after_sensitive": {"result": true}}}]}`, "+ result = (sensitive value)"},
		{"turf_show", `{"planned_values":{},"resource_changes":[{
			"address": "random_pet.p", "change": {"actions": ["update"],
			"before": {"keepers": {"pw": "` + secret + `"}},
			"after": {"keepers": {"pw": "` + secret + `-next"}},
			"before_sensitive": {"keepers": {"pw": true}},
			"after_sensitive": {"keepers": {"pw": true}}}}]}`, "pw = (sensitive value)"},
		{"turf_output", `{
			"workspace_alias": "default",
			"outputs": {"pw": {"value": "` + secret + `", "sensitive": true},
			            "name": {"value": "plain", "sensitive": false}}
		}`, "pw = (sensitive value)"},
		{"turf_state_list", `{"workspace_alias":"default","resources":[{"address":"random_password.pw","mode":"managed","type":"random_password",
			"values":{"result":"` + secret + `"},"sensitive_values":{"result":true}}],
			"outputs":{"pw":{"value":"` + secret + `","sensitive":true}}}`, "result = (sensitive value)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := renderFor(tc.name, tc.content, service.StaticSessionState{})
			secretAbsent(t, out, secret, tc.name)
			if !strings.Contains(plainNorm(out), tc.want) {
				t.Fatalf("%s missing %q:\n%s", tc.name, tc.want, out)
			}
		})
	}
}

// The planfile fixtures: the server's own results on fixture core, recorded
// against a real engine (turf-mcp-server #208): a plan-only run's planned
// result, status and open with the planfile listed, the stale apply of a wrong
// digest, the apply that converged.
const planPlannedResult = `{"convergence_id":"p-0e49a64f","workspace_alias":"default","kind":"up","outcome":"planned","plan":{"uri":"turf://workspaces/default/convergences/p-0e49a64f/rounds/1/plan","digest":"sha256:3bc99a231f7fc3f827395566250581761ba4cebea55abcb2f6e6fb625f554196","add":1,"change":0,"destroy":0},"planfile":{"ref":"p-0e49a64f","digest":"sha256:3bc99a231f7fc3f827395566250581761ba4cebea55abcb2f6e6fb625f554196","expires_at":"2026-11-02T10:12:56Z"},"rounds":[{"round":1,"status":"planned","planned":1,"deferred":0,"applied":0}],"note":"The plan is sealed as planfile p-0e49a64f and the convergence is over: nothing applied, the workspace free. Review it with show (planfile p-0e49a64f; plan.uri reads the same document) and, where a policy tool is yours, hand it the document. To apply exactly this plan — from this server, or from another that opens the workspace — call apply with workspace_alias, planfile p-0e49a64f and plan_digest, the digest you read (planfile.digest): that call is the approval, and the engine refuses any other digest. It applies only while nothing has moved: an edit to the configuration, a change to the state, or another convergence on the workspace makes it stale. It expires at 2026-11-02T10:12:56Z. To plan again, run up (plan_only for another planfile).","ended":true,"next":{"tool":"apply","args":{"planfile":"p-0e49a64f","workspace_alias":"default"}}}`

const statusWithPlanfile = `{"workspaces":[{"workspace_alias":"default","config_alias":"default","config_path":"/var/folders/1l/g4fb_0m924g88y56p24h2hfm0000gn/T/TestZZRecordPlanfileFixtures593876303/003","workspace_name":"default","backend_type":"local","state_path":"/private/var/folders/1l/g4fb_0m924g88y56p24h2hfm0000gn/T/TestZZRecordPlanfileFixtures593876303/003/terraform.tfstate","lineage":"a64a73da-30da-7c46-63d2-c72f7fe3665d","opened_at":"2026-11-01T10:12:50Z","planfiles":[{"ref":"p-0e49a64f","kind":"up","digest":"sha256:3bc99a231f7fc3f827395566250581761ba4cebea55abcb2f6e6fb625f554196","planned":1,"expires_at":"2026-11-02T10:12:56Z"}]}]}`

const openWithPlanfile = `{"workspace_alias":"default","config_alias":"default","config_path":"/var/folders/1l/g4fb_0m924g88y56p24h2hfm0000gn/T/TestZZRecordPlanfileFixtures593876303/003","workspace_name":"default","backend_type":"local","state_path":"/private/var/folders/1l/g4fb_0m924g88y56p24h2hfm0000gn/T/TestZZRecordPlanfileFixtures593876303/003/terraform.tfstate","lineage":"a64a73da-30da-7c46-63d2-c72f7fe3665d","serial":1,"resource_count":0,"planfiles":[{"ref":"p-0e49a64f","kind":"up","digest":"sha256:3bc99a231f7fc3f827395566250581761ba4cebea55abcb2f6e6fb625f554196","planned":1,"expires_at":"2026-11-02T10:12:56Z"}]}`

const applyPlanfileStale = `{"convergence_id":"p-9b9ca992","workspace_alias":"default","kind":"up","outcome":"stale","rounds":[{"round":1,"status":"cancelled","planned":0,"deferred":0,"applied":0,"stale_reason":"the planfile's plan digest is sha256:3bc99a231f7fc3f827395566250581761ba4cebea55abcb2f6e6fb625f554196, not the sha256:0000 this convergence names: the plan approved is not the plan sealed"}],"note":"The configuration changed, or no longer loads, after this plan was made (rounds[].stale_reason), so nothing was applied. If it no longer loads, fix what stale_reason names; then run up to plan it again and review the new plan. Don't edit between up and apply.","ended":true,"next":{"tool":"up","args":{"workspace_alias":"default"}}}`

const applyPlanfileConverged = `{"convergence_id":"p-fc14679f","workspace_alias":"default","kind":"up","outcome":"converged","rounds":[{"round":1,"status":"applied","approval":"planfile","planned":1,"deferred":0,"applied":1}],"note":"Done: nothing is left deferred. Read outputs with output, and state with state_list or show.","ended":true}`

// A plan-only run ends planned: the line carries the plan's tally and the
// planfile's short digest with no totals (nothing applied); the expansion adds a
// planfile: row.
func TestConvergence_Planned(t *testing.T) {
	full := plainNorm(renderFor("turf_plan", planPlannedResult, service.StaticSessionState{}))
	for _, want := range []string{"Plan", "p-0e49a64f", "deploy", "planned", "+1", "planfile sha256:3bc99a231f7f", "planfile:",
		"expires 2026-11-02T10:12:56Z", "round 1 · planned · 1 planned"} {
		if !strings.Contains(full, want) {
			t.Fatalf("planned missing %q:\n%s", want, full)
		}
	}
	if strings.Contains(full, "plan_digest=") {
		t.Fatalf("the digest is the approver's to read, never pre-filled:\n%s", full)
	}
	if compact := plainNorm(renderFor("turf_plan", planPlannedResult, hiddenState{})); strings.Contains(compact, "applied") {
		t.Fatalf("planned compact should count nothing applied: %q", compact)
	}
}

// Applying a planfile: a wrong digest ends the new convergence stale, with the
// engine's reason under the round; the right one converges with the round
// approved by the planfile.
func TestConvergence_PlanfileApply(t *testing.T) {
	stale := plainNorm(renderFor("turf_apply", applyPlanfileStale, service.StaticSessionState{}))
	for _, want := range []string{"Apply", "p-9b9ca992", "deploy", "stale", "stale: the planfile's plan digest is",
		"the plan approved is not the plan sealed"} {
		if !strings.Contains(stale, want) {
			t.Fatalf("stale missing %q:\n%s", want, stale)
		}
	}
	done := plainNorm(renderFor("turf_apply", applyPlanfileConverged, service.StaticSessionState{}))
	for _, want := range []string{"Apply", "p-fc14679f", "deploy", "converged", "1 applied", "approved by planfile"} {
		if !strings.Contains(done, want) {
			t.Fatalf("converged missing %q:\n%s", want, done)
		}
	}
}

// open and status list the planfiles a workspace holds; show's head names a
// planfile it reads.
func TestWorkspace_ListsPlanfiles(t *testing.T) {
	const row = "planfile p-0e49a64f · deploy · 1 planned · sha256:3bc99a231f7f · expires 2026-11-02T10:12:56Z"
	open := plainNorm(renderFor("turf_open", openWithPlanfile, service.StaticSessionState{}))
	for _, want := range []string{"planfiles:", row} {
		if !strings.Contains(open, want) {
			t.Fatalf("open missing %q:\n%s", want, open)
		}
	}
	if status := plainNorm(renderFor("turf_status", statusWithPlanfile, service.StaticSessionState{})); !strings.Contains(status, row) {
		t.Fatalf("status missing %q:\n%s", row, status)
	}
	head := plainNorm(renderWithArgs("turf_show", `{"format_version":"1.2","resource_changes":[]}`,
		`{"planfile":"p-0e49a64f","show_sensitive":true}`, service.StaticSessionState{}, 0))
	if !strings.Contains(head, "plan · planfile p-0e49a64f") {
		t.Fatalf("show's head does not name the planfile: %q", head)
	}
}

// The console link is the one URL in a result that is the reader's: the
// expansion leads with it, for a round and for a workspace alike; a result
// without one shows no console row.
func TestConsoleLinkIsShownFirst(t *testing.T) {
	linked := strings.Replace(planRound1, `"convergence_id"`,
		`"console_url":"http://127.0.0.1:8873/w/fa47e9cf?round=p-9bc1215f.1","convergence_id"`, 1)
	shown := plainNorm(renderFor("turf_plan", linked, service.StaticSessionState{}))
	i, j := strings.Index(shown, "console:"), strings.Index(shown, "plan:")
	if i < 0 || !strings.Contains(shown, "http://127.0.0.1:8873/w/fa47e9cf?round=p-9bc1215f.1") || j < i {
		t.Fatalf("plan expanded should lead with the console link:\n%s", shown)
	}
	if compact := plainNorm(renderFor("turf_plan", linked, hiddenState{})); strings.Contains(compact, "8873") {
		t.Fatalf("the compact line is not the place for a URL: %q", compact)
	}
	if plain := plainNorm(renderFor("turf_plan", planRound1, service.StaticSessionState{})); strings.Contains(plain, "console:") {
		t.Fatalf("no console known, no console row:\n%s", plain)
	}

	const open = `{"workspace_alias":"default","config_alias":"default","config_path":"/work/v1-run/core",
		"workspace_name":"default","backend_type":"local","state_path":"/work/v1-run/core/terraform.tfstate",
		"lineage":"fa47e9cf","console_url":"http://127.0.0.1:8873/w/fa47e9cf","serial":5,"resource_count":6}`
	if shown := plainNorm(renderFor("turf_open", open, service.StaticSessionState{})); !strings.Contains(shown, "console:") ||
		!strings.Contains(shown, "http://127.0.0.1:8873/w/fa47e9cf") {
		t.Fatalf("turf_open expansion missing the console link:\n%s", shown)
	}
}

// Drift sources (1.6). The fixtures are written as the v1.6.0 server's
// driftSourcesResult and driftSettingsFact spell them (no engine with a
// registered source was at hand to record from).
const (
	driftSourcesTwo = `{"sources":[
		{"name":"prod-us-west-2","description":"EKS prod, us-west-2","providers":[
			{"provider":"registry.opentofu.org/hashicorp/kubernetes","heard":"heard 4m ago"},
			{"provider":"registry.opentofu.org/hashicorp/helm","heard":"never heard"}],
			"workspaces":2,"post":"/turf.Signals/prod-us-west-2/Post","watch_set":"/turf.Signals/prod-us-west-2/WatchSet"},
		{"name":"prod-us-east-1","providers":[
			{"provider":"registry.opentofu.org/hashicorp/kubernetes","heard":"heard under a minute ago"}],
			"workspaces":1,"post":"/turf.Signals/prod-us-east-1/Post","watch_set":"/turf.Signals/prod-us-east-1/WatchSet"}],
		"note":"A workspace binds one of its provider configurations to a source with drift({ sources: [{ source, provider }] })."}`
	driftSourcesNone = `{"sources":[],"note":"No drift source is registered on this engine."}`

	driftConfiguredWithSources = `{"outcome":"configured","workspace_alias":"prod",
		"settings":{"settle":30,"sweep":3600,"sources":[
			{"source":"prod-us-west-2","provider":"provider[\"registry.opentofu.org/hashicorp/kubernetes\"]","description":"EKS prod, us-west-2","heard":"heard 4m ago","post":"/turf.Signals/prod-us-west-2/Post","watch_set":"/turf.Signals/prod-us-west-2/WatchSet"},
			{"source":"retired","provider":"provider[\"registry.opentofu.org/hashicorp/kubernetes\"].east","heard":"not registered","post":"/turf.Signals/retired/Post","watch_set":"/turf.Signals/retired/WatchSet"}]},
		"ended":true,"note":"Call watch to wait for drift."}`
)

func TestDriftSources_Lines(t *testing.T) {
	out := plainNorm(renderWithArgs("turf_drift_sources", driftSourcesTwo, `{}`, service.StaticSessionState{}, 10))
	for _, want := range []string{
		"List Drift Sources",
		"2 sources",
		"prod-us-west-2 · EKS prod, us-west-2 · 2 workspaces",
		"registry.opentofu.org/hashicorp/kubernetes · heard 4m ago",
		"registry.opentofu.org/hashicorp/helm · never heard",
		"prod-us-east-1 · 1 workspace",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("drift_sources missing %q:\n%s", want, out)
		}
	}
	for _, never := range []string{"turf.Signals", "binds one of its"} {
		if strings.Contains(out, never) {
			t.Errorf("drift_sources draws %q (the operator's paths and the agent's note are not drawn):\n%s", never, out)
		}
	}

	none := plainNorm(renderWithArgs("turf_drift_sources", driftSourcesNone, `{"provider":"hashicorp/kubernetes"}`, hiddenState{}, 1))
	if !strings.Contains(none, "List Drift Sources hashicorp/kubernetes · none registered") {
		t.Errorf("drift_sources, none: %q", none)
	}
}

func TestDriftConfig_Sources(t *testing.T) {
	out := plainNorm(renderWithArgs("turf_drift", driftConfiguredWithSources, `{"workspace_alias":"prod"}`, service.StaticSessionState{}, 10))
	for _, want := range []string{
		"Configure Drift prod · detection on · settle 30s · sweep 1h · 2 sources",
		`provider["registry.opentofu.org/hashicorp/kubernetes"] → prod-us-west-2 · EKS prod, us-west-2 · heard 4m ago`,
		`provider["registry.opentofu.org/hashicorp/kubernetes"].east → retired · not registered`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("drift with sources missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "turf.Signals") || strings.Contains(out, "Call watch") {
		t.Errorf("drift with sources draws the watcher's paths or the note:\n%s", out)
	}
}

func TestInit_BySource(t *testing.T) {
	const pinned = "oci://ghcr.io/turfbuild/turf-examples/package//terraform/aws/lambda-fleet?digest=sha256:e994cd5ae4dc6c00922c4ea2736b970affa8d4229af265420e60dd8de3caf066"
	content := `{"config_alias":"fleet","path":"","config_source":"` + pinned + `","requested_source":"oci://ghcr.io/turfbuild/turf-examples/package//terraform/aws/lambda-fleet?tag=1.1.0",
		"backend":{"type":"local","defaulted":true},"workspace":"default"}`
	out := plainNorm(renderWithArgs("turf_init", content, `{"source":"oci://ghcr.io/turfbuild/turf-examples/package//terraform/aws/lambda-fleet?tag=1.1.0","config_alias":"fleet"}`, hiddenState{}, 1))
	if !strings.Contains(out, "Init Configuration fleet · "+pinned[:40]) {
		t.Errorf("init by source, alias: %q", out)
	}

	unnamed := `{"config_alias":"default","config_source":"` + pinned + `","backend":{"type":"local","defaulted":true},"workspace":"default"}`
	out = plainNorm(renderWithArgs("turf_init", unnamed, `{"source":"x"}`, hiddenState{}, 1))
	if !strings.Contains(out, "Init Configuration "+pinned[:40]) {
		t.Errorf("init by source, unnamed: %q", out)
	}

	// Running, and a failed call, lead with the source the request named.
	msg := &types.Message{
		ToolStatus: types.ToolStatusRunning,
		ToolCall:   tools.ToolCall{Function: tools.FunctionCall{Name: "turf_init", Arguments: `{"source":"oci://ghcr.io/acme/pkg?tag=1"}`}},
	}
	if got := errorTarget(msg); got != "oci://ghcr.io/acme/pkg?tag=1" {
		t.Errorf("init by source, target %q", got)
	}
}

// Named stacks and identity tokens (1.7). The fixtures in testdata/stacks-1.7 are
// the results a server built for 1.7 (v1.6.0-16-g3749f6d703) returned over stdio,
// against a real engine started as an issuer, for a configuration that declares
// identity_token "aws" and a provider block with for_each: init with and without
// a stack, open before the engine ran and after, status, one up through its plan
// and apply, and state_list. open-unnamed and up-unnamed-start are the same state
// opened by a second server run that left the stack's name out: another workspace,
// with another token subject. Paths are shortened to /work/network and each
// provider's hash list is cut to two entries; nothing else is edited.
func stackFixture(t *testing.T, name string) string {
	t.Helper()
	return strings.TrimSpace(readTestdata(t, filepath.Join("stacks-1.7", name)))
}

func TestInit_StackAndIdentityTokens(t *testing.T) {
	// config_alias defaults to the stack's name, so the name leads and is not
	// said twice.
	named := plainNorm(renderFor("turf_init", stackFixture(t, "init-stack.json"), hiddenState{}))
	if want := "Init Configuration network · /work/network · backend local (default) · 1 provider(s) · 2 variable(s) · 1 output(s) · 1 identity token(s)"; !strings.Contains(plainFlat(named), want) {
		t.Errorf("init, named stack:\n got %q\nwant %q", plainFlat(named), want)
	}
	if strings.Contains(named, "stack network") {
		t.Errorf("the stack's name leads the line already: %q", named)
	}

	// An alias of another name leads, and the stack follows it.
	aliased := plainFlat(renderFor("turf_init", stackFixture(t, "init-stack-alias.json"), hiddenState{}))
	if want := "Init Configuration web · stack network · /work/network · backend local (default)"; !strings.Contains(aliased, want) {
		t.Errorf("init, alias and stack:\n got %q\nwant %q", aliased, want)
	}

	shown := plainNorm(renderFor("turf_init", stackFixture(t, "init-stack.json"), service.StaticSessionState{}))
	for _, want := range []string{"identity tokens:", "aws · audience sts.amazonaws.com", "aws_identity_token string required ephemeral"} {
		if !strings.Contains(shown, want) {
			t.Errorf("init expansion missing %q:\n%s", want, shown)
		}
	}

	// No stack: the path leads as before, and the tokens are still counted. A
	// lock file Terraform wrote brings tofu init's warning, expanded only.
	unnamed := plainFlat(renderFor("turf_init", stackFixture(t, "init-unnamed.json"), hiddenState{}))
	if want := "Init Configuration /work/network · backend local (default) · 1 provider(s) · 2 variable(s) · 1 output(s) · 1 identity token(s)"; !strings.Contains(unnamed, want) {
		t.Errorf("init, no stack:\n got %q\nwant %q", unnamed, want)
	}
	if strings.Contains(unnamed, "stack") || strings.Contains(unnamed, "Dependency lock file") {
		t.Errorf("init, no stack, draws a stack or the lock file warning on the compact line: %q", unnamed)
	}
	shown = plainFlat(renderFor("turf_init", stackFixture(t, "init-unnamed.json"), service.StaticSessionState{}))
	for _, want := range []string{
		"lock file updated",
		"⚠ Dependency lock file entries automatically updated: registry.terraform.io/hashicorp/random => registry.opentofu.org/hashicorp/random (3.6.0).",
		"not byte-for-byte identical to the Terraform registry's",
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("init expansion missing %q:\n%s", want, shown)
		}
	}
}

// plainFlat is plainNorm with wrapped lines joined, for asserting on a line that
// is longer than the test's terminal.
func plainFlat(s string) string {
	return oneLine(s)
}

// A stack name the server refuses leads the error line: the request's stack is
// init's first target argument.
func TestInit_RefusedStackNameLeadsTheError(t *testing.T) {
	out := plainFlat(renderErrArgs("turf_init", stackFixture(t, "init-badname.txt"), `{"path":"/work/network","stack":"my stack"}`, hiddenState{}))
	if want := `Init Configuration my stack · stack name "my stack" may only contain [a-zA-Z0-9_-]`; !strings.Contains(out, want) {
		t.Errorf("init, refused stack name:\n got %q\nwant %q", out, want)
	}
	// With no stack asked for, the path leads as it did.
	out = plainFlat(renderErrArgs("turf_init", "no such directory", `{"path":"/work/network"}`, hiddenState{}))
	if !strings.Contains(out, "Init Configuration /work/network · no such directory") {
		t.Errorf("init error, no stack: %q", out)
	}
}

func TestWorkspaceOpen_NamedStack(t *testing.T) {
	after := stackFixture(t, "open-after.json")
	compact := plainNorm(renderFor("turf_open", after, hiddenState{}))
	if want := "Open Workspace network.default · local · /work/network · 2 resource(s)"; !strings.Contains(compact, want) {
		t.Errorf("open, named stack:\n got %q\nwant %q", compact, want)
	}
	if strings.Contains(compact, "issuer") {
		t.Errorf("the identity block is the expansion's: %q", compact)
	}
	shown := plainNorm(renderFor("turf_open", after, service.StaticSessionState{}))
	for _, want := range []string{
		"identity:",
		"aws_identity_token ← aws · audience sts.amazonaws.com",
		"issuer https://issuer.example.com/turf",
		"plan subject project:platform:stack:network:deployment:default:operation:plan",
		"apply subject project:platform:stack:network:deployment:default:operation:apply",
		"http://127.0.0.1:8879/w/network.default",
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("open expansion missing %q:\n%s", want, shown)
		}
	}

	// Before the engine runs there is no issuer and no subject: the bindings, and
	// the server's note saying why.
	before := plainNorm(renderFor("turf_open", stackFixture(t, "open-before.json"), service.StaticSessionState{}))
	for _, want := range []string{
		"Open Workspace network.default · local · /work/network · 0 resource(s)",
		"aws_identity_token ← aws · audience sts.amazonaws.com",
		"the engine is not running, so its issuer and the tokens' subject are not known yet: status shows them once it is",
	} {
		if !strings.Contains(before, want) {
			t.Errorf("open before the engine runs, missing %q:\n%s", want, before)
		}
	}
	if strings.Contains(before, "issuer https") || strings.Contains(before, "plan subject") {
		t.Errorf("open before the engine runs draws an issuer or a subject:\n%s", before)
	}

	// An alias the caller chose leads, and the id follows it.
	aliased := strings.Replace(after, `"workspace_alias": "default"`, `"workspace_alias": "prod"`, 1)
	if out := plainNorm(renderFor("turf_open", aliased, hiddenState{})); !strings.Contains(out, "Open Workspace prod · network.default · local · /work/network") {
		t.Errorf("open, alias and named stack: %q", out)
	}

	// The same state opened with the name left out is another workspace: "default",
	// known by its lineage, which is what its subjects name.
	unnamed := plainNorm(renderFor("turf_open", stackFixture(t, "open-unnamed.json"), service.StaticSessionState{}))
	for _, want := range []string{
		"Open Workspace default · local · /work/network · 2 resource(s)",
		"plan subject project:platform:stack:f273cb1e-0eb0-177d-d253-b4476d318dee:deployment:default:operation:plan",
	} {
		if !strings.Contains(unnamed, want) {
			t.Errorf("open, no stack, missing %q:\n%s", want, unnamed)
		}
	}
}

func TestWorkspaceShow_NamedStack(t *testing.T) {
	status := stackFixture(t, "status.json")
	compact := plainNorm(renderFor("turf_status", status, hiddenState{}))
	if !strings.Contains(compact, "Workspace Status network.default · /work/network") {
		t.Errorf("status, named stack: %q", compact)
	}
	shown := plainNorm(renderFor("turf_status", status, service.StaticSessionState{}))
	for _, want := range []string{
		"network.default · local · /work/network · opened 2026-12-13T22:37:01Z",
		"identity:",
		"aws_identity_token ← aws · audience sts.amazonaws.com",
		"issuer https://issuer.example.com/turf",
		"plan subject project:platform:stack:network:deployment:default:operation:plan",
		"apply subject project:platform:stack:network:deployment:default:operation:apply",
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("status expansion missing %q:\n%s", want, shown)
		}
	}
	aliased := strings.Replace(status, `"workspace_alias": "default"`, `"workspace_alias": "prod"`, 1)
	if out := plainNorm(renderFor("turf_status", aliased, service.StaticSessionState{})); !strings.Contains(out, "prod · network.default · local · /work/network") {
		t.Errorf("status, alias and named stack:\n%s", out)
	}
}

// The issuer and the subjects are copied into a cloud's trust policy, so they
// must reach the screen whole however narrow the terminal is. line() wraps to the
// width and does not truncate, so a long subject may continue on the next line
// (a reader can join it again), but none of it is dropped and no ellipsis stands
// in for it. 60 columns is narrower than the subject of an unnamed stack, which
// names a lineage and is the longest there is.
func TestIdentity_WholeAtNarrowWidth(t *testing.T) {
	noSpace := func(s string) string { return strings.Join(strings.Fields(ansiRE.ReplaceAllString(s, "")), "") }
	for _, tc := range []struct {
		tool, fixture string
		want          []string
	}{
		{"turf_open", "open-after.json", []string{
			"https://issuer.example.com/turf",
			"project:platform:stack:network:deployment:default:operation:plan",
			"project:platform:stack:network:deployment:default:operation:apply",
		}},
		{"turf_open", "open-unnamed.json", []string{
			"https://issuer.example.com/turf",
			"project:platform:stack:f273cb1e-0eb0-177d-d253-b4476d318dee:deployment:default:operation:plan",
			"project:platform:stack:f273cb1e-0eb0-177d-d253-b4476d318dee:deployment:default:operation:apply",
		}},
		{"turf_status", "status.json", []string{
			"https://issuer.example.com/turf",
			"project:platform:stack:network:deployment:default:operation:plan",
			"project:platform:stack:network:deployment:default:operation:apply",
		}},
	} {
		out := renderAtWidth(tc.tool, stackFixture(t, tc.fixture), "", service.StaticSessionState{}, 60, 10)
		for _, ln := range strings.Split(ansiRE.ReplaceAllString(out, ""), "\n") {
			if n := len([]rune(strings.TrimRight(ln, " "))); n > 60 {
				t.Errorf("%s %s: a line is %d columns wide, so the 60-column render is not what is tested: %q", tc.tool, tc.fixture, n, ln)
			}
		}
		if strings.Contains(out, "…") {
			t.Errorf("%s %s at 60 columns cuts a value:\n%s", tc.tool, tc.fixture, out)
		}
		flat := noSpace(out)
		for _, want := range tc.want {
			if !strings.Contains(flat, want) {
				t.Errorf("%s %s at 60 columns: %q is not whole:\n%s", tc.tool, tc.fixture, want, out)
			}
		}
	}
}

// A named stack's workspace leads the convergence line by its id where the
// unnamed alias "default" would show nothing; an alias the caller chose still
// leads alone.
func TestConvergence_NamedStackLeadsWithItsID(t *testing.T) {
	for _, tc := range []struct {
		tool, fixture, want string
	}{
		{"turf_up", "up-start.json", "Up network.default · p-4b33863c · round 1 · awaiting plan"},
		{"turf_plan", "up-1.json", "Plan network.default · p-4b33863c · deploy · round 1 · +2 · 1 output change(s) · awaiting approval"},
		{"turf_apply", "up-2.json", "Apply network.default · p-4b33863c · deploy · converged · 2 applied"},
	} {
		if out := plainNorm(renderFor(tc.tool, stackFixture(t, tc.fixture), hiddenState{})); !strings.Contains(out, tc.want) {
			t.Errorf("%s %s:\n got %q\nwant %q", tc.tool, tc.fixture, out, tc.want)
		}
	}
	aliased := strings.Replace(stackFixture(t, "up-start.json"), `"workspace_alias": "default"`, `"workspace_alias": "prod"`, 1)
	if out := plainNorm(renderFor("turf_up", aliased, hiddenState{})); !strings.Contains(out, "Up prod · p-4b33863c · round 1") {
		t.Errorf("up, alias and named stack: %q", out)
	}
	// The expansion is as it was: the plan's own diagnostics already say what was
	// minted.
	shown := plainFlat(renderFor("turf_plan", stackFixture(t, "up-1.json"), service.StaticSessionState{}))
	if !strings.Contains(shown, "identity_token.aws is minted for the plan as subject project:platform:stack:network:deployment:default:operation:plan") {
		t.Errorf("plan expansion:\n%s", shown)
	}
}

// A workspace of no stack draws as it did before 1.7: the convergence line names
// no workspace for the alias "default", and open and status say "default". The
// whole line is compared, so nothing is added either.
func TestUnnamedWorkspacesDrawAsBefore(t *testing.T) {
	line := func(out string) string {
		return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(plainFlat(out)), "✓✗ "))
	}
	for _, tc := range []struct {
		tool, content, want string
	}{
		{"turf_up", stackFixture(t, "up-unnamed-start.json"), "Up p-468b0e0b · round 1 · awaiting plan"},
		{"turf_open", stackFixture(t, "open-unnamed.json"), "Open Workspace default · local · /work/network · 2 resource(s)"},
		{"turf_up", upAwaitingPlan, "Up p-9bc1215f · round 1 · awaiting plan"},
		{"turf_open", openUnfollowed, "Open Workspace default · local · /work/core · 0 resource(s) · holds p-9bc1215f · deploy · awaiting plan · round 1"},
		{"turf_status", statusHolding, "Workspace Status default · /work/core · holds p-9bc1215f · deploy · awaiting plan · round 1"},
		{"turf_init", initCore, "Init Configuration /work/v1-run/core · backend local (default) · 2 provider(s) · 1 variable(s) · 3 output(s)"},
	} {
		if got := line(renderFor(tc.tool, tc.content, hiddenState{})); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.tool, got, tc.want)
		}
	}
}

// A resource bound to one instance of a provider block with for_each names the
// instance: the provider, the block's alias and the instance's key.
func TestStateList_ProviderKey(t *testing.T) {
	content := stackFixture(t, "state-list.json")
	shown := plainNorm(renderFor("turf_state_list", content, service.StaticSessionState{}))
	for _, want := range []string{
		`random_pet.name["east"] · provider random.region["east"]`,
		`random_pet.name["west"] · provider random.region["west"]`,
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("state_list expansion missing %q:\n%s", want, shown)
		}
	}
	if compact := plainNorm(renderFor("turf_state_list", content, hiddenState{})); !strings.Contains(compact, "List State 2 resource(s) · 1 output(s) · serial 3") || strings.Contains(compact, "provider") {
		t.Errorf("state_list compact: %q", compact)
	}
	// A resource of an ordinary provider block, aliased or not, names none.
	plainRow := plainNorm(renderFor("turf_state_list", `{"resources":[{"address":"aws_instance.web","mode":"managed","type":"aws_instance","provider_alias":"west"}]}`, service.StaticSessionState{}))
	if strings.Contains(plainRow, "provider") {
		t.Errorf("state_list names a provider for a resource with no provider_key:\n%s", plainRow)
	}
}

// TestSummarizePlanDoc_SensitivityOnly: an import or a move beside it is something else
// the update does.
func TestSummarizePlanDoc_SensitivityOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		row, change string
		want        int
	}{
		"alone":     {"", "", 1},
		"an import": {"", `"importing": {"id": "i-1"},`, 0},
		"a move":    {`"previous_address": "t.old",`, "", 0},
	} {
		var v showView
		if err := json.Unmarshal([]byte(`{"resource_changes": [{"address": "t.x", `+tc.row+` "change": {"actions": ["update"], `+tc.change+`
			"before": {"pw": "x"}, "after": {"pw": "x"}, "before_sensitive": {}, "after_sensitive": {"pw": true}}}]}`), &v); err != nil {
			t.Fatal(err)
		}
		if got := summarizePlanDoc(v).SensitivityOnly; got != tc.want {
			t.Errorf("%s: %d sensitivity-only update(s); want %d", name, got, tc.want)
		}
	}
}
