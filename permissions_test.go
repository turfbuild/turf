package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker-agent/pkg/config/latest"
	"github.com/docker/docker-agent/pkg/permissions"
	"github.com/docker/docker-agent/pkg/tools"
	"github.com/docker/docker-agent/pkg/tools/builtin/filesystem"
	"github.com/docker/docker-agent/pkg/tools/builtin/memory"
	"github.com/docker/docker-agent/pkg/tools/builtin/todo"
	"github.com/docker/docker-agent/pkg/tools/mcp"
)

func toolSet(names []string) map[string]struct{} {
	m := make(map[string]struct{}, len(names))
	for _, n := range names {
		m[n] = struct{}{}
	}
	return m
}

// isDestructive reports whether a tool's MCP annotations mark it destructive.
// DestructiveHint is *bool: nil (unspecified) is treated as not-destructive —
// turf's server sets an explicit true on the tools that mutate live infra.
func isDestructive(t tools.Tool) bool {
	return t.Annotations.DestructiveHint != nil && *t.Annotations.DestructiveHint
}

// destructiveNoConfirm names the tools that are server-annotated destructive yet
// deliberately neither permission-gated nor persona-confirmed, because they
// authorize no new change to infrastructure. Kept as an explicit, reviewable
// exception so the "every destructive tool is accounted for" guard still holds for
// every other destructive tool.
var destructiveNoConfirm = map[string]struct{}{
	"turf_cancel":  {}, // ends a convergence: in-flight work finishes, the rest is abandoned
	"turf_taint":   {}, // marks for replacement; the replace is in the next plan, which is approved
	"turf_untaint": {}, // lifts that mark; likewise applies nothing by itself
	"turf_destroy": {}, // stops at its plan gate; the persona confirms every destroy plan before turf_apply
}

// TestPermissionListsConsistent checks the curated lists are internally coherent,
// independent of whether turf-mcp-server is present: every entry carries the
// turf_ prefix, preApprovedTurfTools has no duplicates, and agentConfirmTurfTools
// (a documentation/drift subset — all turf tools are pre-approved) is fully
// contained in preApprovedTurfTools.
func TestPermissionListsConsistent(t *testing.T) {
	allow := toolSet(preApprovedTurfTools)

	seen := map[string]struct{}{}
	for _, n := range preApprovedTurfTools {
		if !strings.HasPrefix(n, "turf_") {
			t.Errorf("pre-approved entry %q is missing the turf_ prefix", n)
		}
		if _, dup := seen[n]; dup {
			t.Errorf("pre-approved %q is listed more than once", n)
		}
		seen[n] = struct{}{}
	}

	for _, n := range agentConfirmTurfTools {
		if !strings.HasPrefix(n, "turf_") {
			t.Errorf("agent-confirm entry %q is missing the turf_ prefix", n)
		}
		if _, ok := allow[n]; !ok {
			t.Errorf("agent-confirm %q must also be pre-approved (all turf tools are)", n)
		}
	}
}

// assertBuiltinList ties one per-toolset pre-approval list to that toolset's own
// tool-name constants, so an upstream rename (or a new tool) fails CI until the list
// is consciously updated. It also rejects duplicates and accidental turf_ entries
// (those belong in preApprovedTurfTools).
func assertBuiltinList(t *testing.T, toolset string, got, wantNames []string) {
	t.Helper()
	want := toolSet(wantNames)
	seen := map[string]struct{}{}
	for _, n := range got {
		if strings.HasPrefix(n, "turf_") {
			t.Errorf("%s pre-approval %q looks like a turf_ server tool — it belongs in preApprovedTurfTools", toolset, n)
		}
		if _, dup := seen[n]; dup {
			t.Errorf("%s pre-approval %q is listed more than once", toolset, n)
		}
		seen[n] = struct{}{}
	}
	for n := range want {
		if _, ok := seen[n]; !ok {
			t.Errorf("%s tool %q is not pre-approved — add it to the pre-approval list", toolset, n)
		}
	}
	for n := range seen {
		if _, ok := want[n]; !ok {
			t.Errorf("%s pre-approval %q is not a real %s toolset tool (stale entry)", toolset, n, toolset)
		}
	}
}

// TestBuiltinPreApprovalMatchesToolsets ties each per-toolset pre-approval list to
// the toolset package's own tool-name constants, so a rename/addition upstream
// forces a conscious update to the turf lists.
func TestBuiltinPreApprovalMatchesToolsets(t *testing.T) {
	assertBuiltinList(t, "memory", preApprovedMemoryTools, []string{
		memory.ToolNameAddMemory,
		memory.ToolNameGetMemories,
		memory.ToolNameDeleteMemory,
		memory.ToolNameSearchMemories,
		memory.ToolNameUpdateMemory,
	})
	assertBuiltinList(t, "filesystem", preApprovedFilesystemTools, []string{
		filesystem.ToolNameReadFile,
		filesystem.ToolNameReadMultipleFiles,
		filesystem.ToolNameEditFile,
		filesystem.ToolNameWriteFile,
		filesystem.ToolNameDirectoryTree,
		filesystem.ToolNameListDirectory,
		filesystem.ToolNameSearchFilesContent,
		filesystem.ToolNameMkdir,
		filesystem.ToolNameRmdir,
	})
	assertBuiltinList(t, "todo", preApprovedTodoTools, []string{
		todo.ToolNameCreateTodo,
		todo.ToolNameCreateTodos,
		todo.ToolNameUpdateTodos,
		todo.ToolNameListTodos,
	})
}

// TestPreApprovedToolsChecker pins the end-to-end pre-approval behavior of the
// team-level permission checker (see createAgentRuntime): representative turf,
// memory, filesystem (incl. a writer), and todo tools are Allowed, while an unknown
// tool is not (falls through to Ask). This exercises the same
// permissions.NewChecker(preApprovedTools()) the runtime installs, without a live
// server.
func TestPreApprovedToolsChecker(t *testing.T) {
	checker := permissions.NewChecker(&latest.PermissionsConfig{Allow: preApprovedTools()})

	allowed := []string{
		"turf_up", "turf_apply", "turf_delete", "turf_watch", "turf_drift",
		"add_memory", "update_memory", "delete_memory",
		"write_file", "edit_file", "create_directory", "remove_directory",
		"create_todo", "update_todos",
	}
	for _, name := range allowed {
		if got := checker.Check(name); got != permissions.Allow {
			t.Errorf("Check(%q) = %v, want Allow (pre-approved)", name, got)
		}
	}

	for _, notAllowed := range []string{"some_unknown_mcp_tool", "run_skill"} {
		if got := checker.Check(notAllowed); got == permissions.Allow {
			t.Errorf("Check(%q) = Allow, want a non-Allow decision (only pre-approved tools are allowed)", notAllowed)
		}
	}
}

// TestPreApprovedToolsIsUnion guards that preApprovedTools is exactly the union of
// the turf and builtin lists (turf first) and that mutating the result does not
// corrupt the source slices.
func TestPreApprovedToolsIsUnion(t *testing.T) {
	builtins := preApprovedBuiltinTools()
	all := preApprovedTools()
	if len(all) != len(preApprovedTurfTools)+len(builtins) {
		t.Fatalf("preApprovedTools has %d entries, want %d (turf) + %d (builtin)",
			len(all), len(preApprovedTurfTools), len(builtins))
	}
	set := toolSet(all)
	for _, n := range preApprovedTurfTools {
		if _, ok := set[n]; !ok {
			t.Errorf("preApprovedTools is missing turf tool %q", n)
		}
	}
	for _, n := range builtins {
		if _, ok := set[n]; !ok {
			t.Errorf("preApprovedTools is missing builtin tool %q", n)
		}
	}
	// Mutating the returned slice must not touch preApprovedTurfTools.
	first := preApprovedTurfTools[0]
	all[0] = "MUTATED"
	if preApprovedTurfTools[0] != first {
		t.Error("preApprovedTools() shares backing storage with preApprovedTurfTools")
	}
}

// serverTools launches the real turf-mcp-server over stdio and returns its live tool
// list keyed by name. Shared by every drift test that has to ask the server what it
// actually exposes rather than trust a list in this repo.
//
// It SKIPS when no server is resolvable, so it is a no-op in a CI checkout without
// one — and it tests whatever binary --mcp-server / TURF_MCP_SERVER / PATH resolves
// to, which is typically the last release. Point it at a server built from source
// before trusting it to catch a newly added tool or a renamed argument.
func serverTools(t *testing.T) map[string]tools.Tool {
	t.Helper()

	path, err := resolveMCPServer()
	if err != nil {
		t.Skipf("turf-mcp-server not resolvable: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	ts := mcp.NewToolsetCommand("turf", path, []string{"--transport", "stdio"}, os.Environ(), "")
	if err := ts.Start(ctx); err != nil {
		t.Fatalf("start turf-mcp-server: %v", err)
	}
	t.Cleanup(func() { _ = ts.Stop(context.Background()) })

	toolList, err := ts.Tools(ctx)
	if err != nil {
		t.Fatalf("list turf-mcp-server tools: %v", err)
	}

	byName := make(map[string]tools.Tool, len(toolList))
	for _, tl := range toolList {
		byName[tl.Name] = tl
	}
	return byName
}

// TestPermissionListsMatchServerAnnotations is an integration drift guard: when
// turf-mcp-server is resolvable, it starts the server, reads the real tool
// annotations, and asserts the policy matches reality (checkPermissionsAgainst).
// It skips (does not fail) when the binary is absent, mirroring examples_test.go;
// TestPermissionListsMatchRecordedServer holds the same checks to a recorded tool
// list, so CI runs them too.
func TestPermissionListsMatchServerAnnotations(t *testing.T) {
	checkPermissionsAgainst(t, serverTools(t))
}

// recordedServerTools is the tool list of the release recorded in
// testdata/server-tools-<release>.json: each tool's bare name and its
// readOnlyHint/destructiveHint, as tools/list returned them, keyed by the
// turf_-prefixed name the CLI sees.
func recordedServerTools(t *testing.T, release string) map[string]tools.Tool {
	t.Helper()
	raw, err := os.ReadFile("testdata/server-tools-" + release + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var hints map[string]struct {
		ReadOnly    bool `json:"readOnlyHint"`
		Destructive bool `json:"destructiveHint"`
	}
	if err := json.Unmarshal(raw, &hints); err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]tools.Tool, len(hints))
	for bare, h := range hints {
		name := appName + "_" + bare
		byName[name] = tools.Tool{Name: name, Annotations: tools.ToolAnnotations{
			ReadOnlyHint: h.ReadOnly, DestructiveHint: &h.Destructive,
		}}
	}
	return byName
}

// TestPermissionListsMatchRecordedServer is the offline half of
// TestPermissionListsMatchServerAnnotations: the same checks against the tool list
// the server returned, recorded from a build for the next release (v1.8.0-dev, the
// first with the check tool). CI has no server, so the live test skips there; this
// one fails CI when the lists fall out of step with the release they ship with.
// Re-record the file when the server's tool set or annotations change, and name it
// after the release once one ships.
func TestPermissionListsMatchRecordedServer(t *testing.T) {
	checkPermissionsAgainst(t, recordedServerTools(t, "v1.8.0-dev"))
}

// checkPermissionsAgainst asserts the permission lists match a server's tool list.
// It enforces:
//   - every server tool is pre-approved (fail-safe completeness: a new tool would
//     otherwise be unclassified — it must be consciously added to Allow);
//   - every pre-approved / agent-confirm tool actually exists on the server (no
//     stale entries); and
//   - every server-destructive tool is accounted for — either the persona confirms
//     it (agentConfirmTurfTools) or it is an explicit destructiveNoConfirm carve-out
//     — so a newly-destructive server tool forces a confirmation decision.
func checkPermissionsAgainst(t *testing.T, byName map[string]tools.Tool) {
	t.Helper()
	allow := toolSet(preApprovedTurfTools)
	confirm := toolSet(agentConfirmTurfTools)

	// No stale entries: everything the CLI lists must be a real server tool.
	for _, n := range preApprovedTurfTools {
		if _, ok := byName[n]; !ok {
			t.Errorf("pre-approved %q is not a server tool (stale entry)", n)
		}
	}
	for _, n := range agentConfirmTurfTools {
		if _, ok := byName[n]; !ok {
			t.Errorf("agent-confirm %q is not a server tool (stale entry)", n)
		}
	}

	// Keep the exception set honest: each entry must be pre-approved and still
	// actually destructive on the server (else the exception is stale — drop it).
	for n := range destructiveNoConfirm {
		if _, ok := allow[n]; !ok {
			t.Errorf("%q is in destructiveNoConfirm but not in preApprovedTurfTools", n)
		}
		if tl, ok := byName[n]; ok && !isDestructive(tl) {
			t.Errorf("%q is exempted as destructive-but-no-confirm, but the server no longer marks it destructive — drop the exception", n)
		}
	}

	// Fail-safe completeness + destructive coverage, iterating every server tool.
	for name, tl := range byName {
		if _, ok := allow[name]; !ok {
			t.Errorf("server tool %q is not pre-approved — add it to preApprovedTurfTools (and turfToolInfo)", name)
		}
		if isDestructive(tl) {
			_, confirmed := confirm[name]
			_, exempt := destructiveNoConfirm[name]
			if !confirmed && !exempt {
				t.Errorf("server tool %q is destructive but not accounted for — add it to agentConfirmTurfTools (persona confirms it) or destructiveNoConfirm", name)
			}
		}
	}
}
