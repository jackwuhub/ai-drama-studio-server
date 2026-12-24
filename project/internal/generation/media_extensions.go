package generation

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode"

	"ai-drama-studio-server/internal/models"
)

// ValidRawMediaFieldName also protects names used in multipart headers.
func ValidRawMediaFieldName(name string) bool {
	return name != "" && len(name) <= 64 && strings.TrimSpace(name) == name && strings.IndexFunc(name, unicode.IsControl) < 0
}

func validRawMediaExtensions(fields map[string]json.RawMessage, builtins ...string) bool {
	for key, value := range fields {
		builtin := false
		for _, name := range builtins {
			builtin = builtin || key == name
		}
		if !builtin && !validRawMediaExtension(key, value) {
			return false
		}
	}
	return true
}

// ValidRawMediaExtension screens an opaque setting before it is forwarded.
func ValidRawMediaExtension(name string, raw json.RawMessage) bool {
	return validRawMediaExtension(name, raw)
}

func validRawMediaExtension(name string, raw json.RawMessage) bool {
	return validMediaExtensionName(name) && validMediaExtensionValue(raw, 0)
}

func validMediaExtensionName(name string) bool {
	if !ValidRawMediaFieldName(name) {
		return false
	}
	// Recognize common snake_case / camelCase / [] spellings when screening
	// routes, credentials, source assets and billable dimensions.
	key := mediaExtensionKey(name)
	if models.IsVideoMaterial(name) {
		return false // even nested material keys may not bypass media validation
	}
	switch key {
	case "model", "modelid", "skill", "endpoint", "baseurl", "host", "url", "route", "path", "apikey", "key", "token", "credential", "authorization", "headers", "taskid", "jobid", "quote", "quoteid", "price", "usage", "cost", "billing", "unit", "count", "n",
		"candidatecount", "numcandidates", "numberofcandidates", "batch", "batchsize", "samples", "samplecount", "imagecount", "videocount", "outputcount", "numimages", "numvideos", "numoutputs", "numsamples", "numinferenceimages", "numberofimages", "numberofvideos", "numberofoutputs", "numberofvariants", "seconds", "duration", "durationseconds", "durationms", "videoduration", "videodurationseconds", "numseconds", "lengthseconds", "length", "frames", "numframes", "framecount",
		"image", "images", "referenceimage", "referenceimages", "inputimage", "inputimages", "mask", "startframe", "endframe", "firstframe", "lastframe", "video", "videos", "audio", "audios", "audioreference", "file", "files", "filedata", "inlinedata", "cachedcontent", "media", "inputs", "imagebytes", "source", "sourceurl", "uri",
		"inputreference", "firstframeimage", "imagereference", "inputvideo", "stylereferences", "elementreferences", "audioreferences", "referencevideos", "videoreferences", "referenceaudios", "imagesbase64", "audiosbase64",
		"responseformat", "responsemodalities", "imageconfig", "imagesize", "generationconfig", "contents", "stream", "mj", "mjoperation":
		return false
	}
	return key != "" && !strings.HasSuffix(key, "url") && !strings.HasSuffix(key, "urls") && !strings.HasSuffix(key, "uri") && !strings.HasSuffix(key, "filepath")
}

func mediaExtensionKey(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
}

// Opaque settings are not a second media transport. Reject nested resource
// references (including a JSON-encoded object in a multipart text field).
func validMediaExtensionValue(raw json.RawMessage, depth int) bool {
	raw = bytes.TrimSpace(raw)
	if depth > 16 || !json.Valid(raw) {
		return false
	}
	switch raw[0] {
	case '{':
		fields, err := DecodeRawMediaObject(raw)
		if err != nil {
			return false
		}
		for key, value := range fields {
			if !validMediaExtensionName(key) || !validMediaExtensionValue(value, depth+1) {
				return false
			}
		}
	case '[':
		var values []json.RawMessage
		if json.Unmarshal(raw, &values) != nil {
			return false
		}
		for _, value := range values {
			if !validMediaExtensionValue(value, depth+1) {
				return false
			}
		}
	case '"':
		var value string
		if json.Unmarshal(raw, &value) != nil {
			return false
		}
		value = strings.TrimSpace(value)
		if value != "" && (value[0] == '{' || value[0] == '[') && json.Valid([]byte(value)) {
			return validMediaExtensionValue(json.RawMessage(value), depth+1)
		}
		lower := strings.ToLower(value)
		if strings.Contains(lower, "://") || strings.Contains(lower, "data:") || strings.Contains(lower, "file:") || strings.HasPrefix(value, "//") ||
			strings.HasPrefix(value, "/") || strings.HasPrefix(value, `\`) || strings.HasPrefix(value, "../") || strings.HasPrefix(value, "./") ||
			len(value) >= 3 && value[1] == ':' && (value[2] == '\\' || value[2] == '/') || strings.ContainsRune(value, 0) {
			return false
		}
	}
	return true
}
