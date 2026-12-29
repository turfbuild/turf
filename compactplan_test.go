package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/docker/docker-agent/pkg/tui/service"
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
			want: []string{"~ conf = {", `k = "b"`, "}"},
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
			{"address":"acme_disk.scratch","actions":["delete"]}],
		"outputs":[{"name":"api_key","actions":["create"],"after":"__cty_sensitive__"},
			{"name":"endpoint","actions":["create"],"after":{"host":"shop.example"},"unknown":["endpoint.port"]},
			{"name":"legacy","actions":["delete"]},
			{"name":"url","actions":["update"],"diff":{"url.host":{"before":"old.example","after":"shop.example"}}}],
		"deferred":[{"reason":"provider_config_unknown","actions":["create"],"addresses":["acme_app.cart","acme_app.shop"]},
			{"reason":"deferred_prereq","actions":["update"],"previous_address":"acme_app.b","addresses":["acme_app.c"]}],
		"invocations":[{"address":"action.turf_action.smoke","type":"turf_action","caller":"acme_server.web","event":"after_update","on_failure":"continue"}]}`
	line := plainNorm(renderWithArgs("turf_show", view, `{"convergence_id":"p-1","round":2}`, hiddenState{}, 1))
	want := "plan · p-1 · round 2 · +1 ~2 -1 · 1 sensitivity only · 1 replaced · 1 to import · 1 to forget · 1 to read · 1 to invoke · 3 deferred · 2 drifted · 4 output change(s)"
	if !strings.Contains(oneLine(line), want) || strings.Contains(line, "not listed") {
		t.Fatalf("the line reads the counts:\n%s\nwant %s", line, want)
	}
	out := plainNorm(renderFor("turf_show", view, service.StaticSessionState{}))
	wantInOrder(t, out,
		"~ acme_server.web", `~ image = "web-1" → "web-2"`,
		"changed outside Turf:", "acme_server.web · drifted", `~ size = "small" → "large"`, "acme_disk.scratch · gone",
		"deferred:", "+ acme_app.cart · provider_config_unknown", "+ acme_app.shop · provider_config_unknown",
		"~ acme_app.c · moved from acme_app.b · deferred_prereq",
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
		"…(+51 not listed: 48 create, 2 replace, 1 move or import)",
		"changed outside Turf:", "…(+3 not listed)", "deferred:", "…(+5 not listed)",
		"outputs:", "…(not listed: values of url)", "…(+4 not listed)", "6 to invoke:", "…(+6 not listed)")
	if strings.Contains(out, "AGENT NOTE") || strings.Contains(out, "rows_cut") {
		t.Fatalf("the server's note is the agent's:\n%s", out)
	}

	// Values left out of some rows leave out no row.
	if line := plainNorm(renderFor("turf_show", compactPlan(rows, `"left_out":{"note":"n","rows_cut":2}`), hiddenState{})); strings.Contains(line, "not listed") {
		t.Fatalf("no row is missing: %s", line)
	}

	// The expansion's own bound is apart from the view's.
	var many []string
	for i := range maxPlanRows + 7 {
		many = append(many, fmt.Sprintf(`{"address":"acme_disk.data[%d]","actions":["create"],"after":{"size":1}}`, i))
	}
	out = showCompact(strings.Join(many, ","), `"left_out":{"note":"n","not_listed":{"changes: create":9}}`)
	wantInOrder(t, out, "acme_disk.data[24]", "…(+7 more resource changes)", "…(+9 not listed: 9 create)")
	if strings.Contains(out, "acme_disk.data[25]") {
		t.Fatalf("past the bound:\n%s", out)
	}
}

// With show_sensitive the view has its secrets in the clear and does not say which they
// are, so the screen has none of its values, nor the keys inside them.
func TestShow_CompactHidesWhatWasRevealed(t *testing.T) {
	view := compactPlan(`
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
			{"name":"one","actions":["update"],"diff":{"one.hunter2":{"before":"hunter2","after":"x"}}}]`)
	for _, args := range []string{`{"convergence_id":"p-1","show_sensitive":true}`, `{"show_sensitive":"true"}`, `{"show_sens`} {
		for _, ss := range []service.SessionStateReader{hiddenState{}, service.StaticSessionState{}} {
			secretAbsent(t, plainNorm(renderWithArgs("turf_show", view, args, ss, 1)), "hunter2", "show compact "+args)
		}
	}
	out := plainNorm(renderWithArgs("turf_show", view, `{"show_sensitive":true}`, service.StaticSessionState{}, 1))
	wantInOrder(t, out,
		"+ acme_vault.a", "+ entries = (sensitive value)", "+ id = (known after apply)", "+ more = (sensitive value)", "+ password = (sensitive value)",
		"-/+ acme_vault.b · forces replacement: entries", "+ added = (sensitive value)", "~ arn = (known after apply)", "~ entries = (sensitive value) → (sensitive value)",
		"- gone = (sensitive value)", "~ list = (sensitive value) → (sensitive value)", "~ other = (sensitive value) → (sensitive value)",
		"~ password = (sensitive value) # will be marked as sensitive",
		"+ acme_vault.c", "+ (sensitive value)",
		"changed outside Turf:", "~ password = (sensitive value) → (sensitive value)",
		"outputs:", "+ all = (sensitive value)", "~ one = (sensitive value) → (sensitive value)")

	// Not asked for, or refused, the values are the server's to have hidden already.
	for _, args := range []string{"", `{}`, `{"show_sensitive":false}`} {
		out := plainNorm(renderWithArgs("turf_show", compactPlan(`{"address":"acme_a.a","actions":["create"],"after":{"size":3}}`, ""), args, service.StaticSessionState{}, 1))
		wantInOrder(t, out, "+ size = 3")
	}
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
