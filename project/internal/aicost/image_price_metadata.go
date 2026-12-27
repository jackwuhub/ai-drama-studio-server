package aicost

import (
	"bytes"
	"encoding/json"

	"ai-drama-studio-server/internal/upstreammedia"
)

// Read optional reported settings without making delivery depend on them.
// Conflicting values across a batch are not usable as one price dimension.
func imageResponsePriceParameters(body []byte) upstreammedia.MediaPriceParameters {
	type metadata struct {
		Size        json.RawMessage `json:"size"`
		Quality     json.RawMessage `json:"quality"`
		AspectRatio json.RawMessage `json:"aspect_ratio"`
		Data        json.RawMessage `json:"data"`
	}
	var values [3]string
	var conflict [3]bool
	var visit func([]byte, int)
	visit = func(raw []byte, depth int) {
		if depth > 2 {
			return
		}
		var item metadata
		if json.Unmarshal(raw, &item) != nil {
			return
		}
		for i, rawValue := range []json.RawMessage{item.Size, item.Quality, item.AspectRatio} {
			var value string
			if json.Unmarshal(rawValue, &value) != nil {
				continue
			}
			if value == "" || len(value) > 64 {
				continue
			}
			if values[i] != "" && values[i] != value {
				conflict[i] = true
			}
			values[i] = value
		}
		data := bytes.TrimSpace(item.Data)
		if len(data) == 0 {
			return
		}
		if data[0] == '{' {
			visit(data, depth+1)
		}
		if data[0] == '[' {
			var items [17]json.RawMessage
			if json.Unmarshal(data, &items) != nil || len(items[16]) != 0 {
				return
			}
			for _, child := range items {
				if len(child) != 0 {
					visit(child, depth+1)
				}
			}
		}
	}
	visit(body, 0)
	for i := range values {
		if conflict[i] {
			values[i] = ""
		}
	}
	return upstreammedia.MediaPriceParameters{Size: values[0], Quality: values[1], AspectRatio: values[2]}
}
