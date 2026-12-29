package main

import (
	"reflect"
	"strconv"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// This file keeps what a result carries from driving the terminal. A map key, a name or
// a provider's message can hold an escape sequence or a line break, and a plan is what
// people approve from: printed as it is, a key could clear the screen or add a line that
// reads as a change. (A value is safe: fmtVal quotes it.)

// printable is a name on one line: whatever does not print is written as Go and HCL
// escape it, "\x1b", "\n", "\u009b".
func printable(s string) string {
	if !strings.ContainsFunc(s, unprintable) {
		return s
	}
	return escape(s, unprintable)
}

func unprintable(r rune) bool { return !strconv.IsPrint(r) }

// keyName is a map's key as a line leads with it, quoted if it does not print as it is.
func keyName(k string) string {
	if !strings.ContainsFunc(k, unprintable) {
		return k
	}
	return strconv.Quote(k)
}

// cleanText is a message, which may have several lines, without what could move the
// cursor, restyle the screen or reorder the text.
func cleanText(s string) string {
	drives := func(r rune) bool {
		return r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r))
	}
	if !strings.ContainsFunc(s, drives) {
		return s
	}
	return escape(strings.ReplaceAll(s, "\r\n", "\n"), drives)
}

func escape(s string, which func(rune) bool) string {
	var b strings.Builder
	for _, r := range s {
		if !which(r) {
			b.WriteRune(r)
			continue
		}
		quoted := strconv.QuoteRuneToASCII(r)
		b.WriteString(quoted[1 : len(quoted)-1])
	}
	return b.String()
}

// cleanStrings escapes every string of a parsed result: a name takes one line, and a
// field tagged text:"lines", a message, keeps its lines. It leaves alone what is typed
// any, the values and their keys, which are escaped where they print, and a field tagged
// text:"raw", the paths a view is masked by: they have to match as the server spells
// them.
func cleanStrings(v reflect.Value) { cleanStringsAs(v, printable) }

func cleanStringsAs(v reflect.Value, clean func(string) string) {
	switch v.Kind() {
	case reflect.String:
		if s := v.String(); v.CanSet() {
			if c := clean(s); c != s {
				v.SetString(c)
			}
		}
	case reflect.Pointer:
		if !v.IsNil() {
			cleanStringsAs(v.Elem(), clean)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			if !f.IsExported() && !f.Anonymous {
				continue
			}
			switch f.Tag.Get("text") {
			case "raw":
			case "lines":
				cleanStringsAs(v.Field(i), cleanText)
			default:
				cleanStringsAs(v.Field(i), clean)
			}
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return // JSON not parsed yet
		}
		for i := range v.Len() {
			cleanStringsAs(v.Index(i), clean)
		}
	case reflect.Map:
		if v.Type().Elem().Kind() == reflect.Interface {
			return
		}
		for _, k := range v.MapKeys() {
			e := reflect.New(v.Type().Elem()).Elem()
			e.Set(v.MapIndex(k))
			cleanStringsAs(e, clean)
			v.SetMapIndex(k, e)
		}
	}
}

// messageMark stands before a message in a row, for hang to find. No text of a result
// holds one: a control character is escaped by then.
const messageMark = "\x00"

// message is a message as it stands in a row, of which it is the end.
func message(style lipgloss.Style, text string) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(text, "\t", "    ")), "\n")
	for i, l := range lines {
		lines[i] = style.Render(strings.TrimRight(l, " "))
	}
	return messageMark + strings.Join(lines, "\n")
}

// hang puts a bar before every line of a row but its first, whether the message in it
// breaks there or the terminal's width does. No row of a plan or a round starts with one,
// so a message cannot add a line that reads as theirs. A row without a message has one
// line, and is left as it is.
func hang(row string, width int) string {
	if !strings.ContainsAny(row, messageMark+"\n") {
		return row
	}
	row = strings.ReplaceAll(row, messageMark, "")
	plain := ansi.Strip(row)
	bar := strings.Repeat(" ", len(plain)-len(strings.TrimLeft(plain, " "))+2) + muted("│ ")
	first, rest, more := strings.Cut(row, "\n")
	if width > 0 {
		if wrapped, _, over := strings.Cut(lipgloss.Wrap(first, width, ""), "\n"); over {
			// What does not fit goes on in the narrower lines.
			end := ansi.StringWidth(wrapped)
			left := ansi.TruncateLeft(ansi.Strip(first), end, "")
			end += len(left) - len(strings.TrimLeft(left, " "))
			left = ansi.TruncateLeft(first, end, "")
			if more {
				left += "\n" + rest
			}
			first, rest, more = wrapped, left, true
		}
		// Wrap leaves a line too wide where a blank stands before a word longer than it,
		// and the terminal would break that line again, past the bar.
		narrow := max(width-ansi.StringWidth(bar), 1)
		rest = ansi.Hardwrap(lipgloss.Wrap(rest, narrow, ""), narrow, true)
	}
	if !more {
		return first
	}
	return first + "\n" + bar + strings.ReplaceAll(rest, "\n", "\n"+bar)
}
