package translate

import (
	"slices"
	"strconv"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/sse"
)

const (
	defaultJSONWriterCap    = 256
	maxJSONWriterInitialCap = 256 << 10
)

type jsonWriter struct {
	buf           []byte
	depth         int
	firstMask     uint64
	firstOverflow []bool
	afterKey      bool
}

func newJSONWriter() *jsonWriter {
	return newJSONWriterCap(defaultJSONWriterCap)
}

func newJSONWriterCap(capacity int) *jsonWriter {
	if capacity < 0 {
		capacity = 0
	} else if capacity > maxJSONWriterInitialCap {
		capacity = maxJSONWriterInitialCap
	}
	return &jsonWriter{
		buf:       make([]byte, 0, capacity),
		firstMask: 1,
	}
}

func toolResultBlockInitialCap(toolUseID string, content jsonpath.Result) int {
	if content.Type != jsonpath.String {
		return defaultJSONWriterCap
	}
	return len(content.Raw) + len(content.Raw)/2 + len(toolUseID) + 96
}

func (w *jsonWriter) sep() {
	if w.afterKey {
		w.afterKey = false
		return
	}
	if w.depth < 64 {
		bit := uint64(1) << uint(w.depth)
		if w.firstMask&bit != 0 {
			w.firstMask &^= bit
			return
		}
	} else if idx := w.depth - 64; w.firstOverflow[idx] {
		w.firstOverflow[idx] = false
		return
	}
	w.buf = append(w.buf, ',')
}

func (w *jsonWriter) Obj() {
	w.sep()
	w.buf = append(w.buf, '{')
	w.depth++
	w.pushFirst()
}

func (w *jsonWriter) EndObj() {
	w.depth--
	w.buf = append(w.buf, '}')
}

func (w *jsonWriter) pushFirst() {
	if w.depth < 64 {
		w.firstMask |= uint64(1) << uint(w.depth)
		return
	}
	idx := w.depth - 64
	if idx >= len(w.firstOverflow) {
		w.firstOverflow = append(w.firstOverflow, true)
	} else {
		w.firstOverflow[idx] = true
	}
}

func (w *jsonWriter) Arr() {
	w.sep()
	w.buf = append(w.buf, '[')
	w.depth++
	w.pushFirst()
}

func (w *jsonWriter) EndArr() {
	w.depth--
	w.buf = append(w.buf, ']')
}

func (w *jsonWriter) Key(name string) {
	w.sep()
	w.buf = sse.AppendJSONString(w.buf, name)
	w.buf = append(w.buf, ':')
	w.afterKey = true
}

func (w *jsonWriter) Str(s string) {
	w.sep()
	w.buf = sse.AppendJSONString(w.buf, s)
}

func (w *jsonWriter) Int(n int64) {
	w.sep()
	w.buf = strconv.AppendInt(w.buf, n, 10)
}

func (w *jsonWriter) Float(f float64) {
	w.sep()
	w.buf = strconv.AppendFloat(w.buf, f, 'f', -1, 64)
}

func (w *jsonWriter) Bool(b bool) {
	w.sep()
	if b {
		w.buf = append(w.buf, "true"...)
	} else {
		w.buf = append(w.buf, "false"...)
	}
}

func (w *jsonWriter) Null() {
	w.sep()
	w.buf = append(w.buf, "null"...)
}

func (w *jsonWriter) Raw(json string) {
	w.sep()
	w.buf = append(w.buf, json...)
}

func (w *jsonWriter) RawBytes(b []byte) {
	w.sep()
	w.buf = append(w.buf, b...)
}

func (w *jsonWriter) Grow(n int) {
	w.buf = slices.Grow(w.buf, n)
}

func (w *jsonWriter) Bytes() []byte {
	return w.buf
}
