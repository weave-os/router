package ingress_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/ingress"
	"weave-os/router/internal/telemetry"

	"github.com/stretchr/testify/require"
)

func FuzzResponsesTerminalAndUsage(f *testing.F) {
	f.Add(false, []byte{1, 3, 7})
	f.Add(true, []byte{0})
	f.Fuzz(func(t *testing.T, incomplete bool, sizes []byte) {
		status := "completed"
		details := "null"
		if incomplete {
			status = "incomplete"
			details = `{"reason":"max_output_tokens"}`
		}
		fields := []string{
			`{"type":"response.` + status + `",`,
			`"response":{"status":"` + status + `",`,
			`"incomplete_details":` + details + `,`,
			`"usage":{"input_tokens":100,"output_tokens":30,"input_tokens_details":{"cached_tokens":80}}}}`,
		}
		observe := func(body string) (*ingress.ResponsesTerminalObserver, *telemetry.UsageExtractor) {
			o := ingress.NewResponsesTerminalObserver(httptest.NewRecorder())
			u := telemetry.NewUsageExtractor("openai")
			for i := 0; len(body) > 0; i++ {
				n := len(body)
				if len(sizes) > 0 {
					n = min(n, 1+int(sizes[i%len(sizes)]))
				}
				chunk := []byte(body[:n])
				u.Consume(chunk)
				_, err := o.Write(chunk)
				require.NoError(t, err)
				body = body[n:]
			}
			o.Finalize()
			return o, u
		}
		base, usage := observe("data: " + strings.Join(fields, "") + "\n\n")
		require.True(t, base.Observed())
		require.NoError(t, base.Err())
		require.Equal(t, incomplete, base.Signals().OutputLimitReached)
		input, output := usage.Tokens()
		_, cached := usage.CacheTokens()
		require.Equal(t, []int{100, 30, 80}, []int{input, output, cached})
		for _, eol := range []string{"\n", "\r\n"} {
			got, u := observe("data:\t" + strings.Join(fields, eol+": keepalive"+eol+"data:  ") + eol + eol)
			require.Equal(t, usage.UsageFacts(), u.UsageFacts())
			require.True(t, got.Observed())
			require.NoError(t, got.Err())
			require.Equal(t, base.Signals(), got.Signals())
		}
	})
}
