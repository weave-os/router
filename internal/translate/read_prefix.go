package translate

import (
	"fmt"
	"regexp"
	"strings"

	"weave-os/router/internal/jsonpath"
)

const claudeCodeReadToolName = "Read"

const nonAnthropicReadLineSeparator = "→"

var readLinePrefix = regexp.MustCompile(`(?m)^( *\d+)\t`)

var readPrefixDescriptionReplacer = strings.NewReplacer(
	"line number + tab", "line number + "+nonAnthropicReadLineSeparator,
	"after that tab", "after that "+nonAnthropicReadLineSeparator,
)

func (e *RequestEnvelope) withUnambiguousReadPrefixes() (*RequestEnvelope, error) {
	if e.format != FormatAnthropic {
		return e, nil
	}
	readIDs := map[string]struct{}{}
	jsonpath.BorrowBytes(e.body, "messages").ForEach(func(_, message jsonpath.Result) bool {
		message.Get("content").ForEach(func(_, block jsonpath.Result) bool {
			if block.Get("type").String() == "tool_use" && block.Get("name").String() == claudeCodeReadToolName {
				readIDs[block.Get("id").String()] = struct{}{}
			}
			return true
		})
		return true
	})
	if len(readIDs) == 0 {
		return e, nil
	}
	needsRewrite := func(block jsonpath.Result) bool {
		if block.Get("type").String() != "tool_result" {
			return false
		}
		if _, read := readIDs[block.Get("tool_use_id").String()]; !read {
			return false
		}
		content := block.Get("content")
		if content.Type == jsonpath.String {
			return readLinePrefix.MatchString(content.String())
		}
		matched := false
		content.ForEach(func(_, part jsonpath.Result) bool {
			matched = part.Get("type").String() == "text" && readLinePrefix.MatchString(part.Get("text").String())
			return !matched
		})
		return matched
	}
	body, err := rewriteMessageBlocks(e.body, needsRewrite, rewriteReadResultPrefixes)
	if err != nil {
		return nil, err
	}
	body, err = rewriteEditToolDescriptions(body)
	if err != nil {
		return nil, err
	}
	return &RequestEnvelope{body: body, format: e.format}, nil
}

func rewriteReadResultPrefixes(blockRaw string) (string, error) {
	separator := "${1}" + nonAnthropicReadLineSeparator
	content := jsonpath.Get(blockRaw, "content")
	if content.Type == jsonpath.String {
		return jsonpath.Set(blockRaw, "content", readLinePrefix.ReplaceAllString(content.String(), separator))
	}
	out := blockRaw
	var err error
	listOnly(content).ForEach(func(index, part jsonpath.Result) bool {
		if part.Get("type").String() != "text" {
			return true
		}
		out, err = jsonpath.Set(out, fmt.Sprintf("content.%d.text", index.Int()), readLinePrefix.ReplaceAllString(part.Get("text").String(), separator))
		return err == nil
	})
	return out, err
}

func rewriteEditToolDescriptions(body []byte) ([]byte, error) {
	var err error
	listOnly(jsonpath.GetBytes(body, "tools")).ForEach(func(index, tool jsonpath.Result) bool {
		name := tool.Get("name").String()
		if name != "Edit" && name != "MultiEdit" {
			return true
		}
		description := tool.Get("description").String()
		if rewritten := readPrefixDescriptionReplacer.Replace(description); rewritten != description {
			body, err = jsonpath.SetBytes(body, fmt.Sprintf("tools.%d.description", index.Int()), rewritten)
		}
		return err == nil
	})
	return body, err
}
