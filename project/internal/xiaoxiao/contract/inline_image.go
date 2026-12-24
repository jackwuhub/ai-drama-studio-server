package contract

import (
	"encoding/base64"
	"net/http"
	"strings"
)

func inlineImageDataURI(uri string) (mime, encoded string, ok bool) {
	header, encoded, ok := strings.Cut(uri, ",")
	mime = strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
	return mime, encoded, ok && header == "data:"+mime+";base64"
}

func validInlineImage(mime, encoded string, maxBytes int) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return false
	}
	if maxBytes < 1 || len(encoded) > base64.StdEncoding.EncodedLen(maxBytes) || strings.ContainsAny(encoded, "\r\n") {
		return false
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(data) > maxBytes {
		return false
	}
	typeName := http.DetectContentType(data)
	return typeName == mime && len(data) > 0
}
