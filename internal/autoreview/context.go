package autoreview

import (
	"strings"

	"github.com/tidwall/gjson"
)

const (
	dangerousToolUse            = "dangerous_tool_use"
	classifierContextFieldLimit = 4_000
	classifierContextLimit      = 12_000
)

var (
	classifierContextKeys = []string{"permission_mode", "platform", "live_cwd", "home_dir", "trusted_directories", "rules", "auto_mode"}
	gitStateKeys          = []string{"cwd", "root", "branch", "default_branch", "visibility"}
)

func requestedReview(safeguards gjson.Result) (gjson.Result, bool) {
	entries := []gjson.Result{safeguards}
	if safeguards.IsArray() {
		entries = safeguards.Array()
	}
	for _, entry := range entries {
		if entry.IsObject() && entry.Get("type").Str == dangerousToolUse {
			return entry, true
		}
	}
	return gjson.Result{}, false
}

func renderClassifierContext(classifierContext gjson.Result) string {
	if !classifierContext.IsObject() {
		return "{}"
	}
	fields := selectedFields(classifierContext, classifierContextKeys)
	if gitState := classifierContext.Get("git_state"); gitState.IsObject() {
		fields = append(fields, promptJSON("git_state")+":"+joinObject(selectedFields(gitState, gitStateKeys)))
	}
	rendered := joinObject(fields)
	if len(rendered) <= classifierContextLimit {
		return rendered
	}
	return promptJSON(clipped(rendered, classifierContextLimit))
}

func selectedFields(object gjson.Result, keys []string) []string {
	var fields []string
	for _, key := range keys {
		if value := object.Get(gjson.Escape(key)); value.Exists() {
			fields = append(fields, promptJSON(key)+":"+boundedJSON(value.Raw))
		}
	}
	return fields
}

func joinObject(fields []string) string {
	return "{" + strings.Join(fields, ",") + "}"
}

func boundedJSON(raw string) string {
	compact := compactJSON(raw)
	if len(compact) <= classifierContextFieldLimit {
		return compact
	}
	return promptJSON(clipped(compact, classifierContextFieldLimit))
}
