package plugin

// Base64, standard alphabet with padding (protojson's bytes, Nina's node content, the QR's parts): encoding/base64
// would bring fmt into the module.

const b64s = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

func b64enc(o, b []byte) []byte {
	for i := 0; i < len(b); i += 3 {
		var v uint32
		n := len(b) - i
		if n > 3 {
			n = 3
		}
		for k := 0; k < 3; k++ {
			v <<= 8
			if k < n {
				v |= uint32(b[i+k])
			}
		}
		o = append(o, b64s[v>>18&63], b64s[v>>12&63])
		if n > 1 {
			o = append(o, b64s[v>>6&63])
		} else {
			o = append(o, '=')
		}
		if n > 2 {
			o = append(o, b64s[v&63])
		} else {
			o = append(o, '=')
		}
	}
	return o
}

func b64(b []byte) string { return string(b64enc(nil, b)) }

func b64val(c byte) int {
	switch {
	case c >= 'A' && c <= 'Z':
		return int(c - 'A')
	case c >= 'a' && c <= 'z':
		return int(c-'a') + 26
	case c >= '0' && c <= '9':
		return int(c-'0') + 52
	case c == '+' || c == '-':
		return 62
	case c == '/' || c == '_':
		return 63
	}
	return -1
}

// b64dec reads standard or URL base64, padded or not.
func b64dec(s string) ([]byte, bool) {
	for len(s) > 0 && s[len(s)-1] == '=' {
		s = s[:len(s)-1]
	}
	if len(s)%4 == 1 {
		return nil, false
	}
	o := make([]byte, 0, len(s)*3/4)
	var v uint32
	n := 0
	for i := 0; i < len(s); i++ {
		d := b64val(s[i])
		if d < 0 {
			return nil, false
		}
		v = v<<6 | uint32(d)
		n++
		if n == 4 {
			o = append(o, byte(v>>16), byte(v>>8), byte(v))
			v, n = 0, 0
		}
	}
	switch n {
	case 2:
		o = append(o, byte(v>>4))
	case 3:
		o = append(o, byte(v>>10), byte(v>>2))
	}
	return o, true
}
