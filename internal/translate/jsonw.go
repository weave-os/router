package translate

import (
	"strconv"

	"weave-os/router/internal/sse"
)

type jsonWriter struct {
	buf         []byte
	inlineBuf   [128]byte
	inlineFirst [16]bool
	depth       int
	first       []bool
	afterKey    bool
}

const maxInitialJSONCapacity = 64 << 10

func newJSONWriter() *jsonWriter {
	return newJSONWriterWithCap(0)
}

func newJSONWriterWithCap(capHint int) *jsonWriter {
	capHint = min(capHint, maxInitialJSONCapacity)
	w := &jsonWriter{}
	if capHint > len(w.inlineBuf) {
		w.buf = make([]byte, 0, capHint)
	} else {
		w.buf = w.inlineBuf[:0]
	}
	w.inlineFirst[0] = true
	w.first = w.inlineFirst[:1]
	return w
}

func newJSONObjectWriterWithCap(capHint int) *jsonWriter {
	w := newJSONWriterWithCap(capHint)
	w.Obj()
	return w
}

func (w *jsonWriter) sep() {
	if w.afterKey {
		w.afterKey = false
		return
	}
	if w.first[w.depth] {
		w.first[w.depth] = false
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
	if w.depth >= len(w.first) {
		w.first = append(w.first, true)
	} else {
		w.first[w.depth] = true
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

func (w *jsonWriter) Bytes() []byte {
	if len(w.buf) == 0 {
		return nil
	}
	return w.buf
}
