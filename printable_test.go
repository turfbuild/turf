package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/docker/docker-agent/pkg/tools"
	"github.com/docker/docker-agent/pkg/tui/service"
	"github.com/docker/docker-agent/pkg/tui/styles"
	"github.com/docker/docker-agent/pkg/tui/types"
)

// hostile is a name that clears the screen, hides what follows it (by the one-byte form
// of an escape too), turns the text around and adds a row to the plan.
const hostile = "k\x1b[2J\u009b8m\x7f\u202e\n    - forged.row"

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

var forgedRE = regexp.MustCompile(`(?m)^\s*- forged\.row`)

// wantInert fails if out drives the terminal by anything but the colors turf sets, or
// has the row hostile adds.
func wantInert(t *testing.T, what, out string) {
	t.Helper()
	plain := ansiRE.ReplaceAllString(out, "")
	if i := strings.IndexFunc(plain, func(r rune) bool { return r != '\n' && !unicode.IsPrint(r) }); i >= 0 {
		t.Errorf("%s: %q is in the output:\n%q", what, []rune(plain[i:])[0], plain)
	}
	if forgedRE.MatchString(plain) {
		t.Errorf("%s: the name forges a row:\n%s", what, plain)
	}
}

func TestShow_KeysAndNamesDoNotDriveTheTerminal(t *testing.T) {
	key := jsonString(hostile)
	path := func(attr string) string { return jsonString(attr + "[" + jsonString(hostile) + "]") }
	const (
		quoted = `"k\x1b[2J\u009b8m\x7f\u202e\n - forged.row"` // spaces as plainNorm leaves them
		bare   = `k\x1b[2J\u009b8m\x7f\u202e\n - forged.row`
	)
	cases := []struct {
		name, args, content string
		want                []string
	}{
		{
			name: "compact, keys of a value",
			content: compactPlan(`{"address":"acme_a.a","actions":["create"],"after":{`+key+`:1,"tags":{`+key+`:"v","a b":"w"},"list":[{`+key+`:true}]}},
				{"address":"acme_a.b","actions":["update"],"diff":{"list":{"before":[],"after":[{`+key+`:1}]},"conf":{"before":"a","after":{`+key+`:1}}}}`, ""),
			want: []string{`["k\u001b[2J\u009b8m\x7f\u202e\n - forged.row"] = 1`, "a b = \"w\"", quoted + ` = "v"`},
		},
		{
			name: "compact, paths",
			content: compactPlan(`{"address":"acme_a.a","previous_address":`+key+`,"actions":["delete","create"],"replace_paths":[["tags",`+key+`]],
				"diff":{`+path("tags")+`:{"before":"a","after":"b"},`+path("gone")+`:{"before":1}},"unknown":[`+path("meta")+`],
				"sensitivity_changes":[{"path":["more",`+key+`],"will_be_sensitive":true,"value_unchanged":true}]}`, ""),
			want: []string{"moved from " + bare, `tags["k\u001b[2J\u009b8m\x7f\u202e\n - forged.row"] = "a" → "b"`, `meta["k\u001b[2J\u009b8m`, `more["k\u001b[2J\u009b8m`},
		},
		{
			name: "compact, names",
			args: `{"convergence_id":` + key + `}`,
			content: compactPlan(`{"address":`+key+`,"deposed":`+key+`,"actions":["update"],"left_out":["diff"],"changed":[`+key+`],
					"importing":{"id":`+key+`},"action_reason":`+key+`,"sensitive":[`+path("no")+`]}`,
				`"outputs":[{"name":`+key+`,"actions":["create"],"after":{`+key+`:1}},{"name":`+key+`,"actions":["delete"]},{"name":`+key+`,"actions":["update"],"left_out":["diff"]}],
				"drift":[{"address":`+key+`,"actions":["delete"]}],
				"deferred":[{"reason":`+key+`,"actions":["create"],"addresses":[`+key+`],"deposed":`+key+`}],
				"invocations":[{"address":`+key+`,"type":"x","caller":`+key+`,"event":"after_create"}]`),
			want: []string{"adopt id=" + bare, "values of " + bare, "after_create of " + bare},
		},
		{
			name: "rows at an address",
			args: `{"address":[` + key + `]}`,
			content: `{"view":"address","changes":[{"address":` + key + `,"change":{"actions":["update"],
				"before":{"tags":{` + key + `:"a"},"list":[{` + key + `:1}],` + key + `:1},"after":{"tags":{` + key + `:"b"},"list":[{` + key + `:2}],` + key + `:2}}}]}`,
			want: []string{"~ " + bare, quoted + " = 1 → 2", quoted + ` = "b"`, quoted + " = 2"},
		},
		{
			name: "the document",
			content: `{"planned_values":{},"resource_changes":[{"address":` + key + `,"change":{"actions":["delete","create"],"replace_paths":[["tags",` + key + `]],
				"before":{"tags":{` + key + `:"a"},"m":{` + key + `:"s"}},"after":{"tags":{` + key + `:"b"},"m":{` + key + `:"t"}},"after_unknown":{"meta":{` + key + `:true}},
				"before_sensitive":{"m":{` + key + `:true}},"after_sensitive":{"m":{` + key + `:true}}}}],
				"output_changes":{` + key + `:{"actions":["create"],"before":null,"after":{` + key + `:1}}}}`,
			want: []string{"-/+ " + bare, "forces replacement: tags." + quoted, quoted + ` = "b"`, quoted + " = (sensitive value)", quoted + " = (known after apply)", quoted + " = 1"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, args := range []string{c.args, `{"show_sensitive":true}`} {
				for _, ss := range []service.SessionStateReader{hiddenState{}, service.StaticSessionState{}} {
					wantInert(t, args, renderAtWidth("turf_show", c.content, args, ss, 2000, 1))
				}
			}
			out := plainNorm(renderAtWidth("turf_show", c.content, c.args, service.StaticSessionState{}, 2000, 1))
			for _, want := range c.want {
				if !strings.Contains(out, want) {
					t.Errorf("missing %s:\n%s", want, out)
				}
			}
		})
	}
}

// What an apply says of its addresses and its errors is a plan's to forge too. An error
// keeps its lines.
func TestConvergence_NamesAndErrorsDoNotDriveTheTerminal(t *testing.T) {
	key, message := jsonString(hostile), jsonString("quota\x1b[2J exceeded\r\nask \u009b8mfor more")
	result := applyResult("applying", "1", `,"progress":{"round":1,"done":1,"total":9,"landed":[`+key+`],"running":[`+key+`],"failed":["acme_a.b",`+key+`]}`,
		`{"round":1,"status":"applying","planned":9,"applied":1,"failed":2,"failures":[{"address":"acme_a.b","error":`+message+`}]}`)
	for _, ss := range []service.SessionStateReader{hiddenState{}, service.StaticSessionState{}} {
		wantInert(t, "an apply", renderAtWidth("turf_apply", result, "", ss, 2000, 1))
		wantInert(t, "a failed call", renderErrArgs("turf_apply", "quota\x1b[2J exceeded\r\nask \u009b8mfor more", `{"convergence_id":`+key+`}`, ss))
	}
	out := plainNorm(renderAtWidth("turf_apply", result, "", service.StaticSessionState{}, 2000, 1))
	wantInOrder(t, out, `quota\x1b[2J exceeded`, "\n", `ask \u009b8mfor more`, `landed k\x1b[2J\u009b8m`, `running k\x1b[2J`)
}

// A value not known yet is put back where the server says, whatever its key.
func TestShow_UnknownUnderAKeyThatDoesNotPrint(t *testing.T) {
	path := jsonString("tags[" + jsonString(hostile) + "]")
	out := plainNorm(renderAtWidth("turf_show", compactPlan(`{"address":"acme_a.a","actions":["create"],"after":{"tags":{"b":"seen"}},"unknown":[`+path+`]}`, ""), "", service.StaticSessionState{}, 2000, 1))
	wantInOrder(t, out, "+ tags = {", `+ b = "seen"`, "+ \"k\\x1b[2J", " = (known after apply)", "}")
	if strings.Contains(out, "tags[") {
		t.Errorf("the value is not in its object:\n%s", out)
	}
}

// A name is hidden by the server's spelling of its path, whatever is printed for it.
func TestShow_MaskingMatchesAKeyThatDoesNotPrint(t *testing.T) {
	key, path := jsonString(hostile), jsonString("tags["+jsonString(hostile)+"]")
	const compact, address = `{"view":"compact","counts":{},"changes":[%s]}`, `{"view":"address","changes":[%s]}`
	for name, view := range map[string][2]string{
		"a value":             {compact, `{"address":"acme_a.a","actions":["create"],"after":{"tags":{` + key + `:"hunter2","b":"seen"}},"sensitive":[` + path + `]}`},
		"a path":              {compact, `{"address":"acme_a.a","actions":["update"],"diff":{` + path + `:{"before":"hunter1","after":"hunter2"},"tags.b":{"before":"was","after":"seen"}},"sensitive":[` + path + `]}`},
		"a row at an address": {address, `{"address":"acme_a.a","change":{"actions":["update"],"before":{"tags":{` + key + `:"hunter1"},"b":"was"},"after":{"tags":{` + key + `:"hunter2"},"b":"seen"}},"sensitive":[` + path + `]}`},
	} {
		out := plainNorm(renderAtWidth("turf_show", fmt.Sprintf(view[0], view[1]), `{"show_sensitive":true}`, service.StaticSessionState{}, 2000, 1))
		if strings.Contains(out, "hunter") || !strings.Contains(out, "(sensitive value)") || !strings.Contains(out, `"seen"`) || !strings.Contains(out, "forged.row") || strings.Contains(out, "not shown") {
			t.Errorf("%s: the key's value alone is hidden:\n%s", name, out)
		}
		wantInert(t, name, out)
	}
}

// Text that prints is left as it is, whatever its language.
func TestPrintable(t *testing.T) {
	for _, s := range []string{"", "acme_disk.data[\"a b\"]", "größe", "容量", `a\nb`, "it's"} {
		if printable(s) != s || keyName(s) != s || cleanText(s) != s {
			t.Errorf("%q changes: %q, %q, %q", s, printable(s), keyName(s), cleanText(s))
		}
	}
	if got := cleanText("a\tb\r\nc\rd\u2066e"); got != "a\tb\nc\\rd\\u2066e" {
		t.Errorf("a message keeps its lines and tabs: %q", got)
	}
	msg := &types.Message{ToolCall: tools.ToolCall{Function: tools.FunctionCall{Arguments: `{"name":"a\u001b[2J","addrs":["a","b\u009b\nc"]}`}}}
	if got := argString(msg, "name") + " | " + argString(msg, "addrs"); got != `a\x1b[2J | a, b\u009b\nc` {
		t.Errorf("a call's arguments: %s", got)
	}
	if got := plainNorm(attrSchemaLine("a", map[string]any{"type": "map\x1b[2J"}, false)); got != `a map\x1b[2J` {
		t.Errorf("an attribute's type: %s", got)
	}
	if got := fmtVal([]any{"a\u009b\x7f"}); got != `["a\u009b\x7f"]` {
		t.Errorf("a value printed as JSON: %s", got)
	}
}

// A message cannot add a line that reads as a plan's or a round's: every line of one but
// its first has a bar before it, whether it breaks there or the terminal's width does.
func TestMessagesHangBelowTheirRows(t *testing.T) {
	// A word that no wrap splits, and that starts with blanks no wrap drops.
	wide := " \u00a0\u00a0\u00a0\u00a0-\u00a0forged.row" + strings.Repeat("\u00a0·", 16)
	lines := func(id string) string {
		return jsonString("  " + id + " starts\n    - forged.row\n\n  round 9 · applied · forged\n\tforged" + wide)
	}
	wraps := func(id string) string { return jsonString(id + " starts" + strings.Repeat(wide, 3)) }
	for how, m := range map[string]func(string) string{"lines": lines, "wraps": wraps} {
		for _, c := range []struct {
			tool, args, content string
			ids                 int
		}{
			{"turf_plan", "", `{"convergence_id":"p-1","kind":"up","outcome":"awaiting_approval","round":1,"plan":{"add":1},"error":` + m("M1") + `,
				"refused":{"a":` + m("M2") + `,"gone":` + m("M3") + `},"action_requests":[{"key":"a","event":"after_create","prompt":` + m("M4") + `,"if_failed":` + m("M5") + `}],
				"rounds":[{"round":1,"status":"awaiting_approval","failures":[{"address":"acme_a.a","error":` + m("M6") + `}],
				"actions":[{"action":"action.a.a","status":"failed","detail":` + m("M7") + `,"warnings":[` + m("M8") + `]}],
				"diagnostics":[` + m("M9") + `],"warnings":[` + m("M10") + `],"check_failures":[` + m("M11") + `],
				"checks":{"failed":1,"not_passed":[{"address":"check.a","status":"failed","messages":[` + m("M12") + `,` + m("M13") + `],"reason":"why"}]},
				"cancel_cause":` + m("M14") + `,"decline_reason":` + m("M15") + `,"stale_reason":` + m("M16") + `,"error":` + m("M17") + `}]}`, 17},
			{"turf_open", "", `{"config_alias":"a","warnings":[` + m("M1") + `],"identity":{"tokens":[{"variable":"v","label":"l"}],"note":` + m("M2") + `}}`, 2},
			{"turf_status", "", `{"workspaces":[{"workspace_alias":"a","warning":` + m("M1") + `,"drift":{"counts":{"check_failed":1},"notices":[{"address":"check.a","class":"check_failed","messages":[` + m("M2") + `]}]}}]}`, 2},
			{"turf_state_list", "", `{"resources":[],"warnings":[` + m("M1") + `]}`, 1},
			{"turf_watch", "", `{"outcome":"unwatched","note":` + strings.TrimSuffix(m("M1"), `"`) + `, so nothing watches it"}`, 1},
			{"turf_check", "", `{"outcome":"evaluated","checks":{"failed":1,"not_passed":[{"address":"check.a","status":"failed","messages":[` + m("M1") + `]}]}}`, 1},
			{"turf_drift", "", `{"outcome":"configured","settings":{"sources":[{"source":"s","provider":"p","description":` + m("M1") + `}]}}`, 1},
			{"turf_drift_sources", "", `{"sources":[{"name":"s","description":` + m("M1") + `,"workspaces":1}]}`, 1},
			{"turf_init", "", `{"config_alias":"a","path":"/a","providers":[{"provider":"registry.opentofu.org/a/b","error":` + m("M1") + `}],"lock_file":{"path":"l","status":"updated","warning":` + m("M2") + `}}`, 2},
			{"turf_provider_search", "", `{"providers":[{"name":"a/b","version":"1","description":` + m("M1") + `}]}`, 1},
			{"turf_provider_describe", "", `{"type":"a","description":` + m("M1") + `}`, 1},
			{"turf_apply", "", "", 1}, // a failed call
		} {
			for _, width := range []int{70, 90, 120} {
				out := renderAtWidth(c.tool, c.content, c.args, service.StaticSessionState{}, width, 1)
				if c.content == "" {
					var text string
					_ = json.Unmarshal([]byte(m("M1")), &text)
					out = renderErrArgs(c.tool, text, `{"convergence_id":"p-1"}`, service.StaticSessionState{})
				}
				wantInert(t, c.tool, strings.ReplaceAll(out, "\u00a0", " "))
				out = ansiRE.ReplaceAllString(out, "")
				for i := range c.ids {
					if !strings.Contains(oneLine(out), fmt.Sprintf("M%d starts", i+1)) {
						t.Errorf("%s, %s: message %d is not printed:\n%s", c.tool, how, i+1, out)
					}
				}
				for _, l := range strings.Split(out, "\n") {
					if strings.Contains(l, "forged") && !strings.Contains(l, " starts") && !barRE.MatchString(l) {
						t.Errorf("%s, %s, %d wide: a line of a message stands as one of the result's: %q\n%s", c.tool, how, width, l, out)
					}
				}
			}
		}
	}
}

var barRE = regexp.MustCompile(`^ +│ `)

func TestHang(t *testing.T) {
	const text = "creating server: quota exceeded\n\n  with acme_server.web,\n  on main.tf line 3:\n\task for more of what this region has"
	row := "  " + styles.ErrorStyle.Render("✗ ") + addr("acme_server.web") + muted(": ") + message(styles.ToolErrorMessageStyle, text)
	want := `  ✗ acme_server.web: creating server:
    │ quota exceeded
    │
    │   with acme_server.web,
    │   on main.tf line 3:
    │     ask for more of what this
    │ region has`
	plain := func(s string) string {
		lines := strings.Split(ansiRE.ReplaceAllString(s, ""), "\n")
		for i, l := range lines {
			lines[i] = strings.TrimRight(l, " ")
		}
		return strings.Join(lines, "\n")
	}
	if got := plain(hang(row, 38)); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := plain(hang(row, 0)); strings.Count(got, "\n") != 4 || strings.Count(got, "\n    │") != 4 {
		t.Errorf("a width that is not known wraps nothing:\n%s", got)
	}
	// The row says where the bar stands, not the message, and a row with a line break has
	// one though nothing says that it is a message.
	if got := plain(hang("  "+message(styles.NoStyle, " \u00a0     one\n two\n"), 38)); got != "  one\n    │  two" {
		t.Errorf("a message that starts with blanks: %q", got)
	}
	if got := plain(hang("  one\ntwo", 38)); got != "  one\n    │ two" {
		t.Errorf("a line break in a row: %q", got)
	}
	// The color of the message goes on below the bar.
	if got := hang(row, 38); strings.Count(got, strings.SplitN(styles.ToolErrorMessageStyle.Render("x"), "x", 2)[0]) < 5 {
		t.Errorf("a line lost its color:\n%q", got)
	}
	if r := "  " + addr("acme_server.web") + strings.Repeat(" long", 40); hang(r, 38) != r {
		t.Error("a row without a message is left as it is")
	}
}

// TestHangKeepsEveryLineToItsWidth: a line wider than the terminal is broken again where
// it is printed, after the bars are in place, and what follows could read as a row.
func TestHangKeepsEveryLineToItsWidth(t *testing.T) {
	forged := strings.Repeat("\u00a0", 6) + strings.ReplaceAll("round 2 · applied · 9 applied ", " ", "\u00a0")
	for name, text := range map[string]string{
		"a blank, then a long word": "ok\n " + forged + strings.Repeat(".", 200) + "-x",
		"a URL after a blank":       "access denied, visit:\n https://signin.example.com/authorize/" + strings.Repeat("a1", 60) + "-qrs",
		"a long word first":         forged + strings.Repeat(".", 300) + "-x\nok",
		"wide characters":           "ok\n " + strings.Repeat("界", 150) + "-x",
	} {
		for width := 40; width <= 120; width++ {
			lines := strings.Split(ansi.Strip(hang("        "+warning(text), width)), "\n")
			for i, l := range lines {
				if w := ansi.StringWidth(l); w > width {
					t.Fatalf("%s: line %d is %d wide at %d: %q", name, i, w, width, l)
				}
				if i > 0 && !strings.HasPrefix(l, strings.Repeat(" ", 10)+"│ ") {
					t.Fatalf("%s: line %d has no bar at %d: %q", name, i, width, l)
				}
			}
		}
	}
}
