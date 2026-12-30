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
	if c.json[start] == '{' || c.json[start] == '[' {
		end, levels, _ := skipJSONContainer(c.json, start)
		c.pos, c.deepest = end, max(c.deepest, c.depth+levels)
	} else {
		c.pos, _ = skipJSONValue(c.json, start)
	}
	return c.json[start:c.pos:c.pos]
}
