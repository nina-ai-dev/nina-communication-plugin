package plugin

// A node of WhatsApp's binary XML, in the JSON form Nina's codec gives and takes (nina-live wire/node):
// {"tag", "attrs": {…}, "content": [nodes] | {"b64": …} | "text"}; attribute values are strings (a JID as its text).

// Node is one, read or to be written.
type Node struct {
	Tag   string
	Attrs []string // key, value, key, value…
	Kids  []*Node
	Bytes []byte // raw content ({"b64"})
	Text  string // text content
	raw   bool   // its content is bytes (even none)
}

// N is a new node with attributes given as key, value pairs (an empty value is left out).
func N(tag string, kv ...string) *Node {
	n := &Node{Tag: tag}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			n.Attrs = append(n.Attrs, kv[i], kv[i+1])
		}
	}
	return n
}

// Add appends children.
func (n *Node) Add(kids ...*Node) *Node {
	for _, k := range kids {
		if k != nil {
			n.Kids = append(n.Kids, k)
		}
	}
	return n
}

// Raw sets bytes as its content.
func (n *Node) Raw(b []byte) *Node { n.Bytes, n.raw = b, true; return n }

// Say sets text as its content.
func (n *Node) Say(s string) *Node { n.Text = s; return n }

// Set sets an attribute.
func (n *Node) Set(k, v string) *Node {
	for i := 0; i+1 < len(n.Attrs); i += 2 {
		if n.Attrs[i] == k {
			n.Attrs[i+1] = v
			return n
		}
	}
	n.Attrs = append(n.Attrs, k, v)
	return n
}

// Attr is an attribute's value ("" none).
func (n *Node) Attr(k string) string {
	if n == nil {
		return ""
	}
	for i := 0; i+1 < len(n.Attrs); i += 2 {
		if n.Attrs[i] == k {
			return n.Attrs[i+1]
		}
	}
	return ""
}

// Has: the attribute is there.
func (n *Node) Has(k string) bool {
	if n == nil {
		return false
	}
	for i := 0; i+1 < len(n.Attrs); i += 2 {
		if n.Attrs[i] == k {
			return true
		}
	}
	return false
}

// Child is its first child with tag (nil none); a path of tags goes down.
func (n *Node) Child(tags ...string) *Node {
	for _, t := range tags {
		if n == nil {
			return nil
		}
		var found *Node
		for _, k := range n.Kids {
			if k.Tag == t {
				found = k
				break
			}
		}
		n = found
	}
	return n
}

// Children are its children with tag (all: "").
func (n *Node) Children(tag string) []*Node {
	if n == nil {
		return nil
	}
	if tag == "" {
		return n.Kids
	}
	var out []*Node
	for _, k := range n.Kids {
		if k.Tag == tag {
			out = append(out, k)
		}
	}
	return out
}

// Data is its content as bytes (raw, or text).
func (n *Node) Data() []byte {
	if n == nil {
		return nil
	}
	if n.raw {
		return n.Bytes
	}
	if n.Text != "" {
		return []byte(n.Text)
	}
	return nil
}

// NodeOf reads a node from its JSON form (nil: not one).
func NodeOf(j *J) *Node {
	if j == nil || j.Kind != 'o' {
		return nil
	}
	n := &Node{Tag: j.Get("tag").Str()}
	if n.Tag == "" {
		return nil
	}
	if a := j.Get("attrs"); a.Kind == 'o' {
		for i, k := range a.Keys {
			n.Attrs = append(n.Attrs, k, a.Vals[i].Str())
		}
	}
	switch c := j.Get("content"); c.Kind {
	case 'a':
		for _, v := range c.Vals {
			if k := NodeOf(v); k != nil {
				n.Kids = append(n.Kids, k)
			}
		}
	case 'o':
		n.Bytes, n.raw = c.Get("b64").Bytes(), true
	case 's':
		n.Text = c.S
	}
	return n
}

// ParseNode reads a node's JSON.
func ParseNode(b []byte) *Node { return NodeOf(ParseJSON(b)) }

// JSON appends its JSON form.
func (n *Node) JSON(b []byte) []byte {
	b = jfield(append(b, '{'), "tag", n.Tag)
	if len(n.Attrs) > 0 {
		b = append(jkey(b, "attrs"), '{')
		for i := 0; i+1 < len(n.Attrs); i += 2 {
			b = jfield(b, n.Attrs[i], n.Attrs[i+1])
		}
		b = append(b, '}')
	}
	switch {
	case len(n.Kids) > 0:
		b = append(jkey(b, "content"), '[')
		for i, k := range n.Kids {
			if i > 0 {
				b = append(b, ',')
			}
			b = k.JSON(b)
		}
		b = append(b, ']')
	case n.raw:
		b = append(jkey(b, "content"), `{"b64":"`...)
		b = append(b64enc(b, n.Bytes), `"}`...)
	case n.Text != "":
		b = jfield(b, "content", n.Text)
	}
	return append(b, '}')
}
