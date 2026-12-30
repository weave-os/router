package jsonpath_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/jsonpath"
)

// TestEveryShortDocument covers every string of up to five structural characters, so bracket and quote mistakes cannot hide behind chance.
func TestEveryShortDocument(t *testing.T) {
	const alphabet = "{}[]\",:1\\a "
	document := make([]byte, 0, 5)
	var extend func()
	extend = func() {
		text := string(document)
		if want, got := gjson.Valid(text), jsonpath.Valid(text); want != got {
			t.Fatalf("Valid(%q) = %v, gjson %v", text, got, want)
		}
		if message := sameTree("Parse", gjson.Parse(text), jsonpath.Parse(text), 0); message != "" {
			t.Fatalf("document %q: %s", text, message)
		}
		for _, path := range []string{"a", "0", "1.a", "#"} {
			if message := sameResult("Get", gjson.Get(text, path), jsonpath.Get(text, path)); message != "" {
				t.Fatalf("document %q path %q: %s", text, path, message)
			}
		}
		for _, path := range []string{"a", "0", "a.a"} {
			wantSet, wantSetErr := sjson.SetRaw(text, path, "2")
			gotSet, gotSetErr := jsonpath.SetRaw(text, path, "2")
			wantDelete, wantDeleteErr := sjson.Delete(text, path)
			gotDelete, gotDeleteErr := jsonpath.Delete(text, path)
			if wantSet != gotSet || wantDelete != gotDelete || errorText(wantSetErr) != errorText(gotSetErr) || errorText(wantDeleteErr) != errorText(gotDeleteErr) {
				t.Fatalf("document %q path %q: set %q (%v), sjson %q (%v); delete %q (%v), sjson %q (%v)", text, path, gotSet, gotSetErr, wantSet, wantSetErr, gotDelete, gotDeleteErr, wantDelete, wantDeleteErr)
			}
		}
		if len(document) == cap(document) {
			return
		}
		for i := range len(alphabet) {
			document = append(document, alphabet[i])
			extend()
			document = document[:len(document)-1]
		}
	}
	extend()
}

func TestEveryByteInValuesAndNames(t *testing.T) {
	texts := []string{""}
	for first := range 256 {
		texts = append(texts, string([]byte{byte(first)}))
		for second := range 256 {
			texts = append(texts, string([]byte{byte(first), byte(second)}), string([]byte{'a', byte(first), byte(second), 'b'}))
		}
	}
	for _, text := range texts {
		wantValue, wantErr := sjson.Set(`{}`, "k", text)
		gotValue, gotErr := jsonpath.Set(`{}`, "k", text)
		require.Equal(t, wantErr, gotErr)
		require.Equal(t, wantValue, gotValue)
		wantName, _ := sjson.SetRaw(`{}`, gjson.Escape(text), "1")
		gotName, _ := jsonpath.SetRaw(`{}`, jsonpath.Escape(text), "1")
		require.Equal(t, wantName, gotName)
		require.Equal(t, gjson.Escape(text), jsonpath.Escape(text))
		quoted := `{"k":"` + text + `"}`
		require.Empty(t, sameResult("Get", gjson.Get(quoted, "k"), jsonpath.Get(quoted, "k")), "%q", quoted)
		require.Equal(t, gjson.Valid(quoted), jsonpath.Valid(quoted), "%q", quoted)
	}
}

// The first two documents repeat a name that contains a pipe. gjson remembers the pipe from the array under the first one and applies it to the value it finds under the second.
func TestOddClientNamesOnEveryShape(t *testing.T) {
	documents := []string{`{"a|b":[[1]],"a|b":[{"a|b":true}]}`, `{"a":[1],"a":{"a|b":{"b":2}}}`, `{}`, `[]`, `[1,{"a":[2,{"b":3}]}]`, `{"a":{"b":1,"[a":2},"[a,b]":3,"!true":4}`, `{"a":[{"b":1},"x"]}`, `"a"`, `1`, ``, `[[0,{"a":1}],"{\"a\":5}"]`, `{"a|b":{"a":1},"":{"":{"a":2}}}`}
	names := append(append([]string{"a|b", "1|a", "a|", "|", "1|[a]", "0|!true"}, documentKeys...), oddClientNames...)
	for _, document := range documents {
		for _, first := range names {
			for _, second := range append([]string{"\x00none"}, names...) {
				path := escapeClientKey(first)
				if second != "\x00none" {
					path += "." + escapeClientKey(second)
				}
				for _, deeper := range []string{path, "a." + path, "a\\|b.0." + path} {
					if message := sameTree("Get", gjson.Get(document, deeper), jsonpath.Get(document, deeper), 5); message != "" {
						t.Fatalf("document %q path %q: %s", document, deeper, message)
					}
				}
				wantSet, wantSetErr := sjson.SetRaw(document, path, "9")
				gotSet, gotSetErr := jsonpath.SetRaw(document, path, "9")
				wantDelete, wantDeleteErr := sjson.Delete(document, path)
				gotDelete, gotDeleteErr := jsonpath.Delete(document, path)
				if wantSet != gotSet || wantDelete != gotDelete || errorText(wantSetErr) != errorText(gotSetErr) || errorText(wantDeleteErr) != errorText(gotDeleteErr) {
					t.Fatalf("document %q path %q: set %q (%v), sjson %q (%v); delete %q (%v), sjson %q (%v)", document, path, gotSet, gotSetErr, wantSet, wantSetErr, gotDelete, gotDeleteErr, wantDelete, wantDeleteErr)
				}
			}
		}
	}
}

func TestMemberNamesOfEveryLength(t *testing.T) {
	for length := range 300 {
		name := strings.Repeat("n", length)
		for _, raw := range []string{name, name + `\"`, name + `\\`, `\u0041` + name, name + `\n`} {
			document := `{"first":1,"` + raw + `":{"x":2},"last":[3]}`
			for _, path := range []string{name, name + `"`, name + `\\`, "A" + name, name + "\n", name + ".x", "last.0", "first"} {
				if message := sameTree("Get", gjson.Get(document, path), jsonpath.Get(document, path), 5); message != "" {
					t.Fatalf("name of %d bytes, document %q path %q: %s", length, document, path, message)
				}
				want, _ := sjson.SetRaw(document, path, "9")
				got, _ := jsonpath.SetRaw(document, path, "9")
				require.Equal(t, want, got, "name of %d bytes, path %q", length, path)
				want, _ = sjson.Delete(document, path)
				got, _ = jsonpath.Delete(document, path)
				require.Equal(t, want, got, "name of %d bytes, path %q", length, path)
			}
		}
	}
}

func TestEmptyResultsAreNotNil(t *testing.T) {
	edited, err := jsonpath.DeleteBytes([]byte(",[\"i\"E(:\\!E\xff(n{)N"), "1")
	require.NoError(t, err)
	require.NotNil(t, edited)
	require.Equal(t, gjson.Parse(`[1]`).Map() == nil, jsonpath.Parse(`[1]`).Map() == nil)
	require.Equal(t, gjson.Parse(`1`).Map() == nil, jsonpath.Parse(`1`).Map() == nil)
}
