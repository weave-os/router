package translate_test

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
	"weave-os/router/internal/translate"
)

func TestGeminiTranslatedToolArguments(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, number := range []string{"42", "9007199254740992", "9007199254740993", "9007199254740994"} {
			t.Run(fmt.Sprintf("stream=%v/id=%s", stream, number), func(t *testing.T) {
				rec := writeGeminiToolResponse(t, stream, number)
				body := strings.TrimSpace(strings.TrimPrefix(rec.Body.String(), "data: "))
				got := gjson.Get(body, "candidates.0.content.parts.0.functionCall.args.record_id").Raw
				if got != number {
					t.Fatalf("lookup_record: upstream ID %s, translated ID %s (HTTP %d)", number, got, rec.Code)
				}
			})
		}
	}
}

func writeGeminiToolResponse(t *testing.T, stream bool, number string) *httptest.ResponseRecorder {
	t.Helper()
	args := fmt.Sprintf(`{"record_id":%s}`, number)
	tool := fmt.Sprintf(`{"index":0,"type":"function","id":"c1","function":{"name":"lookup_record","arguments":%q}}`, args)
	rec := httptest.NewRecorder()
	w := translate.NewOpenAIChatToGeminiWriter(rec, "test-model")
	msgKey := "message"
	if stream {
		rec.Header().Set("Content-Type", "text/event-stream")
		msgKey = "delta"
	}
	w.WriteHeader(200)
	frame := fmt.Sprintf(`{"choices":[{"index":0,%q:{"role":"assistant","tool_calls":[%s]},"finish_reason":"tool_calls"}]}`, msgKey, tool)
	if stream {
		frame = "data: " + frame + "\n\ndata: [DONE]\n\n"
	}
	if _, err := w.Write([]byte(frame)); err != nil {
		t.Fatal(err)
	}
	if err := w.Finalize(); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 {
		t.Fatalf("HTTP %d", rec.Code)
	}
	return rec
}
