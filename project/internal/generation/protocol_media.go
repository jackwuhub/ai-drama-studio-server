package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/videoduration"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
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
	AcceptedModel                          models.AcceptedModel `json:"-"`
	Protocol                               RawMediaProtocol
	Body                                   json.RawMessage
	VideoFiles                             []upstreammedia.VideoUpload
	VideoMultipart                         bool
}

// SubmitRawMedia translates the supported wire protocols into the same paid
// dispatch pipeline as the platform wrapper. It never accepts an upstream host,
// credential, quote, or task ID from the caller.
func (s *Service) SubmitRawMedia(ctx context.Context, in RawMediaRequest) (SubmitResult, error) {
	if (len(in.VideoFiles) > 0 || in.VideoMultipart) && in.Protocol != RawVideo {
		return SubmitResult{}, ErrStoreInput
	}
	if !storeUUID.MatchString(in.KeyID) || !storeUUID.MatchString(in.UserID) {
		return SubmitResult{}, ErrStoreInput
	}
	body, err := DecodeRawMediaObject(in.Body)
	if err != nil {
		return SubmitResult{}, videoStage(err, in.Protocol, "decode", "invalid_json_object")
	}
	var modelID, capability string
	var geminiImageBody json.RawMessage
	var videoFormExtensions bool
	switch in.Protocol {
	case RawGeminiImage:
		var fields map[string]json.RawMessage
		capability, fields, err = geminiRawMedia(body)
		if err != nil {
			return SubmitResult{}, err
		}
		// Only requests with extensions need native serialization. Keep the
		// original fingerprint and adapter for unextended historical calls.
		config, _ := DecodeRawMediaObject(body["generationConfig"])
		imageConfig, _ := DecodeRawMediaObject(config["imageConfig"])
		if len(body) > 2 || len(config) > 2 || len(imageConfig) > 2 || fields["size"] != nil || fields["aspect_ratio"] != nil {
			geminiImageBody, _ = json.Marshal(body)
		}
		body, modelID = fields, in.ModelID
	case RawImageGeneration, RawImageEdit, RawVideo:
		if in.ModelID != "" || json.Unmarshal(body["model"], &modelID) != nil {
			if in.Protocol == RawVideo {
				return SubmitResult{}, videoRejection(ErrStoreInput, "decode", "model", "expected_model_string")
			}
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
			// count is an internal pricing dimension, not a video wire field.
			if body["count"] != nil {
				return SubmitResult{}, mediaParameterError("count", "视频请求请使用 seconds 或 duration")
			}
			if body["seconds"] != nil && body["duration"] != nil {
				return SubmitResult{}, mediaParameterError("seconds", "seconds 与 duration 只能传一个")
			}
			if resolution := in.AcceptedModel.VideoUpscale(modelID); resolution != "" {
				if err := validateVideoUpscaleSettings(body, resolution); err != nil {
					return SubmitResult{}, err
				}
				if err := validateVideoUpscaleUpload(in.VideoFiles); err != nil {
					return SubmitResult{}, err
				}
			} else {
				if in.VideoMultipart {
					for name := range body {
						videoFormExtensions = videoFormExtensions || !videoHasJSONMapping(name)
					}
				}
				if err := validateVideoUploads(in.VideoFiles); err != nil {
					return SubmitResult{}, videoStage(err, in.Protocol, "video_uploads", "invalid_upload")
				}
			}
		}
	default:
		return SubmitResult{}, ErrStoreInput
	}
	if modelID == "" || len(modelID) > 160 || strings.TrimSpace(modelID) != modelID || strings.ContainsRune(modelID, 0) {
		if in.Protocol == RawVideo {
			return SubmitResult{}, videoRejection(ErrStoreInput, "decode", "model", "invalid_model")
		}
		return SubmitResult{}, ErrStoreInput
	}
	payload, _ := json.Marshal(body)
	return s.submit(ctx, nil, SubmitRequest{UserID: in.UserID, KeyID: in.KeyID, ModelID: modelID, AcceptedModel: in.AcceptedModel,
		Capability: capability, IdempotencyKey: in.IdempotencyKey, Body: payload, autoQuote: true, rawMedia: in.Protocol, videoFiles: in.VideoFiles, rawVideoFormExtensions: videoFormExtensions, rawGeminiImageBody: geminiImageBody}, nil)
}

func validImageCount(raw json.RawMessage, maximum int) bool {
	if raw == nil {
		return true
	}
	var n int
	return json.Unmarshal(raw, &n) == nil && n >= 1 && n <= maximum
}

// DecodeRawMediaObject refuses duplicate fields and trailing documents before
// a model is selected or any billing parameters are evaluated.
func DecodeRawMediaObject(raw []byte) (map[string]json.RawMessage, error) {
	if len(raw) == 0 || len(raw) > requestlimit.GenerationBytes || !utf8.Valid(raw) || !json.Valid(raw) {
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
		if err != nil || !ok || !ValidRawMediaFieldName(key) || len(fields) >= 64 || fields[key] != nil || dec.Decode(&v) != nil {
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
// message, one optional inline reference and TEXT+IMAGE output. Saved choices
// are checked against the native options before any intent commits.
// Do not silently rewrite caller-selected modalities, size, or extra parts.
func geminiRawMedia(input map[string]json.RawMessage) (string, map[string]json.RawMessage, error) {
	invalid := func() (string, map[string]json.RawMessage, error) { return "", nil, ErrStoreInput }
	if input["contents"] == nil || input["generationConfig"] == nil || !validRawMediaExtensions(input, "contents", "generationConfig") {
		return invalid()
	}
	config, err := DecodeRawMediaObject(input["generationConfig"])
	if err != nil || !validRawMediaExtensions(config, "responseModalities", "imageConfig") {
		return invalid()
	}
	var modalities []string
	if json.Unmarshal(config["responseModalities"], &modalities) != nil || len(modalities) != 2 ||
		!(modalities[0] == "TEXT" && modalities[1] == "IMAGE" || modalities[0] == "IMAGE" && modalities[1] == "TEXT") {
		return invalid()
	}
	imageConfig, err := DecodeRawMediaObject(config["imageConfig"])
	if err != nil || !validRawMediaExtensions(imageConfig, "imageSize", "aspectRatio") || !validGeminiImageChoice(imageConfig["imageSize"]) || !validGeminiImageChoice(imageConfig["aspectRatio"]) {
		return invalid()
	}
	for name := range imageConfig {
		if name != "aspectRatio" && mediaExtensionKey(name) == "aspectratio" {
			return invalid() // do not permit a second spelling of the frozen ratio
		}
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
	if !rawStringIn(imageConfig["imageSize"], upstreammedia.DefaultGeminiImageSize) {
		body["size"] = imageConfig["imageSize"]
	}
	if !rawStringIn(imageConfig["aspectRatio"], upstreammedia.DefaultGeminiImageAspectRatio) {
		body["aspect_ratio"] = imageConfig["aspectRatio"]
	}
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

func validGeminiImageChoice(raw json.RawMessage) bool {
	var value string
	return json.Unmarshal(raw, &value) == nil && len(value) <= 64 && strings.TrimSpace(value) == value && value != "" && validMediaExtensionValue(raw, 0)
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

// Keep the existing input sentinel for callers while exposing a public reason.
func mediaParameterError(field, message string) error {
	return fmt.Errorf("%w: %w", ErrStoreInput, &pricing.ParameterError{Field: field, Message: message})
}

func validateVideoSettings(body map[string]json.RawMessage) error {
	for _, name := range []string{"quality", "reference_mode"} {
		if raw := body[name]; raw != nil {
			var value string
			if json.Unmarshal(raw, &value) != nil || strings.TrimSpace(value) == "" || len(value) > 160 || !validRawMediaExtension(name, raw) {
				return mediaParameterError(name, "需要有效的非空字符串")
			}
		}
	}
	if raw := body["audio"]; raw != nil && !bytes.Equal(raw, []byte("true")) && !bytes.Equal(raw, []byte("false")) {
		return mediaParameterError("audio", "需要布尔值 true 或 false")
	}
	return nil
}

func rawMediaNonQuoteField(protocol RawMediaProtocol, field string) bool {
	if protocol == RawVideo {
		return models.IsVideoMaterial(field)
	}
	if protocol == RawImageEdit && field == "images" {
		return true
	}
	return field == "response_format"
}

func rawMediaQuoteParameters(capability string, raw json.RawMessage, allowed map[string]pricing.ParameterSpec) (json.RawMessage, error) {
	return normalizeRawMediaQuoteParameters(capability, raw, allowed, false)
}

// Xiaoxiao bills from the original statement. Project only recognized values
// into the reservation contract, keeping the original dispatch body intact.
// Unknown values use the frozen upper bound for the reservation.
func xiaoxiaoMediaQuoteParameters(raw json.RawMessage, contract pricing.Contract) (json.RawMessage, error) {
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil || input == nil {
		return nil, ErrStoreInput
	}
	out := make(map[string]json.RawMessage)
	for name, spec := range contract.AllowedParameters {
		value := input[name]
		if value != nil {
			var number uint64
			var str string
			switch {
			case spec.Boolean:
				if bytes.Equal(value, []byte("true")) || bytes.Equal(value, []byte("false")) {
					out[name] = value
				}
			case spec.Maximum != 0:
				if json.Unmarshal(value, &number) == nil && (spec.AcceptsNumber(number) || contract.FlexibleVideo && name == "count" && number > 0 && number <= 9007199254740991) {
					out[name] = value
				}
			default:
				if json.Unmarshal(value, &str) == nil {
					for _, option := range spec.Values {
						if strings.EqualFold(str, option) {
							out[name], _ = json.Marshal(option)
							break
						}
					}
				}
			}
		}
		if out[name] != nil || spec.Optional {
			continue
		}
		// Required pricing dimensions need a valid reservation value.
		// Pick the maximum quantity or the most expensive video rate.
		if spec.Maximum > 0 {
			maximum := spec.Maximum
			if len(spec.Numbers) > 0 {
				maximum = 0
				for _, n := range spec.Numbers {
					if n > maximum && spec.AcceptsNumber(n) {
						maximum = n
					}
				}
			} else if spec.Step > 0 && maximum >= spec.Minimum {
				maximum -= (maximum - spec.Minimum) % spec.Step
			}
			out[name], _ = json.Marshal(maximum)
		} else if spec.Boolean {
			out[name] = json.RawMessage("false")
		} else if len(spec.Values) > 0 {
			selected := spec.Values[0]
			for _, option := range spec.Values[1:] {
				if name == "resolution" && xiaoxiaoHigherRate(contract.CatalogVideoQuoteRates[option], contract.CatalogVideoQuoteRates[selected]) {
					selected = option
				}
			}
			out[name], _ = json.Marshal(selected)
		}
	}
	// Pair rules constrain quote evidence only. Never change the dispatch body.
	for _, rule := range contract.ParameterPairs {
		left, right := rule.Fields[0], rule.Fields[1]
		if out[left] == nil || out[right] == nil {
			continue
		}
		var replacement [2]json.RawMessage
		for _, pair := range rule.Pairs {
			a, b, ok := rule.Values(contract.AllowedParameters, pair)
			if !ok {
				continue
			}
			av, _ := json.Marshal(a)
			bv, _ := json.Marshal(b)
			if bytes.Equal(out[left], av) && bytes.Equal(out[right], bv) {
				replacement = [2]json.RawMessage{av, bv}
				break
			}
			if replacement[0] == nil {
				replacement = [2]json.RawMessage{av, bv}
			}
		}
		if replacement[0] == nil || bytes.Equal(out[left], replacement[0]) && bytes.Equal(out[right], replacement[1]) {
			continue
		}
		if contract.AllowedParameters[left].Optional {
			delete(out, left)
		} else if contract.AllowedParameters[right].Optional {
			delete(out, right)
		} else {
			out[left], out[right] = replacement[0], replacement[1]
		}
	}
	return json.Marshal(out)
}

func xiaoxiaoHigherRate(a, b string) bool {
	// Rates are decimal strings. Compare without losing precision.
	ar, aok := new(big.Rat).SetString(a)
	br, bok := new(big.Rat).SetString(b)
	return aok && (!bok || ar.Cmp(br) > 0)
}

func normalizeRawMediaQuoteParameters(capability string, raw json.RawMessage, allowed map[string]pricing.ParameterSpec, configured bool) (json.RawMessage, error) {
	var requested map[string]json.RawMessage
	if json.Unmarshal(raw, &requested) != nil || requested == nil || allowed == nil {
		return nil, ErrStoreInput
	}
	configuredKeys := make(map[string]string, len(allowed))
	for name := range allowed {
		configuredKeys[mediaExtensionKey(name)] = name
	}
	for name, value := range requested {
		if (capability == "image_generation" || capability == "image_edit") && name == "n" && bytes.Equal(value, []byte("1")) {
			if _, ok := allowed[name]; !ok {
				delete(requested, name)
			}
			continue
		}
		if capability == "video_generation" && name == "count" {
			var seconds int
			if json.Unmarshal(value, &seconds) != nil || seconds < 1 || !configured && !videoduration.Valid(seconds) {
				spec := allowed[name]
				lo, hi := spec.Minimum, spec.Maximum
				if hi == 0 {
					lo, hi = videoduration.MinimumSeconds, videoduration.MaximumSeconds
				}
				return nil, fmt.Errorf("%w: %w", ErrStoreInput, &pricing.ParameterError{Field: "seconds", Message: fmt.Sprintf("需要 %d–%d 范围内的整数", lo, hi), Minimum: lo, Maximum: hi})
			}
			if _, ok := allowed[name]; !ok {
				delete(requested, name) // Not a pricing dimension on this contract.
			}
			continue
		}
		if _, ok := allowed[name]; ok {
			continue
		}
		if configuredKeys[mediaExtensionKey(name)] != "" || !(capability == "video_generation" && name == "audio" && validateVideoSettings(requested) == nil) && !validRawMediaExtension(name, value) {
			return nil, mediaParameterError(name, "不支持此参数或参数值无效")
		}
		// Keep extensions in the fingerprinted dispatch body, not the quote.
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
			if spec.Boolean {
				if spec.Default != "true" && spec.Default != "false" {
					return nil, ErrAdmission
				}
				requested[name] = json.RawMessage(spec.Default)
			} else if spec.Maximum > 0 {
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

func bindVideoPrompt(body map[string]json.RawMessage, contract dispatchContract) error {
	var value string
	if raw := body["prompt"]; raw != nil {
		if contract.PlatformVideoPrompt == "disabled" {
			return videoRejection(ErrStoreInput, "video_prompt", "prompt", "field_disabled")
		}
		if json.Unmarshal(raw, &value) != nil {
			return videoRejection(ErrStoreInput, "video_prompt", "prompt", "expected_string")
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
	if contract.PlatformVideoPrompt == "" || contract.PlatformVideoPrompt == "required" {
		return videoRejection(ErrStoreInput, "video_prompt", "prompt", "required")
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
	if req.rawMedia == RawGeminiImage {
		for name, legacy := range geminiImageDefaultOptions {
			var requested string
			if body[name] == nil {
				requested = legacy
			} else if json.Unmarshal(body[name], &requested) != nil {
				return ErrStoreInput
			}
			value := frozen[name]
			if name == "size" && value == nil {
				value = frozen["resolution"]
				// Older fixed-size Gemini offerings record the square 1K
				// image as 1024x1024. The native wire uses the tier 1K.
				if rawStringIn(value, "1024x1024") {
					if requested != upstreammedia.DefaultGeminiImageSize {
						return ErrAdmission
					}
					continue
				}
			}
			if value == nil && requested != legacy || value != nil && !rawStringIn(value, requested) {
				return ErrAdmission
			}
		}
	}
	if resolution := req.AcceptedModel.VideoUpscale(req.ModelID); resolution != "" || contract.VideoUpscale != "" {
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
	if req.rawMediaPassthrough {
		for name := range body {
			if xiao.ReservedForwardField(name) {
				return videoRejection(ErrStoreInput, "contract_binding", "", "reserved_forward_field")
			}
		}
		if req.rawMedia == RawVideo {
			// Check each supplied asset for safe transport. Model options and
			// combinations are forwarded to the provider unchanged.
			for name, value := range body {
				if !models.IsVideoMaterial(name) {
					continue
				}
				part := map[string]json.RawMessage{name: value}
				syntax := dispatchContract{PlatformVideoUploads: map[string]models.VideoUploadInput{}, videoValidateSyntaxOnly: true}
				if err := validateRawVideoSources(part, syntax); err != nil {
					return err
				}
				body[name] = part[name]
			}
			resolver := req.rawSourceResolver
			if resolver == nil {
				resolver = net.DefaultResolver.LookupIPAddr
			}
			return checkRawSourceDNS(ctx, body, resolver)
		}
		return nil
	}
	for name, value := range frozen {
		if name == "reference_video_seconds" {
			continue // server-measured billing evidence is never forwarded
		}
		if req.rawMedia == RawGeminiImage && name == "resolution" && rawStringIn(value, "1024x1024") {
			continue // The native default already supplies 1K.
		}
		if name != "count" || req.rawMedia != RawVideo {
			body[name] = value
		}
	}
	if req.rawMedia != RawVideo {
		maximum := max(1, contract.XiaoxiaoImageBatchMax)
		if !validImageCount(body["n"], maximum) {
			return ErrAdmission
		}
		if req.rawMedia == RawImageEdit && contract.MediaInputTransport == "url" {
			for name := range body {
				if name != "prompt" && name != "response_format" && name != "n" && frozen[name] == nil {
					return ErrStoreInput // no reliable mapping of arbitrary form text to provider JSON types
				}
			}
		}
		return nil
	}
	if contract.XiaoxiaoVideo != nil && !contract.XiaoxiaoVideo.FramesOnly && !contract.XiaoxiaoVideo.Flexible {
		if len(req.videoFiles) != 0 || req.rawVideoFormExtensions {
			return ErrAdmission
		}
		for name := range body {
			if models.IsVideoMaterial(name) {
				return ErrAdmission // Do not inspect caller destinations for unsupported material.
			}
		}
	}
	if contract.XiaoxiaoVideo == nil && contract.PlatformVideoPrompt == "" && len(frozen["count"]) != 0 && body["seconds"] == nil && body["duration"] == nil {
		return ErrStoreInput
	}
	if contract.VideoDurationAs == "duration" {
		count := frozen["count"]
		if count == nil {
			count = body["duration"]
			if count == nil {
				count = body["seconds"]
			}
		}
		if count != nil {
			body["duration"] = count
		}
		delete(body, "seconds")
	} else if (contract.PlatformVideoPrompt != "" || contract.XiaoxiaoVideo != nil) && frozen["count"] != nil && body["duration"] == nil {
		body["seconds"] = frozen["count"]
	}
	if contract.MediaInputTransport == "url" && (req.rawVideoFormExtensions || len(req.videoFiles) > 0) {
		for name := range body {
			if !videoHasJSONMapping(name) && frozen[name] == nil {
				return ErrStoreInput // native form-only settings cannot be mapped reliably to JSON
			}
		}
	}
	if contract.XiaoxiaoFlexibleVideo {
		contract.PlatformVideoUploads = map[string]models.VideoUploadInput{}
		contract.videoValidateSyntaxOnly = true
		contract.PlatformVideoPresence = nil
	} else if err := validatePublishedVideoUploads(body, req.videoFiles, contract); err != nil {
		return err
	}
	if err := validateVideoPresenceRules(body, req.videoFiles, contract.PlatformVideoPresence); err != nil {
		return err
	}
	if err := validateVideoWithFiles(body, req.videoFiles, contract); err != nil {
		return err
	}
	// Check just before the intent commits, but never check DNS on replay:
	// an input domain going offline must not strand an existing paid task.
	return checkRawSourceDNS(ctx, body, net.DefaultResolver.LookupIPAddr)
}

func videoHasJSONMapping(name string) bool {
	switch name {
	case "prompt", "seconds", "duration", "response_format", "size", "aspect_ratio", "resolution", "quality", "reference_mode", "audio":
		return true
	default:
		return models.IsVideoMaterial(name)
	}
}

// Rebuild only the prompt. The native request
// was validated at ingress; retain its exact provider options and inline source.
func nativeGeminiImagePayload(raw, prompt json.RawMessage) (json.RawMessage, error) {
	fields, err := DecodeRawMediaObject(raw)
	if err != nil {
		return nil, err
	}
	var contents []map[string]json.RawMessage
	if json.Unmarshal(fields["contents"], &contents) != nil || len(contents) != 1 {
		return nil, ErrStoreInput
	}
	var parts []json.RawMessage
	if json.Unmarshal(contents[0]["parts"], &parts) != nil || len(parts) == 0 {
		return nil, ErrStoreInput
	}
	parts[0], err = json.Marshal(map[string]json.RawMessage{"text": prompt})
	if err != nil {
		return nil, ErrStoreInput
	}
	contents[0]["parts"], _ = json.Marshal(parts)
	fields["contents"], _ = json.Marshal(contents)
	payload, err := json.Marshal(fields)
	if err != nil {
		return nil, ErrStoreInput
	}
	if len(payload) > requestlimit.GenerationBytes {
		return nil, upstreammedia.ErrImageRequestTooLarge
	}
	return payload, nil
}

type geminiImageNativeUpstream interface {
	CreateGeminiImageNative(context.Context, string, json.RawMessage, bool) (upstreammedia.ImageResult, error)
}

type geminiImageNativeAdmissionUpstream interface {
	geminiImageNativeUpstream
	// SupportsGeminiImage must check provider compatibility without making a request.
	SupportsGeminiImage(model string, hasReference bool) bool
}

var geminiImageDefaultOptions = map[string]string{"size": upstreammedia.DefaultGeminiImageSize, "aspect_ratio": upstreammedia.DefaultGeminiImageAspectRatio}

func geminiImageHasNonDefaultOptions(body map[string]json.RawMessage) bool {
	if raw := body["resolution"]; raw != nil && !rawStringIn(raw, upstreammedia.DefaultGeminiImageSize) {
		return true
	}
	for name, fallback := range geminiImageDefaultOptions {
		if body[name] != nil && !rawStringIn(body[name], fallback) {
			return true
		}
	}
	return false
}

func configuredGeminiImagePayload(body map[string]json.RawMessage, reference []byte) (json.RawMessage, error) {
	var prompt string
	_ = json.Unmarshal(body["prompt"], &prompt)
	options := map[string]string{}
	for name, fallback := range geminiImageDefaultOptions {
		options[name] = fallback
		raw := body[name]
		if name == "size" && body["resolution"] != nil {
			if raw != nil {
				return nil, ErrStoreInput
			}
			raw = body["resolution"]
		}
		if raw != nil {
			if !validGeminiImageChoice(raw) {
				return nil, ErrStoreInput
			}
			var value string
			_ = json.Unmarshal(raw, &value)
			options[name] = value
		}
	}
	return upstreammedia.GeminiImagePayload(prompt, reference, options["size"], options["aspect_ratio"])
}

func validateRawVideoSources(body map[string]json.RawMessage, contract dispatchContract) error {
	used := map[string]bool{}
	counts := map[string]int{}
	for field, raw := range body {
		kind, list := models.VideoMaterialSlot(field)
		if kind == "" {
			continue
		}
		maximum := rawVideoSourceMaximum[field]
		limit := contract.RawVideoSources[field]
		if contract.PlatformVideoUploads != nil {
			maximum = models.ConfiguredVideoSlotCount(field)
		}
		if contract.videoValidateSyntaxOnly {
			limit = maximum
		}
		if contract.VideoReferenceImage && limit == 0 && (field == "image" || field == "images") {
			limit = 1
		}
		if limit < 1 || limit > maximum {
			return ErrAdmission
		}
		var values []string
		if !list {
			var value string
			if json.Unmarshal(raw, &value) != nil {
				return videoRejection(ErrStoreInput, "video_sources", field, "expected_string")
			}
			values = []string{value}
		} else {
			if json.Unmarshal(raw, &values) != nil {
				return videoRejection(ErrStoreInput, "video_sources", field, "expected_string_array")
			}
		}
		if len(values) == 0 || len(values) > limit {
			return videoRejection(ErrStoreInput, "video_sources", field, "invalid_source_count")
		}
		changed := false
		for i, value := range values {
			if kind == "image" && !strings.Contains(value, ":") {
				encoded, _ := json.Marshal(value)
				_, extension, err := decodeEditImage(encoded)
				if err != nil {
					return videoRejection(err, "video_sources", field, "invalid_inline_image")
				}
				values[i] = "data:image/" + extension + ";base64," + value
				changed = true
				continue
			}
			if err := validateRawMediaSource(value, kind); err != nil {
				return videoRejection(err, "video_sources", field, "invalid_source")
			}
		}
		if changed {
			if !list {
				body[field], _ = json.Marshal(values[0])
			} else {
				body[field], _ = json.Marshal(values)
			}
		}
		used[field] = true
		counts[kind]++
	}
	ordinary := used["image"] || used["images"] || used["reference_images"]
	frames := used["start_frame"] || used["end_frame"]
	if contract.PlatformVideoUploads == nil && (frames && (ordinary || counts["video"] > 0 || counts["audio"] > 0) ||
		!frames && counts["image"] > 1 || counts["audio"] > 1 ||
		used["audio_reference"] && !used["reference_images"]) {
		return videoRejection(ErrStoreInput, "video_sources", "", "incompatible_source_fields")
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
	for field := range body {
		if !models.IsVideoMaterial(field) {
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
				return videoRejection(ErrStoreInput, "video_source_dns", "", "too_many_hosts")
			}
			ips, err := resolver(ctx, host+".")
			if err != nil || len(ips) == 0 {
				return videoRejection(ErrStoreInput, "video_source_dns", "", "resolution_failed")
			}
			for _, ip := range ips {
				if media.ValidateResolvedIP(ip.IP) != nil {
					return videoRejection(ErrStoreInput, "video_source_dns", "", "non_public_address")
				}
			}
			hosts[host] = true
		}
	}
	return nil
}

// ReadRawMedia returns the stored state for the account and originating Key.
// Workers poll upstream and reconcile billing independently of this response.
func (s *Service) ReadRawMedia(ctx context.Context, userID, keyID, jobID string, protocol RawMediaProtocol) (SubmitResult, error) {
	d, err := s.lookupRawMedia(ctx, userID, keyID, jobID, protocol)
	if err != nil {
		return SubmitResult{}, err
	}
	// A previously persisted receipt may predate the current worker or have
	// missed a notification. Wake billing without waiting for delivery.
	if d.XiaoxiaoTerms != nil && (d.RequestID != "" || d.TaskID != "") && (!d.StatementConfirmed || !d.BillPosted) {
		s.queueXiaoxiaoBilling(userID, d.JobID)
	}
	return d.result(false), nil
}

func (s *Service) RawMediaContent(ctx context.Context, userID, keyID, jobID string, protocol RawMediaProtocol) ([]byte, string, error) {
	d, err := s.lookupRawMedia(ctx, userID, keyID, jobID, protocol)
	if err != nil {
		return nil, "", err
	}
	// Downloads require owner-scoped, verified, unexpired result evidence;
	// an outstanding bill is not a reason to turn that result into a 404.
	if !d.Downloadable {
		return nil, "", jobs.ErrNotFound
	}
	return s.Content(ctx, userID, keyID, jobID)
}

// RawMediaImages reads only the original job's verified hosted images.
// It preserves all outputs when a synchronous base64 request waited for caching.
func (s *Service) RawMediaImages(ctx context.Context, userID, keyID, jobID string, protocol RawMediaProtocol) ([][]byte, error) {
	d, err := s.lookupRawMedia(ctx, userID, keyID, jobID, protocol)
	if err != nil || !d.Downloadable || aicostDirectMedia(d) || s.ResultAssets == nil {
		return nil, jobs.ErrNotFound
	}
	var o observedGeneration
	if json.Unmarshal(d.Observation, &o) != nil || o.OperatorConfirmed || o.ImageCachePending ||
		o.Expires == nil || !o.Expires.After(time.Now()) || len(o.HostedImages) == 0 || len(o.HostedImages) > 16 {
		return nil, jobs.ErrNotFound
	}
	images := make([][]byte, 0, len(o.HostedImages))
	for _, link := range o.HostedImages {
		_, mime, err := s.ResultAssets.DescribeResultURL(ctx, userID, jobID, link)
		if err != nil || !strings.HasPrefix(mime, "image/") {
			return nil, jobs.ErrNotFound
		}
		data, _, err := s.ResultAssets.ReadResult(link)
		if err != nil {
			return nil, err
		}
		images = append(images, data)
	}
	return images, nil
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
