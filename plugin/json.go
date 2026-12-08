package plugin

import (
	"strconv"
	"unicode/utf8"
)

// The module reads and writes JSON by hand (encoding/json would bring reflect and fmt into it): Nina's node and
// protobuf facilities speak JSON, and so do her calls and its settings.

// J is a JSON value read: an object's members in order, an array's elements, a string or a number's text.
type J struct {
	Kind byte // 'o' object, 'a' array, 's' string, 'n' number, 'b' true/false, 'z' null
	S    string
	Keys []string
	Vals []*J
}

var null = &J{Kind: 'z'}

// Get is an object's member (null when it has none, or is not an object).
func (j *J) Get(k string) *J {
	if j != nil && j.Kind == 'o' {
		for i, key := range j.Keys {
			if key == k {
				return j.Vals[i]
			}
		}
	}
	return null
}

// At follows a path of members ("a.b.c").
func (j *J) At(path string) *J {
	for path != "" {
		k := path
		for i := 0; i < len(path); i++ {
			if path[i] == '.' {
				k, path = path[:i], path[i+1:]
				goto next
			}
		}
		path = ""
	next:
		j = j.Get(k)
	}
	return j
}

// Str is a string's text, a number's or a boolean's (anything else: "").
func (j *J) Str() string {
	if j == nil {
		return ""
	}
	switch j.Kind {
	case 's', 'n', 'b':
		return j.S
	}
	return ""
}

// Int is a number (or a number in a string, as protojson writes 64-bit integers); 0 when not one.
func (j *J) Int() int64 {
	v, _ := strconv.ParseInt(j.Str(), 10, 64)
	return v
}

// Bytes is base64 text decoded (protojson's bytes); nil when not.
func (j *J) Bytes() []byte {
	if j == nil || j.Kind != 's' || j.S == "" {
		return nil
	}
	b, ok := b64dec(j.S)
	if !ok {
		return nil
	}
	return b
}

// Len is an array's length.
func (j *J) Len() int {
	if j == nil || j.Kind != 'a' {
		return 0
	}
	return len(j.Vals)
}

// Exists: present and not null.
func (j *J) Exists() bool { return j != nil && j.Kind != 'z' }

type parser struct {
	d   []byte
	i   int
	err bool
}

// ParseJSON reads a JSON document; nil when it is not one.
func ParseJSON(d []byte) *J {
	p := parser{d: d}
	v := p.value(0)
	p.ws()
	if p.err || p.i != len(d) {
		return nil
	}
	return v
}

func (p *parser) ws() {
	for p.i < len(p.d) {
		switch p.d[p.i] {
		case ' ', '\n', '\r', '\t':
			p.i++
		default:
			return
		}
	}
}

func (p *parser) value(depth int) *J {
	p.ws()
	if p.i >= len(p.d) || depth > 100 {
		p.err = true
		return null
	}
	switch c := p.d[p.i]; {
	case c == '{':
		p.i++
		o := &J{Kind: 'o'}
		p.ws()
		if p.i < len(p.d) && p.d[p.i] == '}' {
			p.i++
			return o
		}
		for !p.err {
			p.ws()
			k := p.str()
			p.ws()
			if p.i >= len(p.d) || p.d[p.i] != ':' {
				p.err = true
				break
			}
			p.i++
			v := p.value(depth + 1)
			o.Keys, o.Vals = append(o.Keys, k), append(o.Vals, v)
			p.ws()
			if p.i < len(p.d) && p.d[p.i] == ',' {
				p.i++
				continue
			}
			if p.i < len(p.d) && p.d[p.i] == '}' {
				p.i++
				return o
			}
			p.err = true
		}
		return null
	case c == '[':
		p.i++
		a := &J{Kind: 'a'}
		p.ws()
		if p.i < len(p.d) && p.d[p.i] == ']' {
			p.i++
			return a
		}
		for !p.err {
			a.Vals = append(a.Vals, p.value(depth+1))
			p.ws()
			if p.i < len(p.d) && p.d[p.i] == ',' {
				p.i++
				continue
			}
			if p.i < len(p.d) && p.d[p.i] == ']' {
				p.i++
				return a
			}
			p.err = true
		}
		return null
	case c == '"':
		return &J{Kind: 's', S: p.str()}
	case c == 't' || c == 'f':
		w := "true"
		if c == 'f' {
			w = "false"
		}
		if len(p.d)-p.i < len(w) || string(p.d[p.i:p.i+len(w)]) != w {
			p.err = true
			return null
		}
		p.i += len(w)
		return &J{Kind: 'b', S: w}
	case c == 'n':
		if len(p.d)-p.i < 4 || string(p.d[p.i:p.i+4]) != "null" {
			p.err = true
		}
		p.i += 4
		return null
	default:
		s := p.i
		for p.i < len(p.d) {
			c := p.d[p.i]
			if c == '-' || c == '+' || c == '.' || c == 'e' || c == 'E' || c >= '0' && c <= '9' {
				p.i++
				continue
			}
			break
		}
		if s == p.i {
			p.err = true
			return null
		}
		return &J{Kind: 'n', S: string(p.d[s:p.i])}
	}
}

func (p *parser) str() string {
	if p.i >= len(p.d) || p.d[p.i] != '"' {
		p.err = true
		return ""
	}
	p.i++
	s := p.i
	for p.i < len(p.d) && p.d[p.i] != '"' && p.d[p.i] != '\\' {
		p.i++
	}
	if p.i < len(p.d) && p.d[p.i] == '"' {
		p.i++
		return string(p.d[s : p.i-1])
	}
	b := append([]byte(nil), p.d[s:p.i]...)
	for p.i < len(p.d) {
		c := p.d[p.i]
		switch {
		case c == '"':
			p.i++
			return string(b)
		case c == '\\' && p.i+1 < len(p.d):
			p.i++
			switch e := p.d[p.i]; e {
			case 'n':
				b = append(b, '\n')
			case 't':
				b = append(b, '\t')
			case 'r':
				b = append(b, '\r')
			case 'b':
				b = append(b, '\b')
			case 'f':
				b = append(b, '\f')
			case 'u':
				if p.i+4 >= len(p.d) {
					p.err = true
					return ""
				}
				r := hex4(p.d[p.i+1 : p.i+5])
				p.i += 4
				if r >= 0xd800 && r < 0xdc00 && p.i+6 < len(p.d) && p.d[p.i+1] == '\\' && p.d[p.i+2] == 'u' {
					lo := hex4(p.d[p.i+3 : p.i+7])
					if lo >= 0xdc00 && lo < 0xe000 {
						r = 0x10000 + (r-0xd800)<<10 + (lo - 0xdc00)
						p.i += 6
					}
				}
				if r < 0 {
					p.err = true
					return ""
				}
				b = utf8.AppendRune(b, r)
			default:
				b = append(b, e)
			}
			p.i++
		default:
			b = append(b, c)
			p.i++
		}
	}
	p.err = true
	return ""
}

func hex4(b []byte) rune {
	var r rune
	for _, c := range b {
		r <<= 4
		switch {
		case c >= '0' && c <= '9':
			r |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			r |= rune(c - 'a' + 10)
		case c >= 'A' && c <= 'F':
			r |= rune(c - 'A' + 10)
		default:
			return -1
		}
	}
	return r
}

// Writing.

// jstr appends s as a JSON string.
func jstr(b []byte, s string) []byte {
	b = append(b, '"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch {
			case c == '"' || c == '\\':
				b = append(b, '\\', c)
			case c == '\n':
				b = append(b, '\\', 'n')
			case c == '\r':
				b = append(b, '\\', 'r')
			case c == '\t':
				b = append(b, '\\', 't')
			case c < 0x20:
				b = append(b, '\\', 'u', '0', '0', hexd[c>>4], hexd[c&15])
			default:
				b = append(b, c)
			}
			i++
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 {
			b = append(b, `�`...)
		} else {
			b = append(b, s[i:i+n]...)
		}
		i += n
	}
	return append(b, '"')
}

const hexd = "0123456789abcdef"

// jkey appends ,"key": (no comma after '{' or '[').
func jkey(b []byte, k string) []byte {
	if len(b) > 0 && b[len(b)-1] != '{' && b[len(b)-1] != '[' {
		b = append(b, ',')
	}
	b = append(b, '"')
	b = append(b, k...)
	return append(b, '"', ':')
}

func jfield(b []byte, k, v string) []byte { return jstr(jkey(b, k), v) }

func jbool(b []byte, k string, v bool) []byte { return strconv.AppendBool(jkey(b, k), v) }

func jint(b []byte, k string, v int64) []byte { return strconv.AppendInt(jkey(b, k), v, 10) }

// jbytes appends bytes as protojson writes them: base64 in a string.
func jbytes(b []byte, k string, v []byte) []byte {
	b = append(jkey(b, k), '"')
	b = b64enc(b, v)
	return append(b, '"')
}

func hexOf(b []byte) string {
	o := make([]byte, 0, 2*len(b))
	for _, c := range b {
		o = append(o, hexd[c>>4], hexd[c&15])
	}
	return string(o)
}

func unhex(s string) ([]byte, bool) {
	if len(s)%2 != 0 {
		return nil, false
	}
	o := make([]byte, len(s)/2)
	for i := range o {
		h, l := hexv(s[2*i]), hexv(s[2*i+1])
		if h < 0 || l < 0 {
			return nil, false
		}
		o[i] = byte(h<<4 | l)
	}
	return o, true
}

func hexv(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}
