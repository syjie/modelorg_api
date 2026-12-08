package entity

import "strings"

// ParsePgArray 解析 PG 数组字面量（如 {a,b} / {"a,b"} / {} / {NULL}），
// 用于把驱动返回的数组文本还原为 Go 切片。无法解析时原样返回。
func ParsePgArray(v any) []string {
	s, ok := toString(v)
	if !ok {
		return nil
	}
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil
	}
	inner := s[1 : len(s)-1]
	if inner == "" {
		return []string{}
	}
	var out []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(inner); i++ {
		ch := inner[i]
		switch {
		case ch == '"':
			inQuote = !inQuote
		case ch == ',' && !inQuote:
			out = append(out, cleanArrayElem(cur.String()))
			cur.Reset()
		case ch == '\\' && inQuote && i+1 < len(inner):
			i++
			cur.WriteByte(inner[i])
		default:
			cur.WriteByte(ch)
		}
	}
	out = append(out, cleanArrayElem(cur.String()))
	return out
}

func cleanArrayElem(s string) string {
	if s == "NULL" {
		return ""
	}
	return strings.TrimSpace(s)
}

func toString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case []byte:
		return string(x), true
	default:
		return "", false
	}
}
