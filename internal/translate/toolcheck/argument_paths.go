package toolcheck

import (
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func (document *argumentDocument) lookup(path []string) *argumentNode {
	if len(path) == 0 {
		return document.root
	}
	if document.firstSmallEdit() || document.libraryEdits || argumentLibraryPath(path) {
		value := gjson.Get(document.materialize(), argumentMutationPath(path))
		if !value.Exists() {
			return nil
		}
		return parseArgumentNode(value.Raw)
	}
	return document.lookupNode(document.root, path)
}

func (document *argumentDocument) lookupNode(node *argumentNode, path []string) *argumentNode {
	if len(path) == 0 {
		return node
	}
	if !document.expandChildren(node) {
		return nil
	}
	switch node.kind {
	case argumentObject:
		for i := node.firstMember(argumentPathToken(path[0])); i >= 0; i = node.nextMember(i, argumentPathToken(path[0])) {
			if found := document.lookupNode(node.memberNode(i), path[1:]); found != nil {
				return found
			}
		}
	case argumentArray:
		index, ok := argumentArrayIndex(path[0])
		if ok && index < len(node.arrayElements) {
			return document.lookupNode(node.arrayElements[index].value, path[1:])
		}
	case argumentString, argumentNumber, argumentBoolean, argumentNull:
	}
	return nil
}

func argumentArrayIndex(token string) (int, bool) {
	if token == "" {
		return 0, false
	}

	var index uint64
	for i := 0; i < len(token); i++ {
		if token[i] < '0' || token[i] > '9' {
			return 0, false
		}
		index = index*10 + uint64(token[i]-'0')
	}
	position := int(index)
	return position, position >= 0
}

func argumentLibraryPath(path []string) bool {
	if len(path) >= 3 && path[0] == "" && path[1] == "" {
		return true
	}
	for _, token := range path {
		token = strings.TrimPrefix(token, ":")
		if strings.HasPrefix(token, "[") || strings.HasPrefix(token, "{") || strings.HasPrefix(token, "!") || strings.ContainsAny(token, "|\"") {
			return true
		}
	}
	return false
}

func (document *argumentDocument) editsThroughLibrary(path []string) bool {
	if document.libraryEdits {
		return true
	}
	if argumentLibraryPath(path) {
		return document.resolve(path) == nil
	}
	return document.firstSmallEdit()
}

func argumentMutationPath(path []string) string {
	var encoded strings.Builder
	for i, token := range path {
		if i > 0 {
			encoded.WriteByte('.')
		}
		for _, r := range token {
			switch r {
			case '.', '*', '?', '\\', '|', '#', '@', '!', '[', '{':
				encoded.WriteByte('\\')
			}
			encoded.WriteRune(r)
		}
	}
	return encoded.String()
}

func (document *argumentDocument) editPath(location []string) []string {
	if len(location) == 1 && location[0] == "" {
		return nil
	}
	node := document.root
	path := make([]string, len(location))
	for i, name := range location {
		path[i] = name
		if node.kind == argumentObject {
			path[i] = memberToken(name)
		}
		if node = document.child(node, path[i]); node == nil {
			return nil
		}
	}
	return path
}

func (document *argumentDocument) nodeAt(path []string) *argumentNode {
	if path == nil || document.libraryEdits {
		return nil
	}
	node := document.root
	for _, token := range path {
		if node = document.child(node, token); node == nil {
			return nil
		}
	}
	return node
}

func (document *argumentDocument) child(node *argumentNode, token string) *argumentNode {
	if !document.expandChildren(node) {
		return nil
	}
	switch node.kind {
	case argumentObject:
		name := strings.TrimPrefix(token, ":")
		if strings.HasPrefix(token, ":") != needsNamePrefix(name) {
			return nil
		}
		if index := node.firstMember(name); index >= 0 && node.nextMember(index, name) < 0 {
			return node.memberNode(index)
		}
	case argumentArray:
		if index, ok := argumentArrayIndex(token); ok && index < len(node.arrayElements) {
			return node.arrayElements[index].value
		}
	default:
	}
	return nil
}

func needsNamePrefix(name string) bool {
	return name != "" && name[0] <= ':'
}

func memberToken(name string) string {
	if needsNamePrefix(name) {
		return ":" + name
	}
	return name
}

func (document *argumentDocument) resolve(path []string) *argumentNode {
	return document.resolveFrom(document.root, path)
}

func (document *argumentDocument) resolveFrom(current *argumentNode, path []string) *argumentNode {
	for _, token := range path {
		if !document.expandChildren(current) {
			return nil
		}
		switch current.kind {
		case argumentObject:
			index := current.firstMember(mutationKey(token))
			if index < 0 {
				return nil
			}
			current = current.memberNode(index)
		case argumentArray:
			index, ok := argumentArrayIndex(mutationKey(token))
			if !ok || index >= len(current.arrayElements) {
				return nil
			}
			current = current.arrayElements[index].value
		default:
			return nil
		}
	}
	return current
}

func (document *argumentDocument) mutationParent(path []string) (*argumentNode, string) {
	parent := document.resolve(path[:len(path)-1])
	if parent == nil || !document.expandChildren(parent) {
		return nil, ""
	}
	return parent, path[len(path)-1]
}

func mutationKey(token string) string {
	return strings.TrimPrefix(argumentPathToken(token), ":")
}

func argumentPathToken(token string) string {
	if utf8.ValidString(token) {
		return token
	}
	return string([]rune(token))
}

func invalidArgumentPath(path []string) bool {
	return len(path) == 0 || (len(path) == 1 && path[0] == "")
}

func quoteArgumentString(raw string) string {
	encoded, _ := sjson.Set(`[]`, "0", raw)
	return encoded[1 : len(encoded)-1]
}
