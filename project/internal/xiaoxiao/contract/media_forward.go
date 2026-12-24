package contract

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode"
)

// Media extensions must not introduce a second source transport, reroute the
// request, or provide an alternative spelling for a frozen billing dimension.
func validMediaForwardField(name string, raw json.RawMessage) bool {
	return validMediaForwardName(name) && validMediaForwardValue(raw, 0)
}

func validMediaForwardName(name string) bool {
	if name == "" || len(name) > 64 || strings.TrimSpace(name) != name || strings.IndexFunc(name, unicode.IsControl) >= 0 || ReservedForwardField(name) {
		return false
	}
	key := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, name)
	switch key {
	case "model", "prompt", "stream", "mode", "async", "responseformat", "referencemode", "quality",
		"modelid", "host", "route", "path", "key", "token", "accesstoken", "credential", "taskid", "jobid", "quote", "quoteid", "billingmode", "unit", "idempotencykey", "callback", "webhook", "previousresponseid", "conversation", "fileid", "fileids", "assistantid", "threadid", "vectorstoreid", "vectorstoreids", "containerid",
		"count", "n", "candidatecount", "numcandidates", "numberofcandidates", "batch", "batchsize", "samples", "samplecount", "imagecount", "videocount", "outputcount", "numimages", "numvideos", "numoutputs", "numsamples", "numinferenceimages", "numberofimages", "numberofvideos", "numberofoutputs", "numberofvariants",
		"size", "resolution", "aspectratio", "width", "height", "imagesize", "videosize", "seconds", "duration", "durationseconds", "durationms", "videoduration", "videodurationseconds", "numseconds", "lengthseconds", "length", "frames", "numframes", "framecount", "fps",
		"image", "images", "referenceimage", "referenceimages", "inputimage", "inputimages", "mask", "startframe", "endframe", "firstframe", "lastframe", "video", "videos", "audio", "audios", "audioreference", "file", "files", "filedata", "inlinedata", "cachedcontent", "media", "inputs", "imagebytes", "source", "sourceurl", "uri",
		"inputreference", "firstframeimage", "imagereference", "inputvideo", "stylereferences", "elementreferences", "audioreferences", "referencevideos", "videoreferences", "referenceaudios", "imagesbase64", "audiosbase64", "generationconfig", "imageconfig", "contents", "mj", "mjoperation":
		return false
	}
	return key != "" && !strings.HasSuffix(key, "url") && !strings.HasSuffix(key, "urls") && !strings.HasSuffix(key, "uri") && !strings.HasSuffix(key, "filepath")
}

func validMediaForwardValue(raw json.RawMessage, depth int) bool {
	raw = bytes.TrimSpace(raw)
	if depth > 16 || !json.Valid(raw) {
		return false
	}
	switch raw[0] {
	case '{':
		dec := json.NewDecoder(bytes.NewReader(raw))
		_, _ = dec.Token()
		seen := make(map[string]bool)
		for dec.More() {
			token, err := dec.Token()
			key, ok := token.(string)
			var value json.RawMessage
			folded := strings.ToLower(key)
			if err != nil || !ok || seen[folded] || len(seen) >= 64 || !validMediaForwardName(key) || dec.Decode(&value) != nil || !validMediaForwardValue(value, depth+1) {
				return false
			}
			seen[folded] = true
		}
	case '[':
		var values []json.RawMessage
		if json.Unmarshal(raw, &values) != nil {
			return false
		}
		for _, value := range values {
			if !validMediaForwardValue(value, depth+1) {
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
			return validMediaForwardValue(json.RawMessage(value), depth+1)
		}
		lower := strings.ToLower(value)
		return !strings.Contains(lower, "://") && !strings.Contains(lower, "data:") && !strings.Contains(lower, "file:") &&
			!strings.HasPrefix(value, "/") && !strings.HasPrefix(value, `\`) && !strings.HasPrefix(value, "../") && !strings.HasPrefix(value, "./") &&
			!(len(value) >= 3 && value[1] == ':' && (value[2] == '\\' || value[2] == '/')) && !strings.ContainsRune(value, 0)
	}
	return true
}
