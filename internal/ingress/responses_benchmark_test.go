package ingress_test

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/requestcontext"
)

var dispatchBodiesBenchmarkSink []byte

func BenchmarkResponsesDispatchBodies(b *testing.B) {
	for _, turns := range []int{64, 256} {
		itemsLabel := strconv.Itoa(turns * 4)
		b.Run("clean-terminal/"+itemsLabel, func(b *testing.B) {
			body := benchmarkResponsesConversation(turns, false, false)
			runDispatchBodiesBenchmark(b, body, requestcontext.ClientAppCodex, true)
		})
		b.Run("badge-and-footer-terminal/"+itemsLabel, func(b *testing.B) {
			body := benchmarkResponsesConversation(turns, true, false)
			runDispatchBodiesBenchmark(b, body, requestcontext.ClientAppCodex, false)
		})
		b.Run("router-reasoning-terminal/"+strconv.Itoa(turns*5), func(b *testing.B) {
			body := benchmarkResponsesConversation(turns, true, true)
			runDispatchBodiesBenchmark(b, body, requestcontext.ClientAppCodex, false)
		})
		b.Run("clean-non-terminal/"+itemsLabel, func(b *testing.B) {
			body := benchmarkResponsesConversation(turns, false, false)
			runDispatchBodiesBenchmark(b, body, "", true)
		})
	}
}

func BenchmarkResponsesDispatchBodiesLargeToolOutputs(b *testing.B) {
	const turns, outputBytes = 64, 24_000
	for _, workload := range []struct{ name, filler string }{
		{"plain-text", "func handler returns the request context "},
		{"file-listing", "/workspace/router/internal/translate/format/models.go "},
		{"command-near-misses", "/r/fm/$rfx/model/u "},
		{"slashes", "//////// "},
	} {
		b.Run(workload.name, func(b *testing.B) {
			output := strings.Repeat(workload.filler, outputBytes/len(workload.filler))
			body := bytes.ReplaceAll(benchmarkResponsesConversation(turns, false, false), []byte(`package main\nfunc main() {}`), []byte(output))
			if len(body) < turns*outputBytes*9/10 {
				b.Fatal("tool outputs were not enlarged")
			}
			runDispatchBodiesBenchmark(b, body, requestcontext.ClientAppCodex, true)
		})
	}
}

func runDispatchBodiesBenchmark(b *testing.B, body []byte, clientApp string, expectClean bool) {
	b.Helper()
	var svc ingress.Responses
	native, conversion, err := svc.DispatchBodies(b.Context(), body, clientApp)
	if err != nil {
		b.Fatal(err)
	}
	if expectClean && (!bytes.Equal(native, body) || !bytes.Equal(conversion, body)) {
		b.Fatal("clean fixture unexpectedly modified")
	}
	if !expectClean && bytes.Equal(native, body) {
		b.Fatal("dirty fixture unexpectedly unchanged")
	}
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		native, conversion, err := svc.DispatchBodies(b.Context(), body, clientApp)
		if err != nil {
			b.Fatal(err)
		}
		dispatchBodiesBenchmarkSink = native
		dispatchBodiesBenchmarkSink = conversion
	}
}

func benchmarkResponsesConversation(turns int, withVisualArtifacts, withRouterReasoning bool) []byte {
	const badge = "\u2063\u2060\u2063\u2060**Weave Router** — model-a ← model-b\n\n"
	const footer = "\n\n_Weave Router feedback:_ `$rf +` good · `$rf -` poor"
	var sb strings.Builder
	sb.WriteString(`{"model":"gpt-5.6-sol","input":[`)
	for i := 0; i < turns; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		id := strconv.Itoa(i)
		sb.WriteString(`{"type":"message","role":"user","content":[{"type":"input_text","text":"inspect src/file_`)
		sb.WriteString(id)
		sb.WriteString(`.go"}]},`)
		if withRouterReasoning {
			sb.WriteString(`{"id":"rs_router_`)
			sb.WriteString(id)
			sb.WriteString(`","type":"reasoning","summary":[{"type":"summary_text","text":"thinking"}],"content":[]},`)
		}
		sb.WriteString(`{"type":"function_call","call_id":"call_`)
		sb.WriteString(id)
		sb.WriteString(`","name":"read_file","arguments":"{\"path\":\"a.go\"}"},`)
		sb.WriteString(`{"type":"function_call_output","call_id":"call_`)
		sb.WriteString(id)
		sb.WriteString(`","output":"package main\nfunc main() {}"},`)
		text := "answer"
		if withVisualArtifacts {
			text = badge + text + footer
		}
		sb.WriteString(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":`)
		sb.WriteString(strconv.Quote(text))
		sb.WriteString(`}]}`)
	}
	sb.WriteString(`]}`)
	return []byte(sb.String())
}
