package main

import (
	"encoding/json"
	"maps"
	"slices"
	"sort"
)

// This file reads a plan change's two masks together: which values to print on neither
// side (joinMasks), and where the change is one of sensitivity (sensitivityMoves).

// sided is a value on one side of a change, with its mask.
type sided struct{ value, mask any }

func (s sided) key(k string) sided {
	m, _ := s.value.(map[string]any)
	return sided{m[k], maskKey(s.mask, k)}
}

// elements is a list's elements, each with its own mask.
func (s sided) elements() []sided {
	v, _ := s.value.([]any)
	out := make([]sided, len(v))
	for i := range v {
		out[i] = sided{v[i], maskIndex(s.mask, i)}
	}
	return out
}

// kind is what sort of value stands there; empty for none, or one not known yet.
func (s sided) kind() string {
	switch s.value.(type) {
	case nil:
		return ""
	case map[string]any:
		return "object"
	case []any:
		return "list"
	}
	if s.value == unknownSentinel {
		return ""
	}
	return "scalar"
}

// anotherShape reports whether a value goes from a scalar, a list or an object to another
// of them.
func anotherShape(before, after any) bool {
	b, a := sided{value: before}.kind(), sided{value: after}.kind()
	return b != "" && a != "" && b != a
}

// joinMasks is the masks to print the two sides of a change by. A path either side marks
// is marked on both. The elements of a list are matched by index where both sides have as
// many; an element added, removed or moved is left to relate.
func joinMasks(before, after, beforeMask, afterMask any) (forBefore, forAfter any) {
	b, a := sided{before, beforeMask}, sided{after, afterMask}
	if !hasMask(b.mask) && !hasMask(a.mask) {
		return nil, nil
	}
	kinds := map[string]bool{}
	for _, s := range []sided{b, a} {
		kinds[s.kind()] = true
		if hasMask(s.mask) {
			kinds[sided{value: s.mask}.kind()] = true
		}
	}
	delete(kinds, "")
	switch {
	case maskSensitive(b.mask), maskSensitive(a.mask), len(kinds) > 1:
		// Marked whole, or two values of different kinds with a mark in one.
		return true, true
	case kinds["list"]:
		return joinListMasks(b, a)
	}
	bMask, _ := b.mask.(map[string]any)
	aMask, _ := a.mask.(map[string]any)
	bOut, aOut := map[string]any{}, map[string]any{}
	for _, k := range unionKeys(bMask, aMask) {
		bk, ak := b.key(k), a.key(k)
		bOut[k], aOut[k] = joinMasks(bk.value, ak.value, bk.mask, ak.mask)
	}
	return bOut, aOut
}

func joinListMasks(b, a sided) (forBefore, forAfter any) {
	sides := [2][]sided{b.elements(), a.elements()}
	apart := len(sides[0]) != len(sides[1])
	if !apart {
		for i, e := range sides[0] {
			sides[0][i].mask, sides[1][i].mask = joinMasks(e.value, sides[1][i].value, e.mask, sides[1][i].mask)
		}
	}
	out := relate(sides, apart, nil)
	return out[0], out[1]
}

// member is one side's value at a path that goes through a list.
type member struct {
	sided
	element   string // the whole element, of the innermost list, that it is in
	inherited bool   // its mark is that of a value it is in
}

// relate is the masks for the elements of a list on the two sides of a change, where an
// index does not say which element is which. apart says that the sides differ in length;
// then moved, where there is one, is told each time the marks of the after side (added),
// or of the before side, had something masked on the other.
func relate(sides [2][]sided, apart bool, moved func(added bool)) [2][]any {
	var members [2][]member
	for s, elements := range sides {
		for _, e := range elements {
			members[s] = append(members[s], member{sided: e, element: jsonOf(e.value)})
		}
	}
	return relateAt(members, apart, moved)
}

// relateAt is relate at one path that leaves the indexes out (env[*].value). Each side is
// its values there, and keeps the marks it has. A value that is not marked whole is
// printed where the other side has the same whole element, not marked whole at the path
// either: they are one element, matched one to one (what is marked below it is settled
// below). Of the rest these are masked:
//
//   - a value the other side marks: it may be the same element, moved;
//   - where the sides are apart, all of them if this side marks fewer values at the path
//     than the other: a mark was probably added or removed, and one of them may be what
//     it is of;
//   - where they are apart, a value of a kind the other side has none of there, if an
//     element the other side marks is not on this one as it was.
func relateAt(sides [2][]member, apart bool, moved func(added bool)) [2][]any {
	var out [2][]any
	var count [2]int
	var partly [2]bool
	kinds := [2]map[string]bool{{}, {}}
	for s, members := range sides {
		out[s] = make([]any, len(members))
		for i, m := range members {
			out[s][i] = m.mask
			partly[s] = partly[s] || hasMask(m.mask)
			if maskSensitive(m.mask) && !m.inherited {
				count[s]++
			}
			if k := m.kind(); k != "" {
				kinds[s][k] = true
			}
		}
	}
	if !partly[0] && !partly[1] {
		return out
	}
	for s, members := range sides {
		other := 1 - s
		if !partly[other] {
			continue
		}
		held, same, kept := map[string]bool{}, map[string]int{}, map[string]int{}
		for _, m := range sides[other] {
			if !maskSensitive(m.mask) {
				same[m.element]++
			} else if m.kind() != "" {
				held[jsonOf(m.value)] = true
			}
		}
		for _, empty := range []string{`""`, "{}", "[]"} {
			delete(held, empty)
		}
		for _, m := range members {
			if hasMask(m.mask) {
				kept[m.element]++
			}
		}
		changed := false
		for _, m := range sides[other] {
			if hasMask(m.mask) {
				changed = changed || kept[m.element] == 0
				kept[m.element]--
			}
		}
		masks := false
		for i, m := range members {
			if m.kind() == "" || maskSensitive(m.mask) {
				continue
			}
			if same[m.element] > 0 {
				same[m.element]--
				continue
			}
			if held[jsonOf(m.value)] ||
				apart && (count[s] < count[other] || changed && len(kinds[other]) > 0 && !kinds[other][m.kind()]) {
				out[s][i], masks = true, true
			}
		}
		if masks && apart && moved != nil {
			moved(other == 1)
		}
	}

	// One step down, by key and past any index: to what is there, and to what a mask
	// marks that is not.
	keys := map[string]bool{}
	lists := false
	for _, members := range sides {
		for _, m := range members {
			obj, _ := m.value.(map[string]any)
			for k := range obj {
				keys[k] = true
			}
			_, isList := m.value.([]any)
			lists = lists || isList
		}
	}
	type place struct {
		member int
		step   any
	}
	down := func(steps func(m member) []any) {
		var inner [2][]member
		var places [2][]place
		for s, members := range sides {
			for i, m := range members {
				for _, step := range steps(m) {
					below := member{element: m.element, inherited: maskSensitive(m.mask)}
					switch at := step.(type) {
					case string:
						below.sided = m.key(at)
					case int:
						v, _ := m.value.([]any)
						below.mask = maskIndex(m.mask, at)
						if at < len(v) {
							below.value = v[at]
						}
						below.element = jsonOf(below.value)
					}
					inner[s], places[s] = append(inner[s], below), append(places[s], place{i, step})
				}
			}
		}
		for s, masks := range relateAt(inner, apart, moved) {
			for j, sub := range masks {
				at := places[s][j]
				out[s][at.member] = withMask(out[s][at.member], at.step, sub)
			}
		}
	}
	for k := range keys {
		down(func(m member) []any {
			obj, _ := m.value.(map[string]any)
			marks, _ := m.mask.(map[string]any)
			if _, ok := obj[k]; ok || hasMask(marks[k]) {
				return []any{k}
			}
			return nil
		})
	}
	if lists {
		down(func(m member) (steps []any) {
			v, _ := m.value.([]any)
			marks, _ := m.mask.([]any)
			for i := range max(len(v), len(marks)) {
				steps = append(steps, i)
			}
			return steps
		})
	}
	return out
}

// withMask is a mask that marks what sub does one step down, beside what it marks
// already. It writes on no mask of the document's.
func withMask(mask, step, sub any) any {
	if maskSensitive(mask) || !hasMask(sub) {
		return mask
	}
	switch at := step.(type) {
	case string:
		m, _ := mask.(map[string]any)
		if m = maps.Clone(m); m == nil {
			m = map[string]any{}
		}
		m[at] = sub
		return m
	case int:
		s, _ := mask.([]any)
		out := make([]any, max(len(s), at+1))
		copy(out, s)
		out[at] = sub
		return out
	}
	return mask
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// hasMask reports whether a mask marks anything at all.
func hasMask(mask any) bool {
	switch m := mask.(type) {
	case bool:
		return m
	case map[string]any:
		for _, sub := range m {
			if hasMask(sub) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(m, hasMask)
	}
	return false
}

// sensitivityMove is one path a change makes sensitive, or stops from being so, where a
// value stands on both sides. It is an entry of a plan document change's
// sensitivity_changes; sensitivityMoves reads the same from the two masks.
type sensitivityMove struct {
	// Path is the path of what is marked, spelled as replace_paths spells one.
	Path []any `json:"path"`
	// WillBeSensitive is what it will be once the change is applied.
	WillBeSensitive bool `json:"will_be_sensitive"`
	// ValueUnchanged is false for a value that changes too, for one not known until
	// apply, for none (null), and where the document does not say.
	ValueUnchanged bool `json:"value_unchanged"`
}

// note is what a row says after the placeholder that stands for the value.
func (m sensitivityMove) note() string {
	words := " # will no longer be marked as sensitive"
	if m.WillBeSensitive {
		words = " # will be marked as sensitive"
	}
	if m.ValueUnchanged {
		words += "; its value is unchanged"
	}
	return muted(words)
}

// sensitivityMoves reads from a change's two masks where they disagree about a value that
// stands on both sides. A path ends where either side is marked whole, so that it names
// nothing below, and at a list whose length changes, whose indexes name no one element. A
// value not known until apply has marks that are not known either. after has its unknowns
// overlaid.
func sensitivityMoves(before, after, beforeMask, afterMask any, path []any) []sensitivityMove {
	b, a := sided{before, beforeMask}, sided{after, afterMask}
	if m, ok := before.(map[string]any); ok && m == nil {
		b.value = nil
	}
	if m, ok := after.(map[string]any); ok && m == nil {
		a.value = nil
	}
	was, will := hasMask(b.mask), hasMask(a.mask)
	wholeB, wholeA := maskSensitive(b.mask), maskSensitive(a.mask)
	if !was && !will || wholeB && wholeA || a.value == unknownSentinel || (b.value == nil) != (a.value == nil) {
		return nil
	}
	if was && will && b.kind() != a.kind() {
		return nil // a value of another shape, sensitive before and after
	}
	if wholeB || wholeA {
		return []sensitivityMove{{Path: path, WillBeSensitive: wholeA,
			ValueUnchanged: b.value != nil && !withheld(b.value) && !withheld(a.value) && jsonEqual(b.value, a.value)}}
	}
	var moves []sensitivityMove
	bm, bMap := b.value.(map[string]any)
	am, aMap := a.value.(map[string]any)
	bl, al := b.elements(), a.elements()
	switch {
	case bMap && aMap:
		keys := unionKeys(bm, am)
		sort.Strings(keys)
		for _, k := range keys {
			moves = append(moves, sensitivityMoves(bm[k], am[k], maskKey(b.mask, k), maskKey(a.mask, k), append(slices.Clip(path), k))...)
		}
	case b.kind() == "list" && a.kind() == "list" && len(bl) == len(al):
		for i := range bl {
			moves = append(moves, sensitivityMoves(bl[i].value, al[i].value, bl[i].mask, al[i].mask, append(slices.Clip(path), float64(i)))...)
		}
	case b.kind() == "list" && a.kind() == "list":
		var added, removed bool
		relate([2][]sided{bl, al}, true, func(add bool) { added, removed = added || add, removed || !add })
		if removed || added { // once: that a mark goes is what to know of both
			moves = append(moves, sensitivityMove{Path: path, WillBeSensitive: !removed})
		}
	case was != will: // a value of another shape
		moves = append(moves, sensitivityMove{Path: path, WillBeSensitive: will})
	}
	return moves
}

// withheld reports whether a value holds a placeholder in place of what it is.
func withheld(v any) bool {
	switch x := v.(type) {
	case string:
		return x == sensitiveSentinel || x == unknownSentinel
	case map[string]any:
		for _, sub := range x {
			if withheld(sub) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(x, withheld)
	}
	return false
}
