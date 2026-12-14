package translate

type anthropicSystemOnlyContentBlock string

const (
	anthropicSystemOnlyContentToolAddition anthropicSystemOnlyContentBlock = "tool_addition"
	anthropicSystemOnlyContentToolRemoval  anthropicSystemOnlyContentBlock = "tool_removal"
)

func isAnthropicSystemOnlyContentBlock(blockType string) bool {
	switch anthropicSystemOnlyContentBlock(blockType) {
	case anthropicSystemOnlyContentToolAddition, anthropicSystemOnlyContentToolRemoval:
		return true
	default:
		return false
	}
}
