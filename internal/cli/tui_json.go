package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Records from the service are shown without knowing their types: an object
// keeps its field order, so the most important fields stay first.

type jsonField struct {
	key   string
	value any
}
type jsonObjectValue []jsonField

func (o jsonObjectValue) get(key string) any {
	for _, f := range o {
		if strings.EqualFold(f.key, key) {
			return f.value
		}
	}
	return nil
}

func decodeOrdered(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return decodeOrderedValue(d, 0)
}

func decodeOrderedValue(d *json.Decoder, depth int) (any, error) {
	if depth > 60 {
		return nil, errors.New("record is nested too deeply")
	}
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		out := jsonObjectValue{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			value, err := decodeOrderedValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, jsonField{fmt.Sprint(key), value})
		}
		_, err = d.Token()
		return out, err
	case json.Delim('['):
		out := []any{}
		for d.More() {
			value, err := decodeOrderedValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		_, err = d.Token()
		return out, err
	}
	return token, nil
}

// jsonPath reads a value such as "command.policy.id".
func jsonPath(v any, path string) any {
	if path == "" {
		return v
	}
	for part := range strings.SplitSeq(path, ".") {
		switch o := v.(type) {
		case jsonObjectValue:
			v = o.get(part)
		case []any: // a list's position
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(o) {
				return nil
			}
			v = o[i]
		default:
			return nil
		}
	}
	return v
}

var hexDigest = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// jsonTime reads a timestamp, if text is one.
func jsonTime(v any) (time.Time, bool) {
	s, ok := v.(string)
	if !ok || len(s) < 20 || s[4] != '-' || s[10] != 'T' {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

// scalarText writes one value for a reader.
func scalarText(v any) (string, bool) {
	switch v := v.(type) {
	case nil:
		return "—", true
	case bool:
		return map[bool]string{true: "yes", false: "no"}[v], true
	case json.Number:
		return v.String(), true
	case string:
		if t, ok := jsonTime(v); ok {
			if t.Year() < 1900 {
				return "—", true
			}
			return t.Local().Format("2 Jan 2006 15:04:05"), true
		}
		if hexDigest.MatchString(v) {
			return v[:12] + "…", true
		}
		if v == "" {
			return "—", true
		}
		return plainText(v), true
	case []any:
		parts := []string{}
		for _, item := range v {
			text, ok := scalarText(item)
			if _, list := item.([]any); !ok || list {
				return "", false
			}
			parts = append(parts, text)
		}
		if len(parts) == 0 {
			return "none", true
		}
		return strings.Join(parts, ", "), true
	case jsonObjectValue:
		if len(v) == 0 {
			return "none", true
		}
	}
	return "", false
}

// fieldName turns "window_start" or "WindowStart" into "window start".
func fieldName(key string) string {
	var b strings.Builder
	runes := []rune(key)
	for i, r := range runes {
		switch {
		case r == '_' || r == '-' || r == '.':
			b.WriteRune(' ')
			continue
		case i > 0 && unicode.IsUpper(r) && (unicode.IsLower(runes[i-1]) || i+1 < len(runes) && unicode.IsLower(runes[i+1]) && unicode.IsUpper(runes[i-1])):
			b.WriteRune(' ')
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return plainText(b.String())
}

const maxRecordLines = 4000

// recordLines lays any record out as indented, labelled lines.
func recordLines(v any, width int) []string {
	var out []string
	var walk func(v any, depth int)
	indent := func(depth int) string { return strings.Repeat("  ", depth) }
	field := func(name string, v any, depth int) {
		if len(out) > maxRecordLines {
			return
		}
		if s, ok := v.(string); ok && len(s) > 1 && s[0] == '{' { // a record kept as its original text
			if inner, err := decodeOrdered([]byte(s)); err == nil {
				v = inner
			}
		}
		if text, ok := scalarText(v); ok {
			label := clip(name, max(8, 26-2*depth))
			if len([]rune(name)) > max(8, 26-2*depth) {
				label = name
			}
			for i, part := range wrapText(text, max(16, width-2*depth-len([]rune(label))-2)) {
				prefix := strings.Repeat(" ", len([]rune(label)))
				if i == 0 {
					prefix = paint(toneDim, label)
				}
				t := toneNone
				if text == "—" || text == "none" {
					t = toneDim
				}
				out = append(out, indent(depth)+prefix+"  "+paint(t, part))
			}
			return
		}
		out = append(out, indent(depth)+paint(toneLabel, name))
		walk(v, depth+1)
	}
	walk = func(v any, depth int) {
		if len(out) > maxRecordLines || depth > 16 {
			return
		}
		switch v := v.(type) {
		case jsonObjectValue:
			for _, f := range v {
				field(fieldName(f.key), f.value, depth)
			}
		case []any:
			for i, item := range v {
				if _, ok := item.(jsonObjectValue); ok {
					out = append(out, indent(depth)+paint(toneLabel, fmt.Sprintf("%d of %d", i+1, len(v))))
					walk(item, depth+1)
					continue
				}
				field(fmt.Sprint(i+1), item, depth)
			}
		default:
			text, _ := scalarText(v)
			out = append(out, indent(depth)+text)
		}
	}
	walk(v, 0)
	if len(out) > maxRecordLines {
		out = append(out[:maxRecordLines], paint(toneWarn, "The rest of this record is too long to show."))
	}
	return out
}

// recordColumn picks one value out of each listed record.
type recordColumn struct {
	tuiColumn
	path string
}

// recordRow builds a table row from one record.
func recordRow(record any, columns []recordColumn, index int) tuiRow {
	row := tuiRow{key: fmt.Sprint(index), value: record, detail: func(width int) []string { return recordLines(record, width) }}
	for i, c := range columns {
		var v any
		for path := range strings.SplitSeq(c.path, "|") { // the first path that has a value
			if v = jsonPath(record, path); v != nil && v != "" {
				break
			}
		}
		if t, ok := jsonTime(v); ok {
			row.cells = append(row.cells, timeCell(t))
			continue
		}
		text, ok := scalarText(v)
		if !ok {
			text = "…"
			if list, isList := v.([]any); isList {
				text = fmt.Sprint(len(list))
			}
		}
		cell := tuiCell{text: text, tone: wordTone(text)}
		if n, isNumber := v.(json.Number); isNumber {
			if f, err := n.Float64(); err == nil {
				cell.num, cell.numeric = f, true
			}
		}
		row.cells = append(row.cells, cell)
		if i == 0 && ok && text != "—" {
			row.key = text
		}
	}
	return row
}

// wordTone colours a few words that mean the same in every record.
func wordTone(s string) tone {
	switch strings.ToLower(s) {
	case "ready", "resolved", "completed", "passed", "pass", "admitted", "active", "current", "filled", "accepted":
		return toneGood
	case "failed", "failure", "error", "rejected", "unavailable", "halted", "blocked":
		return toneBad
	case "open", "degraded", "missed", "warning", "expired", "pending":
		return toneWarn
	case "—", "none", "not_configured":
		return toneDim
	}
	return toneNone
}

// guessColumns chooses columns for records of an unknown kind: an identity, a
// state, some short facts and a time.
func guessColumns(records []any) []recordColumn {
	if len(records) == 0 {
		return nil
	}
	type leaf struct {
		path string
		v    any
	}
	var leaves []leaf
	var flatten func(v any, path string, depth int)
	flatten = func(v any, path string, depth int) {
		o, ok := v.(jsonObjectValue)
		if !ok {
			leaves = append(leaves, leaf{path, v})
			return
		}
		if depth > 2 {
			return
		}
		for _, f := range o {
			next := f.key
			if path != "" {
				next = path + "." + f.key
			}
			flatten(f.value, next, depth+1)
		}
	}
	flatten(records[0], "", 0)
	last := func(path string) string { return path[strings.LastIndex(path, ".")+1:] }
	used := map[string]bool{}
	pick := func(title string, width int, match func(name string, v any) bool) (recordColumn, bool) {
		for _, l := range leaves {
			if !used[l.path] && l.path != "" && match(strings.ToLower(last(l.path)), l.v) {
				used[l.path] = true
				if title == "" {
					title = fieldName(last(l.path))
				}
				return recordColumn{tuiColumn{title: title, width: width}, l.path}, true
			}
		}
		return recordColumn{}, false
	}
	var out []recordColumn
	add := func(c recordColumn, ok bool) {
		if ok {
			out = append(out, c)
		}
	}
	add(pick("id", 0, func(n string, v any) bool { _, text := v.(string); return text && n == "id" }))
	if len(out) == 0 {
		add(pick("", 0, func(n string, v any) bool {
			_, text := v.(string)
			return text && strings.HasSuffix(n, "id") && n != "receiver_id"
		}))
	}
	add(pick("", 16, func(n string, _ any) bool { return n == "status" || n == "state" || n == "action" || n == "kind" }))
	for range 2 {
		add(pick("", 18, func(n string, v any) bool {
			text, ok := v.(string)
			_, isTime := jsonTime(v)
			return ok && !isTime && text != "" && len(text) < 40 && !hexDigest.MatchString(text) && n != "schema" && n != "authority" && !strings.HasSuffix(n, "receiver_id")
		}))
	}
	if c, ok := pick("", 13, func(_ string, v any) bool { _, isTime := jsonTime(v); return isTime }); ok {
		out = append(out, c)
	}
	for i := range out {
		out[i].optional = i > 1
	}
	return out
}
