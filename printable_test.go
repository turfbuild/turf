package main

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/docker/docker-agent/pkg/tools"
	"github.com/docker/docker-agent/pkg/tui/service"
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
			want: []string{quoted + " = 1", "a b = \"w\"", quoted + ` = "v"`},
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

// A name is hidden by the server's spelling of its path, whatever is printed for it.
func TestShow_MaskingMatchesAKeyThatDoesNotPrint(t *testing.T) {
	key, path := jsonString(hostile), jsonString("tags["+jsonString(hostile)+"]")
	for name, row := range map[string]string{
		"a value": `{"address":"acme_a.a","actions":["create"],"after":{"tags":{` + key + `:"hunter2","b":"seen"}},"sensitive":[` + path + `]}`,
		"a path":  `{"address":"acme_a.a","actions":["update"],"diff":{` + path + `:{"before":"hunter1","after":"hunter2"},"tags.b":{"before":"was","after":"seen"}},"sensitive":[` + path + `]}`,
	} {
		out := plainNorm(renderAtWidth("turf_show", compactPlan(row, ""), `{"show_sensitive":true}`, service.StaticSessionState{}, 2000, 1))
		if strings.Contains(out, "hunter") || !strings.Contains(out, "(sensitive value)") || !strings.Contains(out, `"seen"`) || !strings.Contains(out, "forged.row") {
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
	if got := fmtVal([]any{"a\u009b\x7f"}); got != `["a\u009b\x7f"]` {
		t.Errorf("a value printed as JSON: %s", got)
	}
}
