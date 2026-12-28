package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"testing"
)

// randomValues makes values and marks of every shape. Each string it makes is
// one of a kind, so where one stands in the output says where it came from.
type randomValues struct {
	*rand.Rand
	made  int
	lists bool // make lists too
}

func (r *randomValues) leaf() string {
	r.made++
	return fmt.Sprintf("V%d_", r.made)
}

func (r *randomValues) value(depth int) any {
	kind := r.Intn(5)
	switch {
	case depth == 0 || kind < 2:
		return r.leaf()
	case r.lists && kind < 4:
		out := []any{}
		for range 1 + r.Intn(3) {
			out = append(out, r.value(depth-1))
		}
		return out
	}
	out := map[string]any{}
	for range 1 + r.Intn(3) {
		out[[]string{"a", "b.c", "d\"\u00e9", "e"}[r.Intn(4)]] = r.value(depth - 1)
	}
	return out
}

// marks is a random mask for a value.
func (r *randomValues) marks(v any) any {
	if r.Intn(5) == 0 {
		return true
	}
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for _, k := range slices.Sorted(maps.Keys(x)) {
			if sub := r.marks(x[k]); sub != false {
				out[k] = sub
			}
		}
		return out
	case []any:
		out := []any{}
		for _, e := range x {
			out = append(out, r.marks(e))
		}
		return out
	}
	return false
}

// changed is a value with parts of it dropped, moved and replaced.
func (r *randomValues) changed(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for _, k := range slices.Sorted(maps.Keys(x)) {
			if r.Intn(6) > 0 {
				out[k] = r.changed(x[k])
			}
		}
		return out
	case []any:
		out := []any{}
		for _, e := range x {
			if r.Intn(6) > 0 {
				out = append(out, r.changed(e))
			}
		}
		if r.Intn(4) == 0 {
			r.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
		}
		return out
	}
	if r.Intn(5) == 0 {
		return r.leaf()
	}
	return v
}

// grown is a value and its marks with elements added to its lists, some of
// them marked, each in the form of one that is there: an ordinary change, that
// moves no mark. A list either grows or has lists in it that do, so that what
// was there is there whole.
func (r *randomValues) grown(v, mask any) (any, any) {
	if maskSensitive(mask) {
		return v, true
	}
	switch x := v.(type) {
	case map[string]any:
		out, marks := map[string]any{}, map[string]any{}
		for _, k := range slices.Sorted(maps.Keys(x)) {
			out[k], marks[k] = r.grown(x[k], maskKey(mask, k))
		}
		return out, marks
	case []any:
		out, marks := []any{}, []any{}
		grows := r.Intn(2) == 0
		for i, e := range x {
			m := maskIndex(mask, i)
			if grows && r.Intn(2) == 0 {
				added := r.likeness(e)
				out, marks = append(out, added), append(marks, r.marks(added))
			} else if !grows {
				e, m = r.grown(e, m)
			}
			out, marks = append(out, e), append(marks, m)
		}
		return out, marks
	}
	return v, mask
}

func (r *randomValues) likeness(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for _, k := range slices.Sorted(maps.Keys(x)) {
			out[k] = r.likeness(x[k])
		}
		return out
	case []any:
		out := []any{}
		for _, e := range x {
			out = append(out, r.likeness(e))
		}
		return out
	}
	return r.leaf()
}

// leaves calls f with each string of a value and whether its mask marks it.
func leaves(v, mask any, f func(leaf string, marked bool)) {
	switch x := v.(type) {
	case string:
		f(x, maskSensitive(mask))
	case map[string]any:
		for k, e := range x {
			leaves(e, maskKey(mask, k), f)
		}
	case []any:
		for i, e := range x {
			leaves(e, maskIndex(mask, i), f)
		}
	}
}

// TestJoinMasks_RandomValues: what either side of a change marks is marked wherever it
// stands on either side; and an ordinary change, whose marks go where its values go, is
// masked as each side's own masks have it, and moves none.
func TestJoinMasks_RandomValues(t *testing.T) {
	r := &randomValues{Rand: rand.New(rand.NewSource(1))} //nolint:gosec // G404: test data, the same each run
	moves := 0
	for i := range 30_000 {
		r.made, r.lists = 0, i%2 == 0
		before := map[string]any{"r": r.value(3)}
		beforeMask := r.marks(before)

		after := r.changed(before)
		afterMask := r.marks(after)
		marked := map[string]bool{}
		note := func(leaf string, is bool) { marked[leaf] = marked[leaf] || is }
		leaves(before, beforeMask, note)
		leaves(after, afterMask, note)
		forBefore, forAfter := joinMasks(before, after, beforeMask, afterMask)
		check := func(leaf string, is bool) {
			if marked[leaf] && !is {
				t.Fatalf("change %d: %s is marked on one side and not in the masks to print by\n%s %s\n%s %s", i, leaf,
					jsonOf(before), jsonOf(beforeMask), jsonOf(after), jsonOf(afterMask))
			}
		}
		leaves(before, forBefore, check)
		leaves(after, forAfter, check)
		moves += len(sensitivityMoves(before, after, beforeMask, afterMask, nil))

		var smaller, smallerMask any = before, beforeMask
		grown, grownMask := r.grown(before, beforeMask)
		if r.Intn(2) == 0 { // and the other way about, with elements removed
			smaller, smallerMask, grown, grownMask = grown, grownMask, smaller, smallerMask
		}
		forBefore, forAfter = joinMasks(smaller, grown, smallerMask, grownMask)
		for _, side := range []struct{ value, own, got any }{{smaller, smallerMask, forBefore}, {grown, grownMask, forAfter}} {
			var own, got []string
			leaves(side.value, side.own, func(leaf string, is bool) { own = append(own, fmt.Sprint(leaf, is)) })
			leaves(side.value, side.got, func(leaf string, is bool) { got = append(got, fmt.Sprint(leaf, is)) })
			slices.Sort(own)
			slices.Sort(got)
			if !slices.Equal(own, got) {
				t.Fatalf("change %d: an ordinary change is masked %v; its own mask says %v\n%s\n%s", i, got, own, jsonOf(smaller), jsonOf(grown))
			}
		}
		if m := sensitivityMoves(smaller, grown, smallerMask, grownMask, nil); len(m) > 0 {
			t.Fatalf("change %d: an ordinary change is said to move a mark: %v\n%s\n%s", i, m, jsonOf(smaller), jsonOf(grown))
		}
	}
	if moves == 0 {
		t.Error("no change moved a mark: the test shows nothing")
	}
}

// named is an element of a random list of blocks, or of strings.
type named struct {
	name, value     string
	marked, unknown bool
}

// edited is a random list and what a random edit makes of it. The kind of edit
// is one of: plain elements added, removed and changed, and marked ones given
// new values ("plain"); marked elements added and removed ("marked"); all of
// it, and marks added and removed ("marks").
func (r *randomValues) edited(kind string) (before, after []named) {
	fresh := func(marked bool) named {
		name, value := r.leaf(), r.leaf()
		if r.Intn(3) == 0 {
			value = []string{"same1", "same2"}[r.Intn(2)] // and so equal to others
		}
		return named{name: name, value: value, marked: marked}
	}
	for range 1 + r.Intn(4) {
		before = append(before, fresh(r.Intn(3) == 0))
	}
	after = slices.Clone(before)
	for range 1 + r.Intn(3) {
		i := r.Intn(len(after) + 1)
		marked := kind == "marked" || kind == "marks" && r.Intn(2) == 0
		if i == len(after) || r.Intn(3) == 0 {
			after = slices.Insert(after, i, fresh(marked))
			continue
		}
		e := &after[i]
		switch r.Intn(4) {
		case 0:
			if e.marked == marked && len(after) > 1 {
				after = slices.Delete(after, i, i+1)
			}
		case 1:
			if kind != "marked" {
				e.value = r.leaf()
			}
		case 2:
			e.unknown = kind != "marked"
		case 3:
			e.marked = e.marked != (kind == "marks")
		}
	}
	return before, after
}

// listOf is a list with its mask.
func listOf(elements []named, blocks bool) (list, mask any) {
	v, s := []any{}, []any{}
	for _, e := range elements {
		var value any = e.value
		if e.unknown {
			value = unknownSentinel
		}
		if !blocks {
			v, s = append(v, value), append(s, e.marked)
			continue
		}
		block, marks := map[string]any{"name": e.name, "value": value}, map[string]any{}
		if e.marked {
			marks["value"] = true
		}
		v, s = append(v, block), append(s, marks)
	}
	return map[string]any{"l": v}, map[string]any{"l": s}
}

// TestJoinMasks_RandomLists: elements that go by name, with values equal to others' and
// values not known until apply. An element is masked on both sides where one marks it and
// its value stays, and where a mark comes or goes with a new value and the list changes
// its length; and an edit that leaves the marked elements alone, or only adds or removes
// some, masks nothing else but a value equal to a marked one, and moves no mark.
func TestJoinMasks_RandomLists(t *testing.T) {
	r := &randomValues{Rand: rand.New(rand.NewSource(1))} //nolint:gosec // G404: test data, the same each run
	checked := map[string]int{}
	for i := range 30_000 {
		r.made = 0
		kind, blocks := []string{"plain", "marked", "marks"}[i%3], i%2 == 0
		before, after := r.edited(kind)
		bv, bm := listOf(before, blocks)
		av, am := listOf(after, blocks)
		forBefore, forAfter := joinMasks(bv, av, bm, am)
		moves := sensitivityMoves(bv, av, bm, am, nil)
		doc := jsonOf([]any{bv, bm, av, am})
		sides := map[string]any{"before": starred(bv, forBefore), "after": starred(av, forAfter)}
		shown := func(side string, i int) any {
			e := sides[side].(map[string]any)["l"].([]any)[i]
			if blocks {
				return e.(map[string]any)["value"]
			}
			return e
		}
		count := func(list []named) (n int) {
			for _, e := range list {
				if e.marked {
					n++
				}
			}
			return n
		}
		apart := len(before) != len(after)
		for _, side := range []struct {
			name        string
			own, others []named
		}{{"before", before, after}, {"after", after, before}} {
			held := false // a plain value equal to one the other side marks
			for i, e := range side.own {
				if e.unknown {
					continue
				}
				got := shown(side.name, i)
				counterpart := slices.IndexFunc(side.others, func(o named) bool { return o.name == e.name })
				switch {
				case e.marked:
					if got != "*" {
						t.Fatalf("change %d: %s[%d] is marked, and printed:\n%s", i, side.name, i, doc)
					}
				case counterpart >= 0 && side.others[counterpart].marked:
					o := side.others[counterpart]
					stays := o.value == e.value && !o.unknown
					if blocks && (stays || apart && count(side.own) < count(side.others)) {
						checked["marked on the other side"]++
						if got != "*" {
							t.Fatalf("change %d: %s[%d] is marked on the other side, and printed:\n%s", i, side.name, i, doc)
						}
					}
				case kind != "marks" && apart:
					if slices.ContainsFunc(side.others, func(o named) bool { return o.marked && !o.unknown && o.value == e.value }) {
						held = true
						continue
					}
					checked["plain"]++
					if got != e.value {
						t.Fatalf("change %d: %s[%d] is marked on neither side, and masked:\n%s", i, side.name, i, doc)
					}
				}
			}
			if held {
				checked["held"]++
				moves = nil
			}
		}
		if kind != "marks" && apart && len(moves) > 0 {
			t.Fatalf("change %d: no mark comes or goes, and the moves are %v:\n%s", i, moves, doc)
		}
	}
	for _, what := range []string{"marked on the other side", "plain", "held"} {
		if checked[what] < 500 {
			t.Errorf("%d checks of %q: the test shows little", checked[what], what)
		}
	}
}

func TestJoinMasks(t *testing.T) {
	for name, tc := range map[string]struct {
		before, beforeMask, after, afterMask string
		// want is each side with what is masked in it replaced.
		wantBefore, wantAfter string
		// moves is the paths sensitivityMoves finds, + for one becoming sensitive.
		moves string
	}{
		"a mark and a new value at one index": {`["x", "a"]`, `null`, `["x", "b"]`, `[false, true]`,
			`["x","*"]`, `["x","*"]`, "+[1]"},
		"one length, a plain element of another kind": {`["s", "x"]`, `[true]`, `["s", {"k": "y"}]`, `[true]`,
			`["*","x"]`, `["*",{"k":"y"}]`, ""},
		"a block added to a list of strings": {`["x"]`, `null`, `["x", {"n": "y", "v": "s"}]`, `[false, {"v": true}]`,
			`["x"]`, `["x",{"n":"y","v":"*"}]`, ""},
		"a marked null in a list that grows": {`[null]`, `[true]`, `["x", "s"]`, `[false, true]`,
			`["*"]`, `["x","*"]`, ""},
		"equal to an element unmarked on its own side": {`["x", "x"]`, `[true]`, `["x", "x", "y"]`, `[true]`,
			`["*","x"]`, `["*","x","y"]`, ""},
		"an empty string marked": {`["", "s"]`, `[true, true]`, `["s", "", "y"]`, `[true]`,
			`["*","*"]`, `["*","*","*"]`, "-"},
		"an empty list marked whole in a list": {`[[], ["x"]]`, `[true]`, `[["z"], ["s"], ["y"]]`, `[false, true]`,
			`["*",["x"]]`, `[["z"],"*",["y"]]`, ""},
		"an element marked whole moves into a longer list": {`[{"v": "s", "n": "x"}, {"v": "p"}]`, `[true]`,
			`[{"v": "p"}, {"v": "s", "n": "y"}, {"v": "z"}]`, `[false, false, true]`,
			`["*",{"v":"p"}]`, `[{"v":"p"},{"n":"y","v":"*"},"*"]`, "-"},
		"a marked block that becomes a string in a shorter list": {`[{"k": "s"}, {"k": "z"}, {"k": "z"}]`, `[{"k": true}, {"k": true}, {"k": true}]`,
			`["{s}", {"k": "z"}]`, `[false, {"k": true}]`,
			`[{"k":"*"},{"k":"*"},{"k":"*"}]`, `["*",{"k":"*"}]`, "-"},
		"a longer list with its mark gone": {`[{"v": "s"}]`, `[{"v": true}]`, `[{"v": "x"}, {"v": "s"}]`, `null`,
			`[{"v":"*"}]`, `[{"v":"*"},{"v":"*"}]`, "-"},
		"a longer list with a mark": {`["s"]`, `null`, `["x", "s"]`, `[false, true]`,
			`["*"]`, `["x","*"]`, "+"},
		"the first marked element of a list": {`[{"n": "A", "v": "x"}]`, `null`, `[{"n": "A", "v": "x"}, {"n": "P", "v": "s"}]`, `[{}, {"v": true}]`,
			`[{"n":"A","v":"x"}]`, `[{"n":"A","v":"x"},{"n":"P","v":"*"}]`, ""},
		"the last marked element of a list, removed": {`[{"n": "A", "v": "x"}, {"n": "P", "v": "s"}]`, `[{}, {"v": true}]`, `[{"n": "A", "v": "x"}]`, `null`,
			`[{"n":"A","v":"x"},{"n":"P","v":"*"}]`, `[{"n":"A","v":"x"}]`, ""},
		"an element marked with a new value, and another added": {`[{"n": "A", "v": "x"}, {"n": "P", "v": "s"}]`, `null`,
			`[{"n": "A", "v": "x"}, {"n": "P", "v": "t"}, {"n": "B", "v": "y"}]`, `[{}, {"v": true}]`,
			`[{"n":"A","v":"x"},{"n":"P","v":"*"}]`, `[{"n":"A","v":"x"},{"n":"P","v":"*"},{"n":"B","v":"y"}]`, "+"},
		"an element no longer marked, with a new value, and another removed": {`[{"n": "A", "v": "x"}, {"n": "P", "v": "t"}, {"n": "B", "v": "y"}]`, `[{}, {"v": true}]`,
			`[{"n": "A", "v": "x"}, {"n": "P", "v": "s"}]`, `null`,
			`[{"n":"A","v":"x"},{"n":"P","v":"*"},{"n":"B","v":"y"}]`, `[{"n":"A","v":"x"},{"n":"P","v":"*"}]`, "-"},
		"two equal elements, one of them marked": {`["s", "s"]`, `null`, `["s", "s", "x"]`, `[true]`,
			`["s","*"]`, `["*","s","x"]`, "+"},
		"two equal elements, one marked on each side": {`["s", "s"]`, `[true]`, `["s", "s", "t"]`, `[false, false, true]`,
			`["*","s"]`, `["s","*","*"]`, "-"},
		"equal values under other names, one of them marked": {`[{"n": "A", "v": "s"}, {"n": "P", "v": "s"}]`, `[{}, {"v": true}]`,
			`[{"n": "C", "v": "s"}, {"n": "D", "v": "s"}, {"n": "P", "v": "s"}]`, `[{}, {}, {"v": true}]`,
			`[{"n":"A","v":"*"},{"n":"P","v":"*"}]`, `[{"n":"C","v":"*"},{"n":"D","v":"*"},{"n":"P","v":"*"}]`, "-"},
		"an empty string marked on both sides, beside a plain one": {`["", "x"]`, `[true]`, `["", "", "x"]`, `[true]`,
			`["*","x"]`, `["*","","x"]`, ""},
		"a value not known until apply, marked, and an element added": {`[{"n": "A", "v": "x"}, {"n": "P", "v": "s"}]`, `[{}, {"v": true}]`,
			`[{"n": "A", "v": "x"}, {"n": "B", "v": "y"}, {"n": "P", "v": "__cty_unknown__"}]`, `[{}, {}, {"v": true}]`,
			`[{"n":"A","v":"x"},{"n":"P","v":"*"}]`, `[{"n":"A","v":"x"},{"n":"B","v":"y"},{"n":"P","v":"*"}]`, ""},
		"a mark over a key that is not there, and an element added": {`[{"n": "P", "v": "s"}]`, `null`,
			`[{"n": "B", "v": "y"}, {"n": "P"}]`, `[{}, {"v": true}]`,
			`[{"n":"P","v":"*"}]`, `[{"n":"B","v":"y"},{"n":"P"}]`, "+"},
		"a mark over a value not known until apply, and an element added": {`[{"n": "P", "v": "s"}]`, `null`,
			`[{"n": "B", "v": "y"}, {"n": "P", "v": "__cty_unknown__"}]`, `[{}, {"v": true}]`,
			`[{"n":"P","v":"*"}]`, `[{"n":"B","v":"y"},{"n":"P","v":"*"}]`, "+"},
		"a list in a list, marked in part and not known until apply": {`[{"n": "a", "k": ["x", "s"]}]`, `[{"k": [false, true]}]`,
			`[{"n": "a", "k": "__cty_unknown__"}, {"n": "b", "k": ["y"]}]`, `[{"k": [false, true]}]`,
			`[{"k":["x","*"],"n":"a"}]`, `[{"k":"__cty_unknown__","n":"a"},{"k":["y"],"n":"b"}]`, ""},
		"one of two marks gone, and an element added": {`[{"n": "P", "v": "s"}, {"n": "Q", "v": "t"}]`, `[{"v": true}, {"v": true}]`,
			`[{"n": "A", "v": "x"}, {"n": "P", "v": "s"}, {"n": "Q", "v": "t"}]`, `[{}, {}, {"v": true}]`,
			`[{"n":"P","v":"*"},{"n":"Q","v":"*"}]`, `[{"n":"A","v":"*"},{"n":"P","v":"*"},{"n":"Q","v":"*"}]`, "-"},
		"a second mark, with a new value, and an element added": {`[{"n": "P", "v": "s"}, {"n": "Q", "v": "t"}]`, `[{}, {"v": true}]`,
			`[{"n": "A", "v": "x"}, {"n": "P", "v": "u"}, {"n": "Q", "v": "t"}]`, `[{}, {"v": true}, {"v": true}]`,
			`[{"n":"P","v":"*"},{"n":"Q","v":"*"}]`, `[{"n":"A","v":"x"},{"n":"P","v":"*"},{"n":"Q","v":"*"}]`, "+"},
		"marked elements added beside unchanged ones": {`[{"n": "A", "v": "x"}, {"n": "P", "v": "s"}]`, `[{}, {"v": true}]`,
			`[{"n": "Q", "v": "t"}, {"n": "A", "v": "x"}, {"n": "P", "v": "s"}, {"n": "R", "v": "u"}]`, `[{"v": true}, {}, {"v": true}, {"v": true}]`,
			`[{"n":"A","v":"x"},{"n":"P","v":"*"}]`, `[{"n":"Q","v":"*"},{"n":"A","v":"x"},{"n":"P","v":"*"},{"n":"R","v":"*"}]`, ""},
		"a mark gone, and an equal value under a new name": {`[{"n": "P", "v": "s"}, {"n": "D", "v": "s"}, {"n": "Q", "v": "t"}]`, `[{"v": true}, {}, {"v": true}]`,
			`[{"n": "P", "v": "s"}, {"n": "E", "v": "s"}, {"n": "Q", "v": "t"}, {"n": "A", "v": "x"}]`, `[{}, {}, {"v": true}]`,
			`[{"n":"P","v":"*"},{"n":"D","v":"s"},{"n":"Q","v":"*"}]`, `[{"n":"P","v":"*"},{"n":"E","v":"*"},{"n":"Q","v":"*"},{"n":"A","v":"*"}]`, "-"},
		"one of two equal marked blocks becomes a string": {`[{"k": "s"}, {"k": "s"}]`, `[{"k": true}, {"k": true}]`,
			`[{"k": "s"}, "{s}", {"k": "x"}]`, `[{"k": true}, false, {"k": true}]`,
			`[{"k":"*"},{"k":"*"}]`, `[{"k":"*"},"*",{"k":"*"}]`, "-"},
		"a string removed beside a marked block": {`["x", {"k": "s"}]`, `[false, {"k": true}]`, `[{"k": "s"}]`, `[{"k": true}]`,
			`["x",{"k":"*"}]`, `[{"k":"*"}]`, ""},
		"more in a block marked whole, and a plain block fewer": {`[{"k": ["s"]}, {"k": ["x"]}, {"k": ["y"]}]`, `[true]`,
			`[{"k": ["s", "t"]}, {"k": ["x"]}]`, `[true]`,
			`["*",{"k":["x"]},{"k":["y"]}]`, `["*",{"k":["x"]}]`, ""},
		"equal blocks, one of them marked in part beside one marked whole": {`[{"k": "x"}, {"k": "x"}]`, `null`,
			`[{"k": "x"}, {"k": "x"}, {"k": "s"}]`, `[{"k": true}, {}, true]`,
			`[{"k":"x"},{"k":"*"}]`, `[{"k":"*"},{"k":"x"},"*"]`, "+"},
		"a list in a list, its first marked element": {`[{"k": ["x"]}]`, `null`, `[{"k": ["x", "s"]}, {"k": ["y"]}]`, `[{"k": [false, true]}]`,
			`[{"k":["x"]}]`, `[{"k":["x","*"]},{"k":["y"]}]`, ""},
		"a list in a list, a mark added with a new value": {`[{"k": ["x", "s"]}]`, `null`, `[{"k": ["x", "t"]}, {"k": ["y"]}]`, `[{"k": [false, true]}]`,
			`[{"k":["x","*"]}]`, `[{"k":["x","*"]},{"k":["y"]}]`, "+"},
		"a list in a list, a mark removed": {`[{"k": ["x", "s"]}, {"k": ["y"]}]`, `[{"k": [false, true]}]`, `[{"k": ["x", "s"]}]`, `null`,
			`[{"k":["x","*"]},{"k":["y"]}]`, `[{"k":["x","*"]}]`, "-"},
		"more blocks, their secrets not known until apply": {`[{"v": "s"}]`, `[{"v": true}]`, `[{"v": "__cty_unknown__"}, {"v": "__cty_unknown__"}]`, `null`,
			`[{"v":"*"}]`, `[{"v":"__cty_unknown__"},{"v":"__cty_unknown__"}]`, ""},
		"an object marked in part that becomes a list": {`{"k": "s"}`, `{"k": true}`, `["s", "x"]`, `[true]`,
			`"*"`, `"*"`, ""},
		"a map marked whole where a key was": {`{"a": "s", "k": "s"}`, `{"k": true}`, `{"a": "s", "k": "s"}`, `true`,
			`"*"`, `"*"`, "+"},
	} {
		t.Run(name, func(t *testing.T) {
			parse := func(s string) (v any) {
				if err := json.Unmarshal([]byte(s), &v); err != nil {
					t.Fatal(err)
				}
				return v
			}
			before, after, beforeMask, afterMask := parse(tc.before), parse(tc.after), parse(tc.beforeMask), parse(tc.afterMask)
			forBefore, forAfter := joinMasks(before, after, beforeMask, afterMask)
			if b, a := jsonOf(starred(before, forBefore)), jsonOf(starred(after, forAfter)); b != tc.wantBefore || a != tc.wantAfter {
				t.Errorf("masked, the sides are\n%s\n%s\nwant\n%s\n%s", b, a, tc.wantBefore, tc.wantAfter)
			}
			var moves string
			for _, m := range sensitivityMoves(before, after, beforeMask, afterMask, nil) {
				moves += map[bool]string{true: "+", false: "-"}[m.WillBeSensitive] + pathString(m.Path)
			}
			if moves != tc.moves {
				t.Errorf("the moves are %q; want %q", moves, tc.moves)
			}
		})
	}
}

// starred is a value with what its mask marks replaced.
func starred(v, mask any) any {
	if maskSensitive(mask) {
		return "*"
	}
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = starred(e, maskKey(mask, k))
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = starred(e, maskIndex(mask, i))
		}
		return out
	}
	return v
}
