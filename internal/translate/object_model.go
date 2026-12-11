package translate

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"

	"github.com/tidwall/gjson"
)

type modelMember struct {
	key        string
	keyRaw     []byte
	value      []byte
	keyStart   int
	valueStart int
	valueEnd   int
	deleted    bool
}

type objectModel struct {
	obj     []byte
	open    int
	close   int
	orig    []*modelMember
	appends []*modelMember
	byKey   map[string]*modelMember
}

var errObjectModelNotObject = errors.New("object model requires a JSON object")

func newObjectModel(obj []byte) (*objectModel, error) {
	open := skipJSONSpace(obj, 0)
	if open >= len(obj) || obj[open] != '{' {
		return nil, errObjectModelNotObject
	}
	close := len(obj) - 1
	for close > open && isJSONSpace(obj[close]) {
		close--
	}
	if obj[close] != '}' {
		return nil, errObjectModelNotObject
	}
	model := &objectModel{obj: obj, open: open, close: close, byKey: map[string]*modelMember{}}
	if !forEachRawMember(obj, model.collectMember) {
		return nil, errObjectModelNotObject
	}
	return model, nil
}

func (m *objectModel) collectMember(keyStart, keyEnd, valueStart, valueEnd int) bool {
	member := &modelMember{
		key:        gjson.ParseBytes(m.obj[keyStart:keyEnd]).String(),
		keyStart:   keyStart,
		valueStart: valueStart,
		valueEnd:   valueEnd,
		value:      m.obj[valueStart:valueEnd],
	}
	m.orig = append(m.orig, member)
	if _, exists := m.byKey[member.key]; !exists {
		m.byKey[member.key] = member
	}
	return true
}

func forEachRawMember(obj []byte, visit func(keyStart, keyEnd, valueStart, valueEnd int) bool) bool {
	i := skipJSONSpace(obj, 0)
	if i >= len(obj) || obj[i] != '{' {
		return false
	}
	i++
	for {
		i = skipJSONSpace(obj, i)
		if i >= len(obj) {
			return false
		}
		if obj[i] == '}' {
			return true
		}
		if obj[i] != '"' {
			return false
		}
		keyStart := i
		keyEnd, ok := scanJSONStringEnd(obj, i)
		if !ok {
			return false
		}
		i = skipJSONSpace(obj, keyEnd)
		if i >= len(obj) || obj[i] != ':' {
			return false
		}
		i = skipJSONSpace(obj, i+1)
		valueStart := i
		valueEnd, ok := scanJSONValueEnd(obj, i)
		if !ok {
			return false
		}
		if !visit(keyStart, keyEnd, valueStart, valueEnd) {
			return true
		}
		i = skipJSONSpace(obj, valueEnd)
		if i < len(obj) && obj[i] == ',' {
			i++
			continue
		}
		return true
	}
}

func skipJSONSpace(b []byte, i int) int {
	for i < len(b) && isJSONSpace(b[i]) {
		i++
	}
	return i
}

func scanJSONStringEnd(b []byte, i int) (int, bool) {
	for j := i + 1; j < len(b); {
		quote := j + bytes.IndexByte(b[j:], '"')
		if quote < j {
			return 0, false
		}
		backslashes := 0
		for k := quote - 1; k > i && b[k] == '\\'; k-- {
			backslashes++
		}
		if backslashes%2 == 0 {
			return quote + 1, true
		}
		j = quote + 1
	}
	return 0, false
}

func scanJSONValueEnd(b []byte, i int) (int, bool) {
	if i >= len(b) {
		return 0, false
	}
	switch b[i] {
	case '{':
		return scanJSONContainerEnd(b, i, '{', '}')
	case '[':
		return scanJSONContainerEnd(b, i, '[', ']')
	case '"':
		return scanJSONStringEnd(b, i)
	default:
		return scanJSONScalarEnd(b, i)
	}
}

func scanJSONContainerEnd(b []byte, i int, open, close byte) (int, bool) {
	depth := 0
	for ; i < len(b); i++ {
		switch b[i] {
		case '"':
			end, ok := scanJSONStringEnd(b, i)
			if !ok {
				return 0, false
			}
			i = end - 1
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return 0, false
}

func scanJSONScalarEnd(b []byte, i int) (int, bool) {
	start := i
	for i < len(b) && b[i] != ',' && b[i] != '}' && b[i] != ']' && !isJSONSpace(b[i]) {
		i++
	}
	if i == start {
		return 0, false
	}
	return i, true
}

func rawIsArray(raw []byte) bool {
	return len(raw) > 0 && raw[0] == '['
}

func rawIsNonEmptyArray(raw []byte) bool {
	if !rawIsArray(raw) {
		return false
	}
	found := false
	forEachRawArrayElement(raw, func([]byte) bool {
		found = true
		return false
	})
	return found
}

func rawTopLevelTools(body []byte) []byte {
	value, _ := rawMemberValueSpan(body, "tools")
	return value
}

func rawMemberValueSpan(objRaw []byte, key string) ([]byte, bool) {
	var value []byte
	found := false
	forEachRawMember(objRaw, func(keyStart, keyEnd, valueStart, valueEnd int) bool {
		if gjson.ParseBytes(objRaw[keyStart:keyEnd]).String() == key {
			value = objRaw[valueStart:valueEnd]
			found = true
			return false
		}
		return true
	})
	return value, found
}

func rawBlockString(block []byte, key string) string {
	value, ok := rawMemberValueSpan(block, key)
	if !ok {
		return ""
	}
	return gjson.ParseBytes(value).String()
}

func rawBlockIsThinking(block []byte) bool {
	blockType := rawBlockString(block, "type")
	return blockType == "thinking" || blockType == "redacted_thinking"
}

func rawBlockIsUnsignedThinking(block []byte) bool {
	return rawBlockString(block, "type") == "thinking" && rawBlockString(block, "signature") == ""
}

func rawBlockIsForeignSignedThinking(block []byte) bool {
	if rawBlockString(block, "type") != "thinking" {
		return false
	}
	_, ok := decodeOpenAIReasoningSignature(rawBlockString(block, "signature"))
	return ok
}

func rawBlockHasThoughtSignature(block []byte) bool {
	_, ok := rawMemberValueSpan(block, "thought_signature")
	return ok
}

func rawBlockNeedsToolUseIDSanitize(block []byte) bool {
	switch rawBlockString(block, "type") {
	case "tool_use":
		id := rawBlockString(block, "id")
		return anthropicRequestToolUseID(id) != id
	case "tool_result":
		id := rawBlockString(block, "tool_use_id")
		return anthropicRequestToolUseID(id) != id
	default:
		return false
	}
}

func forEachRawArrayElement(arrayRaw []byte, visit func(element []byte) bool) {
	if !rawIsArray(arrayRaw) {
		return
	}
	i := skipJSONSpace(arrayRaw, 1)
	for {
		if i >= len(arrayRaw) || arrayRaw[i] == ']' {
			return
		}
		end, ok := scanJSONValueEnd(arrayRaw, i)
		if !ok {
			return
		}
		if !visit(arrayRaw[i:end]) {
			return
		}
		i = skipJSONSpace(arrayRaw, end)
		if i < len(arrayRaw) && arrayRaw[i] == ',' {
			i = skipJSONSpace(arrayRaw, i+1)
			continue
		}
		return
	}
}

func (m *objectModel) entry(key string) *modelMember {
	member, ok := m.byKey[key]
	if !ok || member.deleted {
		return nil
	}
	return member
}

func (m *objectModel) raw(key string) []byte {
	member := m.entry(key)
	if member == nil {
		return nil
	}
	return member.value
}

func (m *objectModel) has(key string) bool {
	return m.entry(key) != nil
}

func (m *objectModel) hasNonEmptyArray(key string) bool {
	return rawIsNonEmptyArray(m.raw(key))
}

func (m *objectModel) get(key string) gjson.Result {
	member := m.entry(key)
	if member == nil {
		return gjson.Result{}
	}
	return gjson.ParseBytes(member.value)
}

func (m *objectModel) setRaw(key string, raw []byte) {
	if member := m.entry(key); member != nil {
		member.value = raw
		return
	}
	member := &modelMember{key: key, keyRaw: jsonKeyRaw(key), value: raw}
	m.appends = append(m.appends, member)
	m.byKey[key] = member
}

func (m *objectModel) setString(key, value string) {
	m.setRaw(key, jsonStringRaw(value))
}

func (m *objectModel) setInt(key string, value int64) {
	m.setRaw(key, []byte(strconv.FormatInt(value, 10)))
}

func (m *objectModel) delete(key string) {
	member := m.byKey[key]
	if member == nil {
		return
	}
	member.deleted = true
	delete(m.byKey, key)
}

func (m *objectModel) setNested(parent, child string, raw []byte) error {
	member := m.entry(parent)
	if member == nil {
		m.setRaw(parent, singleObjectRaw(child, raw))
		return nil
	}
	if gjson.ParseBytes(member.value).IsArray() {
		return fmt.Errorf("cannot set array element for non-numeric key '%s'", child)
	}
	member.value = nestedEdit(member.value, child, raw, false)
	return nil
}

func (m *objectModel) deleteNested(parent, child string) {
	member := m.entry(parent)
	if member == nil {
		return
	}
	member.value = nestedEdit(member.value, child, nil, true)
}

func (m *objectModel) nestedExists(parent, child string) bool {
	member := m.entry(parent)
	if member == nil {
		return false
	}
	sub, err := newObjectModel(member.value)
	if err != nil {
		return false
	}
	return sub.entry(child) != nil
}

func (m *objectModel) hasMembers(key string) bool {
	member := m.entry(key)
	if member == nil {
		return false
	}
	sub, err := newObjectModel(member.value)
	if err != nil {
		return false
	}
	return len(sub.orig) > 0
}

func (m *objectModel) emit() []byte {
	out := make([]byte, 0, len(m.obj)+64)
	appendsExist := m.hasAppends()
	if appendsExist {
		out = append(out, m.obj[m.open])
	} else {
		out = append(out, m.obj[:m.open+1]...)
	}
	cur := m.open + 1
	survivors := 0
	for _, member := range m.orig {
		if member.deleted {
			cutStart, cutEnd := m.deleteRange(member, survivors == 0, appendsExist)
			if cutStart < cur {
				cutStart = cur
			}
			out = append(out, m.obj[cur:cutStart]...)
			cur = cutEnd
			continue
		}
		survivors++
		out = append(out, m.obj[cur:member.valueStart]...)
		out = append(out, member.value...)
		cur = member.valueEnd
	}
	out = append(out, m.obj[cur:m.close]...)
	appended := 0
	for _, member := range m.appends {
		if member.deleted {
			continue
		}
		if appended > 0 || survivors > 0 {
			out = append(out, ',')
		}
		out = append(out, member.keyRaw...)
		out = append(out, ':')
		out = append(out, member.value...)
		appended++
	}
	if appendsExist {
		out = append(out, m.obj[m.close])
	} else {
		out = append(out, m.obj[m.close:]...)
	}
	return out
}

func (m *objectModel) hasAppends() bool {
	for _, member := range m.appends {
		if !member.deleted {
			return true
		}
	}
	return false
}

func (m *objectModel) deleteRange(member *modelMember, leading, appendFollows bool) (int, int) {
	if leading {
		start := m.open + 1
		if comma := m.commaAfter(member); comma >= 0 {
			return start, comma + 1
		}
		if appendFollows {
			return start, m.close
		}
		return start, member.valueEnd
	}
	if comma := m.commaBefore(member); comma >= 0 {
		return comma, member.valueEnd
	}
	return member.keyStart, member.valueEnd
}

func (m *objectModel) commaBefore(member *modelMember) int {
	for i := member.keyStart - 1; i >= 0; i-- {
		if isJSONSpace(m.obj[i]) {
			continue
		}
		if m.obj[i] == ',' {
			return i
		}
		return -1
	}
	return -1
}

func (m *objectModel) commaAfter(member *modelMember) int {
	for i := member.valueEnd; i < len(m.obj); i++ {
		if isJSONSpace(m.obj[i]) {
			continue
		}
		if m.obj[i] == ',' {
			return i
		}
		return -1
	}
	return -1
}

func nestedEdit(obj []byte, child string, raw []byte, del bool) []byte {
	parsed := gjson.ParseBytes(obj)
	if !parsed.IsObject() {
		if del || parsed.IsArray() {
			return obj
		}
		return singleObjectRaw(child, raw)
	}
	sub, err := newObjectModel(obj)
	if err != nil {
		if del {
			return obj
		}
		return singleObjectRaw(child, raw)
	}
	if del {
		sub.delete(child)
	} else {
		sub.setRaw(child, raw)
	}
	return sub.emit()
}

func singleObjectRaw(child string, raw []byte) []byte {
	out := make([]byte, 0, len(child)+len(raw)+4)
	out = append(out, '{')
	out = append(out, jsonKeyRaw(child)...)
	out = append(out, ':')
	out = append(out, raw...)
	out = append(out, '}')
	return out
}

func jsonKeyRaw(key string) []byte {
	encoded, err := encodeJSONStringNoHTMLEscape(key)
	if err != nil {
		return []byte{'"'}
	}
	return encoded
}

func jsonStringRaw(value string) []byte {
	encoded, err := encodeJSONStringNoHTMLEscape(value)
	if err != nil {
		return []byte{'"'}
	}
	return encoded
}

func isJSONSpace(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r':
		return true
	default:
		return false
	}
}
