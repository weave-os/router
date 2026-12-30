package jsonpath_test

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/jsonpath"
)

// differentialCases is enough to catch an ordinary mistake in a normal test run.
// Set JSONPATH_DIFFERENTIAL_CASES for the long comparison.
const differentialCases = 20_000

func TestMatchesGJSONAndSJSON(t *testing.T) {
	cases := differentialCases
	if raw := os.Getenv("JSONPATH_DIFFERENTIAL_CASES"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			t.Fatal(err)
		}
		cases = parsed
	}
	seed := uint64(1)
	if raw := os.Getenv("JSONPATH_DIFFERENTIAL_SEED"); raw != "" {
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		seed = parsed
	}
	workers := runtime.GOMAXPROCS(0)
	var (
		wait    sync.WaitGroup
		mu      sync.Mutex
		totals  tally
		failure string
	)
	for worker := range workers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			g := newGenerator(seed*1_000_003 + uint64(worker))
			var local tally
			for range cases / workers {
				document := g.document()
				message := compareDocument(document, g, &local)
				if message == "" {
					continue
				}
				mu.Lock()
				if failure == "" || len(message) < len(failure) {
					failure = message
				}
				mu.Unlock()
				return
			}
			mu.Lock()
			totals.add(local)
			mu.Unlock()
		}()
	}
	wait.Wait()
	if failure != "" {
		t.Fatal(failure)
	}
	t.Logf("%d documents (%d malformed), %d reads (%d found), %d edits (%d changed, %d refused)",
		totals.documents, totals.malformed, totals.reads, totals.found, totals.edits, totals.changed, totals.refused)
}

func FuzzMatchesGJSONAndSJSON(f *testing.F) {
	for seed := range uint64(64) {
		f.Add([]byte(newGenerator(seed).document()), seed)
	}
	f.Fuzz(func(t *testing.T, document []byte, seed uint64) {
		var totals tally
		if message := compareDocument(string(document), newGenerator(seed), &totals); message != "" {
			t.Fatal(message)
		}
	})
}

type tally struct{ documents, malformed, reads, found, edits, changed, refused int }

func (a *tally) add(b tally) {
	a.documents += b.documents
	a.malformed += b.malformed
	a.reads += b.reads
	a.found += b.found
	a.edits += b.edits
	a.changed += b.changed
	a.refused += b.refused
}

func compareDocument(document string, g *generator, totals *tally) string {
	totals.documents++
	valid := gjson.Valid(document)
	if !valid {
		totals.malformed++
	}
	if got := jsonpath.Valid(document); got != valid {
		return fmt.Sprintf("Valid(%q) = %v, gjson %v", document, got, valid)
	}
	if got := jsonpath.ValidBytes([]byte(document)); got != valid {
		return fmt.Sprintf("ValidBytes(%q) = %v, gjson %v", document, got, valid)
	}
	if message := sameTree("Parse", gjson.Parse(document), jsonpath.Parse(document), 0); message != "" {
		return fmt.Sprintf("document %q: %s", document, message)
	}
	if message := sameTree("ParseBytes", gjson.ParseBytes([]byte(document)), jsonpath.ParseBytes([]byte(document)), 6); message != "" {
		return fmt.Sprintf("document %q: %s", document, message)
	}
	for i := range 8 {
		path := g.readPath()
		if i%2 == 0 {
			path = g.pathInto(document)
		}
		totals.reads++
		message, found := compareRead(document, path, g)
		if message != "" {
			return fmt.Sprintf("document %q path %q: %s", document, path, message)
		}
		if found {
			totals.found++
		}
	}
	for i := range 4 {
		path := g.editPath()
		if i%2 == 0 {
			path = g.pathInto(document)
		}
		totals.edits++
		message, changed, refused := compareEdits(document, path, g)
		if message != "" {
			return fmt.Sprintf("document %q path %q: %s", document, path, message)
		}
		if changed {
			totals.changed++
		}
		if refused {
			totals.refused++
		}
	}
	return ""
}

func compareRead(document, path string, g *generator) (message string, found bool) {
	want := gjson.Get(document, path)
	if message := sameTree("Get", want, jsonpath.Get(document, path), 0); message != "" {
		return message, false
	}
	input := []byte(document)
	got := jsonpath.GetBytes(input, path)
	for i := range input {
		input[i] = 'X'
	}
	if message := sameTree("GetBytes", gjson.GetBytes([]byte(document), path), got, 4); message != "" {
		return message, false
	}
	next := g.readPath()
	parent := gjson.Parse(document)
	if want.Exists() {
		parent = want
		parent.Indexes = nil
	}
	child := jsonpath.Result{Type: jsonpath.Type(parent.Type), Raw: parent.Raw, Str: parent.Str, Num: parent.Num, Index: parent.Index}
	if message := sameTree(fmt.Sprintf("Result.Get(%q)", next), parent.Get(next), child.Get(next), 4); message != "" {
		return message, false
	}
	return "", want.Exists()
}

func sameTree(label string, want gjson.Result, got jsonpath.Result, depth int) string {
	if message := sameResult(label, want, got); message != "" {
		return message
	}
	if depth > 6 || want.Type != gjson.JSON && depth > 0 {
		return ""
	}
	var wantItems []gjson.Result
	var gotItems []jsonpath.Result
	want.Indexes = nil
	want.ForEach(func(key, value gjson.Result) bool { wantItems = append(wantItems, key, value); return true })
	got.ForEach(func(key, value jsonpath.Result) bool { gotItems = append(gotItems, key, value); return true })
	if message := sameList(label+".ForEach", wantItems, gotItems, depth); message != "" {
		return message
	}
	if message := sameList(label+".Array", want.Array(), got.Array(), depth); message != "" {
		return message
	}
	wantMap, gotMap := want.Map(), got.Map()
	if len(wantMap) != len(gotMap) {
		return fmt.Sprintf("%s.Map has %d members, gjson %d", label, len(gotMap), len(wantMap))
	}
	for key, value := range wantMap {
		if message := sameResult(label+".Map["+strconv.Quote(key)+"]", value, gotMap[key]); message != "" {
			return message
		}
	}
	return ""
}

func sameList(label string, want []gjson.Result, got []jsonpath.Result, depth int) string {
	if len(want) != len(got) {
		return fmt.Sprintf("%s has %d items, gjson %d", label, len(got), len(want))
	}
	for i := range want {
		if message := sameTree(label+"["+strconv.Itoa(i)+"]", want[i], got[i], depth+1); message != "" {
			return message
		}
	}
	return ""
}

func sameResult(label string, want gjson.Result, got jsonpath.Result) string {
	sameNumber := want.Num == got.Num || math.IsNaN(want.Num) && math.IsNaN(got.Num)
	if int(want.Type) != int(got.Type) || want.Raw != got.Raw || want.Str != got.Str || !sameNumber || want.Index != got.Index {
		return fmt.Sprintf("%s = {%s raw=%q str=%q num=%v index=%d}, gjson {%s raw=%q str=%q num=%v index=%d}", label,
			got.Type, got.Raw, got.Str, got.Num, got.Index, want.Type, want.Raw, want.Str, want.Num, want.Index)
	}
	type view struct {
		Name                                       string
		Text                                       string
		Exists, Object, Array, Bool, NaN, IntValid bool
		Int                                        int64
		Float                                      float64
	}
	wantView := view{Name: want.Type.String(), Text: want.String(), Exists: want.Exists(), Object: want.IsObject(), Array: want.IsArray(), Bool: want.Bool(), Int: want.Int(), Float: want.Float()}
	gotView := view{Name: got.Type.String(), Text: got.String(), Exists: got.Exists(), Object: got.IsObject(), Array: got.IsArray(), Bool: got.Bool(), Int: got.Int(), Float: got.Float()}
	if math.IsNaN(wantView.Float) && math.IsNaN(gotView.Float) {
		wantView.Float, gotView.Float = 0, 0
	}
	if wantView != gotView {
		return fmt.Sprintf("%s reads as %+v, gjson %+v", label, gotView, wantView)
	}
	if want.Type != gjson.JSON || len(want.Raw) < 2000 {
		if wantValue, gotValue := want.Value(), got.Value(); !sameValue(wantValue, gotValue) {
			return fmt.Sprintf("%s.Value() = %#v, gjson %#v", label, gotValue, wantValue)
		}
	}
	return ""
}

func sameValue(want, got any) bool {
	return reflect.DeepEqual(want, got) || fmt.Sprintf("%#v", want) == fmt.Sprintf("%#v", got)
}

// hugeIndex matches path tokens that make sjson pad an array without limit. Real sjson must never run with one: it takes the machine down.
var hugeIndex = regexp.MustCompile(`(^|\.):?\\?[0-9]{7,}(\.|$)`)

func compareEdits(document, path string, g *generator) (message string, changed, refused bool) {
	if hugeIndex.MatchString(path) {
		return "", false, false
	}
	value, raw := g.value(), g.rawValue()
	type outcome struct {
		text string
		err  string
	}
	text := func(s string, err error) outcome { return outcome{s, errorText(err)} }
	raws := func(b []byte, err error) outcome { return outcome{string(b), errorText(err)} }
	input, untouched := []byte(document), []byte(document)
	comparisons := []struct {
		name      string
		want, got func() outcome
	}{
		{"Set", func() outcome { return text(sjson.Set(document, path, value)) }, func() outcome { return text(jsonpath.Set(document, path, value)) }},
		{"SetRaw", func() outcome { return text(sjson.SetRaw(document, path, raw)) }, func() outcome { return text(jsonpath.SetRaw(document, path, raw)) }},
		{"Delete", func() outcome { return text(sjson.Delete(document, path)) }, func() outcome { return text(jsonpath.Delete(document, path)) }},
		{"SetBytes", func() outcome { return raws(sjson.SetBytes([]byte(document), path, value)) }, func() outcome { return raws(jsonpath.SetBytes(input, path, value)) }},
		{"SetRawBytes", func() outcome { return raws(sjson.SetRawBytes([]byte(document), path, []byte(raw))) }, func() outcome { return raws(jsonpath.SetRawBytes(input, path, []byte(raw))) }},
		{"DeleteBytes", func() outcome { return raws(sjson.DeleteBytes([]byte(document), path)) }, func() outcome { return raws(jsonpath.DeleteBytes(input, path)) }},
	}
	for _, c := range comparisons {
		want, got := c.want(), c.got()
		if want != got {
			return fmt.Sprintf("%s(value %#v, raw %q) = %q (error %q), sjson %q (error %q)", c.name, value, raw, got.text, got.err, want.text, want.err), false, false
		}
		changed = changed || want.text != document
		refused = refused || want.err != ""
	}
	if !bytes.Equal(input, untouched) {
		return "an edit wrote to its input", false, false
	}
	return "", changed, refused
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// generator is a splitmix64 stream, so a seed always rebuilds the same documents.
type generator struct{ state uint64 }

func TestHugeIndexesNeverReachSJSON(t *testing.T) {
	for _, path := range []string{"9223372036854775808", "a.10000000", "a.10000000.b", ":10000000", "10000000.a", "a.:99999999"} {
		require.True(t, hugeIndex.MatchString(path), path)
	}
	for _, path := range []string{"0", "a.999999", "a10000000", "10000000a", "-1", "a.b"} {
		require.False(t, hugeIndex.MatchString(path), path)
	}
}

func newGenerator(seed uint64) *generator { return &generator{state: seed * 0xbf58476d1ce4e5b9} }

func (g *generator) intN(n int) int {
	g.state += 0x9e3779b97f4a7c15
	z := g.state
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return int((z ^ z>>31) % uint64(n))
}

func (g *generator) pick(options ...string) string { return options[g.intN(len(options))] }

func (g *generator) chance(percent int) bool { return g.intN(100) < percent }

func (g *generator) document() string {
	if g.chance(4) {
		return g.garbage(g.intN(40))
	}
	var out strings.Builder
	g.space(&out)
	g.write(&out, 0)
	g.space(&out)
	document := out.String()
	for g.chance(45) {
		document = g.corrupt(document)
	}
	return document
}

func (g *generator) corrupt(document string) string {
	if document == "" {
		return document
	}
	at := g.intN(len(document))
	switch g.intN(8) {
	case 0:
		return document[:at]
	case 1:
		return document[at:]
	case 2:
		return document[:at] + document[at+1:]
	case 3:
		return document[:at] + string([]byte{byte(g.intN(256))}) + document[at+1:]
	case 4:
		return document[:at] + g.garbage(1+g.intN(4)) + document[at:]
	case 5:
		return document + g.garbage(1+g.intN(6))
	case 6:
		end := at + g.intN(len(document)-at)
		return document[:end] + document[at:]
	default:
		return document[:at] + g.pick(`"`, `\`, `\"`, `{`, `}`, `[`, `]`, `,`, `:`, `(`, `)`, "\n", "\x00", `\u`, `n`, `tr`, `-`) + document[at:]
	}
}

func (g *generator) garbage(n int) string {
	const structural = "{}[]():,\"\\ntfu0123456789-+.eEINi \t\n\r\x00\x1f\x7f\x80\xff#.*?|@!"
	out := make([]byte, n)
	for i := range out {
		if g.chance(80) {
			out[i] = structural[g.intN(len(structural))]
		} else {
			out[i] = byte(g.intN(256))
		}
	}
	return string(out)
}

func (g *generator) space(out *strings.Builder) {
	for g.chance(12) {
		out.WriteString(g.pick(" ", "\n", "\t", "\r", "  "))
	}
}

var documentKeys = []string{"a", "b", "type", "content", "messages", "input", "role", "text", "0", "1", "-1", "#", "", "a.b", "a b", "é", "[a", "{b", "!true", "[a,b]", "..", ":1", "@this", "a|b", "*", "?", "x\"y", "back\\slash", "signature"}

func (g *generator) key() string { return documentKeys[g.intN(len(documentKeys))] }

func (g *generator) write(out *strings.Builder, depth int) {
	kind := g.intN(10)
	if depth == 0 && g.chance(85) {
		kind = g.intN(2)
	}
	if depth > 5 {
		kind = 2 + g.intN(8)
	}
	switch kind {
	case 0:
		out.WriteByte('{')
		for i := range g.intN(6) {
			if i > 0 {
				out.WriteByte(',')
			}
			g.space(out)
			g.string(out, g.key())
			g.space(out)
			out.WriteByte(':')
			g.space(out)
			g.write(out, depth+1)
			g.space(out)
		}
		out.WriteByte('}')
	case 1:
		out.WriteByte('[')
		for i := range g.intN(6) {
			if i > 0 {
				out.WriteByte(',')
			}
			g.space(out)
			g.write(out, depth+1)
			g.space(out)
		}
		out.WriteByte(']')
	case 2, 3:
		out.WriteString(g.number())
	case 4:
		out.WriteString(g.pick("true", "false", "null"))
	default:
		g.string(out, g.text())
	}
}

func (g *generator) number() string {
	if g.chance(40) {
		return strconv.Itoa(g.intN(2000) - 1000)
	}
	return g.pick("0", "-0", "1.50", "1e+06", "1E400", "-1e-400", "9007199254740991", "9007199254740993", "-9007199254740993",
		"18446744073709551616", "123456789012345678901234567890", "0.1", "1.0", "01", "1.", "-", "+1", "nan", "NaN", "Inf", "inf", "Infinity", "0x1p4", "1_000", "nul", "nullx", "truex")
}

func (g *generator) text() string {
	length := g.intN(12)
	switch g.intN(12) {
	case 0, 1:
		length = 50 + g.intN(60)
	case 2:
		length = 200 + g.intN(400)
	}
	var out strings.Builder
	for out.Len() < length {
		switch g.intN(14) {
		case 0:
			out.WriteString(g.pick("\"", "\\", "\n", "\t", "/", "\b", "\f", "\r"))
		case 1:
			out.WriteString(g.pick("é", "🎉", "\u2028", "\ufffd", "<", ">", "&", "\x7f"))
		case 2:
			out.WriteString(strings.Repeat(`\`, g.intN(5)))
		case 3:
			out.WriteString(g.pick("{", "}", "[", "]", "{\"type\":\"x\"}", ",", ":", "\xff", "\xc3"))
		default:
			out.WriteString(g.pick("word", "text ", "abcdefgh", "x", "tool_result", "document", "0123"))
		}
	}
	return out.String()
}

func (g *generator) string(out *strings.Builder, text string) {
	out.WriteByte('"')
	for _, r := range text {
		switch {
		case r == '"' || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\n' && g.chance(90):
			out.WriteString(`\n`)
		case r < ' ' && g.chance(90):
			fmt.Fprintf(out, `\u%04x`, r)
		case g.chance(2):
			out.WriteString(g.pick(`\u0041`, `\uD83C\uDF89`, `\ud83c`, `\udf89`, `\uD83C\u0041`, `\/`, `\b`, `\x`, `\u12`, `\uZZZZ`, `\u00e9`, `\u0000`))
			out.WriteRune(r)
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte('"')
}

// pathInto follows members that exist, so most of these reads and edits hit a value.
func (g *generator) pathInto(document string) string {
	var parts []string
	node := gjson.Parse(document)
	for range 1 + g.intN(5) {
		var names []string
		var values []gjson.Result
		node.ForEach(func(key, value gjson.Result) bool {
			name := key.String()
			if key.Type == gjson.String {
				name = escapeClientKey(name)
			}
			names, values = append(names, name), append(values, value)
			return len(names) < 50
		})
		if node.Type != gjson.JSON || len(names) == 0 {
			break
		}
		i := g.intN(len(names))
		parts, node = append(parts, names[i]), values[i]
	}
	if len(parts) == 0 {
		return escapeClientKey(g.key())
	}
	if g.chance(10) {
		parts = append(parts, g.pick("a", "0", "-1", "type"))
	}
	return strings.Join(parts, ".")
}

// oddClientNames are member names a client may send that look like path syntax.
var oddClientNames = []string{"[a", "{a", "[", "{", "!", "!true", "!false.a", "!nan", `!"a"`, "!{", "!12", "[a,b]", "[a,b", "{a,b}", `{"x":a}`, `{"x:a,b}`, "[!true,a]", "[[a]]", "[a]b", "[0]", "{0}", ":a", ":0", "a:b", "(", "\"", "[a.b]", "[]", "{}", "~", "%", "=", "<", " ", "\x01", "[\"a,b\"]", "{\x01}"}

// clientPath encodes arbitrary member names the way toolcheck does, so names that look like path syntax reach the parser.
func (g *generator) clientPath() string {
	parts := make([]string, 1+g.intN(3))
	for i := range parts {
		token := g.key()
		if g.chance(25) {
			token = g.pick(oddClientNames...)
		}
		parts[i] = escapeClientKey(token)
	}
	return strings.Join(parts, ".")
}

func escapeClientKey(token string) string {
	var out strings.Builder
	for _, r := range token {
		if strings.ContainsRune(`.*?\|#@![{`, r) {
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	return out.String()
}

func (g *generator) routerPath() string {
	parts := make([]string, 1+g.intN(4))
	for i := range parts {
		parts[i] = g.pick("a", "b", "type", "content", "messages", "input", "role", "text", "signature", "0", "1", "2", "3", "99", "")
	}
	switch g.intN(8) {
	case 0:
		parts = append(parts, "#")
	case 1:
		parts = append(parts, "#", g.pick("type", "a", "content", "0", "", "signature.a"))
	case 2:
		parts = append(parts, "#("+g.query()+")")
	case 3:
		parts = append(parts, "#("+g.query()+")", g.pick("type", "a", "content.0", "#"))
	}
	if g.chance(30) {
		parts = parts[len(parts)-1:]
	}
	return strings.Join(parts, ".")
}

func (g *generator) query() string {
	left := g.pick("type", "a", "content.#.type", "content.#.signature", "", "0", "content.a")
	if g.chance(25) {
		return left
	}
	return left + g.pick("==", "!=", "=") + g.pick(`"document"`, `"word"`, `""`, "1", "0", "true", "false", `"x\"y"`, `"\u0041"`, "1.0", "null")
}

func (g *generator) readPath() string {
	if g.chance(35) {
		return g.clientPath()
	}
	if g.chance(5) {
		return jsonpath.Escape(g.key())
	}
	return g.routerPath()
}

func (g *generator) editPath() string {
	if g.chance(40) {
		return g.clientPath()
	}
	parts := make([]string, 1+g.intN(4))
	for i := range parts {
		parts[i] = g.pick("a", "b", "type", "content", "messages", "0", "1", "2", "7", "-1", "", ":0", ":-1", "text", "a\\.b", "\\")
	}
	return strings.Join(parts, ".")
}

func (g *generator) value() any {
	switch g.intN(12) {
	case 0:
		return g.intN(1000)
	case 1:
		return int64(math.MinInt64)
	case 2:
		return []any{1.5, 1e21, 1e-9, math.MaxFloat64}[g.intN(4)]
	case 3:
		return g.chance(50)
	case 4:
		return nil
	case 5:
		return map[string]any{"b": "<&>", "a": []int{1, 2}}
	case 6:
		return []byte(g.text())
	case 7:
		return []any{uint64(math.MaxUint64), float32(1.1), int8(-3), uint16(9), func() {}}[g.intN(5)]
	default:
		return g.text()
	}
}

func (g *generator) rawValue() string {
	if g.chance(15) {
		return g.garbage(g.intN(6))
	}
	var out strings.Builder
	g.write(&out, 4)
	return out.String()
}
