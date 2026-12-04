package translate

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	geminiSignatureCarrierIDPrefix      = "rs_gsig"
	geminiSignatureCarrierContentPrefix = "weave.gemini_thought_signature.v1:"
)

func geminiSignatureCarrierContent(callID, signature string) string {
	return geminiSignatureCarrierContentPrefix + callID + ":" + base64.RawURLEncoding.EncodeToString([]byte(signature))
}

func geminiSignatureCarrierOutputItem(itemID, content string) map[string]any {
	return map[string]any{"id": itemID, "type": "reasoning", "summary": []any{}, "encrypted_content": content}
}

func parseGeminiSignatureCarrier(item gjson.Result) (callID, signature string, ok bool) {
	if item.Get("type").Str != "reasoning" || !strings.HasPrefix(item.Get("id").Str, geminiSignatureCarrierIDPrefix+"_") {
		return "", "", false
	}
	rest, found := strings.CutPrefix(item.Get("encrypted_content").Str, geminiSignatureCarrierContentPrefix)
	sep := strings.LastIndexByte(rest, ':')
	if !found || sep <= 0 {
		return "", "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(rest[sep+1:])
	if err != nil || len(decoded) == 0 {
		return "", "", false
	}
	return rest[:sep], string(decoded), true
}

func isGeminiSignatureCarrier(item gjson.Result) bool {
	_, _, ok := parseGeminiSignatureCarrier(item)
	return ok
}

func restoreGeminiSignaturesInResponsesInput(body []byte) ([]byte, error) {
	items := gjson.GetBytes(body, "input").Array()
	signatures := map[string]string{}
	var carriers []int
	for index, item := range items {
		if callID, signature, ok := parseGeminiSignatureCarrier(item); ok {
			signatures[callID] = signature
			carriers = append(carriers, index)
		}
	}
	if len(carriers) == 0 {
		return body, nil
	}
	out := body
	for index, item := range items {
		callID := item.Get("call_id").Str
		signature, signed := signatures[callID]
		if !signed || item.Get("type").Str == "reasoning" {
			continue
		}
		restored, err := sjson.SetBytes(out, "input."+strconv.Itoa(index)+".call_id", embedSignatureInID(callID, signature))
		if err != nil {
			return nil, fmt.Errorf("restore gemini thought signature on input %d: %w", index, err)
		}
		out = restored
	}
	for i := len(carriers) - 1; i >= 0; i-- {
		stripped, err := sjson.DeleteBytes(out, "input."+strconv.Itoa(carriers[i]))
		if err != nil {
			return nil, fmt.Errorf("strip gemini signature carrier %d: %w", carriers[i], err)
		}
		out = stripped
	}
	return out, nil
}

func (t *ResponsesWriter) emitGeminiSignatureCarrier(externalID, callID string) error {
	_, signature := extractSignatureFromID(externalID)
	if signature == "" {
		return nil
	}
	item := &responsesSummaryItem{itemID: newResponsesID(geminiSignatureCarrierIDPrefix), encryptedContent: geminiSignatureCarrierContent(callID, signature)}
	t.reasoningItems = append(t.reasoningItems, item)
	item.outputIndex = t.nextOutputIndex()
	if err := t.lifecycle.Output(item.outputIndex); err != nil {
		return err
	}
	payload := geminiSignatureCarrierOutputItem(item.itemID, item.encryptedContent)
	if err := t.writeEvent("response.output_item.added", map[string]any{"output_index": item.outputIndex, "item": payload}); err != nil {
		return err
	}
	return t.writeEvent("response.output_item.done", map[string]any{"output_index": item.outputIndex, "item": payload})
}
