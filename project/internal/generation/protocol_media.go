package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/videoduration"
)

type RawMediaProtocol string

const (
	RawImageGeneration RawMediaProtocol = "openai_image_generation"
	RawImageEdit       RawMediaProtocol = "openai_image_edit"
	RawVideo           RawMediaProtocol = "aicost_video"
	RawGeminiImage     RawMediaProtocol = "gemini_generate_content"
)

type RawMediaRequest struct {
	UserID, KeyID, IdempotencyKey, ModelID string
	Protocol                               RawMediaProtocol
	Body                                   json.RawMessage
	VideoFiles                             []aicost.VideoUpload
	Skill                                  *SkillContext
}

// SubmitRawMedia translates the supported wire protocols into the same paid
// dispatch pipeline as the platform wrapper. It never accepts an upstream host,
// credential, quote, or task ID from the caller.
func (s *Service) SubmitRawMedia(ctx context.Context, in RawMediaRequest) (SubmitResult, error) {
	if len(in.VideoFiles) > 0 && in.Protocol != RawVideo {
		return SubmitResult{}, ErrStoreInput
	}
	if !storeUUID.MatchString(in.KeyID) || !storeUUID.MatchString(in.UserID) {
		return SubmitResult{}, ErrStoreInput
	}
	body, err := DecodeRawMediaObject(in.Body)
	if err != nil {
		return SubmitResult{}, err
	}
	var modelID, capability string
	switch in.Protocol {
	case RawGeminiImage:
		var fields map[string]json.RawMessage
		capability, fields, err = geminiRawMedia(body)
		if err != nil {
			return SubmitResult{}, err
		}
		body, modelID = fields, in.ModelID
	case RawImageGeneration, RawImageEdit, RawVideo:
		if in.ModelID != "" || json.Unmarshal(body["model"], &modelID) != nil {
			return SubmitResult{}, ErrStoreInput
		}
		delete(body, "model")
		switch in.Protocol {
		case RawImageGeneration:
			capability = "image_generation"
		case RawImageEdit:
			capability = "image_edit"
		case RawVideo:
			capability = "video_generation"
			if resolution := models.VideoUpscaleResolution(modelID); resolution != "" {
				if in.Skill != nil {
					return SubmitResult{}, ErrStoreInput // upscaling has no prompt to compose
				}
				if err := validateVideoUpscaleSettings(body, resolution); err != nil {
					return SubmitResult{}, err
				}
				if err := validateVideoUpscaleUpload(in.VideoFiles); err != nil {
					return SubmitResult{}, err
				}
			} else {
				if err := normalizeRawVideoAliases(body); err != nil {
					return SubmitResult{}, err
				}
				if err := validateVideoUploads(in.VideoFiles); err != nil {
					return SubmitResult{}, err
				}
				if err := validateVideoWithFiles(body, in.VideoFiles, dispatchContract{RawVideoSources: rawVideoSourceMaximum}); err != nil {
					return SubmitResult{}, err
				}
			}
		}
	default:
		return SubmitResult{}, ErrStoreInput
	}
	if modelID == "" || len(modelID) > 160 || strings.TrimSpace(modelID) != modelID || strings.ContainsRune(modelID, 0) {
		return SubmitResult{}, ErrStoreInput
	}
	if format := body["response_format"]; format != nil && !rawStringIn(format, "url", "b64_json") {
		return SubmitResult{}, ErrStoreInput
	}
	payload, _ := json.Marshal(body)
	return s.submit(ctx, nil, SubmitRequest{UserID: in.UserID, KeyID: in.KeyID, ModelID: modelID,
		Capability: capability, IdempotencyKey: in.IdempotencyKey, Body: payload, autoQuote: true, rawMedia: in.Protocol, videoFiles: in.VideoFiles, Skill: in.Skill}, nil)
}

// DecodeRawMediaObject refuses duplicate fields and trailing documents before
// a model is selected or any billing parameters are evaluated.
func DecodeRawMediaObject(raw []byte) (map[string]json.RawMessage, error) {
	if len(raw) == 0 || len(raw) > 1<<20 || !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, ErrStoreInput
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, ErrStoreInput
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		k, err := dec.Token()
		key, ok := k.(string)
		var v json.RawMessage
		if err != nil || !ok || key == "" || len(key) > 64 || len(fields) >= 64 || fields[key] != nil || dec.Decode(&v) != nil {
			return nil, ErrStoreInput
		}
		fields[key] = v
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') || dec.Decode(new(any)) != io.EOF {
		return nil, ErrStoreInput
	}
	return fields, nil
}

func rawStringIn(raw json.RawMessage, choices ...string) bool {
	var v string
	if json.Unmarshal(raw, &v) == nil {
		for _, choice := range choices {
			if v == choice {
				return true
			}
		}
	}
	return false
}

// The frozen Gemini image contract permits the documented single user
// message, one optional inline reference and 1K/1:1 TEXT+IMAGE output.
// Do not silently rewrite caller-selected modalities, size, or extra parts.
func geminiRawMedia(input map[string]json.RawMessage) (string, map[string]json.RawMessage, error) {
	invalid := func() (string, map[string]json.RawMessage, error) { return "", nil, ErrStoreInput }
	if len(input) != 2 || input["contents"] == nil || input["generationConfig"] == nil {
		return invalid()
	}
	config, err := DecodeRawMediaObject(input["generationConfig"])
	if err != nil || len(config) != 2 {
		return invalid()
	}
	var modalities []string
	if json.Unmarshal(config["responseModalities"], &modalities) != nil || len(modalities) != 2 ||
		!(modalities[0] == "TEXT" && modalities[1] == "IMAGE" || modalities[0] == "IMAGE" && modalities[1] == "TEXT") {
		return invalid()
	}
	imageConfig, err := DecodeRawMediaObject(config["imageConfig"])
	if err != nil || len(imageConfig) != 2 || !rawStringIn(imageConfig["imageSize"], aicost.GeminiImageSize) || !rawStringIn(imageConfig["aspectRatio"], aicost.GeminiImageAspectRatio) {
		return invalid()
	}
	var contents []json.RawMessage
	if json.Unmarshal(input["contents"], &contents) != nil || len(contents) != 1 {
		return invalid()
	}
	message, err := DecodeRawMediaObject(contents[0])
	if err != nil || len(message) != 2 || !rawStringIn(message["role"], "user") {
		return invalid()
	}
	var parts []json.RawMessage
	if json.Unmarshal(message["parts"], &parts) != nil || len(parts) < 1 || len(parts) > 2 {
		return invalid()
	}
	first, err := DecodeRawMediaObject(parts[0])
	if err != nil || len(first) != 1 || first["text"] == nil {
		return invalid()
	}
	body := map[string]json.RawMessage{"prompt": first["text"]}
	if len(parts) == 1 {
		return "image_generation", body, nil
	}
	second, err := DecodeRawMediaObject(parts[1])
	if err != nil || len(second) != 1 {
		return invalid()
	}
	inline, err := DecodeRawMediaObject(second["inlineData"])
	if err != nil || len(inline) != 2 {
		return invalid()
	}
	_, extension, err := decodeEditImage(inline["data"])
	if err != nil || !rawStringIn(inline["mimeType"], "image/"+extension) {
		return invalid()
	}
	body["image"] = inline["data"]
	return "image_edit", body, nil
}

func normalizeRawVideoAliases(body map[string]json.RawMessage) error {
	// Never accept the platform's reservation-only alias on the raw wire.
	if body["count"] != nil || body["seconds"] != nil && body["duration"] != nil {
		return ErrStoreInput
	}
	return nil
}

// Only model-selected resolution and FPS are request parameters. In particular,
// videos must arrive as a local multipart file, never as caller-provided URLs.
func validateVideoUpscaleSettings(body map[string]json.RawMessage, resolution string) error {
	if body == nil || (resolution != "720p" && resolution != "1080p") {
		return ErrStoreInput
	}
	fps := 30
	for name, value := range body {
		switch name {
		case "resolution":
			if !rawStringIn(value, resolution) {
				return ErrStoreInput
			}
		case "fps":
			fps = 0 // JSON null leaves an integer unchanged; reject it as zero.
			if json.Unmarshal(value, &fps) != nil || !models.ValidUpscaleFPS(fps) {
				return ErrStoreInput
			}
		default:
			return ErrStoreInput
		}
	}
	body["resolution"], _ = json.Marshal(resolution)
	body["fps"], _ = json.Marshal(fps)
	return nil
}

var rawVideoSourceMaximum = map[string]int{
	"image": 1, "images": 30, "reference_images": 30, "start_frame": 1, "end_frame": 1,
	"videos": 10, "audios": 10, "audio_reference": 3,
}

func rawMediaNonQuoteField(protocol RawMediaProtocol, field string) bool {
	if protocol == RawVideo {
		return rawVideoSourceMaximum[field] != 0
	}
	return field == "response_format"
}

func rawMediaQuoteParameters(capability string, raw json.RawMessage, allowed map[string]pricing.ParameterSpec) (json.RawMessage, error) {
	return normalizeRawMediaQuoteParameters(capability, raw, allowed, false)
}

func normalizeRawMediaQuoteParameters(capability string, raw json.RawMessage, allowed map[string]pricing.ParameterSpec, configured bool) (json.RawMessage, error) {
	var requested map[string]json.RawMessage
	if json.Unmarshal(raw, &requested) != nil || requested == nil || allowed == nil {
		return nil, ErrStoreInput
	}
	for name, value := range requested {
		if capability == "video_generation" && name == "count" {
			var seconds int
			if json.Unmarshal(value, &seconds) != nil || !videoduration.Valid(seconds) {
				return nil, ErrStoreInput
			}
			if _, ok := allowed[name]; !ok {
				if configured {
					return nil, ErrStoreInput
				}
				delete(requested, name) // Validate legacy fixed-price contracts too.
			}
			continue
		}
		if _, ok := allowed[name]; ok {
			continue
		}
		if configured || capability != "video_generation" || !allowedRawVideoSetting(name, value) {
			return nil, ErrStoreInput
		}
		delete(requested, name)
	}
	// Materialize a documented frozen single choice when omitted. Do not
	// guess seconds, output size, or other parameters that admit choices.
	for name, spec := range allowed {
		if name == "model" || name == "prompt" || name == "image" || rawMediaNonQuoteField(RawVideo, name) || name == "response_format" {
			return nil, ErrAdmission
		}
		if requested[name] != nil {
			continue
		}
		if spec.Default != "" {
			if spec.Maximum > 0 {
				n, err := strconv.ParseUint(spec.Default, 10, 64)
				if err != nil || !spec.AcceptsNumber(n) {
					return nil, ErrAdmission
				}
				requested[name] = json.RawMessage(spec.Default)
			} else {
				requested[name], _ = json.Marshal(spec.Default)
			}
			continue
		}
		if configured || name == "count" {
			continue
		}
		if len(spec.Values) == 1 {
			requested[name], _ = json.Marshal(spec.Values[0])
		} else if spec.Minimum != 0 && spec.Minimum == spec.Maximum {
			requested[name], _ = json.Marshal(spec.Minimum)
		}
	}
	return json.Marshal(requested)
}

func allowedRawVideoSetting(name string, value json.RawMessage) bool {
	switch name {
	case "count": // legacy fixed-price contracts still use the shared duration policy
		var seconds int
		return json.Unmarshal(value, &seconds) == nil && videoduration.Valid(seconds)
	case "aspect_ratio":
		return rawStringIn(value, "16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "2:3", "3:2")
	case "resolution":
		return rawStringIn(value, "480p", "720p", "1080p", "1440P", "1k", "2k")
	}
	return false
}

func bindVideoPrompt(body map[string]json.RawMessage, contract dispatchContract, hasFiles, hasSkill bool) error {
	var value string
	if raw := body["prompt"]; raw != nil {
		if contract.PlatformVideoPrompt == "disabled" || json.Unmarshal(raw, &value) != nil {
			return ErrStoreInput
		}
	}
	if strings.TrimSpace(value) == "" {
		value = contract.PlatformVideoPromptDefault
		if value != "" {
			body["prompt"], _ = json.Marshal(value)
		} else {
			delete(body, "prompt")
		}
	}
	if value != "" {
		return nil
	}
	if contract.PlatformVideoPrompt == "" || contract.PlatformVideoPrompt == "required" || hasSkill {
		return ErrStoreInput
	}
	if !hasFiles {
		return ErrStoreInput
	}
	return nil
}

func bindRawMediaContract(ctx context.Context, req SubmitRequest, body map[string]json.RawMessage, params json.RawMessage, contract dispatchContract) error {
	if (req.rawMedia == RawGeminiImage) != (contract.ImageWireProtocol == "gemini_generate_content") {
		return ErrAdmission
	}
	var frozen map[string]json.RawMessage
	if json.Unmarshal(params, &frozen) != nil || frozen == nil {
		return ErrAdmission
	}
	if resolution := models.VideoUpscaleResolution(req.ModelID); resolution != "" || contract.VideoUpscale != "" {
		if resolution == "" || contract.VideoUpscale != resolution || contract.MediaInputTransport != "url" || req.rawMedia != RawVideo || req.Capability != "video_generation" {
			return ErrAdmission
		}
		if len(body) != 2 || validateVideoUpscaleSettings(body, resolution) != nil || len(req.videoFiles) != 1 || req.videoFiles[0].Field != "videos" ||
			(req.videoFiles[0].ContentType != "video/mp4" && req.videoFiles[0].ContentType != "video/quicktime") {
			return ErrStoreInput
		}
		if len(frozen) != 2 || !bytes.Equal(frozen["resolution"], body["resolution"]) || !bytes.Equal(frozen["fps"], body["fps"]) {
			return ErrAdmission
		}
		if contract.PlatformUpscaleFPS != nil {
			var fps int
			if json.Unmarshal(body["fps"], &fps) != nil || !slices.Contains(contract.PlatformUpscaleFPS, fps) {
				return ErrAdmission
			}
		}
		return nil // Hosting below dispatch will add the only URL; no caller DNS.
	}
	for name, value := range frozen {
		if name != "count" || req.rawMedia != RawVideo {
			body[name] = value
		}
	}
	if req.rawMedia != RawVideo {
		// The shared image observation tracks exactly one output. A config
		// allowing multiple images must not become an unbounded raw call.
		if n := body["n"]; n != nil && !bytes.Equal(n, []byte("1")) {
			return ErrAdmission
		}
		return nil
	}
	if contract.PlatformVideoPrompt == "" && len(frozen["count"]) != 0 && body["seconds"] == nil && body["duration"] == nil {
		return ErrStoreInput
	}
	if contract.VideoDurationAs == "duration" {
		if count := frozen["count"]; count != nil {
			body["duration"] = count
		} else if contract.PlatformVideoPrompt != "" {
			delete(body, "duration")
		}
		delete(body, "seconds")
	}
	if err := validatePublishedVideoUploads(body, req.videoFiles, contract); err != nil {
		return err
	}
	if err := validateVideoWithFiles(body, req.videoFiles, contract); err != nil {
		return err
	}
	// Check just before the intent commits, but never check DNS on replay:
	// an input domain going offline must not strand an existing paid task.
	return checkRawSourceDNS(ctx, body, net.DefaultResolver.LookupIPAddr)
}

func validateRawVideoSources(body map[string]json.RawMessage, contract dispatchContract) error {
	used := map[string]bool{}
	counts := map[string]int{}
	for field, max := range rawVideoSourceMaximum {
		raw, ok := body[field]
		if !ok {
			continue
		}
		limit := contract.RawVideoSources[field]
		if contract.VideoReferenceImage && limit == 0 && (field == "image" || field == "images") {
			limit = 1
		}
		if limit < 1 || limit > max {
			return ErrAdmission
		}
		kind := "image"
		if field == "videos" {
			kind = "video"
		} else if field == "audios" || field == "audio_reference" {
			kind = "audio"
		}
		var values []string
		switch field {
		case "image", "start_frame", "end_frame":
			var value string
			if json.Unmarshal(raw, &value) != nil {
				return ErrStoreInput
			}
			values = []string{value}
		default:
			if json.Unmarshal(raw, &values) != nil {
				return ErrStoreInput
			}
		}
		if len(values) == 0 || len(values) > limit {
			return ErrStoreInput
		}
		changed := false
		for i, value := range values {
			if kind == "image" && !strings.Contains(value, ":") {
				encoded, _ := json.Marshal(value)
				_, extension, err := decodeEditImage(encoded)
				if err != nil {
					return err
				}
				values[i] = "data:image/" + extension + ";base64," + value
				changed = true
				continue
			}
			if err := validateRawMediaSource(value, kind); err != nil {
				return err
			}
		}
		if changed {
			switch field {
			case "image", "start_frame", "end_frame":
				body[field], _ = json.Marshal(values[0])
			default:
				body[field], _ = json.Marshal(values)
			}
		}
		used[field] = true
		counts[kind]++
	}
	ordinary := used["image"] || used["images"] || used["reference_images"]
	frames := used["start_frame"] || used["end_frame"]
	if frames && (ordinary || counts["video"] > 0 || counts["audio"] > 0) ||
		!frames && counts["image"] > 1 || counts["audio"] > 1 ||
		used["audio_reference"] && !used["reference_images"] {
		return ErrStoreInput
	}
	// For contracts frozen before the raw surface was added, normalize either
	// supported single-image spelling to the one already verified upstream.
	if contract.VideoReferenceImage && !used["reference_images"] && (used["image"] || used["images"]) &&
		contract.RawVideoSources["image"] == 0 && contract.RawVideoSources["images"] == 0 {
		if contract.VideoImageField == "images" && used["image"] {
			body["images"], _ = json.Marshal([]json.RawMessage{body["image"]})
			delete(body, "image")
		} else if contract.VideoImageField != "images" && used["images"] {
			var array []json.RawMessage
			_ = json.Unmarshal(body["images"], &array)
			body["image"] = array[0]
			delete(body, "images")
		}
	}
	return nil
}

func validateRawMediaSource(value, kind string) error {
	if strings.HasPrefix(value, "data:") {
		if kind != "image" {
			return ErrStoreInput // bounded inline image only; supply audio/video as existing URLs
		}
		header, data, ok := strings.Cut(value, ",")
		if !ok {
			return ErrStoreInput
		}
		encoded, _ := json.Marshal(data)
		_, extension, err := decodeEditImage(encoded)
		if err != nil || header != "data:image/"+extension+";base64" {
			return ErrStoreInput
		}
		return nil
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || strings.Contains(value, "#") || media.ValidateURL(value, []string{u.Hostname()}) != nil {
		return ErrStoreInput
	}
	return nil
}

// The service does not download user-supplied inputs. Check their public DNS
// addresses before delegating fetch to AICost; AICost is still responsible for
// connect-time egress checks and redirect handling in its own network.
func checkRawSourceDNS(ctx context.Context, body map[string]json.RawMessage, resolver func(context.Context, string) ([]net.IPAddr, error)) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	hosts := map[string]bool{}
	for field := range rawVideoSourceMaximum {
		if body[field] == nil {
			continue
		}
		var values []string
		if json.Unmarshal(body[field], &values) != nil {
			var single string
			_ = json.Unmarshal(body[field], &single)
			values = []string{single}
		}
		for _, value := range values {
			if !strings.HasPrefix(value, "https://") {
				continue
			}
			u, _ := url.Parse(value)
			host := u.Hostname()
			if hosts[host] {
				continue
			}
			if len(hosts) == 8 {
				return ErrStoreInput
			}
			ips, err := resolver(ctx, host+".")
			if err != nil || len(ips) == 0 {
				return ErrStoreInput
			}
			for _, ip := range ips {
				if media.ValidateResolvedIP(ip.IP) != nil {
					return ErrStoreInput
				}
			}
			hosts[host] = true
		}
	}
	return nil
}

// ReadRawMedia enforces both the account and exact originating Key, then
// refreshes using only the stored upstream task ID. A video UUID never routes
// to the image endpoint (or vice versa).
func (s *Service) ReadRawMedia(ctx context.Context, userID, keyID, jobID string, protocol RawMediaProtocol) (SubmitResult, error) {
	d, err := s.lookupRawMedia(ctx, userID, keyID, jobID, protocol)
	if err != nil {
		return SubmitResult{}, err
	}
	if d.Status == "running" || d.Status == "submit_unknown" || d.Status == "settlement_pending" {
		d, err = s.refreshDispatch(ctx, userID, keyID, d)
	}
	return d.result(false), err
}

func (s *Service) RawMediaContent(ctx context.Context, userID, keyID, jobID string, protocol RawMediaProtocol) ([]byte, string, error) {
	d, err := s.lookupRawMedia(ctx, userID, keyID, jobID, protocol)
	if err != nil {
		return nil, "", err
	}
	// Publishing the compatibility URL only on success is not enough: the
	// caller can construct the path from its task ID before settlement.
	if d.Status != string(Succeeded) || !d.Downloadable {
		return nil, "", jobs.ErrNotFound
	}
	return s.Content(ctx, userID, keyID, jobID)
}

func (s *Service) lookupRawMedia(ctx context.Context, userID, keyID, jobID string, protocol RawMediaProtocol) (dispatchRecord, error) {
	if !storeUUID.MatchString(keyID) {
		return dispatchRecord{}, jobs.ErrNotFound
	}
	d, err := s.lookup(ctx, userID, keyID, jobID, false)
	if err != nil {
		return d, err
	}
	image := d.Capability == "image_generation" || d.Capability == "image_edit"
	if protocol == RawVideo && d.Capability == "video_generation" ||
		(protocol == RawImageGeneration || protocol == RawImageEdit || protocol == RawGeminiImage) && image {
		return d, nil
	}
	return dispatchRecord{}, jobs.ErrNotFound
}
