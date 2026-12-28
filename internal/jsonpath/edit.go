package jsonpath

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

var (
	errEmptyPath      = errors.New("path cannot be empty")
	errComplexDelete  = errors.New("cannot delete value from a complex path")
	errComplexSet     = errors.New("cannot set value at a complex path")
	errNothingDeleted = errors.New("no change")
	errIndexTooLarge  = errors.New("array index is too large")
)

const largestPadding = 1 << 24

func Set(document, path string, value any) (string, error) {
	text, err := encodeValue(value)
	if err != nil {
		return "", err
	}
	return SetRaw(document, path, text)
}

func SetRaw(document, path, value string) (string, error) {
	change, err := planSet(document, path, value)
	return change.text(document, err)
}

func Delete(document, path string) (string, error) {
	change, err := planDelete(document, path)
	return change.text(document, err)
}

func SetBytes(document []byte, path string, value any) ([]byte, error) {
	text, err := encodeValue(value)
	if err != nil {
		return nil, err
	}
	change, err := planSet(readOnlyString(document), path, text)
	return change.bytes(document, err)
}

func SetRawBytes(document []byte, path string, value []byte) ([]byte, error) {
	change, err := planSet(readOnlyString(document), path, readOnlyString(value))
	return change.bytes(document, err)
}

func DeleteBytes(document []byte, path string) ([]byte, error) {
	change, err := planDelete(readOnlyString(document), path)
	return change.bytes(document, err)
}

func encodeValue(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return quoteForEdit(v), nil
	case []byte:
		return quoteForEdit(readOnlyString(v)), nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 64), nil
	default:
		encoded, err := json.Marshal(value)
		return readOnlyString(encoded), err
	}
}

type edit struct {
	before string
	middle string
	after  string
}

func (e edit) text(document string, err error) (string, error) {
	if errors.Is(err, errNothingDeleted) {
		return document, nil
	}
	if err != nil {
		return document, err
	}
	return e.before + e.middle + e.after, nil
}

func (e edit) bytes(document []byte, err error) ([]byte, error) {
	if errors.Is(err, errNothingDeleted) {
		return document, nil
	}
	if err != nil {
		return append([]byte{}, document...), err
	}
	edited := make([]byte, 0, len(e.before)+len(e.middle)+len(e.after))
	edited = append(edited, e.before...)
	edited = append(edited, e.middle...)
	return append(edited, e.after...), nil
}

func planSet(document, path, value string) (edit, error) {
	if path == "" {
		return edit{}, errEmptyPath
	}
	steps, simple := splitEditPath(path)
	if !simple {
		return edit{}, errComplexSet
	}
	parent, offset, remaining := document, 0, steps
	for {
		found := Get(parent, remaining[0].lookup)
		if found.Index == 0 {
			break
		}
		offset += found.Index
		if len(remaining) == 1 {
			return edit{before: document[:offset], middle: value, after: document[offset+len(found.Raw):]}, nil
		}
		parent, remaining = found.Raw, remaining[1:]
	}
	change, err := planInsert(parent, remaining, value)
	if err != nil {
		return edit{}, err
	}
	if offset > 0 {
		change.before = document[:offset+len(change.before)]
	}
	change.after = document[offset+len(parent):]
	return change, nil
}

func planInsert(parent string, steps []editStep, value string) (edit, error) {
	index, numeric := steps[0].arrayIndex()
	container := Parse(parent)
	if slices.ContainsFunc(steps[1:], editStep.needsTooMuchPadding) {
		return edit{}, errIndexTooLarge
	}
	if container.Type != JSON {
		if steps[0].needsTooMuchPadding() {
			return edit{}, errIndexTooLarge
		}
		if numeric {
			return edit{middle: "[" + strings.Repeat("null,", max(index, 0)) + newMember(true, steps, value) + "]"}, nil
		}
		return edit{middle: "{" + newMember(false, steps, value) + "}"}, nil
	}
	separator := ""
	if hasMembers(container.Raw) {
		separator = ","
	}
	if container.IsObject() {
		end := max(strings.LastIndexByte(container.Raw, '}'), 0)
		return edit{before: container.Raw[:end], middle: separator + newMember(false, steps, value) + "}"}, nil
	}
	if steps[0].appends() {
		open := strings.TrimSuffix(trimSpace(container.Raw), "]")
		return edit{before: open, middle: separator + newMember(true, steps, value) + "]"}, nil
	}
	if !numeric {
		return edit{}, errors.New("cannot set array element for non-numeric key '" + steps[0].key + "'")
	}
	elements := container.Array()
	missing := index - len(elements)
	if missing > largestPadding {
		return edit{}, errIndexTooLarge
	}
	return edit{middle: extendArray(elements, missing, separator) + newMember(true, steps, value) + "]"}, nil
}

func hasMembers(container string) bool {
	i := 1
	for i < len(container) && container[i] <= ' ' {
		i++
	}
	return i < len(container) && container[i] != '}' && container[i] != ']'
}

func extendArray(elements []Result, missing int, separator string) string {
	var out strings.Builder
	out.WriteByte('[')
	for i, element := range elements {
		if i > 0 {
			out.WriteByte(',')
		}
		out.WriteString(element.Raw)
	}
	missing = max(missing, 0)
	if len(elements) == 0 {
		out.WriteString(strings.Repeat("null,", missing))
	} else {
		out.WriteString(strings.Repeat(",null", missing))
		out.WriteString(separator)
	}
	return out.String()
}

func newMember(inArray bool, steps []editStep, value string) string {
	var out, closers strings.Builder
	for i, step := range steps {
		if !inArray {
			out.WriteString(quoteForEdit(step.key))
			out.WriteByte(':')
		}
		if i+1 == len(steps) {
			break
		}
		index, numeric := steps[i+1].arrayIndex()
		inArray = numeric || steps[i+1].appends()
		if inArray {
			out.WriteByte('[')
			out.WriteString(strings.Repeat("null,", max(index, 0)))
			closers.WriteByte(']')
		} else {
			out.WriteByte('{')
			closers.WriteByte('}')
		}
	}
	out.WriteString(value)
	closing := []byte(closers.String())
	slices.Reverse(closing)
	out.Write(closing)
	return out.String()
}
