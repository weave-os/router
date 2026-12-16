package google

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/httputil"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/timing"
)

var cloudCodeThinkingLevelModels = map[string]struct{}{
	router.ModelGemini4Hydrogen: {},
	"gemini-3.8-flash":          {},
}

func cloudCodeModel(model string, geminiBody []byte) string {
	if _, ok := cloudCodeThinkingLevelModels[model]; !ok {
		return model
	}
	level := strings.ToLower(gjson.GetBytes(geminiBody, "generationConfig.thinkingConfig.thinkingLevel").String())
	if level == "" {
		level = "high"
	}
	return model + "-" + level
}

func cloudCodeEnvelope(geminiBody []byte, project, model string) ([]byte, error) {
	envelope, err := sjson.SetBytes([]byte(`{"requestType":"agent"}`), "project", project)
	if err != nil {
		return nil, err
	}
	if envelope, err = sjson.SetBytes(envelope, "model", model); err != nil {
		return nil, err
	}
	return sjson.SetRawBytes(envelope, "request", geminiBody)
}

func (c *NativeClient) proxyCloudCode(ctx context.Context, cancel context.CancelCauseFunc, decision router.Decision, prep providers.PreparedRequest, stream bool, w http.ResponseWriter, r *http.Request) error {
	creds := requestcontext.CredentialsFromContext(ctx)
	body, err := cloudCodeEnvelope(prep.Body, r.Header.Get(requestcontext.CloudCodeProjectHeader), cloudCodeModel(requestcontext.EffectiveUpstreamModel(ctx, decision.Model), prep.Body))
	if err != nil {
		return fmt.Errorf("build cloud code envelope: %w", err)
	}
	method := ":generateContent"
	if stream {
		method = ":streamGenerateContent?alt=sse"
	}
	upstream, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cloudCodeBaseURL+"/v1internal"+method, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build upstream request: %w", err)
	}
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Authorization", "Bearer "+string(creds.APIKey))
	if userAgent := r.Header.Get("User-Agent"); userAgent != "" {
		upstream.Header.Set("User-Agent", userAgent)
	}
	if stream {
		upstream.Header.Set("Accept", "text/event-stream")
	}

	t := timing.TimingFrom(ctx)
	t.StampUpstreamRequest()
	resp, err := c.http.Do(upstream)
	if err != nil {
		return fmt.Errorf("upstream call: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	t.StampUpstreamHeaders()

	if resp.StatusCode >= 400 {
		errBody, totalRead, readErr := httputil.ReadCapped(resp.Body, providers.MaxBufferedErrorBytes)
		if len(errBody) > 0 {
			t.StampUpstreamFirstByte()
		}
		if readErr == nil {
			t.StampUpstreamEOF()
		}
		headers := http.Header{}
		providers.CopyUpstreamHeaders(httputil.HeaderCapture{H: headers}, resp)
		return &providers.UpstreamErrorResponse{Status: resp.StatusCode, Headers: headers, Body: errBody, BodyBytes: totalRead, BodyCapped: totalRead > int64(len(errBody))}
	}

	if !stream {
		return writeCloudCodeNonStreamingResponse(w, resp, t)
	}
	providers.CopyUpstreamHeaders(w, resp)
	w.Header().Del("Content-Length")
	w.WriteHeader(resp.StatusCode)
	return httputil.StreamBody(ctx, cancel, c.idleTimeout(), newCloudCodeResponseUnwrapper(resp.Body), resp.StatusCode, w, t)
}

func writeCloudCodeNonStreamingResponse(w http.ResponseWriter, resp *http.Response, t *timing.Timing) error {
	return writeCloudCodeNonStreamingResponseWithLimit(w, resp, t, requestcontext.MaxRequestBodyBytes)
}

func writeCloudCodeNonStreamingResponseWithLimit(w http.ResponseWriter, resp *http.Response, t *timing.Timing, maxBytes int64) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return fmt.Errorf("read cloud code response: %w", err)
	}
	if len(raw) > 0 {
		t.StampUpstreamFirstByte()
	}
	if int64(len(raw)) > maxBytes {
		return fmt.Errorf("cloud code response exceeds %d bytes", maxBytes)
	}
	t.StampUpstreamEOF()
	if !gjson.ValidBytes(raw) {
		return fmt.Errorf("cloud code response is not valid JSON")
	}
	response := gjson.GetBytes(raw, "response")
	if !response.IsObject() {
		return fmt.Errorf("cloud code response missing JSON response object")
	}
	providers.CopyUpstreamHeaders(w, resp)
	w.Header().Del("Content-Length")
	w.WriteHeader(resp.StatusCode)
	_, err = w.Write([]byte(response.Raw))
	return err
}

type cloudCodeResponseUnwrapper struct {
	lines   *bufio.Reader
	pending []byte
	err     error
}

func newCloudCodeResponseUnwrapper(body io.Reader) *cloudCodeResponseUnwrapper {
	return &cloudCodeResponseUnwrapper{lines: bufio.NewReader(body)}
}

func (u *cloudCodeResponseUnwrapper) Read(p []byte) (int, error) {
	for len(u.pending) == 0 {
		if u.err != nil {
			return 0, u.err
		}
		line, err := u.lines.ReadBytes('\n')
		u.err = err
		u.pending = unwrapCloudCodeSSELine(line)
		if u.err != nil && len(u.pending) == 0 {
			return 0, u.err
		}
	}
	n := copy(p, u.pending)
	u.pending = u.pending[n:]
	return n, nil
}

func unwrapCloudCodeSSELine(line []byte) []byte {
	payload, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return line
	}
	trimmed := bytes.TrimRight(payload, "\r\n")
	response := gjson.GetBytes(trimmed, "response")
	if !response.IsObject() {
		return line
	}
	unwrapped := make([]byte, 0, len(line))
	unwrapped = append(unwrapped, "data: "...)
	unwrapped = append(unwrapped, response.Raw...)
	return append(unwrapped, payload[len(trimmed):]...)
}
