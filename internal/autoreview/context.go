package autoreview

import (
	"strings"

	"github.com/tidwall/gjson"
)

const (
	dangerousToolUse            = "dangerous_tool_use"
	classifierContextFieldLimit = 16_000
	classifierContextLimit      = 48_000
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

func renderClassifierContext(classifierContext gjson.Result) (string, bool) {
	if !classifierContext.IsObject() {
		return "{}", true
	}
	fields, fits := selectedFields(classifierContext, classifierContextKeys)
	if gitState := classifierContext.Get("git_state"); gitState.IsObject() {
		gitFields, gitFits := selectedFields(gitState, gitStateKeys)
		fields = append(fields, promptJSON("git_state")+":"+joinObject(gitFields))
		fits = fits && gitFits
	}
	rendered := joinObject(fields)
	if !fits || len(rendered) > classifierContextLimit {
		return "", false
	}
	return rendered, true
}

func selectedFields(object gjson.Result, keys []string) ([]string, bool) {
	var fields []string
	fits := true
	for _, key := range keys {
		if value := object.Get(gjson.Escape(key)); value.Exists() {
			compact := compactJSON(value.Raw)
			fits = fits && len(compact) <= classifierContextFieldLimit
			fields = append(fields, promptJSON(key)+":"+compact)
		}
	}
	return fields, fits
}

func joinObject(fields []string) string {
	return "{" + strings.Join(fields, ",") + "}"
}
