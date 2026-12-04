package translate

import "sync/atomic"

type estimateStats struct{ textBytes, imageTokens, signatureSavings int }
type estimateCache = atomic.Pointer[estimateStats]

func (e *RequestEnvelope) Clone() *RequestEnvelope {
	if e == nil {
		return nil
	}
	clone := &RequestEnvelope{body: append([]byte(nil), e.body...), format: e.format, threadDiscriminator: e.threadDiscriminator}
	clone.estimates.Store(e.estimates.Load())
	return clone
}

func (e *RequestEnvelope) replaceBody(body []byte) { e.body = body; e.estimates.Store(nil) }

func (e *RequestEnvelope) tokenStats() *estimateStats {
	if s := e.estimates.Load(); s != nil {
		return s
	}
	img, count := e.base64ImageStats()
	sig, id := e.routerReasoningTransportBytes()
	s := &estimateStats{textBytes: len(e.body) - img - sig - id, imageTokens: count * imageTokenEstimate}
	if e.format == FormatAnthropic {
		s.signatureSavings = max(0, base64SignatureBytes(e.body)-sig) / contentBytesPerToken
	}
	e.estimates.Store(s)
	return s
}
