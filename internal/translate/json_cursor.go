package translate

type rawJSON []byte

type jsonContainer struct{ end, next int }

type jsonCursor struct {
	json       []byte
	pos        int
	containers []jsonContainer
	container  int
}

func (c *jsonCursor) object(member func(keyStart, keyEnd int)) {
	c.items('}', func() {
		keyStart := c.pos
		keyEnd, _ := skipJSONString(c.json, keyStart)
		c.pos = skipJSONSpace(c.json, skipJSONSpace(c.json, keyEnd)+1)
		member(keyStart, keyEnd)
	})
}

func (c *jsonCursor) array(element func()) { c.items(']', element) }

func (c *jsonCursor) items(closer byte, item func()) {
	c.container++
	c.pos = skipJSONSpace(c.json, c.pos+1)
	for c.json[c.pos] != closer {
		if c.json[c.pos] == ',' {
			c.pos = skipJSONSpace(c.json, c.pos+1)
		}
		item()
		c.pos = skipJSONSpace(c.json, c.pos)
	}
	c.pos++
}

func (c *jsonCursor) raw() rawJSON {
	start := c.pos
	if c.containers != nil && isJSONContainer(c.json[start:]) {
		c.pos, c.container = c.containers[c.container].end, c.containers[c.container].next
	} else {
		c.pos, _ = skipJSONValue(c.json, start)
	}
	return c.json[start:c.pos:c.pos]
}

func isJSONContainer(value rawJSON) bool { return value[0] == '{' || value[0] == '[' }
