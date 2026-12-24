package xiaoxiao

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

// generationJSON rejects ambiguous or excessively nested generation evidence
// before typed decoding can silently pick the last occurrence of a field.
func generationJSON(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 64 {
			return false
		}
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		var keys map[string]bool
		switch tok {
		case json.Delim('{'):
			keys = make(map[string]bool)
		case json.Delim('['):
		default:
			return true
		}
		for dec.More() {
			if keys != nil {
				key, err := dec.Token()
				name, ok := key.(string)
				name = strings.ToLower(name) // typed fields use case-insensitive matching
				if err != nil || !ok || keys[name] {
					return false
				}
				keys[name] = true
			}
			if !value(depth + 1) {
				return false
			}
		}
		_, err = dec.Token()
		return err == nil
	}
	if !value(0) {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}
