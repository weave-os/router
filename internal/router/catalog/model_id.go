package catalog

const ModelGPT6Luna = "gpt-6-luna"

const ModelMiMoV26Flash = "xiaomi/mimo-v2.6-flash"

const ModelMiMoV26Pro = "xiaomi/mimo-v2.6-pro"

const ModelMuseSparkOpen = "meta/muse-spark-open"

const ModelMuseEmber = "muse-ember-1.0"

const ModelMuseWonder = "muse-wonder-1.0"

type ModelID string

const (
	ModelIDClaudeHaiku45      ModelID = "claude-haiku-4-5"
	ModelIDClaudeHaiku55      ModelID = "claude-haiku-5-5"
	ModelIDGPT41Nano          ModelID = "gpt-4.1-nano"
	ModelIDGPT41Mini          ModelID = "gpt-4.1-mini"
	ModelIDClaudeSonnet46     ModelID = "claude-sonnet-4-6"
	ModelIDClaudeOpus47       ModelID = "claude-opus-4-7"
	ModelIDGPT56Luna          ModelID = "gpt-5.6-luna"
	ModelIDClaudeOpus48       ModelID = "claude-opus-4-8"
	ModelIDGPT55              ModelID = "gpt-5.5"
	ModelIDGemini31ProPreview ModelID = "gemini-3.1-pro-preview"
)

func (id ModelID) String() string {
	return string(id)
}
