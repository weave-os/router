package translate

import (
	"bytes"
	"strconv"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const collaborationToolNamespace = "collaboration"

var plaintextCollaborationTools = map[string]struct{}{
	"spawn_agent":   {},
	"send_message":  {},
	"followup_task": {},
}

func StripCollaborationEncryptionMarkers(body []byte) ([]byte, error) {
	out := body
	for toolIndex, tool := range gjson.GetBytes(body, "tools").Array() {
		if tool.Get("type").Str != "namespace" || tool.Get("name").Str != collaborationToolNamespace {
			continue
		}
		for nestedIndex, nested := range tool.Get("tools").Array() {
			if _, ok := plaintextCollaborationTools[nested.Get("name").Str]; !ok {
				continue
			}
			for name, property := range nested.Get("parameters.properties").Map() {
				if !property.Get("encrypted").Exists() {
					continue
				}
				path := "tools." + strconv.Itoa(toolIndex) + ".tools." + strconv.Itoa(nestedIndex) + ".parameters.properties." + gjsonEscapeKey(name) + ".encrypted"
				stripped, err := sjson.DeleteBytes(out, path)
				if err != nil {
					return nil, err
				}
				out = stripped
			}
		}
	}
	return out, nil
}

func markPlaintextCollaborationCalls(data []byte, paths ...string) ([]byte, bool) {
	changed := false
	for _, path := range paths {
		value := gjson.GetBytes(data, path)
		if value.IsArray() {
			for index, item := range value.Array() {
				data, changed = markPlaintextCollaborationCall(data, path+"."+strconv.Itoa(index), item, changed)
			}
			continue
		}
		data, changed = markPlaintextCollaborationCall(data, path, value, changed)
	}
	return data, changed
}

func markPlaintextCollaborationCall(data []byte, path string, item gjson.Result, changed bool) ([]byte, bool) {
	if item.Get("type").Str != "function_call" || item.Get("namespace").Str != collaborationToolNamespace {
		return data, changed
	}
	if _, ok := plaintextCollaborationTools[item.Get("name").Str]; !ok {
		return data, changed
	}
	if marker := item.Get("encrypted_function_args"); marker.Exists() && marker.Type != gjson.Null {
		return data, changed
	}
	marked, err := sjson.SetRawBytes(data, path+".encrypted_function_args", []byte("[]"))
	if err != nil {
		return data, changed
	}
	return marked, true
}

func gjsonEscapeKey(key string) string {
	escaped := make([]byte, 0, len(key))
	for i := 0; i < len(key); i++ {
		switch key[i] {
		case '.', '*', '?', '|', '#', '@', '\\', '!', '=', '<', '>', '%':
			escaped = append(escaped, '\\')
		}
		escaped = append(escaped, key[i])
	}
	return string(escaped)
}

func markPlaintextCollaborationEvent(event, data []byte) ([]byte, []byte) {
	marked, changed := markPlaintextCollaborationCalls(data, "item", "response.output")
	if !changed {
		return event, data
	}
	return replaceSSEEventData(event, data, marked), marked
}

func replaceSSEEventData(raw, data, rewrittenData []byte) []byte {
	offset := bytes.Index(raw, data)
	if offset < 0 {
		return raw
	}
	rewritten := make([]byte, 0, len(raw))
	rewritten = append(rewritten, raw[:offset]...)
	rewritten = append(rewritten, rewrittenData...)
	rewritten = append(rewritten, raw[offset+len(data):]...)
	return rewritten
}
