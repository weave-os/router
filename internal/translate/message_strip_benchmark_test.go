package translate_test

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"weave-os/router/internal/translate"
)

var messageStripBenchmarkSink []byte

func BenchmarkMessageAndGeminiStrip(b *testing.B) {
	for _, count := range []int{128, 1024} {
		suffix := "/" + strconv.Itoa(count)
		b.Run("messages-marker-clean"+suffix, func(b *testing.B) {
			body := benchmarkMessagesBody(count, false, false, false)
			runStripBenchmark(b, body, true, translate.StripRoutingMarkerFromMessages)
		})
		b.Run("messages-marker-blocks"+suffix, func(b *testing.B) {
			body := benchmarkMessagesBody(count, true, false, false)
			runStripBenchmark(b, body, false, translate.StripRoutingMarkerFromMessages)
		})
		b.Run("messages-marker-string"+suffix, func(b *testing.B) {
			body := benchmarkMessagesBody(count, true, false, true)
			runStripBenchmark(b, body, false, translate.StripRoutingMarkerFromMessages)
		})
		b.Run("messages-footer-clean"+suffix, func(b *testing.B) {
			body := benchmarkMessagesBody(count, false, false, false)
			runStripBenchmark(b, body, true, translate.StripFeedbackFooterFromMessages)
		})
		b.Run("messages-footer-blocks"+suffix, func(b *testing.B) {
			body := benchmarkMessagesBody(count, false, true, false)
			runStripBenchmark(b, body, false, translate.StripFeedbackFooterFromMessages)
		})
		b.Run("gemini-marker-clean"+suffix, func(b *testing.B) {
			body := benchmarkGeminiBody(count, false, false)
			runStripBenchmark(b, body, true, translate.StripRoutingMarkerFromGeminiContents)
		})
		b.Run("gemini-marker-parts"+suffix, func(b *testing.B) {
			body := benchmarkGeminiBody(count, true, false)
			runStripBenchmark(b, body, false, translate.StripRoutingMarkerFromGeminiContents)
		})
		b.Run("gemini-footer-clean"+suffix, func(b *testing.B) {
			body := benchmarkGeminiBody(count, false, false)
			runStripBenchmark(b, body, true, translate.StripFeedbackFooterFromGeminiContents)
		})
		b.Run("gemini-footer-parts"+suffix, func(b *testing.B) {
			body := benchmarkGeminiBody(count, false, true)
			runStripBenchmark(b, body, false, translate.StripFeedbackFooterFromGeminiContents)
		})
	}
}

func runStripBenchmark(b *testing.B, body []byte, expectSame bool, strip func([]byte) ([]byte, error)) {
	b.Helper()
	out, err := strip(body)
	if err != nil {
		b.Fatal(err)
	}
	if expectSame && !bytes.Equal(out, body) {
		b.Fatal("clean fixture changed")
	}
	if !expectSame && bytes.Equal(out, body) {
		b.Fatal("dirty fixture unchanged")
	}
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := strip(body)
		if err != nil {
			b.Fatal(err)
		}
		messageStripBenchmarkSink = out
	}
}

func benchmarkMessagesBody(count int, withMarker, withFooter, stringContent bool) []byte {
	const marker = "\u2063\u2060\u2063\u2060✦ **Weave Router** → claude-sonnet-5 · best pick for this turn\n\n"
	const footer = "\n\n_Weave Router feedback:_ `/rf +` good · `/rf -` poor"
	var sb strings.Builder
	sb.WriteString(`{"model":"claude-sonnet-5","messages":[`)
	for i := 0; i < count; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		text := "answer"
		if withMarker {
			text = marker + text
		}
		if withFooter {
			text += footer
		}
		if stringContent {
			sb.WriteString(`{"role":"assistant","content":`)
			sb.WriteString(strconv.Quote(text))
			sb.WriteByte('}')
			continue
		}
		sb.WriteString(`{"role":"assistant","content":[`)
		if withMarker {
			sb.WriteString(`{"type":"text","text":`)
			sb.WriteString(strconv.Quote(marker))
			sb.WriteString(`},{"type":"text","text":"answer"}`)
		} else {
			sb.WriteString(`{"type":"text","text":`)
			sb.WriteString(strconv.Quote(text))
			sb.WriteByte('}')
		}
		sb.WriteString(`]}`)
	}
	sb.WriteString(`]}`)
	return []byte(sb.String())
}

func benchmarkGeminiBody(count int, withMarker, withFooter bool) []byte {
	const marker = "\u2063\u2060\u2063\u2060✦ **Weave Router** → gemini-3.1-pro · best pick for this turn\n\n"
	const footer = "\n\n_Weave Router feedback:_ `/rf +` good · `/rf -` poor"
	var sb strings.Builder
	sb.WriteString(`{"model":"gemini-3.1-pro","contents":[`)
	for i := 0; i < count; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(`{"role":"model","parts":[`)
		if withMarker {
			sb.WriteString(`{"text":`)
			sb.WriteString(strconv.Quote(marker))
			sb.WriteString(`},{"text":"answer"}`)
		} else {
			text := "answer"
			if withFooter {
				text += footer
			}
			sb.WriteString(`{"text":`)
			sb.WriteString(strconv.Quote(text))
			sb.WriteByte('}')
		}
		sb.WriteString(`]}`)
	}
	sb.WriteString(`]}`)
	return []byte(sb.String())
}
