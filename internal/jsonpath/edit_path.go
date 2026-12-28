package jsonpath

import (
	"strconv"
	"strings"
)

type editStep struct {
	key    string
	lookup string
	forced bool
}

func (s editStep) appends() bool {
	return s.key == "-1" && !s.forced
}

func (s editStep) arrayIndex() (index int64, numeric bool) {
	if s.forced || !allDigits(s.key) {
		return 0, false
	}
	value, _ := wrappingUint(s.key)
	return int64(value), true
}

func (s editStep) needsTooMuchPadding() bool {
	index, _ := s.arrayIndex()
	return index > largestPadding
}

func splitEditPath(path string) (steps []editStep, simple bool) {
	for more := true; more; {
		var step editStep
		step, path, more, simple = nextEditStep(path)
		if !simple {
			return nil, false
		}
		steps = append(steps, step)
	}
	return steps, true
}

func nextEditStep(path string) (step editStep, rest string, more, simple bool) {
	path, step.forced = strings.CutPrefix(path, ":")
	end := len(path)
	escaped := false
	for i := 0; i < len(path); i++ {
		if strings.IndexByte("|#@*?", path[i]) >= 0 {
			return editStep{}, "", false, false
		}
		if path[i] == '\\' {
			escaped = true
			i++
			continue
		}
		if path[i] == '.' {
			end, rest, more = i, path[i+1:], true
			break
		}
	}
	step.key, step.lookup = path[:end], path[:end]
	if escaped {
		step.key = withoutEscapes(step.key)
	}
	return step, rest, more, true
}

func withoutEscapes(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' {
			i++
			if i == len(text) {
				break
			}
		}
		out.WriteByte(text[i])
	}
	return out.String()
}

func planDelete(document, path string) (edit, error) {
	if path == "" {
		return edit{}, errEmptyPath
	}
	steps, simple := splitEditPath(path)
	if !simple {
		return edit{}, errComplexDelete
	}
	value, offset, parentEnd := document, 0, 0
	for _, step := range steps {
		parentEnd = offset + len(value)
		found := findForDelete(value, step)
		if found.Index == 0 {
			return edit{}, errNothingDeleted
		}
		offset += found.Index
		value = found.Raw
	}
	start, first := deletionStart(document, offset)
	end := offset + len(value)
	if first {
		end = afterComma(document[:parentEnd], end)
	}
	return edit{before: document[:start], after: document[end:]}, nil
}

func findForDelete(parent string, step editStep) Result {
	if step.appends() {
		if count := Get(parent, "#").Int(); count > 0 {
			return Get(parent, strconv.FormatInt(count-1, 10))
		}
	}
	return Get(parent, step.lookup)
}

func afterComma(document string, end int) int {
	next := end
	for next < len(document) && document[next] <= ' ' {
		next++
	}
	if next < len(document) && document[next] == ',' {
		return next + 1
	}
	return end
}

func deletionStart(document string, valueStart int) (start int, first bool) {
	for i := valueStart - 1; i >= 0; i-- {
		switch document[i] {
		case '[':
			return valueStart, true
		case ',':
			return i, false
		case ':':
			return memberStart(document, i, valueStart)
		}
	}
	return valueStart, false
}

func memberStart(document string, colon, valueStart int) (start int, first bool) {
	closing := strings.LastIndexByte(document[:colon], '"')
	for i := beforeKey(document, closing-1); i >= 0; i-- {
		switch document[i] {
		case '{':
			return i + 1, true
		case ',':
			return i, false
		}
	}
	return valueStart, false
}

func beforeKey(document string, i int) int {
	for ; i >= 0; i-- {
		if document[i] != '"' {
			continue
		}
		if i == 0 || document[i-1] != '\\' {
			return i - 1
		}
		i -= 2
	}
	return -1
}
