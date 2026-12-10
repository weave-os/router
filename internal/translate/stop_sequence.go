package translate

import (
	"bufio"
	"strings"

	"github.com/tidwall/gjson"

	"weave-os/router/internal/sse"
	"weave-os/router/internal/translate/toolcheck"
)

type openAIAnthropicOptions struct {
	toolValidator     *toolcheck.Validator
	thinkTagReasoning bool
	escapeNormalize   bool
	seedToolNames     map[string]string
	stopSequences     []string
	clientInputScale  float64
}

func (e *RequestEnvelope) StopSequences() []string {
	if e == nil {
		return nil
	}
	key := stopSequenceKeyForFormat(e.format)
	if key == "" {
		return nil
	}
	r := gjson.GetBytes(e.body, key)
	if !r.Exists() {
		return nil
	}
	if r.Type == gjson.String {
		return normalizeStopSequences([]string{r.Str})
	}
	if !r.IsArray() {
		return nil
	}
	var raw []string
	r.ForEach(func(_, item gjson.Result) bool {
		if item.Type == gjson.String && item.Str != "" {
			raw = append(raw, item.Str)
		}
		return true
	})
	return normalizeStopSequences(raw)
}

func stopSequenceKeyForFormat(format Format) string {
	switch format {
	case FormatAnthropic:
		return "stop_sequences"
	case FormatOpenAI:
		return "stop"
	default:
		return ""
	}
}

const (
	maxStopSequenceCount = 64
	maxStopSequenceBytes = 1024
)

func normalizeStopSequences(stops []string) []string {
	if len(stops) == 0 {
		return nil
	}
	out := make([]string, 0, min(len(stops), maxStopSequenceCount))
	seen := make(map[string]struct{}, min(len(stops), maxStopSequenceCount))
	for _, s := range stops {
		if s == "" || len(s) > maxStopSequenceBytes {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
		if len(out) >= maxStopSequenceCount {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func matchStopSequence(s string, stops []string) (prefix, matched string, ok bool) {
	if s == "" || len(stops) == 0 {
		return s, "", false
	}
	bestIdx := -1
	bestStop := ""
	for _, stop := range stops {
		if stop == "" {
			continue
		}
		idx := strings.Index(s, stop)
		if idx < 0 {
			continue
		}
		if bestIdx < 0 || idx < bestIdx || (idx == bestIdx && len(stop) < len(bestStop)) {
			bestIdx = idx
			bestStop = stop
		}
	}
	if bestIdx < 0 {
		return s, "", false
	}
	return s[:bestIdx], bestStop, true
}

func writeStopSequenceJSONField(jw *jsonWriter, matched string) {
	jw.Key("stop_sequence")
	if matched != "" {
		jw.Str(matched)
		return
	}
	jw.Null()
}

func writeSSEStopSequenceField(bw *bufio.Writer, matched string) {
	if matched != "" {
		bw.WriteString(",\"stop_sequence\":")
		sse.WriteJSONString(bw, matched)
		bw.WriteString("},\"usage\":")
		return
	}
	bw.WriteString(",\"stop_sequence\":null},\"usage\":")
}

type stopSequenceMatcher struct {
	stops   []string
	maxLen  int
	buf     string
	matched string
}

func newStopSequenceMatcher(stops []string) stopSequenceMatcher {
	norm := normalizeStopSequences(stops)
	maxLen := 0
	for _, s := range norm {
		if len(s) > maxLen {
			maxLen = len(s)
		}
	}
	return stopSequenceMatcher{stops: norm, maxLen: maxLen}
}

func (m *stopSequenceMatcher) Active() bool     { return len(m.stops) > 0 }
func (m *stopSequenceMatcher) Matched() string  { return m.matched }
func (m *stopSequenceMatcher) HasPending() bool { return m.buf != "" }

func (m *stopSequenceMatcher) Feed(chunk string) (emit, matched string, hit bool) {
	if m.matched != "" {
		return "", m.matched, true
	}
	if len(m.stops) == 0 || chunk == "" {
		return chunk, "", false
	}
	m.buf += chunk

	if prefix, stop, ok := matchStopSequence(m.buf, m.stops); ok {
		if earlier := m.earliestPendingPrefix(len(prefix)); earlier >= 0 {
			emit = m.buf[:earlier]
			m.buf = m.buf[earlier:]
			return emit, "", false
		}
		m.matched = stop
		m.buf = ""
		return prefix, stop, true
	}

	keepFrom := m.pendingSuffixStart()
	emit = m.buf[:keepFrom]
	m.buf = m.buf[keepFrom:]
	return emit, "", false
}

func (m *stopSequenceMatcher) Flush() (emit, matched string, hit bool) {
	if m.matched != "" {
		return "", m.matched, true
	}
	if m.buf == "" {
		return "", "", false
	}
	if prefix, stop, ok := matchStopSequence(m.buf, m.stops); ok {
		m.matched = stop
		m.buf = ""
		return prefix, stop, true
	}
	emit = m.buf
	m.buf = ""
	return emit, "", false
}

func (m *stopSequenceMatcher) earliestPendingPrefix(limit int) int {
	return m.firstPendingPrefix(limit)
}

func (m *stopSequenceMatcher) pendingSuffixStart() int {
	if p := m.firstPendingPrefix(len(m.buf)); p >= 0 {
		return p
	}
	return len(m.buf)
}

func (m *stopSequenceMatcher) firstPendingPrefix(limit int) int {
	start := max(0, len(m.buf)-(m.maxLen-1))
	for p := start; p < limit; p++ {
		if m.isStrictPrefix(m.buf[p:]) {
			return p
		}
	}
	return -1
}

func (m *stopSequenceMatcher) isStrictPrefix(tail string) bool {
	for _, stop := range m.stops {
		if len(tail) < len(stop) && strings.HasPrefix(stop, tail) {
			return true
		}
	}
	return false
}
