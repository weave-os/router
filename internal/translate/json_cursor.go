package translate

type rawJSON []byte

type jsonCursor struct {
	json    []byte
	pos     int
	depth   int
	deepest int
}

func (c *jsonCursor) object(member func(key []byte)) {
	c.container('}', func() {
		keyStart := c.pos
		c.pos, _ = skipJSONString(c.json, keyStart)
		key := c.json[keyStart:c.pos]
		c.pos = skipJSONSpace(c.json, skipJSONSpace(c.json, c.pos)+1)
		member(key)
	})
}

func (c *jsonCursor) array(element func()) { c.container(']', element) }

func (c *jsonCursor) container(closer byte, item func()) {
	c.depth++
	c.deepest = max(c.deepest, c.depth)
	c.pos = skipJSONSpace(c.json, c.pos+1)
	for c.json[c.pos] != closer {
		if c.json[c.pos] == ',' {
			c.pos = skipJSONSpace(c.json, c.pos+1)
		}
		item()
		c.pos = skipJSONSpace(c.json, c.pos)
	}
	c.pos++
	c.depth--
}

func (c *jsonCursor) raw() rawJSON {
	start := c.pos
	if c.json[start] != '{' && c.json[start] != '[' {
		c.pos, _ = skipJSONValue(c.json, start)
		return c.json[start:c.pos:c.pos]
	}
	for depth := c.depth; ; c.pos++ {
		switch c.json[c.pos] {
		case '"':
			c.pos, _ = skipJSONString(c.json, c.pos)
			c.pos--
		case '{', '[':
			depth++
			c.deepest = max(c.deepest, depth)
		case '}', ']':
			if depth--; depth == c.depth {
				c.pos++
				return c.json[start:c.pos:c.pos]
			}
		}
	}
}
