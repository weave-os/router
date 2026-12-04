package catalog

type ModelIDRewrite struct {
	Pattern     string
	Replacement string
}

const (
	ModelIDTrimmedCharacters = " \t\n\v\f\r"
	ModelIDRemovedCharacters = "\u200b"
)

var ModelIDCandidateStages = [][]ModelIDRewrite{
	{},
	{{`^[^/]*/`, ``}},
	{
		{`[ \t\n\v\f\r]*\([^)]*\)$`, ``},
		{`[ \t\n\v\f\r]+`, `-`},
		{`^cursor-`, ``},
		{`^([a-z0-9-]+\.|)anthropic\.`, ``},
		{`-v[0-9]+(:[0-9]+|)$`, ``},
		{`(\[[^\]]*\]|-1m)$`, ``},
	},
	{{`:[a-z-]+$`, ``}},
	{{`-fast$`, ``}},
	{{`(-thinking|)(-(extra-high|xhigh|high|medium|low|max|none)|)(-thinking|)$`, ``}},
	{
		{`(-|@)20[0-9]{6}$`, ``},
		{`-20[0-9]{2}-[0-9]{2}-[0-9]{2}$`, ``},
		{`^(deepseek)-(.*)-0731$`, `${1}-${2}`},
	},
	{
		{`-(codex|review)$`, ``},
		{`-20[0-9]{2}-[0-9]{2}-[0-9]{2}$`, ``},
	},
	{
		{`^(claude-[a-z]+-[0-9]+)\.([0-9]+)$`, `${1}-${2}`},
		{`^claude-([0-9]+)\.([0-9]+)-([a-z]+)$`, `claude-${3}-${1}-${2}`},
		{`^claude-([0-9]+)-([a-z]+)$`, `claude-${2}-${1}`},
	},
}
