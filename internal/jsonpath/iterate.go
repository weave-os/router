package jsonpath

func Parse(json string) Result {
	i := 0
	for i < len(json) && json[i] <= ' ' {
		i++
	}
	if i == len(json) || tokenKinds[json[i]] == noToken {
		return Result{}
	}
	if json[i] == '{' || json[i] == '[' {
		return Result{Type: JSON, Raw: json[i:], Index: i}
	}
	value, _, _ := readToken(json, i)
	return value
}

func ParseBytes(json []byte) Result {
	return Parse(string(json))
}

func (r Result) ForEach(visit func(key, value Result) bool) {
	if !r.Exists() {
		return
	}
	if r.Type != JSON {
		visit(Result{}, r)
		return
	}
	json := r.Raw
	i := 0
	for i < len(json) && json[i] <= ' ' {
		i++
	}
	if i == len(json) || tokenKinds[json[i]] != containerToken {
		return
	}
	isObject := json[i] == '{'
	key := Result{Type: Number, Num: -1}
	for i++; i < len(json); i++ {
		if isObject {
			if json[i] != '"' {
				continue
			}
			end := stringEnd(json, i)
			if end >= len(json) {
				return
			}
			key = Result{Type: String, Raw: json[i : end+1], Str: unescapeIfNeeded(json[i+1 : end]), Index: i + r.Index}
			i = end + 1
		} else {
			key.Num++
		}
		for i < len(json) && (json[i] <= ' ' || json[i] == ',' || json[i] == ':') {
			i++
		}
		start := i
		value, next, ok := parseElement(json, i)
		if !ok {
			return
		}
		value.Index = start + r.Index
		if !visit(key, value) {
			return
		}
		i = next
	}
}

func (r Result) Array() []Result {
	if r.Type == Null {
		return []Result{}
	}
	if !r.IsArray() {
		return []Result{r}
	}
	elements := []Result{}
	for value, i, ok := nextChild(r.Raw, 1); ok; value, i, ok = nextChild(r.Raw, i) {
		value.Index += r.Index
		elements = append(elements, value)
	}
	return elements
}

func (r Result) Map() map[string]Result {
	if r.Type != JSON {
		return map[string]Result{}
	}
	if !r.IsObject() {
		return nil
	}
	members := map[string]Result{}
	r.eachMember(func(key string, value Result) {
		if _, seen := members[key]; !seen {
			value.Index += r.Index
			members[key] = value
		}
	})
	return members
}

func (r Result) eachMember(visit func(key string, value Result)) {
	for key, i, ok := nextChild(r.Raw, 1); ok; key, i, ok = nextChild(r.Raw, i) {
		value, next, exists := nextChild(r.Raw, i)
		if !exists {
			return
		}
		visit(key.Str, value)
		i = next
	}
}

const endOfContainer tokenKind = 255

var childKinds = func() [256]tokenKind {
	kinds := tokenKinds
	for _, ignored := range "+iIN" {
		kinds[ignored] = noToken
	}
	kinds[']'], kinds['}'] = endOfContainer, endOfContainer
	return kinds
}()

func nextChild(json string, i int) (child Result, next int, ok bool) {
	for ; i < len(json); i++ {
		switch childKinds[json[i]] {
		case noToken:
			continue
		case endOfContainer:
			return Result{}, i, false
		case nullOrNaNToken:
			end := literalEnd(json, i)
			return Result{Raw: json[i:end], Index: i}, end, true
		default:
			child, next, _ = readToken(json, i)
			return child, min(next, len(json)), true
		}
	}
	return Result{}, i, false
}

func (r Result) Value() any {
	switch r.Type {
	case False:
		return false
	case True:
		return true
	case Number:
		return r.Num
	case String:
		return r.Str
	case JSON:
		return r.containerValue()
	default:
		return nil
	}
}

func (r Result) containerValue() any {
	if r.IsArray() {
		elements := []any{}
		for value, i, ok := nextChild(r.Raw, 1); ok; value, i, ok = nextChild(r.Raw, i) {
			elements = append(elements, value.Value())
		}
		return elements
	}
	if !r.IsObject() {
		return nil
	}
	members := map[string]any{}
	r.eachMember(func(key string, value Result) {
		if _, seen := members[key]; !seen {
			members[key] = value.Value()
		}
	})
	return members
}
