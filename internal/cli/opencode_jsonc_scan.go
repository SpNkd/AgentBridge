package cli

import (
	"encoding/json"
	"fmt"
	"strings"
)

func validateJSONC(source []byte) error {
	clean, err := stripJSONC(source)
	if err != nil {
		return err
	}
	var v any
	return json.Unmarshal(clean, &v)
}
func stripJSONC(s []byte) ([]byte, error) {
	var out strings.Builder
	inString, escape := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			out.WriteByte(c)
			if escape {
				escape = false
			} else if c == '\\' {
				escape = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '/' {
			for i < len(s) && s[i] != '\n' {
				i++
			}
			out.WriteByte('\n')
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			if i+1 >= len(s) {
				return nil, fmt.Errorf("unterminated comment")
			}
			i++
			continue
		}
		out.WriteByte(c)
	}
	if inString {
		return nil, fmt.Errorf("unterminated JSON string")
	}
	raw := out.String()
	var b strings.Builder
	inString = false
	escape = false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			b.WriteByte(c)
			if escape {
				escape = false
			} else if c == '\\' {
				escape = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			b.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(raw) && (raw[j] == ' ' || raw[j] == '\n' || raw[j] == '\r' || raw[j] == '\t') {
				j++
			}
			if j < len(raw) && (raw[j] == '}' || raw[j] == ']') {
				continue
			}
		}
		b.WriteByte(c)
	}
	return []byte(b.String()), nil
}

func findTopObject(source []byte, key string) (int, int, bool, error) {
	return findObjectKey(source, 0, len(source), key)
}
func findObjectKey(source []byte, start, end int, key string) (int, int, bool, error) {
	open := nextSignificant(source, start, end)
	if open >= end || source[open] != '{' {
		return 0, 0, false, fmt.Errorf("expected JSON object")
	}
	close, err := matchingClose(source, open, end)
	if err != nil {
		return 0, 0, false, err
	}
	for pos := open + 1; pos < close; {
		pos = nextSignificant(source, pos, close)
		if pos >= close {
			break
		}
		if source[pos] == ',' {
			pos++
			continue
		}
		if source[pos] != '"' {
			pos++
			continue
		}
		name, after, err := readJSONString(source, pos)
		if err != nil {
			return 0, 0, false, err
		}
		colon := nextSignificant(source, after, close)
		if colon >= close || source[colon] != ':' {
			pos = after
			continue
		}
		value := nextSignificant(source, colon+1, close)
		valueEnd, err := valueEndAt(source, value, close)
		if err != nil {
			return 0, 0, false, err
		}
		if name == key {
			return value, valueEnd, true, nil
		}
		pos = valueEnd
		comma := nextSignificant(source, pos, close)
		if comma < close && source[comma] == ',' {
			pos = comma + 1
		} else {
			pos = close
		}
	}
	return open, close, false, nil
}
func findProperty(source []byte, open, close int, key string) (int, int, bool, error) {
	for pos := open + 1; pos < close; {
		pos = nextSignificant(source, pos, close)
		if pos >= close {
			break
		}
		if source[pos] == ',' {
			pos++
			continue
		}
		keyStart := pos
		name, after, err := readJSONString(source, pos)
		if err != nil {
			return 0, 0, false, err
		}
		colon := nextSignificant(source, after, close)
		if colon >= close || source[colon] != ':' {
			pos = after
			continue
		}
		value := nextSignificant(source, colon+1, close)
		end, err := valueEndAt(source, value, close)
		if err != nil {
			return 0, 0, false, err
		}
		if name == key {
			return keyStart, end, true, nil
		}
		pos = end
		comma := nextSignificant(source, pos, close)
		if comma < close && source[comma] == ',' {
			pos = comma + 1
		} else {
			break
		}
	}
	return 0, 0, false, nil
}
func valueEndAt(s []byte, start, limit int) (int, error) {
	if start >= limit {
		return 0, fmt.Errorf("missing JSON value")
	}
	if s[start] == '{' || s[start] == '[' {
		end, err := matchingClose(s, start, limit)
		return end + 1, err
	}
	if s[start] == '"' {
		_, end, err := readJSONString(s, start)
		return end, err
	}
	end := start
	for end < limit && s[end] != ',' && s[end] != '}' && s[end] != ']' {
		end++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\n' || s[end-1] == '\r' || s[end-1] == '\t') {
		end--
	}
	return end, nil
}
func matchingClose(s []byte, start, limit int) (int, error) {
	stack := []byte{s[start]}
	inString, escape := false, false
	for i := start + 1; i < limit; i++ {
		c := s[i]
		if inString {
			if escape {
				escape = false
			} else if c == '\\' {
				escape = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c == '{' || c == '[' {
			stack = append(stack, c)
			continue
		}
		if c == '}' || c == ']' {
			if len(stack) == 0 {
				return 0, fmt.Errorf("unbalanced JSON object")
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return i, nil
			}
		}
	}
	return 0, fmt.Errorf("unterminated JSON object")
}
func readJSONString(s []byte, start int) (string, int, error) {
	var raw string
	end := start + 1
	escape := false
	for end < len(s) {
		c := s[end]
		if escape {
			escape = false
		} else if c == '\\' {
			escape = true
		} else if c == '"' {
			end++
			if err := json.Unmarshal(s[start:end], &raw); err != nil {
				return "", 0, err
			}
			return raw, end, nil
		}
		end++
	}
	return "", 0, fmt.Errorf("unterminated JSON key")
}
func nextSignificant(s []byte, pos, limit int) int {
	for pos < limit {
		if s[pos] == ' ' || s[pos] == '\n' || s[pos] == '\r' || s[pos] == '\t' {
			pos++
			continue
		}
		if pos+1 < limit && s[pos] == '/' && s[pos+1] == '/' {
			for pos < limit && s[pos] != '\n' {
				pos++
			}
			continue
		}
		if pos+1 < limit && s[pos] == '/' && s[pos+1] == '*' {
			pos += 2
			for pos+1 < limit && !(s[pos] == '*' && s[pos+1] == '/') {
				pos++
			}
			pos += 2
			continue
		}
		break
	}
	return pos
}
func previousSignificant(s []byte, pos, limit int) int {
	for pos > limit {
		pos--
		if s[pos] == ' ' || s[pos] == '\n' || s[pos] == '\r' || s[pos] == '\t' {
			continue
		}
		return pos
	}
	return limit - 1
}
func insertObjectProperty(source []byte, property string) []byte {
	open := nextSignificant(source, 0, len(source))
	close, _ := matchingClose(source, open, len(source))
	return insertObjectPropertyAt(source, close, property)
}
func insertObjectPropertyAt(source []byte, close int, property string) []byte {
	previous := previousSignificant(source, close, 0)
	comma := ""
	if previous >= 0 && source[previous] != '{' && source[previous] != ',' {
		comma = ","
	}
	indent := "\n  "
	insert := []byte(comma + indent + property + "\n")
	out := append([]byte{}, source[:close]...)
	out = append(out, insert...)
	return append(out, source[close:]...)
}
