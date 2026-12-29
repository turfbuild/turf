package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/docker/docker-agent/pkg/tui/components/spinner"
	"github.com/docker/docker-agent/pkg/tui/service"
	"github.com/docker/docker-agent/pkg/tui/styles"
	"github.com/docker/docker-agent/pkg/tui/types"
)

// This file renders the two views show gives of a plan since turf-mcp-server 1.8: the
// compact one, its default, and the rows at some addresses. The whole document (full:
// true, and every older server) is renderShow's.
//
// The compact view has, of each change, only what moves: an object that is made with its
// values, otherwise each path that changes with its two sides, and the paths not known
// until apply. An object that goes away is its address. Long strings arrive cut, saying
// so. Past a size the server leaves out values, then rows, and left_out says which. Its
// note, and left_out's, are for the agent and are not printed.

type compactPlanView struct {
	Errored bool `json:"errored,omitempty"`
	// Counts are the plan's, whatever rows are listed. They have the vended plan's
	// names, and leave the invocations to Invocations.
	Counts  vendedPlanView `json:"counts"`
	LeftOut struct {
		// NotListed counts the rows that are missing: "drift", "outputs", "deferred",
		// "invocations", and the changes by their actions, "changes: delete, create".
		NotListed map[string]int `json:"not_listed,omitempty"`
	} `json:"left_out"`
	Changes     []compactRowView      `json:"changes"`
	Drift       []compactRowView      `json:"drift,omitempty"`
	Outputs     []compactRowView      `json:"outputs,omitempty"`
	Deferred    []compactDeferredView `json:"deferred,omitempty"`
	Invocations []invocationView      `json:"invocations,omitempty"`
}

// compactRowView is one change, drifted object or output (which has a Name and no
// Address, and paths that begin with it).
type compactRowView struct {
	Address         string             `json:"address,omitempty"`
	Name            string             `json:"name,omitempty"`
	Deposed         string             `json:"deposed,omitempty"`
	PreviousAddress string             `json:"previous_address,omitempty"`
	Actions         []string           `json:"actions"`
	ActionReason    string             `json:"action_reason,omitempty"`
	Importing       *importingInfoView `json:"importing,omitempty"`
	ReplacePaths    [][]any            `json:"replace_paths,omitempty"`
	// After is an object that is only being made. Diff is what changes of any other, by
	// path, and Unknown the paths not known until apply. Sensitive, of a view asked for
	// with show_sensitive, is the paths of the secrets among the values: a key of Diff, a
	// path below one, or a path in After, where "." is all of it.
	After              any                     `json:"after,omitempty"`
	Diff               map[string]compactSides `json:"diff,omitempty"`
	Unknown            []string                `json:"unknown,omitempty" text:"raw"`
	Sensitive          []string                `json:"sensitive,omitempty" text:"raw"`
	SensitivityChanges []sensitivityMove       `json:"sensitivity_changes,omitempty"`
	// Identity is there where the resource's identity changes.
	Identity *compactSides `json:"identity,omitempty"`
	// LeftOut names the fields the row lost to the view's size, and Changed the
	// attributes they were of.
	LeftOut []string `json:"left_out,omitempty"`
	Changed []string `json:"changed,omitempty"`
}

// compactSides is a path's value before and after; a side that is not there is nil. Of
// two lists of different lengths it holds only the part that differs: From is the index
// it starts at, Unchanged how many elements around it are left out.
type compactSides struct {
	From      int `json:"from,omitempty"`
	Unchanged int `json:"unchanged,omitempty"`
	Before    any `json:"before,omitempty"`
	After     any `json:"after,omitempty"`
}

// compactDeferredView is the deferred changes that wait for one reason to do one thing.
type compactDeferredView struct {
	Reason          string             `json:"reason"`
	Actions         []string           `json:"actions"`
	Deposed         string             `json:"deposed,omitempty"`
	PreviousAddress string             `json:"previous_address,omitempty"`
	Importing       *importingInfoView `json:"importing,omitempty"`
	Addresses       []string           `json:"addresses"`
}

func renderCompactPlan(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width int, head string) string {
	var v compactPlanView
	if !parseContent(msg, &v) {
		return fallbackLine(msg, s, ss, width)
	}
	maps.DeleteFunc(v.LeftOut.NotListed, func(_ string, n int) bool { return n <= 0 })
	revealed := asksRevealed(msg)
	var notes []string
	for _, rows := range [][]compactRowView{v.Changes, v.Drift, v.Outputs} {
		for i := range rows {
			if (revealed || len(rows[i].Sensitive) > 0) && !rows[i].mask() {
				notes = append(notes, unmatchedNote(cmp.Or(rows[i].Address, rows[i].Name)))
			}
		}
	}
	return lineWithDetail(msg, s, ss, appendDot(head, v.tally()), append(notes, v.detail()...), width)
}

// tally is planCountsTally of the whole plan, whatever rows are listed. It says "no
// changes" of a plan that was made and has none, which one with an error or with rows
// left out may not be.
func (v compactPlanView) tally() string {
	p := v.Counts
	p.Errored, p.Invocations, p.unlisted = v.Errored, v.Invocations, v.LeftOut.NotListed["invocations"]
	missing := 0
	for _, n := range v.LeftOut.NotListed {
		missing += n
	}
	none := "no changes"
	if v.Errored || missing > 0 {
		none = ""
	}
	out := planTally(p, none)
	if missing > 0 {
		out = appendDot(out, styles.WarningStyle.Render(fmt.Sprintf("%d row(s) not listed", missing)))
	}
	return out
}

// unmatchedNote says why a row's values are not printed, where a path it names as
// sensitive is of none of them.
func unmatchedNote(row string) string {
	return styles.WarningStyle.Render("…(values of " + printable(row) + " not shown: it names a sensitive path it does not have)")
}

// detail is planDocDetail for the compact view: the same sections, in the same order.
func (v compactPlanView) detail() []string {
	var detail []string
	for i, r := range v.Changes {
		if i == maxPlanRows {
			detail = append(detail, moreChangesByKind(v.Changes[i:], func(r compactRowView) string { return changeKind(r.Actions) }))
			break
		}
		detail = append(detail, r.header())
		detail = append(detail, r.lines("  ")...)
	}
	detail = append(detail, v.notListed("changes", "")...)

	add := func(label, list string, lines []string) {
		if lines = append(lines, v.notListed(list, "  ")...); len(lines) > 0 {
			detail = append(append(detail, section(label)), lines...)
		}
	}
	var lines []string
	for _, r := range v.Drift {
		header := driftHeader(r.Address, r.Deposed, r.does("delete"))
		if r.Identity != nil {
			header += identityNote()
		}
		lines = append(lines, "  "+header)
		lines = append(lines, r.lines("    ")...)
	}
	add("changed outside Turf", "drift", lines)

	lines = nil
	for _, d := range v.Deferred {
		for _, address := range d.Addresses {
			lines = append(lines, "  "+deferredRow(resourceChangeView{Address: address, PreviousAddress: d.PreviousAddress,
				Deposed: d.Deposed, Change: changeView{Actions: d.Actions, Importing: d.Importing}}, d.Reason))
		}
	}
	add("deferred", "deferred", lines)

	var changes []pathChange
	var cut []string
	for _, r := range v.Outputs {
		changes = append(changes, r.changes()...)
		cut = append(cut, r.valuesNotListed("  ")...)
	}
	add("outputs", "outputs", append(pathChangeLines(changes, "  "), cut...))

	lines = nil
	for _, inv := range v.Invocations {
		lines = append(lines, "  "+invocationLine(inv.Address, inv.Event, inv.Caller, inv.OnFailure))
	}
	add(fmt.Sprintf("%d to invoke", len(v.Invocations)+v.LeftOut.NotListed["invocations"]), "invocations", lines)
	return detail
}

// notListed says how many rows of a list the view does not have; of the changes, how
// many of each kind.
func (v compactPlanView) notListed(list, indent string) []string {
	total, kinds := v.LeftOut.NotListed[list], map[string]int{}
	for key, n := range v.LeftOut.NotListed {
		if actions, ok := strings.CutPrefix(key, list+": "); ok {
			total += n
			kinds[changeKind(strings.Split(actions, ", "))] += n
		}
	}
	if total == 0 {
		return nil
	}
	words := fmt.Sprintf("…(+%d not listed", total)
	if len(kinds) > 0 {
		words += ": " + kindsWords(kinds)
	}
	return []string{indent + styles.WarningStyle.Render(words+")")}
}

// changeKind is what a change does, in a word: planAction's, and for a no-op what one is
// listed for.
func changeKind(actions []string) string {
	label, _, _ := planAction(actions)
	if label == "no-op" {
		return "move or import"
	}
	return label
}

// kindsWords counts changes by kind, those that destroy something first.
func kindsWords(kinds map[string]int) string {
	first := []string{"destroy", "replace", "forget"}
	order := slices.SortedFunc(maps.Keys(kinds), func(a, b string) int {
		ia, ib := slices.Index(first, a), slices.Index(first, b)
		if (ia < 0) != (ib < 0) {
			return cmp.Compare(ib, ia) // the one that is in first
		}
		return cmp.Or(cmp.Compare(ia, ib), cmp.Compare(a, b))
	})
	words := make([]string, len(order))
	for i, kind := range order {
		words[i] = fmt.Sprintf("%d %s", kinds[kind], kind)
	}
	return strings.Join(words, ", ")
}

// moreChangesByKind is moreChanges with what the rows not printed do, so that one that
// destroys or replaces something is not missed. A row of no kind changes nothing.
func moreChangesByKind[R any](rows []R, kind func(R) string) string {
	kinds := map[string]int{}
	for _, r := range rows {
		kinds[kind(r)]++
	}
	unchanged := kinds[""]
	delete(kinds, "")
	switch changes := len(rows) - unchanged; {
	case changes == 0:
		return muted(fmt.Sprintf("…(+%d unchanged)", unchanged))
	case unchanged == 0:
		return styles.WarningStyle.Render(fmt.Sprintf("…(+%d more resource changes: %s)", changes, kindsWords(kinds)))
	default:
		return styles.WarningStyle.Render(fmt.Sprintf("…(+%d more resource changes: %s; +%d unchanged)", changes, kindsWords(kinds), unchanged))
	}
}

// identityNote says that a resource's identity changes. An identity is a whole object,
// so it is named rather than spelled out.
func identityNote() string { return dot() + muted("resource identity changes") }

func (r compactRowView) does(action string) bool {
	return len(r.Actions) == 1 && r.Actions[0] == action
}

func (r compactRowView) header() string {
	header := resourceChangeHeader(resourceChangeView{Address: r.Address, PreviousAddress: r.PreviousAddress, Deposed: r.Deposed,
		ActionReason: r.ActionReason, Change: changeView{Actions: r.Actions, ReplacePaths: r.ReplacePaths, Importing: r.Importing}}, "")
	if r.Identity != nil {
		header += identityNote()
	}
	return header
}

func (r compactRowView) lines(indent string) []string {
	return append(pathChangeLines(r.changes(), indent), r.valuesNotListed(indent)...)
}

// valuesNotListed says what the view dropped of a row it still lists.
func (r compactRowView) valuesNotListed(indent string) []string {
	left := func(fields ...string) bool {
		return slices.ContainsFunc(fields, func(f string) bool { return slices.Contains(r.LeftOut, f) })
	}
	var lost []string
	if left("after", "diff", "unknown") {
		words := "values"
		if len(r.Changed) > 0 {
			words += " of " + printable(strings.Join(r.Changed, ", "))
		} else if r.Name != "" {
			words += " of " + printable(r.Name)
		}
		lost = append(lost, words)
	}
	if left("sensitivity_changes") {
		lost = append(lost, "changes of sensitivity")
	}
	if left("replace_paths") {
		lost = append(lost, "what forces replacement")
	}
	if left("identity") {
		lost = append(lost, "a change of the resource's identity")
	}
	if len(lost) == 0 {
		return nil
	}
	return []string{indent + muted("…(not listed: "+strings.Join(lost, "; ")+")")}
}

// mask puts the sensitive placeholder over the values the screen may not have, of a row
// that has them in the clear, and is the only thing that decides which: those Sensitive
// names. A row that names none has none. Where a name is of nothing in the row, all of
// the row is hidden, and mask reports false.
func (r *compactRowView) mask() bool {
	if r.maskNamed() {
		return true
	}
	r.maskAll()
	return false
}

// maskNamed hides the values the row's Sensitive names. In the clear a path goes on into
// a map that is sensitive as a whole, whose keys are then hidden too, and Sensitive names
// only what is below. So a key is printed only where another value of its map is in the
// clear, on the same side of the change: a path ends at the first step into a map, or a
// list, not known to be open.
func (r *compactRowView) maskNamed() bool {
	m := &masker{names: map[string]bool{}, found: map[string]bool{}, open: [2]map[string]bool{{}, {}}}
	for _, name := range r.Sensitive {
		m.names[name] = true
	}
	after := m.value(afterSide, cmp.Or(r.Name, "."), r.After, 0)
	diff := make(map[string]compactSides, len(r.Diff))
	for path, sides := range r.Diff {
		sides.Before = m.value(beforeSide, path, sides.Before, sides.From)
		sides.After = m.value(afterSide, path, sides.After, sides.From)
		diff[path] = sides
		steps, ok := splitPath(path)
		if !ok || m.names[path] {
			continue
		}
		for _, side := range sides.present() {
			for n := range steps {
				m.open[side][joinPath(steps[:n])] = true
			}
		}
	}
	if !accounted(r.Sensitive, m.found) {
		return false
	}

	// A path that a change of sensitivity names is named without show_sensitive too.
	told := map[string]bool{}
	for _, move := range r.SensitivityChanges {
		if r.Name != "" {
			move.Path = append([]any{r.Name}, move.Path...)
		}
		told[joinPath(move.Path)] = true
	}
	hidden := maps.Clone(m.names)
	for path := range m.names {
		sides, ok := diff[path]
		if !ok || told[path] {
			continue
		}
		if end, whole := m.reach(path, sides.present()...); !whole {
			delete(diff, path)
			diff[end] = compactSides{Before: sensitiveSentinel, After: sensitiveSentinel}
			hidden[end] = true
		}
	}
	var unknown []string
	for _, path := range r.Unknown {
		end, whole := m.reach(path, afterSide)
		switch {
		case whole:
			unknown = append(unknown, path)
		case !hidden[end] && !slices.Contains(unknown, end+"[*]"):
			unknown = append(unknown, end+"[*]") // something in it
		}
	}
	for i, path := range r.ReplacePaths {
		if end, whole := m.reach(joinPath(path), beforeSide, afterSide); !whole {
			r.ReplacePaths[i], _ = splitPath(end)
		}
	}
	r.After, r.Diff, r.Unknown = after, diff, unknown
	return true
}

const beforeSide, afterSide = 0, 1

// present is the sides that have a value.
func (s compactSides) present() (sides []int) {
	if s.Before != nil {
		sides = append(sides, beforeSide)
	}
	if s.After != nil {
		sides = append(sides, afterSide)
	}
	return sides
}

// accounted reports whether each name is of a value that was found, or of what is in one:
// a value may be hidden whole on one side of a change, and in part on the other.
func accounted(names []string, found map[string]bool) bool {
	return !slices.ContainsFunc(names, func(name string) bool {
		if found[name] {
			return false
		}
		steps, _ := splitPath(name)
		for n := range steps {
			if found[joinPath(steps[:n])] {
				return false
			}
		}
		return true
	})
}

// masker hides the values at the paths it is given.
type masker struct {
	names, found map[string]bool
	// open is, for each side, the paths of the maps and lists not hidden themselves.
	open [2]map[string]bool
}

// value is v, which stands at path, without what is named. from is the index v's first
// element has in the list it is a part of.
func (m *masker) value(side int, path string, v any, from int) any {
	if m.names[path] {
		m.found[path] = true
		if v == nil {
			return nil
		}
		return sensitiveSentinel
	}
	switch x := v.(type) {
	case map[string]any:
		m.open[side][path] = true
		out := make(map[string]any, len(x))
		for k, sub := range x {
			out[k] = m.value(side, stepPath(path, k), sub, 0)
		}
		return out
	case []any:
		m.open[side][path] = true
		out := make([]any, len(x))
		for i, sub := range x {
			out[i] = m.value(side, stepPath(path, float64(from+i)), sub, 0)
		}
		return out
	}
	return v
}

// reach is a path up to the first step that is not known to be open on one of these
// sides, and whether that is all of it.
func (m *masker) reach(path string, sides ...int) (end string, whole bool) {
	steps, ok := splitPath(path)
	if !ok {
		return attributeOf(path), false
	}
	n := min(len(steps), 1)
	for n < len(steps) && slices.ContainsFunc(sides, func(side int) bool { return m.open[side][joinPath(steps[:n])] }) {
		n++
	}
	return joinPath(steps[:n]), n == len(steps)
}

// maskAll hides every value of the row: what is left is which attributes change, without
// the keys in them.
func (r *compactRowView) maskAll() {
	hide := func(v any) any {
		if v == nil {
			return nil
		}
		return sensitiveSentinel
	}
	after, isObject := r.After.(map[string]any)
	if isObject && r.Name == "" {
		masked := make(map[string]any, len(after))
		for k, v := range after {
			masked[k] = hide(v)
		}
		after, r.After = masked, masked
	} else {
		r.After = hide(r.After)
	}
	diff := map[string]compactSides{}
	for path, sides := range r.Diff {
		if name := attributeOf(path); name != path {
			diff[name] = compactSides{Before: sensitiveSentinel, After: sensitiveSentinel}
		} else {
			diff[path] = compactSides{Before: hide(sides.Before), After: hide(sides.After)}
		}
	}
	var unknown []string
	for _, path := range r.Unknown {
		switch name := attributeOf(path); {
		case name == path:
			unknown = append(unknown, path)
		case isObject && r.Name == "":
			after[name] = sensitiveSentinel
		case r.After == nil:
			diff[name] = compactSides{Before: sensitiveSentinel, After: sensitiveSentinel}
		}
	}
	r.Diff, r.Unknown = diff, unknown
	for i, path := range r.ReplacePaths {
		r.ReplacePaths[i] = path[:min(len(path), 1)]
	}
}

// attributeOf is the attribute, or the output, a path of the view is of.
func attributeOf(path string) string {
	if i := strings.IndexAny(path, ".["); i >= 0 && path != "." {
		return cmp.Or(path[:i], ".")
	}
	return path
}

// asksRevealed reports whether a call asked for sensitive values in the clear.
// Arguments that cannot be read count as asking.
func asksRevealed(msg *types.Message) bool {
	if msg.ToolCall.Function.Arguments == "" {
		return false
	}
	var args map[string]any
	if json.Unmarshal([]byte(msg.ToolCall.Function.Arguments), &args) != nil {
		return true
	}
	v := args["show_sensitive"]
	return v != nil && v != false
}

// pathChange is one line's worth of a change: a path, and its two sides.
type pathChange struct {
	path string
	compactSides
	// pending is a value there was and that is not known until apply: the view does not
	// say what it was.
	pending bool
	// move is a change of sensitivity, printed in place of the values.
	move *sensitivityMove
}

// changes is what the row changes, by path. An unknown inside a value the row lists goes
// into that value, as it does in the document's rows.
func (r compactRowView) changes() []pathChange {
	var out []pathChange
	var unknown [][]any
	place := func(path string, sides compactSides, root []any) pathChange {
		unknown = slices.DeleteFunc(unknown, func(u []any) bool {
			if len(u) < len(root) || !slices.Equal(u[:len(root)], root) {
				return false
			}
			after, ok := setUnknown(sides.After, u[len(root):], sides.From)
			if ok {
				sides.After = after
			}
			return ok
		})
		return pathChange{path: path, compactSides: sides}
	}
	made := len(r.Diff) == 0 && (r.does("create") || r.does("read"))
	for _, u := range r.Unknown {
		path, ok := splitPath(u)
		if !ok {
			out = append(out, pathChange{path: u, compactSides: compactSides{After: unknownSentinel}, pending: !made})
			continue
		}
		unknown = append(unknown, path)
	}
	switch {
	case r.Name != "" && (made || r.After != nil):
		if c := place(r.Name, compactSides{After: r.After}, []any{r.Name}); c.After != nil {
			out = append(out, c)
		}
	case made || r.After != nil:
		whole := place(".", compactSides{After: r.After}, nil).After
		object, ok := whole.(map[string]any)
		if !ok && whole != nil {
			out = append(out, pathChange{path: ".", compactSides: compactSides{After: whole}})
		}
		for k, v := range object {
			if v != nil {
				if strings.ContainsFunc(k, unprintable) {
					k = stepPath(".", k)
				}
				out = append(out, pathChange{path: k, compactSides: compactSides{After: v}})
			}
		}
	case r.Name != "" && r.does("delete"):
		out = append(out, pathChange{path: r.Name})
	}
	for path, sides := range r.Diff {
		if sides.Before == nil && sides.After == nil {
			continue
		}
		root, ok := splitPath(path)
		if !ok || isScalar(sides.After) {
			out = append(out, pathChange{path: path, compactSides: sides})
			continue
		}
		out = append(out, place(path, sides, root))
	}
	for _, u := range unknown {
		out = append(out, pathChange{path: joinPath(u), compactSides: compactSides{After: unknownSentinel}, pending: !made})
	}
	for _, m := range r.SensitivityChanges {
		if r.Name != "" {
			m.Path = append([]any{r.Name}, m.Path...)
		}
		path := joinPath(m.Path)
		if sides, ok := r.Diff[path]; ok && !isScalar(sides.Before) && !isScalar(sides.After) {
			path += "[*]" // a list whose length changes: the move is of something in it
		} else {
			out = slices.DeleteFunc(out, func(c pathChange) bool { return c.path == path })
		}
		out = append(out, pathChange{path: path, move: &m})
	}
	return out
}

// pathChangeLines is attrDiff for changes known by path: the same marks and alignment,
// one line for each path rather than the whole of an attribute.
func pathChangeLines(changes []pathChange, indent string) []string {
	slices.SortFunc(changes, func(a, b pathChange) int { return cmp.Compare(a.path, b.path) })
	keys := make([]string, len(changes))
	for i, c := range changes {
		keys[i] = printable(c.path)
	}
	heads := keyHeads(keys)
	var out []string
	for i, c := range changes {
		if len(out) >= maxDiffLines {
			return append(out, indent+muted(fmt.Sprintf("…(+%d more attrs)", len(changes)-i)))
		}
		head := heads[i]
		if c.path == "." {
			head = "" // the object as a whole
		}
		update := bold("~", styles.Accent)
		switch {
		case c.move != nil:
			out = append(out, indent+update+" "+head+colored(sensitiveLeaf, styles.Accent)+c.move.note())
		case c.After == unknownSentinel && c.path == ".":
			out = append(out, indent+muted(fmtVal(unknownSentinel)))
		case c.pending:
			out = append(out, indent+update+" "+head+colored(fmtVal(c.After), styles.Accent))
		case c.Before == nil && c.After == nil:
			// An output that goes away: the view has its name alone.
			out = append(out, indent+bold("-", styles.Error)+" "+muted(keys[i]))
		case c.Before == nil:
			out = append(out, renderValue(bold("+", styles.Success), head, c.After, nil, indent, styles.Success)...)
		case c.After == nil:
			out = append(out, renderValue(bold("-", styles.Error), head, c.Before, nil, indent, styles.Error)...)
		case isScalar(c.Before) && isScalar(c.After):
			out = append(out, indent+update+" "+head+muted(fmtVal(c.Before))+muted(" → ")+colored(fmtVal(c.After), styles.Accent))
		default:
			before, was := c.Before.([]any)
			after, is := c.After.([]any)
			if was && is {
				out = append(out, listChangeLines(head, c.compactSides, before, after, indent)...)
				continue
			}
			// A value of another shape: the old one, and the new one.
			out = append(out, renderValue(bold("-", styles.Error), head, c.Before, nil, indent, styles.Error)...)
			out = append(out, renderValue(bold("+", styles.Success), head, c.After, nil, indent, styles.Success)...)
		}
	}
	return out
}

// listChangeLines renders a list whose length changes: the elements it loses and gains,
// and how many it keeps around them, in Terraform's words.
func listChangeLines(head string, sides compactSides, before, after []any, indent string) []string {
	child := indent + "    "
	out := []string{indent + bold("~", styles.Accent) + " " + head + muted("[")}
	kept := func(n int) {
		switch {
		case n == 1:
			out = append(out, child+"  "+muted("# (1 unchanged element hidden)"))
		case n > 1:
			out = append(out, child+"  "+muted(fmt.Sprintf("# (%d unchanged elements hidden)", n)))
		}
	}
	kept(sides.From)
	for _, e := range before {
		lines := renderValue(bold("-", styles.Error), "", e, nil, child, styles.Error)
		out = append(append(out, lines[:len(lines)-1]...), lines[len(lines)-1]+muted(","))
	}
	for _, e := range after {
		lines := renderValue(bold("+", styles.Success), "", e, nil, child, styles.Success)
		out = append(append(out, lines[:len(lines)-1]...), lines[len(lines)-1]+muted(","))
	}
	kept(sides.Unchanged - sides.From)
	return append(out, indent+"  "+muted("]"))
}

// setUnknown is v with unknownSentinel at a path in it. from is the index v's first
// element has in the list it is a part of. What is hidden stays so. ok is false where v
// has no such place.
func setUnknown(v any, path []any, from int) (_ any, ok bool) {
	if v == sensitiveSentinel {
		return v, true
	}
	if len(path) == 0 {
		return unknownSentinel, true
	}
	switch step := path[0].(type) {
	case string:
		m, isMap := v.(map[string]any)
		if v != nil && !isMap {
			return v, false
		}
		sub, ok := setUnknown(m[step], path[1:], 0)
		if !ok {
			return v, false
		}
		out := map[string]any{step: sub}
		for k, x := range m {
			if k != step {
				out[k] = x
			}
		}
		return out, true
	case float64:
		s, isList := v.([]any)
		i := int(step) - from
		if v != nil && !isList || i < 0 || i > len(s) {
			return v, false
		}
		s = slices.Clone(s)
		if i == len(s) {
			s = append(s, nil)
		}
		sub, ok := setUnknown(s[i], path[1:], 0)
		if !ok {
			return v, false
		}
		s[i] = sub
		return s, true
	}
	return v, false
}

// splitPath reads a path as the view spells one, metadata[0].labels["example.com/app"],
// into the steps a plan document writes: names, and indexes as JSON numbers. "." is the
// object as a whole.
func splitPath(path string) (steps []any, ok bool) {
	if path == "." {
		return nil, true
	}
	for rest := path; rest != ""; {
		if inner, bracketed := strings.CutPrefix(rest, "["); bracketed {
			dec := json.NewDecoder(strings.NewReader(inner))
			var step any
			if dec.Decode(&step) != nil {
				return nil, false
			}
			switch step.(type) {
			case string, float64:
			default:
				return nil, false
			}
			rest, ok = strings.CutPrefix(inner[dec.InputOffset():], "]")
			if !ok {
				return nil, false
			}
			steps = append(steps, step)
			continue
		}
		if len(steps) > 0 {
			if rest, ok = strings.CutPrefix(rest, "."); !ok {
				return nil, false
			}
		}
		end := strings.IndexAny(rest, ".[")
		if end < 0 {
			end = len(rest)
		}
		if end == 0 {
			return nil, false
		}
		steps, rest = append(steps, rest[:end]), rest[end:]
	}
	return steps, len(steps) > 0
}

// joinPath is splitPath's inverse.
func joinPath(steps []any) string {
	path := "."
	for _, step := range steps {
		path = stepPath(path, step)
	}
	return path
}

// bareKey is a key a path writes without quotes.
var bareKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// stepPath is the path one step below another.
func stepPath(path string, step any) string {
	if path == "." {
		path = ""
	}
	switch s := step.(type) {
	case float64:
		return path + "[" + strconv.FormatFloat(s, 'f', -1, 64) + "]"
	case string:
		if !bareKey.MatchString(s) {
			var quoted strings.Builder
			enc := json.NewEncoder(&quoted)
			enc.SetEscapeHTML(false)
			_ = enc.Encode(s)
			return path + "[" + strings.TrimSpace(quoted.String()) + "]"
		}
		if path == "" {
			return s
		}
		return path + "." + s
	}
	return path
}

// planRowsView is the rows of a plan at the addresses a show call named, each as the
// document has it, with its masks.
type planRowsView struct {
	Changes  []resourceChangeView `json:"changes"`
	Drift    []resourceChangeView `json:"drift,omitempty"`
	Deferred []deferredChangeView `json:"deferred,omitempty"`
}

// markSensitive adds to a change's masks the paths its row names (its own are only what
// this copy of a value is marked with). A name that is of no value here marks all of it,
// and it reports false.
func (ch *changeView) markSensitive(names []string) bool {
	found := map[string]bool{}
	var mark func(path string, v, mask any) any
	mark = func(path string, v, mask any) any {
		if v != nil && slices.Contains(names, path) {
			found[path] = true
			return true
		}
		if maskSensitive(mask) {
			return mask
		}
		switch x := v.(type) {
		case map[string]any:
			own, _ := mask.(map[string]any)
			out := make(map[string]any, len(own))
			maps.Copy(out, own)
			for k, sub := range x {
				if m := mark(stepPath(path, k), sub, own[k]); m != nil {
					out[k] = m
				}
			}
			return out
		case []any:
			own, _ := mask.([]any)
			out := make([]any, max(len(x), len(own)))
			copy(out, own)
			for i, sub := range x {
				out[i] = mark(stepPath(path, float64(i)), sub, out[i])
			}
			return out
		}
		return mask
	}
	before, after := mark(".", ch.Before, ch.BeforeSensitive), mark(".", ch.After, ch.AfterSensitive)
	ok := accounted(names, found)
	if !ok {
		before, after = true, true
	}
	ch.BeforeSensitive, ch.AfterSensitive = before, after
	return ok
}

// renderPlanRows renders the rows as the document's own. The tally is of these rows, and
// one that changes nothing is listed, since it was asked for.
func renderPlanRows(msg *types.Message, s spinner.Spinner, ss service.SessionStateReader, width int, head string) string {
	var v planRowsView
	if !parseContent(msg, &v) {
		return fallbackLine(msg, s, ss, width)
	}
	var notes []string
	moved := 0
	for _, rc := range v.Changes {
		if rc.PreviousAddress != "" && rc.PreviousAddress != rc.Address {
			moved++
		}
	}
	for _, rows := range [][]resourceChangeView{v.Changes, v.Drift} {
		for i := range rows {
			rows[i].Change.annotated = true
			if len(rows[i].Sensitive) > 0 && !rows[i].Change.markSensitive(rows[i].Sensitive) {
				notes = append(notes, unmatchedNote(rows[i].Address))
			}
		}
	}
	rest := showView{ResourceDrift: v.Drift, DeferredChanges: v.Deferred}
	detail := append(append(notes, resourceChangeRows(v.Changes)...), planDocDetail(rest)...)
	rest.ResourceChanges = v.Changes
	p := summarizePlanDoc(rest)
	p.Moved = moved
	return lineWithDetail(msg, s, ss, appendDot(head, planCountsTally(p)), detail, width)
}
