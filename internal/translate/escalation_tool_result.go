package translate

import (
	"regexp"
	"strconv"

	"weave-os/router/internal/jsonpath"
)

type codexExecTool string

const (
	codexExecCommand codexExecTool = "exec_command"
	codexWriteStdin  codexExecTool = "write_stdin"
)

var codexExecExitHeader = regexp.MustCompile(`^(?:Chunk ID: [^\r\n]+\n)?Wall time: [0-9]+(?:\.[0-9]+)? seconds\nProcess exited with code (-?[0-9]+)\n(?:Original token count: [0-9]+\n)?Output:(?:\n|$)`)

var codexScriptHeader = regexp.MustCompile(`^Script (completed|failed|running with cell ID [0-9]+)\nWall time [0-9]+(?:\.[0-9]+)? seconds\nOutput:(?:\n|$)`)
var codexScriptExitEnvelope = regexp.MustCompile(`^(?:Warning: truncated output \(original token count: [0-9]+\)\nTotal output lines: [0-9]+\n\n)?\{"chunk_id":"[^"\\]*","wall_time_seconds":[0-9.eE+-]+,"exit_code":(-?[0-9]+),`)

func (block EscalationBlock) ToolResultFailed(call EscalationBlock, codexToolResults bool) bool {
	if block.IsError != nil {
		return *block.IsError
	}
	if !codexToolResults || (call.Namespace != "" && call.Namespace != responsesDefaultToolNamespace) {
		return false
	}
	switch codexExecTool(call.Name) {
	case codexCodeExec:
		return codexScriptFailed(block.ContentJSON)
	case codexExecCommand, codexWriteStdin:
	default:
		return false
	}
	output := jsonpath.Parse(block.ContentJSON)
	if output.IsArray() {
		fragments := output.Array()
		if len(fragments) != 1 || escalationWireType(fragments[0].Get("type").String()) != escalationWireInputText {
			return false
		}
		output = fragments[0].Get("text")
	}
	if output.Type != jsonpath.String {
		return false
	}
	header := codexExecExitHeader.FindStringSubmatch(output.String())
	if header == nil {
		return false
	}
	exitCode, err := strconv.ParseInt(header[1], 10, 32)
	return err == nil && exitCode != 0
}

func codexScriptFailed(contentJSON string) bool {
	content := jsonpath.Parse(contentJSON)
	fragments := []jsonpath.Result{content}
	if content.IsArray() {
		fragments = content.Array()
		for index, fragment := range fragments {
			if escalationWireType(fragment.Get("type").String()) != escalationWireInputText {
				return false
			}
			fragments[index] = fragment.Get("text")
		}
	}
	if len(fragments) == 0 || fragments[0].Type != jsonpath.String {
		return false
	}
	header := codexScriptHeader.FindStringSubmatch(fragments[0].String())
	if header == nil {
		return false
	}
	if header[1] == "failed" {
		return true
	}
	for _, fragment := range fragments[1:] {
		envelope := codexScriptExitEnvelope.FindStringSubmatch(fragment.String())
		if envelope == nil {
			continue
		}
		if exitCode, err := strconv.ParseInt(envelope[1], 10, 32); err == nil && exitCode != 0 {
			return true
		}
	}
	return false
}
