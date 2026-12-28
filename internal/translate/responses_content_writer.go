package translate

import "strings"

type responsesContentWriter struct {
	jw   *jsonWriter
	role string
	open bool
	text []string
}

func (w *responsesContentWriter) addText(text string) {
	if text != "" {
		w.text = append(w.text, text)
	}
}

func (w *responsesContentWriter) start() {
	if w.open {
		return
	}
	w.jw.Obj()
	w.jw.Key("role")
	w.jw.Str(w.role)
	w.jw.Key("content")
	w.jw.Arr()
	w.open = true
}

func (w *responsesContentWriter) writeText(text string) {
	if text == "" {
		return
	}
	w.start()
	partType := "input_text"
	if w.role == "assistant" {
		partType = "output_text"
	}
	w.jw.Obj()
	w.jw.Key("type")
	w.jw.Str(partType)
	w.jw.Key("text")
	w.jw.Str(text)
	w.jw.EndObj()
}

func (w *responsesContentWriter) flushText() {
	w.writeText(strings.Join(w.text, "\n"))
	w.text = w.text[:0]
}

func (w *responsesContentWriter) addMedia(raw string) {
	if raw == "" || w.role == "assistant" {
		return
	}
	w.flushText()
	w.start()
	w.jw.Raw(raw)
}

func (w *responsesContentWriter) close() {
	w.flushText()
	if w.open {
		w.jw.EndArr()
		w.jw.EndObj()
		w.open = false
	}
}
