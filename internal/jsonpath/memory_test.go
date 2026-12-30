//go:build linux || darwin

package jsonpath_test

import (
	"strings"
	"sync"
	"syscall"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/jsonpath"
)

// beforeGuardPage copies text so that its last byte is the last readable byte: reading one byte further crashes the test.
func beforeGuardPage(t *testing.T, text string) []byte {
	t.Helper()
	page := syscall.Getpagesize()
	size := (len(text)/page + 1) * page
	memory, err := syscall.Mmap(-1, 0, size+page, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, syscall.Munmap(memory)) })
	require.NoError(t, syscall.Mprotect(memory[size:], syscall.PROT_NONE))
	document := memory[size-len(text) : size : size]
	copy(document, text)
	return document
}

func TestNeverReadsPastTheDocument(t *testing.T) {
	for length := range 180 {
		text := strings.Repeat("a", length)
		for _, document := range []string{`"` + text, `"` + text + `"`, `"` + text + `\"`, `"` + text + `\`, `{"a":"` + text, `{"a":"` + text + `"`, `{"a":"` + text + `"}`, `["` + text + `\\"]`, `{"` + text, `[` + text} {
			guarded := beforeGuardPage(t, document)
			view := unsafe.String(unsafe.SliceData(guarded), len(guarded))
			require.Equal(t, jsonpath.Valid(document), jsonpath.ValidBytes(guarded))
			require.Equal(t, jsonpath.Get(document, "a"), jsonpath.GetBytes(guarded, "a"))
			require.Equal(t, jsonpath.Parse(document), jsonpath.Parse(view))
			require.Equal(t, jsonpath.Parse(document).Array(), jsonpath.Parse(view).Array())
			want, wantErr := jsonpath.Set(document, "a.b", text)
			got, err := jsonpath.SetBytes(guarded, "a.b", text)
			require.Equal(t, wantErr, err)
			require.Equal(t, want, string(got))
		}
	}
}

func TestResultsDoNotPointIntoTheRequestBody(t *testing.T) {
	long := strings.Repeat("tool output ", 40)
	document := `{"plain":"` + long + `","escaped":"` + long + `\n","number":12345,"list":["` + long + `"],"object":{"k":"v"}}`
	for _, path := range []string{"plain", "escaped", "number", "list", "list.0", "list.#", "object", "object.k", "missing"} {
		body := []byte(document)
		result := jsonpath.GetBytes(body, path)
		clear(body)
		assert.Equal(t, jsonpath.Get(document, path), result, path)
	}
	body := []byte(document)
	parsed := jsonpath.ParseBytes(body)
	edited, err := jsonpath.SetRawBytes(body, "object.k", []byte(`1`))
	require.NoError(t, err)
	want := string(edited)
	clear(body)
	assert.Equal(t, document, parsed.Raw)
	assert.Equal(t, want, string(edited))
}

func TestConcurrentReadsOfOneDocument(t *testing.T) {
	text := strings.Repeat(`line \"quoted\" and\nmore `, 200)
	body := []byte(`{"messages":[{"role":"user","content":"` + text + `"},{"role":"assistant","content":[{"type":"text","text":"` + text + `"}]}],"model":"m"}`)
	shared := jsonpath.ParseBytes(body)
	want := shared.Get("messages.1.content.0.text").String()
	var wait sync.WaitGroup
	for range 16 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for range 200 {
				assert.Equal(t, want, shared.Get("messages.1.content.0.text").String())
				assert.Equal(t, "m", jsonpath.GetBytes(body, "model").String())
				assert.True(t, jsonpath.ValidBytes(body))
				_, err := jsonpath.SetBytes(body, "model", "other")
				assert.NoError(t, err)
			}
		}()
	}
	wait.Wait()
}
