package google

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"weave-os/router/internal/jsonpath"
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
	level := strings.ToLower(jsonpath.GetBytes(geminiBody, "generationConfig.thinkingConfig.thinkingLevel").String())
	if level == "" {
		level = "high"
	}
	return model + "-" + level
}

func cloudCodeEnvelope(geminiBody []byte, project, model string) ([]byte, error) {
	envelope, err := jsonpath.SetBytes([]byte(`{"requestType":"agent"}`), "project", project)
	if err != nil {
		return nil, err
	}
	if envelope, err = jsonpath.SetBytes(envelope, "model", model); err != nil {
		return nil, err
	}
	return jsonpath.SetRawBytes(envelope, "request", geminiBody)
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

	attempt := timing.BeginUpstream(ctx)
	defer attempt.End()
	resp, err := c.http.Do(upstream)
	if err != nil {
		return fmt.Errorf("upstream call: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	attempt.StampUpstreamHeaders()

	if resp.StatusCode >= 400 {
		errBody, totalRead, readErr := httputil.ReadCappedIdle(ctx, cancel, resp.Body, providers.MaxBufferedErrorBytes, c.idleTimeout())
		if len(errBody) > 0 {
			attempt.StampUpstreamFirstByte()
		}
		if readErr == nil {
			attempt.StampUpstreamEOF()
		}
		headers := http.Header{}
		providers.CopyUpstreamHeaders(httputil.HeaderCapture{H: headers}, resp)
		return &providers.UpstreamErrorResponse{Status: resp.StatusCode, Headers: headers, Body: errBody, BodyBytes: totalRead, BodyCapped: totalRead > int64(len(errBody))}
	}

	providers.CopyUpstreamHeaders(w, resp)
	w.Header().Del("Content-Length")
	w.WriteHeader(resp.StatusCode)
	if !stream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, requestcontext.MaxRequestBodyBytes))
		if err != nil {
			return fmt.Errorf("read cloud code response: %w", err)
		}
		attempt.StampUpstreamFirstByte()
		attempt.StampUpstreamEOF()
		_, err = w.Write([]byte(jsonpath.GetBytes(raw, "response").Raw))
		return err
	}
	return httputil.StreamBody(ctx, cancel, c.idleTimeout(), httputil.ObserveOutput(newCloudCodeResponseUnwrapper(resp.Body), attempt, resp.Header, providers.FamilyGemini, prep.Endpoint), resp.StatusCode, w, attempt.Timing)
}

type cloudCodeResponseUnwrapper struct {
	lines   *bufio.Reader
	pending []byte
}

func newCloudCodeResponseUnwrapper(body io.Reader) *cloudCodeResponseUnwrapper {
	return &cloudCodeResponseUnwrapper{lines: bufio.NewReader(body)}
}

func (u *cloudCodeResponseUnwrapper) Read(p []byte) (int, error) {
	for len(u.pending) == 0 {
		line, err := u.lines.ReadBytes('\n')
		u.pending = unwrapCloudCodeSSELine(line)
		if err != nil && len(u.pending) == 0 {
			return 0, err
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
	response := jsonpath.GetBytes(trimmed, "response")
	if !response.IsObject() {
		return line
	}
	unwrapped := make([]byte, 0, len(line))
	unwrapped = append(unwrapped, "data: "...)
	unwrapped = append(unwrapped, response.Raw...)
	return append(unwrapped, payload[len(trimmed):]...)
}
