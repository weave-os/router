package translate

import (
	"encoding/base64"
	"fmt"
	"strings"

	"weave-os/router/internal/jsonpath"
)

const maxSignatureRestoreGrowth = 4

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

func parseGeminiSignatureCarrier(item jsonpath.Result) (callID, signature string, ok bool) {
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

func restoreGeminiSignaturesInResponsesInput(body []byte) ([]byte, error) {
	items := jsonpath.BorrowBytes(body, "input").Array()
	signatures := map[string]string{}
	for _, item := range items {
		if callID, signature, ok := parseGeminiSignatureCarrier(item); ok {
			signatures[callID] = signature
		}
	}
	if len(signatures) == 0 {
		return body, nil
	}
	references := map[string]int{}
	for _, item := range items {
		if _, signed := signatures[item.Get("call_id").Str]; signed && item.Get("type").Str != "reasoning" {
			references[item.Get("call_id").Str]++
		}
	}
	growthBudget := maxSignatureRestoreGrowth * len(body)
	for callID, count := range references {
		growth := count * (len(embedSignatureInID(callID, signatures[callID])) - len(callID))
		if growth > growthBudget {
			delete(signatures, callID)
			continue
		}
		growthBudget -= growth
	}
	restored := make([]string, len(items))
	for index, item := range items {
		restored[index] = item.Raw
		callID := item.Get("call_id").Str
		signature, signed := signatures[callID]
		if !signed || item.Get("type").Str == "reasoning" {
			continue
		}
		signedItem, err := jsonpath.Set(item.Raw, "call_id", embedSignatureInID(callID, signature))
		if err != nil {
			return nil, fmt.Errorf("restore gemini thought signature on input %d: %w", index, err)
		}
		restored[index] = signedItem
	}
	out, err := jsonpath.SetRawBytes(body, "input", []byte("["+strings.Join(restored, ",")+"]"))
	if err != nil {
		return nil, fmt.Errorf("restore gemini thought signatures: %w", err)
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

func parseSignedResponsesRequest(original []byte) ([]byte, jsonpath.Result, error) {
	if err := validateResponsesRequest(original); err != nil {
		return nil, jsonpath.Result{}, err
	}
	signed, err := restoreGeminiSignaturesInResponsesInput(original)
	if err != nil {
		return nil, jsonpath.Result{}, err
	}
	return signed, jsonpath.ParseBytes(signed), nil
}
