package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/docker/docker-agent/pkg/chat"
	"github.com/docker/docker-agent/pkg/leantui/ui"
	"github.com/docker/docker-agent/pkg/session"
	"github.com/docker/docker-agent/pkg/tools"
	"github.com/docker/docker-agent/pkg/tui/animation"
	"github.com/docker/docker-agent/pkg/tui/components/messages"
	"github.com/docker/docker-agent/pkg/tui/service"
	"github.com/docker/docker-agent/pkg/tui/types"
)

// The fixtures here are invented, to the shapes of the server's compact view of a plan
// (its internal/plan/compact.go).

// compactPlan is a compact view with these rows; more is any other fields.
func compactPlan(changes, more string) string {
	if more != "" {
		more = "," + more
	}
	return `{"view":"compact","note":"AGENT NOTE: not policy input","counts":{"add":0,"change":0,"destroy":0},"changes":[` + changes + `]` + more + `}`
}

func showCompact(changes, more string) string {
	return plainNorm(renderFor("turf_show", compactPlan(changes, more), service.StaticSessionState{}))
}

// wantInOrder fails unless each of want is in out, after the one before it.
func wantInOrder(t *testing.T, out string, want ...string) {
	t.Helper()
	rest := out
	for _, w := range want {
		i := strings.Index(rest, w)
		if i < 0 {
			t.Fatalf("missing %q, or it is out of order:\n%s", w, out)
		}
		rest = rest[i+len(w):]
	}
}

func TestShow_CompactRows(t *testing.T) {
	cases := []struct {
		name, row string
		want      []string
		absent    []string
	}{
		{
			name: "create",
			row: `{"address":"acme_network.main","actions":["create"],
				"after":{"cidr":"10.20.0.0/16","key":"__cty_sensitive__","route":[{"to":"0.0.0.0/0"},{}],"tags":{"env":"prod"}},
				"unknown":["id","route[0].via","route[1].to","tags.rev","zones[0]"]}`,
			want: []string{"+ acme_network.main", `+ cidr = "10.20.0.0/16"`, "+ id = (known after apply)", "+ key = (sensitive value)",
				"+ route = [", `+ to = "0.0.0.0/0"`, "+ via = (known after apply)", "+ to = (known after apply)", "]",
				"+ tags = {", `+ env = "prod"`, "+ rev = (known after apply)", "}", "+ zones = [(known after apply)]"},
			absent: []string{"route[0]", "tags.rev", "null"},
		},
		{
			name: "update",
			row: `{"address":"acme_server.web","actions":["update"],"diff":{
				"image":{"before":"web-1","after":"web-2"},
				"labels[\"example.com/rev\"]":{"before":"41","after":"42"},
				"note":{"before":"keep"},
				"owner":{"before":null,"after":"shop"},
				"ports":{"from":2,"unchanged":3,"before":[8080],"after":[9090,9091]},
				"token":{"before":"__cty_sensitive__","after":"__cty_sensitive__"}},
				"unknown":["arn"]}`,
			want: []string{"~ acme_server.web", "~ arn = (known after apply)", `~ image = "web-1" → "web-2"`,
				`~ labels["example.com/rev"] = "41" → "42"`, `- note = "keep"`, `+ owner = "shop"`,
				"~ ports = [", "# (2 unchanged elements hidden)", "- 8080,", "+ 9090,", "+ 9091,", "# (1 unchanged element hidden)", "]",
				"~ token = (sensitive value) → (sensitive value)"},
		},
		{
			name: "an unknown inside what an update adds",
			row: `{"address":"acme_server.web","actions":["update"],"diff":{
				"disk":{"before":null,"after":{"size":10}},
				"peers":{"from":1,"unchanged":1,"before":[],"after":["b",null]}},
				"unknown":["disk.id","peers[2]"]}`,
			want: []string{"+ disk = {", "+ id = (known after apply)", "+ size = 10", "~ peers = [", "# (1 unchanged element hidden)",
				`+ "b",`, "+ (known after apply),"},
			absent: []string{"disk.id", "peers[2]", "null"},
		},
		{
			name: "replace",
			row: `{"address":"acme_database.main","actions":["delete","create"],"action_reason":"replace_because_cannot_update",
				"replace_paths":[["engine"],["disk",0,"type"]],"diff":{"engine":{"before":"pg15","after":"pg16"}},"unknown":["id"]}`,
			want: []string{"-/+ acme_database.main · forces replacement: engine, disk[0].type · replace because cannot update",
				`~ engine = "pg15" → "pg16"`, "~ id = (known after apply)"},
		},
		{
			name: "delete",
			row:  `{"address":"acme_server.old","actions":["delete"],"action_reason":"delete_because_no_resource_config"}`,
			want: []string{"- acme_server.old · delete because no resource config"},
		},
		{
			name: "delete of a deposed object",
			row:  `{"address":"acme_server.old","deposed":"ab12cd34","actions":["delete"]}`,
			want: []string{"- acme_server.old (deposed ab12cd34)"},
		},
		{
			name: "read",
			row:  `{"address":"data.acme_image.base","actions":["read"],"after":{"family":"base"},"unknown":["id"]}`,
			want: []string{"<= data.acme_image.base", `+ family = "base"`, "+ id = (known after apply)"},
		},
		{
			name: "forget",
			row:  `{"address":"acme_bucket.kept","actions":["forget"]}`,
			want: []string{". acme_bucket.kept"},
		},
		{
			name: "move and import",
			row: `{"address":"acme_bucket.assets","previous_address":"acme_bucket.files","actions":["no-op"]},
				{"address":"acme_bucket.logs","actions":["no-op"],"importing":{"id":"logs"}}`,
			want: []string{"acme_bucket.assets · moved from acme_bucket.files", "acme_bucket.logs · adopt id=logs"},
		},
		{
			name: "a value that becomes sensitive",
			row: `{"address":"acme_secret.a","actions":["update"],"sensitivity_only":true,
				"sensitivity_changes":[{"path":["value"],"will_be_sensitive":true,"value_unchanged":true}]}`,
			want:   []string{"~ acme_secret.a", "~ value = (sensitive value) # will be marked as sensitive; its value is unchanged"},
			absent: []string{"→"},
		},
		{
			name: "a value that becomes sensitive and changes",
			row: `{"address":"acme_secret.a","actions":["update"],
				"diff":{"data[\"api.key\"]":{"before":"__cty_sensitive__","after":"__cty_sensitive__"},"env":{"before":[],"after":[{"v":"__cty_sensitive__"}]}},
				"sensitivity_changes":[{"path":["data","api.key"],"will_be_sensitive":true,"value_unchanged":false},
					{"path":["env"],"will_be_sensitive":true,"value_unchanged":false}]}`,
			want: []string{`~ data["api.key"] = (sensitive value) # will be marked as sensitive`, "~ env = [", "+ v = (sensitive value)",
				"~ env[*] = (sensitive value) # will be marked as sensitive"},
			absent: []string{"→"},
		},
		{
			name:   "an object unknown as a whole",
			row:    `{"address":"acme_manifest.a","actions":["create"],"unknown":["."]},{"address":"acme_manifest.b","actions":["update"],"unknown":["."]}`,
			want:   []string{"+ acme_manifest.a", "(known after apply)", "~ acme_manifest.b", "(known after apply)"},
			absent: []string{". =", "- "},
		},
		{
			name: "an object sensitive as a whole",
			row: `{"address":"acme_manifest.a","actions":["create"],"after":"__cty_sensitive__"},
				{"address":"acme_manifest.b","actions":["update"],"diff":{".":{"before":"__cty_sensitive__","after":"__cty_sensitive__"}}}`,
			want: []string{"+ acme_manifest.a", "+ (sensitive value)", "~ acme_manifest.b", "~ (sensitive value) → (sensitive value)"},
		},
		{
			name: "a value that takes another shape",
			row:  `{"address":"acme_server.web","actions":["update"],"diff":{"conf":{"before":"a","after":{"k":"b"}}}}`,
			want: []string{`- conf = "a"`, "+ conf = {", `+ k = "b"`, "}"},
		},
		{
			name: "values of another shape, sensitive and unknown parts too",
			row: `{"address":"acme_server.web","actions":["update"],"diff":{"ports":{"before":[80,"__cty_sensitive__"],"after":"all"},
				"peers":{"before":{"a":1},"after":["b",null]},"zone":{"before":["a"],"after":{}}},"unknown":["peers[1]"]}`,
			want:   []string{`- peers = {`, "- a = 1", "}", `+ peers = ["b", (known after apply)]`, "- ports = [80, (sensitive value)]", `+ ports = "all"`, `- zone = ["a"]`, "+ zone = {}"},
			absent: []string{"~ p", "~ z", "null"},
		},
		{
			name:   "nothing on either side",
			row:    `{"address":"acme_server.web","actions":["update"],"diff":{"gone":{"before":null},"size":{"before":1,"after":2},"void":{"before":null,"after":null}}}`,
			want:   []string{"~ acme_server.web", "~ size = 1 → 2"},
			absent: []string{"gone", "void"},
		},
		{
			name:   "an unknown inside what is hidden",
			row:    `{"address":"acme_db.main","actions":["create"],"after":{"conn":"__cty_sensitive__","list":["__cty_sensitive__"]},"unknown":["conn","conn.id","list[0].id"]}`,
			want:   []string{"+ conn = (sensitive value)", "+ list = [(sensitive value)]"},
			absent: []string{"known after apply", "conn.id", "list[0]"},
		},
		{
			name: "a change of the resource's identity",
			row: `{"address":"acme_server.web","actions":["update"],"identity":{"before":{"id":"i-1"},"after":{"id":"i-2"}}},
				{"address":"acme_server.db","actions":["update"],"left_out":["identity"]}`,
			want:   []string{"~ acme_server.web · resource identity changes", "~ acme_server.db", "…(not listed: a change of the resource's identity)"},
			absent: []string{"i-1", "i-2"},
		},
		{
			name: "a path this CLI cannot read",
			row:  `{"address":"acme_server.web","actions":["update"],"diff":{"a..b":{"before":1,"after":2}},"unknown":["c[x]"]}`,
			want: []string{"~ a..b = 1 → 2", "~ c[x] = (known after apply)"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := showCompact(c.row, "")
			wantInOrder(t, out, c.want...)
			for _, absent := range append(c.absent, "__cty_", "AGENT NOTE") {
				if strings.Contains(out, absent) {
					t.Fatalf("should not contain %q:\n%s", absent, out)
				}
			}
		})
	}
}

func TestShow_CompactSections(t *testing.T) {
	const view = `{"view":"compact","note":"AGENT NOTE",
		"counts":{"add":1,"change":2,"sensitivity_only":1,"destroy":1,"replace":1,"import":1,"forget":1,"read":1,"deferred":3,"drift":2,"outputs":4,"moved":1,"unchanged":9},
		"changes":[{"address":"acme_server.web","actions":["update"],"diff":{"image":{"before":"web-1","after":"web-2"}}}],
		"drift":[{"address":"acme_server.web","actions":["update"],"diff":{"size":{"before":"small","after":"large"}}},
			{"address":"acme_disk.scratch","actions":["delete"]},
			{"address":"acme_disk.data","actions":["update"],"identity":{"before":{"id":"d-1"},"after":{"id":"d-2"}}}],
		"outputs":[{"name":"api_key","actions":["create"],"after":"__cty_sensitive__"},
			{"name":"endpoint","actions":["create"],"after":{"host":"shop.example"},"unknown":["endpoint.port"]},
			{"name":"legacy","actions":["delete"]},
			{"name":"url","actions":["update"],"diff":{"url.host":{"before":"old.example","after":"shop.example"}}}],
		"deferred":[{"reason":"provider_config_unknown","actions":["create"],"addresses":["acme_app.cart","acme_app.shop"]},
			{"reason":"deferred_prereq","actions":["update"],"previous_address":"acme_app.b","addresses":["acme_app.c"]},
			{"reason":"resource_config_unknown","actions":["delete"],"deposed":"a1b2c3d4","addresses":["acme_app.old"]},
			{"reason":"resource_config_unknown","actions":["no-op"],"importing":{"id":"app-9"},"addresses":["acme_app.found"]}],
		"invocations":[{"address":"action.turf_action.smoke","type":"turf_action","caller":"acme_server.web","event":"after_update","on_failure":"continue"}]}`
	line := plainNorm(renderWithArgs("turf_show", view, `{"convergence_id":"p-1","round":2}`, hiddenState{}, 1))
	want := "plan · p-1 · round 2 · +1 ~2 -1 · 1 sensitivity only · 1 replaced · 1 to import · 1 to forget · 1 to move · 1 to read · 1 to invoke · 3 deferred · 2 drifted · 4 output change(s)"
	if !strings.Contains(oneLine(line), want) || strings.Contains(line, "not listed") {
		t.Fatalf("the line reads the counts:\n%s\nwant %s", line, want)
	}
	out := plainNorm(renderFor("turf_show", view, service.StaticSessionState{}))
	wantInOrder(t, out,
		"~ acme_server.web", `~ image = "web-1" → "web-2"`,
		"changed outside Turf:", "acme_server.web · drifted", `~ size = "small" → "large"`, "acme_disk.scratch · gone", "acme_disk.data · drifted · resource identity changes",
		"deferred:", "+ acme_app.cart · provider_config_unknown", "+ acme_app.shop · provider_config_unknown",
		"~ acme_app.c · moved from acme_app.b · deferred_prereq",
		"- acme_app.old (deposed a1b2c3d4) · resource_config_unknown", "acme_app.found · adopt id=app-9 · resource_config_unknown",
		"outputs:", "+ api_key = (sensitive value)", "+ endpoint = {", `+ host = "shop.example"`, "+ port = (known after apply)", "- legacy",
		`~ url.host = "old.example" → "shop.example"`,
		"1 to invoke:", "action.turf_action.smoke · after_update of acme_server.web · on failure: continue")
	if strings.Contains(out, "AGENT NOTE") {
		t.Fatalf("the note is the agent's:\n%s", out)
	}
}

// A plan reads the same by its compact view and by its document, but for what the view
// does not have.
func TestShow_CompactLineIsTheDocuments(t *testing.T) {
	const args = `{"convergence_id":"p-1"}`
	document := renderWithArgs("turf_show", readTestdata(t, "show-plan-every-action.json"), args, hiddenState{}, 1)
	compact := renderWithArgs("turf_show", readTestdata(t, "show-compact-every-action.json"), args, hiddenState{}, 1)
	if document != compact {
		t.Fatalf("the two lines differ:\n%s\n%s", document, compact)
	}
	out := plainNorm(renderFor("turf_show", readTestdata(t, "show-compact-every-action.json"), service.StaticSessionState{}))
	wantInOrder(t, out, "+ aws_db_instance.main", "+ password = (sensitive value)", "+ port = 5432", "~ aws_instance.web", `~ tags.k = "old" → "new"`,
		"- aws_instance.old", "-/+ aws_instance.r", "aws_s3_bucket.b · adopt id=b", "<= data.aws_ami.a", ". aws_instance.gone",
		"changed outside Turf:", "~ secret = (sensitive value) → (sensitive value)", "deferred:", "+ k8s.x", "outputs:", "+ conn = (sensitive value)",
		"action.turf_confirm.gate · before_create of aws_db_instance.main")
}

func TestShow_CompactSaysWhatIsNotListed(t *testing.T) {
	const more = `"left_out":{"note":"AGENT NOTE: the view stops at 40000 characters","rows_cut":2,
			"not_listed":{"changes: create":48,"changes: delete, create":2,"changes: no-op":1,"drift":3,"outputs":4,"deferred":5,"invocations":6}},
		"outputs":[{"name":"url","actions":["update"],"left_out":["diff"]}]`
	const rows = `{"address":"acme_server.web","actions":["update"],"left_out":["diff","unknown"],"changed":["image","tags"]},
		{"address":"acme_database.main","actions":["delete","create"],"left_out":["diff","sensitivity_changes","replace_paths"]}`
	line := oneLine(plainNorm(renderFor("turf_show", compactPlan(rows, more), hiddenState{})))
	if !strings.Contains(line, "6 to invoke") || !strings.Contains(line, "69 row(s) not listed") {
		t.Fatalf("the line says that rows are missing: %s", line)
	}
	out := showCompact(rows, more)
	wantInOrder(t, out, "~ acme_server.web", "…(not listed: values of image, tags)",
		"-/+ acme_database.main", "…(not listed: values; changes of sensitivity; what forces replacement)",
		"…(+51 not listed: 2 replace, 48 create, 1 move or import)",
		"changed outside Turf:", "…(+3 not listed)", "deferred:", "…(+5 not listed)",
		"outputs:", "…(not listed: values of url)", "…(+4 not listed)", "6 to invoke:", "…(+6 not listed)")
	if strings.Contains(out, "AGENT NOTE") || strings.Contains(out, "rows_cut") {
		t.Fatalf("the server's note is the agent's:\n%s", out)
	}

	// Values left out of some rows leave out no row.
	if line := plainNorm(renderFor("turf_show", compactPlan(rows, `"left_out":{"note":"n","rows_cut":2}`), hiddenState{})); strings.Contains(line, "not listed") {
		t.Fatalf("no row is missing: %s", line)
	}

	// The expansion's own bound is apart from the view's, and says what is past it too.
	var many []string
	for i := range maxPlanRows + 7 {
		actions, rest := `"create"`, `,"after":{"size":1}`
		switch i {
		case maxPlanRows + 2, maxPlanRows + 5:
			actions, rest = `"delete"`, ""
		case maxPlanRows + 3:
			actions, rest = `"create","delete"`, ""
		}
		many = append(many, fmt.Sprintf(`{"address":"acme_disk.data[%d]","actions":[%s]%s}`, i, actions, rest))
	}
	out = showCompact(strings.Join(many, ","), `"left_out":{"note":"n","not_listed":{"changes: create":9}}`)
	wantInOrder(t, out, "acme_disk.data[24]", "…(+7 more resource changes: 2 destroy, 1 replace, 4 create)", "…(+9 not listed: 9 create)")
	if strings.Contains(out, "acme_disk.data[25]") {
		t.Fatalf("past the bound:\n%s", out)
	}
}

// The line is all that is read of a plan before its rows are: it must not call one clean
// that has an error, moves something or has rows left out.
func TestShow_CompactLineOfAPlanThatIsNotClean(t *testing.T) {
	const none = `"counts":{"add":0,"change":0,"destroy":0}`
	cases := []struct {
		name, view, want string
	}{
		{"nothing", none, "plan · p-1 · no changes"},
		{"drift alone", `"counts":{"add":0,"change":0,"destroy":0,"drift":2}`, "plan · p-1 · no changes · 2 drifted"},
		{"an error", none + `,"errored":true`, "plan · p-1 · errored"},
		{"an error, and what was planned before it", `"counts":{"add":2,"change":0,"destroy":0,"deferred":1},"errored":true`, "plan · p-1 · +2 · 1 deferred · errored"},
		{"moves alone", `"counts":{"add":0,"change":0,"destroy":0,"moved":3}`, "plan · p-1 · 3 to move"},
		{"rows left out", none + `,"left_out":{"note":"n","not_listed":{"changes: no-op":4}}`, "plan · p-1 · 4 row(s) not listed"},
		{"a count that is none", none + `,"left_out":{"note":"n","not_listed":{"invocations":-3,"drift":-1}}`, "plan · p-1 · no changes"},
		{"a count that would hide another", none + `,"left_out":{"note":"n","not_listed":{"changes: delete":3,"drift":-3}}`, "plan · p-1 · 3 row(s) not listed"},
		{"more invocations than there is room for", none + `,"left_out":{"note":"n","not_listed":{"invocations":1000000000000}}`,
			"plan · p-1 · 1000000000000 to invoke · 1000000000000 row(s) not listed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, ss := range []service.SessionStateReader{hiddenState{}, service.StaticSessionState{}} {
				out := oneLine(renderWithArgs("turf_show", `{"view":"compact","changes":[],`+c.view+`}`, `{"convergence_id":"p-1"}`, ss, 1))
				if line, _, _ := strings.Cut(strings.TrimPrefix(out, "✓ Show "), " …("); !strings.HasPrefix(line, c.want) || strings.Contains(line, "no changes") != strings.Contains(c.want, "no changes") {
					t.Fatalf("got  %s\nwant %s", out, c.want)
				}
			}
		})
	}
}

// The keys of a map that may be sensitive are hidden in a view that was asked for in the
// clear, or that may have been.
func TestAsksRevealed(t *testing.T) {
	for args, want := range map[string]bool{
		"": false, `{}`: false, `{"show_sensitive":false}`: false, `{"show_sensitive":null}`: false, `{"convergence_id":"p-1"}`: false,
		`{"show_sensitive":true}`: true, `{"show_sensitive":"true"}`: true, `{"show_sensitive":1}`: true, `{"show_sensitive":"false"}`: true,
		`{"show_sens`: true, `[]`: true, `not JSON`: true,
	} {
		out := plainNorm(renderWithArgs("turf_show", compactPlan(`{"address":"acme_db.main","actions":["create"],"unknown":["users.app_key"]}`, ""), args, service.StaticSessionState{}, 1))
		if hides := !strings.Contains(out, "app_key"); hides != want {
			t.Errorf("asked with %q, keys hidden: %v, want %v:\n%s", args, hides, want, out)
		}
	}
}

// A row whose names do not fit it cannot be masked by them: the screen has none of its
// values, nor the keys inside them, and says so.
func TestShow_CompactHidesARowItsNamesDoNotFit(t *testing.T) {
	view := strings.ReplaceAll(compactPlan(`
		{"address":"acme_vault.a","actions":["create"],"after":{"password":"hunter2","entries":{"hunter2@corp":"x"}},"unknown":["id","entries[\"hunter2@new\"]","more.hunter2"]},
		{"address":"acme_vault.b","actions":["delete","create"],"replace_paths":[["entries","hunter2@corp"]],"diff":{
			"password":{"before":"hunter2","after":"hunter2-new"},
			"added":{"before":null,"after":"hunter2"},"gone":{"before":"hunter2"},
			"entries[\"hunter2@corp\"]":{"before":"hunter2","after":null},
			"list":{"from":1,"unchanged":1,"before":["hunter2"],"after":[]}},
			"unknown":["arn","other.hunter2"],
			"sensitivity_changes":[{"path":["password"],"will_be_sensitive":true,"value_unchanged":false}]},
		{"address":"acme_vault.c","actions":["create"],"after":"hunter2"}`,
		`"drift":[{"address":"acme_vault.b","actions":["update"],"diff":{"password":{"before":"hunter2","after":"hunter2"}}}],
		 "outputs":[{"name":"all","actions":["create"],"after":{"hunter2":"hunter2"},"unknown":["all.hunter2_id"]},
			{"name":"one","actions":["update"],"diff":{"one.hunter2":{"before":"hunter2","after":"x"}}}]`), `"actions":`, `"sensitive":["elsewhere"],"actions":`)
	for _, args := range []string{`{"convergence_id":"p-1","show_sensitive":true}`, `{"show_sens`, ""} {
		for _, ss := range []service.SessionStateReader{hiddenState{}, service.StaticSessionState{}} {
			secretAbsent(t, plainNorm(renderWithArgs("turf_show", view, args, ss, 1)), "hunter2", "show compact "+args)
		}
	}
	out := plainNorm(renderWithArgs("turf_show", view, `{"show_sensitive":true}`, service.StaticSessionState{}, 1))
	wantInOrder(t, out, "…(values of acme_vault.a not shown: it names a sensitive path it does not have)", "…(values of acme_vault.b not shown",
		"…(values of all not shown", "…(values of one not shown",
		"+ acme_vault.a", "+ entries = (sensitive value)", "+ id = (known after apply)", "+ more = (sensitive value)", "+ password = (sensitive value)",
		"-/+ acme_vault.b · forces replacement: entries", "+ added = (sensitive value)", "~ arn = (known after apply)", "~ entries = (sensitive value) → (sensitive value)",
		"- gone = (sensitive value)", "~ list = (sensitive value) → (sensitive value)", "~ other = (sensitive value) → (sensitive value)",
		"~ password = (sensitive value) # will be marked as sensitive",
		"+ acme_vault.c", "+ (sensitive value)",
		"changed outside Turf:", "~ password = (sensitive value) → (sensitive value)",
		"outputs:", "+ all = (sensitive value)", "~ one = (sensitive value) → (sensitive value)")
}

func TestShow_CompactMasksWhatIsNamed(t *testing.T) {
	const hidden = "(sensitive value)"
	cases := []struct {
		name, row string
		want      []string
		absent    []string
	}{
		{
			name: "what is made",
			row: `{"address":"acme_db.main","actions":["create"],"after":{"password":"hunter2","size":3,"block":[{"pw":"hunter2","user":"app"}],"tags":{"a&b":"hunter2","a.b":"blue","é":"hunter2"}},
				"unknown":["id"],"sensitive":["block[0].pw","password","tags[\"a&b\"]","tags[\"é\"]"]}`,
			want: []string{"+ block = [", "+ pw = " + hidden, `+ user = "app"`, "+ id = (known after apply)", "+ password = " + hidden, "+ size = 3",
				"+ a&b = " + hidden, `+ a.b = "blue"`, "+ é = " + hidden},
		},
		{
			name: "the whole object",
			row:  `{"address":"acme_db.main","actions":["create"],"after":{"hunter2":"hunter2"},"sensitive":["."]}`,
			want: []string{"+ acme_db.main", "+ " + hidden},
		},
		{
			name: "both sides of a path, of one side, and a value below a path",
			row: `{"address":"acme_db.main","actions":["update"],"diff":{"password":{"before":"hunter2","after":"hunter2-new"},"old":{"before":"hunter2"},"new":{"before":null,"after":"hunter2"},
				"conn":{"before":{"host":"a","pw":"hunter2"},"after":{"host":"b","pw":"hunter2-new"}},"size":{"before":1,"after":2}},"sensitive":["conn.pw","new","old","password"]}`,
			want: []string{"- conn = {", `- host = "a"`, "- pw = " + hidden, "+ conn = {", `+ host = "b"`, "+ pw = " + hidden, "+ new = " + hidden, "- old = " + hidden, "~ password = " + hidden + " → " + hidden, "~ size = 1 → 2"},
		},
		{
			name: "an element of a list that begins later",
			row: `{"address":"acme_db.main","actions":["update"],"diff":{"keys":{"from":2,"unchanged":3,"before":["hunter2","k3"],"after":["hunter2-new",{"ids":["i0","hunter2"]},"k4"]}},
				"sensitive":["keys[2]","keys[3].ids[1]"]}`,
			want: []string{"~ keys = [", "# (2 unchanged elements hidden)", "- " + hidden + ",", `- "k3",`, "+ " + hidden + ",", `ids = ["i0", ` + hidden + "]", `+ "k4",`, "# (1 unchanged element hidden)"},
		},
		{
			name: "whole on one side, in part on the other",
			row: `{"address":"acme_db.main","actions":["update"],"diff":{"conn":{"before":{"host":"a","pw":"hunter2"},"after":"b"},"size":{"before":1,"after":2}},
				"sensitive":["conn","conn.pw"]}`,
			want: []string{"~ conn = " + hidden + " → " + hidden, "~ size = 1 → 2"},
		},
		{
			// The keys may be those of a map that is sensitive as a whole.
			name: "keys of a map where nothing is in the clear",
			row: `{"address":"acme_db.main","actions":["delete","create"],"replace_paths":[["users","hunter2"],["tags","env"]],"diff":{"users.hunter2":{"before":"x","after":"y"},
				"tags.env":{"before":"dev","after":"prod"},"tags.key":{"before":"hunter2","after":"hunter2-new"}},"unknown":["tags.rev","users.hunter2_id","peers.hunter2"],"sensitive":["tags.key","users.hunter2"]}`,
			want: []string{"forces replacement: users, tags.env", "~ peers[*] = (known after apply)", `~ tags.env = "dev" → "prod"`, "~ tags.key = " + hidden + " → " + hidden,
				"~ tags.rev = (known after apply)", "~ users = " + hidden + " → " + hidden},
			absent: []string{"users."},
		},
		{
			name: "an unknown key, in a row that names none",
			row:  `{"address":"acme_db.main","actions":["create"],"after":{"size":3,"tags":{"env":"dev"}},"unknown":["tags.rev","users.hunter2"]}`,
			want: []string{"+ size = 3", `+ env = "dev"`, "+ rev = (known after apply)", "+ users[*] = (known after apply)"},
		},
		{
			name: "a key on a side of its map that is hidden",
			row:  `{"address":"acme_db.main","actions":["update"],"diff":{"users.hunter2":{"after":"x"},"users.app":{"before":"y"}},"sensitive":["users.hunter2"]}`,
			want: []string{"~ users = " + hidden + " → " + hidden, `- users.app = "y"`},
		},
		{
			name: "a path a change of sensitivity names too",
			row: `{"address":"acme_db.main","actions":["update"],"diff":{"conn.pw":{"before":"hunter2","after":"hunter2-new"}},"sensitive":["conn.pw"],
				"sensitivity_changes":[{"path":["conn","pw"],"will_be_sensitive":true,"value_unchanged":false}]}`,
			want:   []string{"~ conn.pw = " + hidden + " # will be marked as sensitive"},
			absent: []string{"~ conn ="},
		},
		{
			name: "a name of nothing in the row",
			row:  `{"address":"acme_db.main","actions":["update"],"diff":{"conn":{"before":{"pw":"hunter2"},"after":{"pw":"hunter2-new"}}},"sensitive":["conn[\"pw\"]"]}`,
			want: []string{"…(values of acme_db.main not shown", "~ conn = " + hidden + " → " + hidden},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := plainNorm(renderWithArgs("turf_show", compactPlan(c.row, ""), `{"show_sensitive":true}`, service.StaticSessionState{}, 1))
			secretAbsent(t, out, "hunter2", c.name)
			wantInOrder(t, out, c.want...)
			for _, a := range c.absent {
				if strings.Contains(out, a) {
					t.Errorf("unwanted %q:\n%s", a, out)
				}
			}
		})
	}

	// A row that names none has no secret, alone or beside one that has.
	for _, args := range []string{"", `{}`, `{"show_sensitive":false}`, `{"show_sensitive":true}`} {
		out := plainNorm(renderWithArgs("turf_show", compactPlan(`{"address":"acme_a.a","actions":["create"],"after":{"size":3,"tags":{"env":"dev"}},"unknown":["id"]},
			{"address":"acme_a.b","actions":["update"],"diff":{"tags.env":{"before":"dev","after":"prod"}}}`,
			`"outputs":[{"name":"url","actions":["create"],"after":"https://shop.example"}]`), args, service.StaticSessionState{}, 1))
		wantInOrder(t, out, "+ id = (known after apply)", "+ size = 3", `+ env = "dev"`, `~ tags.env = "dev" → "prod"`, `+ url = "https://shop.example"`)
		if strings.Contains(out, "sensitive") || strings.Contains(out, "not shown") {
			t.Errorf("no secret, and the view speaks of one, asked with %s:\n%s", args, out)
		}
	}

	// The names count whatever the call's arguments say.
	view := compactPlan(`{"address":"acme_db.main","actions":["create"],"after":{"size":3}}`,
		`"drift":[{"address":"acme_db.main","actions":["update"],"diff":{"password":{"before":"hunter2","after":"hunter2-new"}},"sensitive":["password"]}],
		 "outputs":[{"name":"all","actions":["create"],"after":"hunter2","sensitive":["all"]},
			{"name":"conn","actions":["update"],"diff":{"conn.host":{"before":"a","after":"b"},"conn.pw":{"before":"hunter2","after":"hunter2-new"}},"sensitive":["conn.pw"]},
			{"name":"made","actions":["create"],"after":{"host":"c","pw":"hunter2"},"sensitive":["made.pw"]},
			{"name":"user","actions":["update"],"diff":{"user.pw":{"before":"hunter2","after":"hunter2-new"}},"sensitive":["user.pw"],
				"sensitivity_changes":[{"path":["pw"],"will_be_sensitive":false,"value_unchanged":false}]}]`)
	for _, args := range []string{`{"show_sensitive":true}`, ""} {
		out := plainNorm(renderWithArgs("turf_show", view, args, service.StaticSessionState{}, 1))
		secretAbsent(t, out, "hunter2", "named, asked with "+args)
		wantInOrder(t, out, "+ size = 3", "~ password = "+hidden+" → "+hidden, "+ all = "+hidden, `~ conn.host = "a" → "b"`, "~ conn.pw = "+hidden+" → "+hidden,
			"+ made = {", `+ host = "c"`, "+ pw = "+hidden, "~ user.pw = "+hidden+" # will no longer be marked as sensitive")
		if strings.Contains(out, "~ user =") {
			t.Errorf("the change of sensitivity says it:\n%s", out)
		}
	}
}

// Each line of the fixture is a random plan read with show_sensitive, as the server's own
// code (its internal/plan) puts it in the two views: a V<n>_ is a value and a K<n>_ the
// key of a map. hidden is those of them that without show_sensitive neither the plan
// document has (its masks apart) nor the compact view, and shown the values the compact
// view's names leave in the clear.
func TestShow_MaskingHidesWhatRedactionDoes(t *testing.T) {
	registerTurfToolRenderers()
	lines, err := os.ReadFile("testdata/show-sensitive.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	const args = `{"convergence_id":"p-1","show_sensitive":true}`
	for i, line := range strings.Split(strings.TrimSpace(string(lines)), "\n") {
		var plan struct {
			Compact, Address json.RawMessage
			Hidden, Shown    []string
		}
		if err := json.Unmarshal([]byte(line), &plan); err != nil {
			t.Fatal(err)
		}
		for view, content := range map[string]string{"compact": string(plan.Compact), "address": string(plan.Address)} {
			call := tools.ToolCall{ID: "call-1", Type: "function", Function: tools.FunctionCall{Name: "turf_show", Arguments: args}}
			outs := map[string]string{
				"screen":        renderAtWidth("turf_show", content, args, service.StaticSessionState{}, 400, 1),
				"line":          renderAtWidth("turf_show", content, args, hiddenState{}, 400, 1),
				"scrollback":    leanTool(call, content),
				"saved session": reopened(call, content),
			}
			for where, out := range outs {
				wantInert(t, fmt.Sprintf("plan %d, %s view, %s", i, view, where), out)
				out = ansiRE.ReplaceAllString(out, "")
				for _, hidden := range plan.Hidden {
					secretAbsent(t, out, hidden, fmt.Sprintf("plan %d, %s view, %s", i, view, where))
				}
				if !strings.Contains(out, "p-1") {
					t.Fatalf("plan %d, %s view: no row in the %s:\n%s", i, view, where, out)
				}
			}
			if view == "compact" {
				for _, shown := range plan.Shown {
					if !strings.Contains(outs["screen"], shown) {
						t.Errorf("plan %d: %s is not sensitive, and not shown:\n%s\n%s", i, shown, outs["screen"], content)
					}
				}
			}
		}
	}
}

// leanTool is what the lean TUI writes to the scrollback of a finished call.
func leanTool(call tools.ToolCall, content string) string {
	transcript := ui.NewTranscript()
	transcript.UpsertTool("root", call, tools.Tool{Name: call.Function.Name}, types.ToolStatusRunning)
	transcript.FinishTool(call.ID, ui.ToolResult{Response: content, Result: tools.ResultSuccess(content), AgentName: "root"}, service.StaticSessionState{})
	return strings.Join(transcript.Lines(400, 0, false, service.StaticSessionState{}, nil), "\n")
}

// reopened is what the full TUI shows of a call in a session it loads.
func reopened(call tools.ToolCall, content string) string {
	sess := session.New()
	sess.AddMessage(session.NewAgentMessage("root", &chat.Message{Role: chat.MessageRoleAssistant, ToolCalls: []tools.ToolCall{call}}))
	sess.AddMessage(session.NewAgentMessage("root", &chat.Message{Role: chat.MessageRoleTool, ToolCallID: call.ID, Content: content}))
	view := messages.NewScrollableView(animation.NewRuntime(), 400, 400, service.NewSessionState(sess))
	view.SetSize(400, 400)
	view.LoadFromSession(sess)
	return view.View()
}

// The rows at an address are the document's: masks, unknowns and all, so they render as
// the document's do, with the ones that change nothing listed too.
func TestShow_AddressRows(t *testing.T) {
	const view = `{"view":"address","note":"AGENT NOTE",
		"changes":[{"address":"acme_server.web","change":{"actions":["update"],"before":{"image":"web-1","token":"hunter2","size":1},
				"after":{"image":"web-2","token":"hunter2-new","size":1},"after_unknown":{"arn":true},
				"before_sensitive":{"token":true},"after_sensitive":{"token":true}}},
			{"address":"acme_server.db","change":{"actions":["no-op"],"before":{"image":"db-1"},"after":{"image":"db-1"},"after_unknown":{},"before_sensitive":{},"after_sensitive":{}}}],
		"drift":[{"address":"acme_server.web","change":{"actions":["update"],"before":{"size":2},"after":{"size":1}}}],
		"deferred":[{"reason":"provider_config_unknown","resource_change":{"address":"acme_app.shop","change":{"actions":["create"],"before":null,"after":{"key":"hunter2"},"after_sensitive":{"key":true}}}}]}`
	const args = `{"convergence_id":"p-1","address":["acme_server.web","acme_server.db","acme_app.shop"],"show_sensitive":true}`
	line := plainNorm(renderWithArgs("turf_show", view, args, hiddenState{}, 1))
	if want := "plan · p-1 · acme_server.web, acme_server.db, acme_app.shop · ~1 · 1 deferred · 1 drifted"; !strings.Contains(line, want) {
		t.Fatalf("the line names the addresses and counts their rows:\n%s\nwant %s", line, want)
	}
	out := plainNorm(renderWithArgs("turf_show", view, args, service.StaticSessionState{}, 1))
	wantInOrder(t, out, "~ acme_server.web", "+ arn = (known after apply)", `~ image = "web-1" → "web-2"`, "~ token = (sensitive value) → (sensitive value)",
		"acme_server.db · no changes", "changed outside Turf:", "acme_server.web · drifted", "~ size = 2 → 1",
		"deferred:", "+ acme_app.shop · provider_config_unknown")
	secretAbsent(t, out, "hunter2", "show address")
	if strings.Contains(out, "AGENT NOTE") {
		t.Fatalf("the note is the agent's:\n%s", out)
	}
}

// What the compact view's rows say, a row at an address says too.
func TestShow_AddressRowsThatChangeNoAttribute(t *testing.T) {
	const same = `"before":{"id":"i"},"after":{"id":"i"}`
	show := func(rows string) string {
		return oneLine(renderWithArgs("turf_show", `{"view":"address","changes":[`+rows+`]}`, `{"convergence_id":"p-1"}`, service.StaticSessionState{}, 1))
	}
	out := show(`{"address":"acme_disk.b","previous_address":"acme_disk.a","change":{"actions":["no-op"],` + same + `}}`)
	if want := "p-1 · 1 to move acme_disk.b · moved from acme_disk.a"; !strings.HasSuffix(out, want) {
		t.Fatalf("a move: %s\nwant %s", out, want)
	}
	out = show(`{"address":"acme_disk.a","change":{"actions":["update"],` + same + `,"before_identity":{"arn":"x"},"after_identity":{"arn":"y"}}}`)
	if want := "p-1 · ~1 ~ acme_disk.a · resource identity changes"; !strings.HasSuffix(out, want) {
		t.Fatalf("an identity: %s\nwant %s", out, want)
	}
	for _, unchanged := range []string{`"actions":["update"],` + same + `,"before_identity":{"arn":"x"},"after_identity":{"arn":"x"}`,
		`"actions":["create"],"before":null,"after":{"id":"i"},"after_identity":{"arn":"x"}`} {
		if out := show(`{"address":"acme_disk.a","change":{` + unchanged + `}}`); strings.Contains(out, "identity") {
			t.Fatalf("no identity changes: %s", out)
		}
	}

	many := make([]string, maxPlanRows+3)
	for i := range many {
		many[i] = fmt.Sprintf(`{"address":"acme_disk.data[%d]","change":{"actions":["%s"],"before":{"size":1},"after":null}}`, i, []string{"forget", "delete"}[i%2])
	}
	if out := show(strings.Join(many, ",")); !strings.Contains(out, "…(+3 more resource changes: 2 destroy, 1 forget)") {
		t.Fatalf("what is past the bound: %s", out)
	}
	// A row that does nothing is here because its address was asked for.
	for i := range many {
		many[i] = fmt.Sprintf(`{"address":"acme_disk.data[%d]","change":{"actions":["no-op"],%s}}`, i, same)
	}
	if out := show(strings.Join(many, ",")); !strings.HasSuffix(out, "acme_disk.data[24] · no changes …(+3 unchanged)") {
		t.Fatalf("rows that do nothing: %s", out)
	}
	many[maxPlanRows] = `{"address":"acme_disk.b","previous_address":"acme_disk.a","change":{"actions":["no-op"],` + same + `}}`
	if out := show(strings.Join(many, ",")); !strings.HasSuffix(out, "…(+1 more resource changes: 1 move or import; +2 unchanged)") {
		t.Fatalf("a move among them: %s", out)
	}
}

// A value of another shape prints both sides, and one that is or was a secret neither.
func TestShow_AddressRowOfAnotherShape(t *testing.T) {
	const change = `{"actions":["update"],"before":{"a":[80,90],"b":"all","c":{"k":1},"d":{"k":1},"e":"hunter1","f":[1]},
		"after":{"a":"all","b":{"p":80},"c":[2],"d":{"k":2},"e":["hunter2"],"f":null},"after_unknown":{"f":true},
		"before_sensitive":{"e":true},"after_sensitive":{"e":[true]}}`
	render := func(content string) string {
		return plainNorm(renderFor("turf_show", content, service.StaticSessionState{}))
	}
	out := render(`{"view":"address","changes":[{"address":"acme_a.a","change":` + change + `}]}`)
	wantInOrder(t, out, "~ acme_a.a", "- a = [80, 90]", `+ a = "all"`, `- b = "all"`, "+ b = {", "+ p = 80", "- c = {", "- k = 1", "+ c = [2]",
		"~ d = {", "k = 2", "~ e = (sensitive value) → (sensitive value)", "~ f = (known after apply)")
	if strings.Contains(out, "hunter") {
		t.Fatalf("a secret is printed:\n%s", out)
	}
	// The document's rows are as they were.
	out = render(`{"planned_values":{},"resource_changes":[{"address":"acme_a.a","change":` + strings.Replace(change, `"actions"`, `"before_identity":{"id":"1"},"after_identity":{"id":"2"},"actions"`, 1) + `}]}`)
	wantInOrder(t, out, "~ acme_a.a", `~ a = "all"`, "~ b = {", "~ c = [2]", "~ d = {")
	if strings.Contains(out, "80, 90") || strings.Contains(out, "identity") {
		t.Fatalf("the document says more than it did:\n%s", out)
	}
}

// An address row's masks are its own copy's. What another copy marks, Sensitive names.
func TestShow_AddressMasksWhatIsNamed(t *testing.T) {
	const args = `{"convergence_id":"p-1","address":["acme_db.main"],"show_sensitive":true}`
	show := func(drifted string) string {
		return plainNorm(renderWithArgs("turf_show", `{"view":"address","changes":[],"drift":[{"address":"acme_db.main",`+drifted+`}]}`, args, service.StaticSessionState{}, 1))
	}

	out := show(`"change":{"actions":["update"],"before":{"password":"hunter2","tags":{"a&b":"hunter2","env":"dev"},"old":"hunter2","size":1,"token":"hunter2"},
			"after":{"password":"hunter2-new","tags":{"a&b":"hunter2-new","env":"prod"},"size":2,"token":"hunter2-new"},"before_sensitive":{"token":true},"after_sensitive":{"tags":{}}},
		"sensitive":["old","password","tags[\"a&b\"]"]`)
	secretAbsent(t, out, "hunter2", "an address row")
	wantInOrder(t, out, "- old = (sensitive value)", "~ password = (sensitive value) → (sensitive value)", "~ size = 1 → 2", "~ tags = {", "a&b = (sensitive value)", `env = "prod"`,
		"~ token = (sensitive value) → (sensitive value)")
	if strings.Contains(out, "not shown") {
		t.Fatalf("each name is of a value here:\n%s", out)
	}

	// The names say nothing of a change of sensitivity: the row would.
	out = show(`"change":{"actions":["update"],"before":{"keys":["k1"]},"after":{"keys":["hunter2","k2"]}},"sensitive":["keys[0]"]`)
	secretAbsent(t, out, "hunter2", "a list that grows")
	if strings.Contains(out, "marked as sensitive") {
		t.Fatalf("a change of sensitivity the server does not report:\n%s", out)
	}

	out = show(`"change":{"actions":["update"],"before":{"conn":{"pw":"hunter2"}},"after":{"conn":{"pw":"hunter2-new"}}},"sensitive":["conn[\"pw\"]"]`)
	secretAbsent(t, out, "hunter2", "a name of nothing in the row")
	wantInOrder(t, out, "…(values of acme_db.main not shown: it names a sensitive path it does not have)", "acme_db.main · drifted")
}

// A view a newer server has must not read as an empty plan.
func TestShow_UnknownView(t *testing.T) {
	out := plainNorm(renderWithArgs("turf_show", `{"view":"graph","nodes":[]}`, `{"convergence_id":"p-1"}`, service.StaticSessionState{}, 1))
	if !strings.Contains(out, "plan · p-1") || strings.Contains(out, "no changes") {
		t.Fatalf("an unknown view: %s", out)
	}
}

func TestCompactPaths(t *testing.T) {
	for path, want := range map[string][]any{
		".":                               nil,
		"tags":                            {"tags"},
		"metadata[0].labels[\"a.b/c\"].x": {"metadata", float64(0), "labels", "a.b/c", "x"},
		`m["a]\"["][12]`:                  {"m", `a]"[`, float64(12)},
		`m[""]`:                           {"m", ""},
		`m["-x"]`:                         {"m", "-x"},
		"a-b_c.d1":                        {"a-b_c", "d1"},
		`m["<a&b>é"]`:                     {"m", "<a&b>é"},
	} {
		got, ok := splitPath(path)
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("splitPath(%s) = %#v, %v; want %#v", path, got, ok, want)
		}
		if back := joinPath(want); back != path {
			t.Errorf("joinPath(%#v) = %s; want %s", want, back, path)
		}
	}
	for _, path := range []string{"", "a.", "a..b", ".a", "a[", "a[0", "a[x]", "a[[1]]", "a[0]b", "a[true]"} {
		if got, ok := splitPath(path); ok {
			t.Errorf("splitPath(%q) = %#v; want none", path, got)
		}
	}
}
