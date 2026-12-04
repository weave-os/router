package translate

import (
	"bytes"
	"fmt"
	"strconv"

	"weave-os/router/internal/sse"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const collaborationToolNamespace = "collaboration"

const (
	maxCollaborationNamespaceDepth = 2
	maxCollaborationMarkerStrips   = 8
)

var plaintextCollaborationTools = map[string]struct{}{
	"spawn_agent":   {},
	"send_message":  {},
	"followup_task": {},
}

type collaborationMarkers struct {
	paths      []string
	incomplete bool
}

func StripCollaborationEncryptionMarkers(body []byte) ([]byte, bool, error) {
	var markers collaborationMarkers
	markers.collect(gjson.GetBytes(body, "tools"), "", "tools", 0)
	for index, item := range gjson.GetBytes(body, "input").Array() {
		if item.Get("type").Str == "additional_tools" {
			markers.collect(item.Get("tools"), "", "input."+strconv.Itoa(index)+".tools", 0)
		}
	}
	if len(markers.paths) == 0 || markers.incomplete {
		return body, false, nil
	}
	out := body
	for _, marker := range markers.paths {
		stripped, err := sjson.DeleteBytes(out, marker)
		if err != nil {
			return nil, false, fmt.Errorf("strip %s: %w", marker, err)
		}
		out = stripped
	}
	return out, true, nil
}

func (m *collaborationMarkers) collect(tools gjson.Result, namespace, path string, depth int) {
	for index, tool := range tools.Array() {
		if m.incomplete {
			return
		}
		toolPath := path + "." + strconv.Itoa(index)
		switch tool.Get("type").Str {
		case "namespace":
			if depth >= maxCollaborationNamespaceDepth {
				m.incomplete = true
				return
			}
			m.collect(tool.Get("tools"), tool.Get("name").Str, toolPath+".tools", depth+1)
		case "function":
			m.collectParameters(tool, namespace, toolPath)
		}
	}
}

func (m *collaborationMarkers) collectParameters(tool gjson.Result, namespace, path string) {
	if namespace != collaborationToolNamespace {
		return
	}
	if _, ok := plaintextCollaborationTools[tool.Get("name").Str]; !ok {
		return
	}
	tool.Get("parameters.properties").ForEach(func(name, property gjson.Result) bool {
		if property.Get("encrypted").Exists() {
			m.paths = append(m.paths, path+".parameters.properties."+gjson.Escape(name.Str)+".encrypted")
			m.incomplete = len(m.paths) > maxCollaborationMarkerStrips
		}
		return !m.incomplete
	})
}

func markPlaintextCollaborationCalls(data []byte, paths ...string) ([]byte, bool, error) {
	changed := false
	for _, path := range paths {
		value := gjson.GetBytes(data, path)
		items, itemPaths := []gjson.Result{value}, []string{path}
		if value.IsArray() {
			items, itemPaths = value.Array(), nil
			for index := range items {
				itemPaths = append(itemPaths, path+"."+strconv.Itoa(index))
			}
		}
		for index, item := range items {
			if !isPlaintextCollaborationCall(item) {
				continue
			}
			marked, err := sjson.SetRawBytes(data, itemPaths[index]+".encrypted_function_args", []byte("[]"))
			if err != nil {
				return nil, false, fmt.Errorf("mark plaintext collaboration call %s: %w", itemPaths[index], err)
			}
			data, changed = marked, true
		}
	}
	return data, changed, nil
}

func isPlaintextCollaborationCall(item gjson.Result) bool {
	if item.Get("type").Str != "function_call" || item.Get("namespace").Str != collaborationToolNamespace {
		return false
	}
	if _, ok := plaintextCollaborationTools[item.Get("name").Str]; !ok {
		return false
	}
	encryptedArgs := item.Get("encrypted_function_args")
	return !encryptedArgs.Exists() || encryptedArgs.Type == gjson.Null
}

func (t *ResponsesWriter) DeliverCollaborationAsPlaintext(enabled bool) {
	t.plaintextCollaboration = enabled
}

func (t *ResponsesWriter) markBufferedCollaborationCalls(body []byte) ([]byte, error) {
	if !t.plaintextCollaboration {
		return body, nil
	}
	marked, _, err := markPlaintextCollaborationCalls(body, "output")
	return marked, err
}

func (t *ResponsesWriter) writeCollaborationMarkedNativeEvent(event, delimiter []byte) error {
	if !t.plaintextCollaboration {
		return t.writeNativeResponsesEvent(event, delimiter)
	}
	_, data := sse.ParseEvent(event)
	marked, changed, err := markPlaintextCollaborationCalls(data, "item", "response.output")
	if err != nil {
		return err
	}
	if changed {
		event = replaceSSEEventData(event, data, marked)
	}
	return t.writeNativeResponsesEvent(event, delimiter)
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
