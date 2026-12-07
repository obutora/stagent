// Package osckv is the key=value grammar the OSC reports stagent reads
// share (OSC 7501, OSC 7577): pairs split by ':', a key of lower-case
// ASCII letters, a value of [A-Za-z0-9_.,+/=-] (base64 fits).
package osckv

// Key reports whether k is a key: 1+ of [a-z].
func Key[T ~string | ~[]byte](k T) bool {
	if len(k) == 0 {
		return false
	}
	for i := range len(k) {
		if c := k[i]; c < 'a' || c > 'z' {
			return false
		}
	}
	return true
}

// Value reports whether v is a value: 0+ of [A-Za-z0-9_.,+/=-].
func Value[T ~string | ~[]byte](v T) bool {
	for i := range len(v) {
		switch c := v[i]; {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '_', c == '.', c == ',', c == '+', c == '/', c == '=', c == '-':
		default:
			return false
		}
	}
	return true
}
