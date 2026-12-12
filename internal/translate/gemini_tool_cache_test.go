package translate

import (
	"bytes"
	"sync"
	"testing"
)

// geminiToolsRawSample mirrors the OpenAI tool block a coding session resends:
// nested object/array/enum/anyOf parameter schemas across several declarations.
const geminiToolsRawSample = `[
	{"type":"function","function":{"name":"read_file","description":"Read a file.","parameters":{"type":"object","properties":{"path":{"type":"string"},"options":{"type":"object","properties":{"depth":{"type":"integer","minimum":1,"maximum":10},"encoding":{"type":"string","enum":["utf-8","base64"]}},"required":["depth"]}},"required":["path"]}}},
	{"type":"function","function":{"name":"search","description":"Search the tree.","parameters":{"type":"object","properties":{"targets":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}},"comment":{"anyOf":[{"type":"string"},{"type":"null"}]}},"required":["targets"]}}}
]`

const geminiToolsRawOther = `[
	{"type":"function","function":{"name":"run_command","description":"Run a shell command.","parameters":{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}}}
]`

func TestGeminiToolsFragmentCacheByteIdentical(t *testing.T) {
	first, err := geminiToolsFragmentCached(geminiToolsRawSample)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	second, err := geminiToolsFragmentCached(geminiToolsRawSample)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	fresh, err := buildGeminiToolsFragment([]byte(geminiToolsRawSample))
	if err != nil {
		t.Fatalf("uncached build: %v", err)
	}
	if len(first) == 0 || len(fresh) == 0 {
		t.Fatalf("expected non-empty fragments, got first=%d fresh=%d", len(first), len(fresh))
	}
	if !bytes.Equal(first, fresh) {
		t.Fatalf("cached fragment differs from uncached: cached=%s fresh=%s", first, fresh)
	}
	if !bytes.Equal(second, fresh) {
		t.Fatalf("second cached fragment differs from uncached: second=%s fresh=%s", second, fresh)
	}
}

func TestGeminiToolsFragmentCacheKeySensitivity(t *testing.T) {
	sample, err := geminiToolsFragmentCached(geminiToolsRawSample)
	if err != nil {
		t.Fatalf("sample: %v", err)
	}
	other, err := geminiToolsFragmentCached(geminiToolsRawOther)
	if err != nil {
		t.Fatalf("other: %v", err)
	}
	if bytes.Equal(sample, other) {
		t.Fatalf("different tools produced identical output: %s", sample)
	}
	// Re-requesting the first key must still return its own fragment, proving the
	// second key did not clobber it.
	again, err := geminiToolsFragmentCached(geminiToolsRawSample)
	if err != nil {
		t.Fatalf("sample again: %v", err)
	}
	if !bytes.Equal(again, sample) {
		t.Fatalf("re-requested sample changed: before=%s after=%s", sample, again)
	}
}

func TestGeminiToolsFragmentCacheConcurrent(t *testing.T) {
	want, err := buildGeminiToolsFragment([]byte(geminiToolsRawSample))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	const goroutines = 64
	const iterations = 200
	var wg sync.WaitGroup
	errs := make(chan string, goroutines)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				raw := geminiToolsRawSample
				if i%2 == 1 {
					raw = geminiToolsRawOther
				}
				got, err := geminiToolsFragmentCached(raw)
				if err != nil {
					errs <- err.Error()
					return
				}
				if raw == geminiToolsRawSample && !bytes.Equal(got, want) {
					errs <- "concurrent call returned a different fragment"
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
}
