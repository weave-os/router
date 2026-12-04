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

func StripCollaborationEncryptionMarkers(body []byte) ([]byte, bool, error) {
	var markers []string
	collectCollaborationMarkers(gjson.GetBytes(body, "tools"), "", "tools", 0, &markers)
	for index, item := range gjson.GetBytes(body, "input").Array() {
		if item.Get("type").Str == "additional_tools" {
			collectCollaborationMarkers(item.Get("tools"), "", "input."+strconv.Itoa(index)+".tools", 0, &markers)
		}
	}
	if len(markers) == 0 || len(markers) > maxCollaborationMarkerStrips {
		return body, false, nil
	}
	out := body
	for _, marker := range markers {
		stripped, err := sjson.DeleteBytes(out, marker)
		if err != nil {
			return nil, false, fmt.Errorf("strip %s: %w", marker, err)
		}
		out = stripped
	}
	return out, true, nil
}

func collectCollaborationMarkers(tools gjson.Result, namespace, path string, depth int, markers *[]string) {
	for index, tool := range tools.Array() {
		if len(*markers) > maxCollaborationMarkerStrips {
			return
		}
		toolPath := path + "." + strconv.Itoa(index)
		switch tool.Get("type").Str {
		case "namespace":
			if depth < maxCollaborationNamespaceDepth {
				collectCollaborationMarkers(tool.Get("tools"), tool.Get("name").Str, toolPath+".tools", depth+1, markers)
			}
		case "function":
			collectParameterMarkers(tool, namespace, toolPath, markers)
		}
	}
}

func collectParameterMarkers(tool gjson.Result, namespace, path string, markers *[]string) {
	if namespace != collaborationToolNamespace {
		return
	}
	if _, ok := plaintextCollaborationTools[tool.Get("name").Str]; !ok {
		return
	}
	tool.Get("parameters.properties").ForEach(func(name, property gjson.Result) bool {
		if property.Get("encrypted").Exists() {
			*markers = append(*markers, path+".parameters.properties."+gjson.Escape(name.Str)+".encrypted")
		}
		return len(*markers) <= maxCollaborationMarkerStrips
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
