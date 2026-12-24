package generation

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/upstreammedia"
)

// VideoUpscaleMaxFileBytes is the documented decimal 80 MB source limit.
const VideoUpscaleMaxFileBytes = 80_000_000

type videoUploadFingerprint struct{ Field, Type, SHA256 string }

func fingerprintVideoUploads(files []upstreammedia.VideoUpload) []videoUploadFingerprint {
	var out []videoUploadFingerprint
	for _, file := range files {
		h := sha256.Sum256(file.Data)
		out = append(out, videoUploadFingerprint{file.Field, file.ContentType, hex.EncodeToString(h[:])})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Field < out[j].Field })
	return out
}

func validateVideoMultipartFields(body map[string]json.RawMessage) error {
	for _, value := range body {
		if len(value) == 0 || bytes.Equal(value, []byte("null")) || value[0] == '{' {
			return ErrStoreInput
		}
		if value[0] == '[' {
			var ss []string
			if json.Unmarshal(value, &ss) != nil {
				return ErrStoreInput
			}
		}
	}
	return nil
}

func validateVideoUpscaleUpload(files []upstreammedia.VideoUpload) error {
	if len(files) != 1 || files[0].Field != "videos" || len(files[0].Data) > VideoUpscaleMaxFileBytes {
		return ErrStoreInput
	}
	typ, err := media.ValidateVideoSource(files[0].Data)
	if err != nil {
		return ErrStoreInput
	}
	name := "source.mp4"
	if typ == "video/quicktime" {
		name = "source.mov"
	}
	files[0].Filename, files[0].ContentType = name, typ
	return nil
}

// Do not trust the client's filename or MIME declaration. All bytes are
// bounded, validated before the durable intent, and sent only to the pinned upstream.
func validateVideoUploads(files []upstreammedia.VideoUpload) error {
	if len(files) > upstreammedia.MaxVideoMultipartParts {
		return ErrStoreInput
	}
	total := 0
	for i := range files {
		f := &files[i]
		kind, _ := models.VideoMaterialSlot(f.Field)
		if kind == "" || len(f.Data) == 0 || len(f.Data) > 20<<20 {
			return ErrStoreInput
		}
		total += len(f.Data)
		if total > 24<<20 {
			return ErrStoreInput
		}
		var name, typ string
		switch kind {
		case "video":
			if media.ValidateVideo(f.Data) != nil {
				return ErrStoreInput
			}
			name, typ = "reference.mp4", "video/mp4"
		case "audio":
			if validUploadedWAV(f.Data) {
				name, typ = "reference.wav", "audio/wav"
			} else if validUploadedMP3(f.Data) {
				name, typ = "reference.mp3", "audio/mpeg"
			} else {
				return ErrStoreInput
			}
		default:
			kind, err := media.ValidateImage(f.Data)
			if err != nil {
				return ErrStoreInput
			}
			switch kind {
			case "image/png":
				name = "reference.png"
			case "image/jpeg":
				name = "reference.jpg"
			case "image/webp":
				name = "reference.webp"
			default:
				return ErrStoreInput
			}
			typ = kind
		}
		f.Filename, f.ContentType = name, typ
	}
	return nil
}

func validUploadedMP3(data []byte) bool {
	if len(data) >= 10 && bytes.Equal(data[:3], []byte("ID3")) {
		offset := 10
		for _, x := range data[6:10] {
			if x >= 128 {
				return false
			}
		}
		offset += int(data[6])<<21 | int(data[7])<<14 | int(data[8])<<7 | int(data[9])
		if data[3] == 4 && data[5]&16 != 0 {
			offset += 10
		}
		if offset >= len(data) {
			return false
		}
		data = data[offset:]
	}
	return len(data) >= 24 && data[0] == 0xff && data[1]&0xe0 == 0xe0 && data[1]&0x18 != 0x08 && data[1]&0x06 == 0x02 && data[2]&0xf0 != 0 && data[2]&0xf0 != 0xf0 && data[2]&0x0c != 0x0c
}

func validUploadedWAV(data []byte) bool {
	if len(data) < 44 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" || uint64(binary.LittleEndian.Uint32(data[4:8]))+8 != uint64(len(data)) {
		return false
	}
	var format, samples bool
	for i := 12; i+8 <= len(data); {
		n := uint64(binary.LittleEndian.Uint32(data[i+4 : i+8]))
		if n+(n&1) > uint64(len(data)-i-8) {
			return false
		}
		switch string(data[i : i+4]) {
		case "fmt ":
			format = n >= 16
		case "data":
			samples = n > 0
		}
		i += 8 + int(n+(n&1))
	}
	return format && samples
}

// Only local parts have a verified size and MIME. Never fetch client URLs
// merely to verify user-configured limits.
func validateVideoPresenceRules(body map[string]json.RawMessage, files []upstreammedia.VideoUpload, rules []models.VideoPresenceRule) error {
	if len(rules) == 0 {
		return nil
	}
	present := make(map[string]bool, len(body)+len(files)+1)
	for key, value := range body {
		v := string(value)
		if v != "" && v != "null" && v != `""` {
			present[key] = true
		}
	}
	present["count"] = present["count"] || present["seconds"] || present["duration"]
	for _, file := range files {
		present[file.Field] = true
	}
	for _, rule := range rules {
		a, b := rule.Fields[0], rule.Fields[1]
		if a == "" || b == "" || a == b {
			return ErrAdmission
		}
		switch rule.Type {
		case "requires":
			if present[a] && !present[b] {
				return ErrStoreInput
			}
		case "exclusive":
			if present[a] && present[b] {
				return ErrStoreInput
			}
		default:
			return ErrAdmission
		}
	}
	return nil
}

func validatePublishedVideoUploads(body map[string]json.RawMessage, files []upstreammedia.VideoUpload, contract dispatchContract) error {
	if contract.PlatformVideoUploads == nil {
		return nil
	}
	for name := range body {
		if models.IsVideoMaterial(name) {
			return ErrStoreInput
		}
	}
	counts := map[string]int{}
	for _, file := range files {
		input, ok := contract.PlatformVideoUploads[file.Field]
		counts[file.Field]++
		if !ok || counts[file.Field] > input.MaxCount || len(file.Data) == 0 || len(file.Data) > input.MaxBytes || !slices.Contains(input.MIMETypes, file.ContentType) {
			return ErrStoreInput
		}
	}
	for _, input := range contract.PlatformVideoUploads {
		if input.Required && counts[input.Name] == 0 {
			return ErrStoreInput
		}
	}
	return nil
}

// Check files and URLs together against the same frozen model contract.
// Sentinels are validation-only: never stored, resolved, or sent upstream.
func validateVideoWithFiles(body map[string]json.RawMessage, files []upstreammedia.VideoUpload, contract dispatchContract) error {
	if len(files) == 0 {
		return validateRawVideoSources(body, contract)
	}
	combined := make(map[string]json.RawMessage, len(body)+len(files))
	for key, value := range body {
		combined[key] = value
	}
	const sentinel = "https://example.com/reference"
	byField := map[string][]string{}
	for _, file := range files {
		if body[file.Field] != nil {
			return ErrStoreInput
		}
		byField[file.Field] = append(byField[file.Field], sentinel)
	}
	for field, values := range byField {
		_, list := models.VideoMaterialSlot(field)
		if !list {
			if len(values) != 1 {
				return ErrStoreInput
			}
			combined[field], _ = json.Marshal(values[0])
		} else {
			combined[field], _ = json.Marshal(values)
		}
	}
	if err := validateRawVideoSources(combined, contract); err != nil {
		return err
	}
	normalizeVideoUploadFields(files, contract)
	for key := range body {
		if models.IsVideoMaterial(key) {
			delete(body, key)
		}
	}
	for _, file := range files {
		delete(combined, file.Field)
	}
	for key, value := range combined {
		if models.IsVideoMaterial(key) {
			body[key] = value
		}
	}
	return nil
}

func normalizeVideoUploadFields(files []upstreammedia.VideoUpload, contract dispatchContract) {
	if !contract.VideoReferenceImage || contract.RawVideoSources["image"] != 0 || contract.RawVideoSources["images"] != 0 {
		return
	}
	for i := range files {
		if files[i].Field == "image" || files[i].Field == "images" {
			if contract.VideoImageField == "images" {
				files[i].Field = "images"
			} else {
				files[i].Field = "image"
			}
		}
	}
}
