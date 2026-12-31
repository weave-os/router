package translate

import "weave-os/router/internal/jsonpath"

type byteSpan struct{ start, end int }

type responsesItemRemover struct {
	rw      bodySpanRewriter
	leading []byteSpan
	kept    bool
}

func (r *responsesItemRemover) remove(item jsonpath.Result) {
	span := byteSpan{start: item.Index, end: item.Index + len(item.Raw)}
	if comma, found := precedingComma(r.rw.body, item.Index); found {
		span.start = comma
	}
	if !r.kept {
		r.leading = append(r.leading, span)
		return
	}
	r.cut(span)
}

func (r *responsesItemRemover) keep(item jsonpath.Result) {
	if !r.kept && len(r.leading) > 0 {
		end := item.Index
		if comma, found := precedingComma(r.rw.body, item.Index); found {
			end = comma + 1
		}
		r.cut(byteSpan{start: r.leading[0].start, end: end})
		r.leading = nil
	}
	r.kept = true
}

func (r *responsesItemRemover) finish() []byte {
	for _, span := range r.leading {
		r.cut(span)
	}
	return r.rw.finish()
}

func (r *responsesItemRemover) cut(span byteSpan) {
	r.rw.advanceTo(span.start)
	r.rw.cursor = span.end
}

func precedingComma(body []byte, start int) (index int, found bool) {
	i := start - 1
	for i >= 0 && body[i] <= ' ' {
		i--
	}
	return i, i >= 0 && body[i] == ','
}
