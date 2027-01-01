package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/upstreammedia"
	"github.com/gin-gonic/gin"
)

const (
	rawVideoFilePartMax    = 20 << 20
	rawVideoTotalFileMax   = 24 << 20
	rawVideoTextPartMax    = 64 << 10
	rawVideoMultipartParts = upstreammedia.MaxVideoMultipartParts
)

var (
	errRawVideoPartTooLarge = errors.New("video multipart part too large")
	errRawImageFileTooLarge = errors.New("image edit file exceeds the platform request budget")
)

type RawMediaService interface {
	SubmitRawMedia(context.Context, generation.RawMediaRequest) (generation.SubmitResult, error)
	ReadRawMedia(context.Context, string, string, string, generation.RawMediaProtocol) (generation.SubmitResult, error)
	RawMediaContent(context.Context, string, string, string, generation.RawMediaProtocol) ([]byte, string, error)
}

// RegisterKeyRawMediaRoutes installs the fixed media routes on the authenticated
// /v1 platform-Key group. Bind RegisterKeyRawGeminiImageRoute to a /v1beta group
// with the exact same Key authentication middleware, not browser user auth.
func RegisterKeyRawMediaRoutes(group *gin.RouterGroup, service RawMediaService) {
	if group == nil || service == nil {
		return
	}
	group.POST("/images/generations", rawMediaSubmit(service, generation.RawImageGeneration))
	group.POST("/images/edits", rawMediaSubmit(service, generation.RawImageEdit))
	group.POST("/videos", rawMediaSubmit(service, generation.RawVideo))

}

func RegisterKeyRawGeminiImageRoute(group *gin.RouterGroup, service RawMediaService) {
	if group != nil && service != nil {
		group.POST("/models/:action", rawMediaSubmit(service, generation.RawGeminiImage))
	}
}

func rawMediaActor(c *gin.Context) (string, string, bool) {
	c.Header("Cache-Control", "private, no-store")
	userID, keyID := generationActor(c)
	if keyID == "" || userID == "" {
		authError(c, http.StatusUnauthorized, "UNAUTHORIZED", "平台 Key 无效")
		return "", "", false
	}
	if c.Request.URL.RawQuery != "" {
		generationError(c, generation.ErrStoreInput)
		return "", "", false
	}
	return userID, keyID, true
}

func rawMediaSubmit(service RawMediaService, protocol generation.RawMediaProtocol) gin.HandlerFunc {
	return rawMediaSubmitForModel(service, protocol, models.AcceptedModel{})
}

// Gemini's combined gateway has already authorized the resolved model ID.
func rawMediaSubmitForModel(service RawMediaService, protocol generation.RawMediaProtocol, resolvedGeminiModel models.AcceptedModel) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, keyID, ok := rawMediaActor(c)
		if !ok {
			return
		}
		var payload []byte
		var videoFiles []upstreammedia.VideoUpload
		requestID := "req_" + rand.Text()
		c.Header("Request-Id", requestID)
		defer func() { logRejectedGeneration(c, requestID, string(protocol), payload, videoFiles) }()
		kind := "image_generation"
		if protocol == generation.RawVideo {
			kind = "video_generation"
		}
		defer trackAIRequest(c, kind)()
		idem := "media_" + rand.Text()
		if values := c.Request.Header.Values("Idempotency-Key"); len(values) != 0 {
			if len(values) != 1 || values[0] == "" || len(values[0]) > 128 || strings.TrimSpace(values[0]) != values[0] || strings.ContainsAny(values[0], "\r\n\x00,") {
				generationError(c, generation.ErrStoreInput)
				return
			}
			idem = values[0]
		}
		model := resolvedGeminiModel
		if protocol == generation.RawGeminiImage && model.LegacyID == "" {
			name, found := strings.CutSuffix(c.Param("action"), ":generateContent")
			if !found || name == "" || strings.Contains(name, ":") {
				generationError(c, jobs.ErrNotFound)
				return
			}
			var err error
			model, err = resolveAcceptedPublicModel(c, name)
			if err != nil {
				generationError(c, err)
				return
			}
		}
		contentType, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
		if err != nil || c.GetHeader("Content-Encoding") != "" && c.GetHeader("Content-Encoding") != "identity" {
			generationError(c, generation.ErrStoreInput)
			return
		}
		var responseFormat string
		videoMultipart := contentType == "multipart/form-data" && protocol == generation.RawVideo
		body, err := limitGenerationBody(c)
		if err != nil {
			if protocol == generation.RawVideo {
				authError(c, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", generationBodyTooLarge)
			} else {
				writeImageSizeError(c, "")
			}
			return
		}
		switch contentType {
		case "application/json":
			if protocol == generation.RawImageEdit {
				authError(c, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "该图片编辑协议需要 multipart/form-data")
				return
			}
			payload, err = io.ReadAll(body)
		case "multipart/form-data":
			if !videoMultipart && protocol != generation.RawImageEdit {
				message := "此接口不接受 multipart/form-data"
				if protocol == generation.RawImageGeneration {
					message = "文生图仅接受 JSON；如模型支持图生图，请使用 /v1/images/edits 上传原图"
				}
				authError(c, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", message)
				return
			}
			if params["boundary"] == "" || len(params["boundary"]) > 70 {
				authError(c, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "multipart/form-data 缺少有效的 boundary")
				return
			}
			if videoMultipart {
				payload, videoFiles, err = readRawVideoMultipart(body, params["boundary"], func(name string) (string, error) {
					var resolveErr error
					model, resolveErr = resolveAcceptedPublicModel(c, name)
					return model.LegacyID, resolveErr
				}, func(legacyID string) bool { return model.VideoUpscale(legacyID) != "" })
			} else {
				payload, err = readRawImageEdit(body, params["boundary"])
			}
		default:
			authError(c, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "此接口不接受该内容类型")
			return
		}
		if err != nil {
			var limit *http.MaxBytesError
			if errors.Is(err, errRawImageFileTooLarge) {
				writeImageSizeError(c, "")
				return
			}
			if protocol != generation.RawVideo && (errors.As(err, &limit) || errors.Is(err, upstreammedia.ErrImageRequestTooLarge)) {
				writeImageSizeError(c, "")
				return
			}
			if errors.As(err, &limit) {
				authError(c, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", generationBodyTooLarge)
			} else if errors.Is(err, errRawVideoPartTooLarge) {
				authError(c, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "视频表单分段过大")
			} else if errors.Is(err, pricing.ErrBounds) {
				generationError(c, err)
			} else if errors.Is(err, models.ErrCatalogStorage) || errors.Is(err, models.ErrPublicModelNotFound) {
				generationError(c, err)
			} else {
				generationError(c, generation.ErrStoreInput)
			}
			return
		}
		if protocol != generation.RawVideo && len(payload) > requestlimit.GenerationBytes {
			writeImageSizeError(c, "")
			return
		}
		fields, err := generation.DecodeRawMediaObject(payload)
		if err != nil {
			generationError(c, err)
			return
		}
		if err := rejectRemovedGenerationFields(fields); err != nil {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", err.Error())
			return
		}
		// For the OpenAI-shaped protocols, the raw submitter expects the ID in
		// the body. Video multipart already resolved it before checking limits.
		rewrite := false
		if protocol != generation.RawGeminiImage && !videoMultipart {
			var name string
			if json.Unmarshal(fields["model"], &name) == nil && validRawMediaModelName(name) {
				model, err = resolveAcceptedPublicModel(c, name)
				if err != nil {
					generationError(c, err)
					return
				}
				if model.LegacyID != name {
					fields["model"], _ = json.Marshal(model.LegacyID)
					rewrite = true
				}
			}
		}
		if rewrite {
			payload, _ = json.Marshal(fields)
		}
		_ = json.Unmarshal(fields["response_format"], &responseFormat)
		c.Header("Idempotency-Key", idem)
		var modelID string
		if protocol == generation.RawGeminiImage {
			modelID = model.LegacyID
		}
		res, err := service.SubmitRawMedia(c.Request.Context(), generation.RawMediaRequest{UserID: userID,
			KeyID: keyID, IdempotencyKey: idem, ModelID: modelID, AcceptedModel: model, Protocol: protocol, Body: payload, VideoFiles: videoFiles, VideoMultipart: videoMultipart})
		if protocol != generation.RawVideo && res.JobID != "" && (err == nil || errors.Is(err, generation.ErrReconciliation)) {
			// Inline-only images are not stored for later retrieval. Return the
			// original response even when the caller prefers asynchronous delivery.
			if c.GetHeader("Prefer") == "respond-async" && len(res.InlineImage) == 0 && len(res.InlineImages) == 0 {
				c.Header("X-Generation-Job-Id", res.JobID)
				c.Header("Preference-Applied", "respond-async")
				c.JSON(http.StatusAccepted, gin.H{"id": res.JobID})
				return
			}
			var available struct {
				Download bool `json:"download_available"`
			}
			_ = json.Unmarshal(res.Output, &available)
			if !available.Download && res.Status != "failed" && res.Status != "expired" && len(res.InlineImage) == 0 && len(res.InlineImages) == 0 {
				res, err = waitRawImage(c.Request.Context(), service, userID, keyID, res.JobID, protocol)
				if err != nil {
					c.Header("X-Generation-Job-Id", res.JobID)
					c.JSON(http.StatusGatewayTimeout, gin.H{"error": gin.H{"code": "RESULT_NOT_READY", "message": "请使用任务 ID 查询原任务"}, "id": res.JobID})
					return
				}
			}
		}
		writeRawMedia(c, service, userID, keyID, protocol, res, err, responseFormat)
	}
}

// waitRawImage only reads the original job. It never resubmits generation.
func waitRawImage(ctx context.Context, service RawMediaService, user, key, id string, protocol generation.RawMediaProtocol) (generation.SubmitResult, error) {
	work, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		res, err := service.ReadRawMedia(work, user, key, id, protocol)
		if err != nil {
			return generation.SubmitResult{JobID: id}, err
		}
		var available struct {
			Download bool `json:"download_available"`
		}
		_ = json.Unmarshal(res.Output, &available)
		if available.Download || res.Status == "failed" || res.Status == "expired" {
			return res, nil
		}
		select {
		case <-work.Done():
			return generation.SubmitResult{JobID: id}, work.Err()
		case <-ticker.C:
		}
	}
}

func rawVideoMultipartReference(field string) (reference, list bool) {
	kind, list := models.VideoMaterialSlot(field)
	return kind != "", list
}

func validRawMediaModelName(name string) bool {
	return name != "" && len(name) <= 160 && strings.TrimSpace(name) == name && !strings.ContainsRune(name, 0)
}

func readRawVideoMultipart(input io.Reader, boundary string, resolveModel func(string) (string, error), isUpscale ...func(string) bool) (_ []byte, _ []upstreammedia.VideoUpload, resultErr error) {
	body := &multipartGenerationBody{input: input}
	defer body.preserveLimitError(&resultErr)
	reader := multipart.NewReader(body, boundary)
	fields := make(map[string]any)
	fileFields := make(map[string]bool)
	var files []upstreammedia.VideoUpload
	var upscale bool
	var totalFileBytes int64
	for parts := 0; ; parts++ {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			if parts == 0 {
				return nil, nil, generation.ErrStoreInput
			}
			break
		}
		if err != nil {
			return nil, nil, err
		}
		if parts >= rawVideoMultipartParts || len(part.Header.Values("Content-Transfer-Encoding")) != 0 || len(part.Header.Values("Content-Disposition")) != 1 {
			return nil, nil, generation.ErrStoreInput
		}
		disposition, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil || disposition != "form-data" {
			return nil, nil, generation.ErrStoreInput
		}
		field := params["name"]
		if !generation.ValidRawMediaFieldName(field) {
			return nil, nil, generation.ErrStoreInput
		}
		if name, suffix := strings.CutSuffix(field, "[]"); suffix {
			if _, list := rawVideoMultipartReference(name); list {
				field = name
			}
		}
		reference, list := rawVideoMultipartReference(field)
		filename, file := params["filename"]
		if upscale && (file && (field != "videos" || len(files) != 0) || !file && field != "resolution" && field != "fps" && field != "model") {
			return nil, nil, generation.ErrStoreInput
		}
		limit := int64(rawVideoTextPartMax)
		if file {
			if !reference || filename == "" || len(part.Header.Values("Content-Type")) > 1 || fields[field] != nil || fileFields[field] && !list {
				return nil, nil, generation.ErrStoreInput
			}
			limit = min(rawVideoFilePartMax, rawVideoTotalFileMax-totalFileBytes)
			if upscale {
				limit = generation.VideoUpscaleMaxFileBytes
			}
		} else if fileFields[field] || fields[field] != nil && !list {
			return nil, nil, generation.ErrStoreInput
		}
		data, err := io.ReadAll(io.LimitReader(part, limit+1))
		if err != nil {
			return nil, nil, err
		}
		if int64(len(data)) > limit {
			return nil, nil, errRawVideoPartTooLarge
		}
		if len(data) == 0 && file {
			return nil, nil, generation.ErrStoreInput
		}
		if file {
			totalFileBytes += int64(len(data))
			fileFields[field] = true
			// Leave the media type, file contents and model limits to the service.
			files = append(files, upstreammedia.VideoUpload{Field: field, Filename: filename, ContentType: part.Header.Get("Content-Type"), Data: data})
			continue
		}
		if !utf8.Valid(data) {
			return nil, nil, generation.ErrStoreInput
		}
		value := string(data)
		if reference {
			// Binary assets belong in file parts; text references use HTTPS URLs.
			u, err := url.Parse(value)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
				return nil, nil, generation.ErrStoreInput
			}
			if list {
				values, _ := fields[field].([]string)
				fields[field] = append(values, value)
			} else {
				fields[field] = value
			}
			continue
		}
		switch field {
		case "model":
			if validRawMediaModelName(value) {
				value, err = resolveModel(value)
				if err != nil {
					return nil, nil, err
				}
			}
			fields[field] = value
			upscale = models.VideoUpscaleResolution(value) != ""
			if len(isUpscale) != 0 {
				upscale = isUpscale[0](value)
			}
			if upscale {
				for name := range fields {
					if name != "model" && name != "resolution" && name != "fps" {
						return nil, nil, generation.ErrStoreInput
					}
				}
				if len(files) > 1 || len(files) == 1 && files[0].Field != "videos" {
					return nil, nil, generation.ErrStoreInput
				}
			}
		case "prompt", "size", "aspect_ratio", "resolution", "response_format", "fps", "quality", "reference_mode":
			fields[field] = value
		case "audio":
			if value != "true" && value != "false" {
				return nil, nil, generation.ErrStoreInput
			}
			fields[field] = value == "true"
		case "seconds", "duration":
			// Decode video duration form values as numbers for pricing and dispatch.
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 1 {
				return nil, nil, &pricing.ParameterError{Field: field, Message: "需要正整数秒"}
			}
			fields[field] = n
		default:
			// Explicit JSON form parts retain their types. Ordinary form
			// fields remain strings, including empty custom options.
			raw, _ := json.Marshal(value)
			if typ, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type")); typ == "application/json" {
				if !json.Valid(data) {
					return nil, nil, generation.ErrStoreInput
				}
				raw = data
			}
			if !generation.ValidRawMediaExtension(field, raw) {
				return nil, nil, generation.ErrStoreInput
			}
			fields[field] = json.RawMessage(raw)
		}
	}
	if upscale && len(files) != 1 {
		return nil, nil, generation.ErrStoreInput
	}
	if value, ok := fields["fps"].(string); upscale && ok {
		fps, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return nil, nil, generation.ErrStoreInput
		}
		fields["fps"] = fps
	}
	// Count any epilogue in the wire-size limit. Bytes buffered by reader have
	// already passed through the body limit, and need not be visited again.
	if _, err := io.Copy(io.Discard, body); err != nil {
		return nil, nil, err
	}
	payload, err := json.Marshal(fields)
	return payload, files, err
}

func readRawImageEdit(input io.Reader, boundary string) (_ []byte, resultErr error) {
	body := &multipartGenerationBody{input: input}
	defer body.preserveLimitError(&resultErr)
	reader := multipart.NewReader(body, boundary)
	fields := make(map[string]json.RawMessage)
	var images []string
	var formField string
	var totalImageBytes int64
	for parts := 0; ; parts++ {
		p, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if parts >= 24+upstreammedia.MaxImageEditReferences || len(fields) >= 24 || len(p.Header.Values("Content-Transfer-Encoding")) != 0 || len(p.Header.Values("Content-Disposition")) != 1 {
			return nil, generation.ErrStoreInput
		}
		disposition, params, err := mime.ParseMediaType(p.Header.Get("Content-Disposition"))
		if err != nil || disposition != "form-data" {
			return nil, generation.ErrStoreInput
		}
		field := params["name"]
		filename, file := params["filename"]
		image := field == "image" || field == "image[]"
		if image && (!file || filename == "" || formField != "" && field != formField || len(images) >= upstreammedia.MaxImageEditReferences) {
			return nil, generation.ErrStoreInput
		}
		if !generation.ValidRawMediaFieldName(field) || fields[field] != nil || field == "images" {
			return nil, generation.ErrStoreInput
		}
		limit := int64(64 << 10)
		if image {
			// Bound decoded multipart bytes so the internal base64 payload fits
			// the total request budget. The saved slot's own limit is checked by
			// the generation service after resolving the offering.
			limit = (requestlimit.GenerationBytes-(2<<20))/4*3 - totalImageBytes
		}
		data, err := io.ReadAll(io.LimitReader(p, limit+1))
		if err != nil {
			return nil, err
		}
		if image && int64(len(data)) > limit {
			return nil, errRawImageFileTooLarge
		}
		if image && len(data) == 0 || int64(len(data)) > limit {
			return nil, generation.ErrStoreInput
		}
		if image {
			// The service validates bytes and chooses its own outgoing filename.
			totalImageBytes += int64(len(data))
			images = append(images, base64.StdEncoding.EncodeToString(data))
			formField = field
		} else if !file && utf8.Valid(data) {
			if field == "n" {
				n, err := strconv.ParseUint(string(data), 10, 64)
				if err != nil || n == 0 {
					return nil, generation.ErrStoreInput
				}
				fields[field], _ = json.Marshal(n)
			} else {
				if typ, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type")); typ == "application/json" {
					if !json.Valid(data) {
						return nil, generation.ErrStoreInput
					}
					fields[field] = data
				} else {
					fields[field], _ = json.Marshal(string(data))
				}
			}
		} else {
			return nil, generation.ErrStoreInput
		}
	}
	if len(images) == 0 {
		return nil, generation.ErrStoreInput
	}
	if len(images) == 1 {
		fields["image"], _ = json.Marshal(images[0]) // keep historical idempotency
	} else {
		fields["images"], _ = json.Marshal(images)
	}
	if _, err := io.Copy(io.Discard, body); err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

func rawMediaStatus(service RawMediaService, protocol generation.RawMediaProtocol) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, keyID, ok := rawMediaActor(c)
		if !ok {
			return
		}
		id := c.Param("id")
		if !requiredID(c, id) {
			return
		}
		res, err := service.ReadRawMedia(c.Request.Context(), userID, keyID, id, protocol)
		writeRawMedia(c, service, userID, keyID, protocol, res, err, "url")
	}
}

func writeImageSizeError(c *gin.Context, jobID string) {
	writeImageSizeMessage(c, jobID, upstreammedia.ImageRequestTooLargeMessage)
}

func writeImageSizeMessage(c *gin.Context, jobID, message string) {
	if jobID != "" {
		c.Header("X-Generation-Job-Id", jobID)
	}
	c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": gin.H{"message": message}})
}

func writeRawMedia(c *gin.Context, service RawMediaService, userID, keyID string, protocol generation.RawMediaProtocol, res generation.SubmitResult, err error, responseFormat string) {
	if errors.Is(err, upstreammedia.ErrImageRequestTooLarge) {
		writeImageSizeError(c, res.JobID)
		return
	}
	var available struct {
		Download bool `json:"download_available"`
	}
	_ = json.Unmarshal(res.Output, &available)
	knownPending := errors.Is(err, generation.ErrReconciliation) && (res.Status == "running" || res.Status == "settlement_pending" || available.Download)
	if err != nil && res.UpstreamHTTPStatus >= 400 {
		c.Set("video_rejection", gin.H{"stage": "upstream_response", "reason": "upstream_http_status", "upstream_status": res.UpstreamHTTPStatus})
		_, code, message, param := publicUpstreamTextError(http.StatusBadRequest, res.UpstreamErrorBody)
		status := res.UpstreamHTTPStatus
		c.Set("generation_error_code", code)
		if res.JobID != "" {
			c.Header("X-Generation-Job-Id", res.JobID)
		}
		detail := gin.H{"code": code, "message": message}
		if param != "" {
			detail["param"] = param
		}
		c.JSON(status, gin.H{"error": detail})
		return
	}
	if res.JobID == "" || err != nil && !knownPending {
		if err == nil {
			err = generation.ErrServiceUnavailable
		}
		if res.JobID != "" {
			status, code, message := generationErrorDetails(err)
			c.Set("generation_error_code", code)
			recordVideoRejection(c, err)
			c.Header("X-Generation-Job-Id", res.JobID)
			c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}, "task_id": res.JobID, "status": res.Status})
		} else {
			generationError(c, err)
		}
		return
	}
	c.Header("X-Generation-Job-Id", res.JobID)
	if err == nil && c.Request.Method == http.MethodPost &&
		(protocol == generation.RawImageGeneration || protocol == generation.RawImageEdit) && len(res.InlineImages) > 0 {
		data := make([]gin.H, 0, len(res.InlineImages))
		for _, image := range res.InlineImages {
			if _, err := media.ValidateImage(image); err != nil {
				generationError(c, generation.ErrEvidence)
				return
			}
			data = append(data, gin.H{"b64_json": base64.StdEncoding.EncodeToString(image)})
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"created": time.Now().Unix(), "data": data})
		return
	}
	if err == nil && c.Request.Method == http.MethodPost && protocol != generation.RawVideo && len(res.InlineImage) > 0 {
		contentType, err := media.ValidateImage(res.InlineImage)
		if err != nil {
			generationError(c, generation.ErrEvidence)
			return
		}
		c.Header("Cache-Control", "no-store")
		result := gin.H{}
		if protocol != generation.RawGeminiImage {
			result["created"] = time.Now().Unix()
		}
		writeEncodedImage(result, protocol, res.InlineImage, contentType)
		c.JSON(http.StatusOK, result)
		return
	}
	phase, progress := "processing", 0
	switch res.Status {
	case "submitting":
		phase = "queued"
	case "submit_unknown":
		phase = "submit_unknown"
	case "succeeded":
		phase, progress = "succeeded", 100
	case "failed", "expired":
		phase = "failed"
	}
	if available.Download && phase != "failed" {
		phase, progress = "succeeded", 100 // Native status describes the result, not the ledger.
	}
	result := gin.H{"created": time.Now().Unix(), "status": phase}
	if protocol == generation.RawGeminiImage {
		result = gin.H{}
	}
	status := http.StatusOK
	if c.Request.Method == http.MethodPost && (phase == "queued" || phase == "processing") {
		status = http.StatusAccepted
	}
	if protocol == generation.RawVideo {
		delete(result, "created")
		if phase == "processing" || phase == "submit_unknown" || phase == "succeeded" && !available.Download {
			result["status"] = "in_progress"
		}
		if phase == "succeeded" && available.Download {
			result["status"] = "completed"
		}
		result["id"], result["object"], result["progress"] = res.JobID, "video", progress
		if phase == "succeeded" && available.Download {
			link := res.VideoURL
			if link == "" {
				var ok bool
				link, ok = rawResultURL(c, service, userID, keyID, res.JobID)
				if !ok {
					return
				}
			}
			result["result_url"] = link
		}
	} else if phase == "succeeded" && available.Download {
		if protocol != generation.RawGeminiImage && (responseFormat != "b64_json" || res.DirectImageURLs) {
			urls := res.ImageURLs
			if len(urls) == 0 {
				link, ok := rawResultURL(c, service, userID, keyID, res.JobID)
				if !ok {
					return
				}
				urls = []string{link}
			}
			data := make([]gin.H, 0, len(urls))
			for _, link := range urls {
				data = append(data, gin.H{"url": link})
			}
			result["data"] = data
		} else if protocol != generation.RawGeminiImage {
			if images, ok := service.(interface {
				RawMediaImages(context.Context, string, string, string, generation.RawMediaProtocol) ([][]byte, error)
			}); ok {
				all, err := images.RawMediaImages(c.Request.Context(), userID, keyID, res.JobID, protocol)
				if err != nil || len(all) == 0 {
					if err == nil {
						err = generation.ErrEvidence
					}
					status, code, message := generationErrorDetails(err)
					c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}, "id": res.JobID})
					return
				}
				data := make([]gin.H, 0, len(all))
				for _, image := range all {
					if _, err := media.ValidateImage(image); err != nil {
						generationError(c, generation.ErrEvidence)
						return
					}
					data = append(data, gin.H{"b64_json": base64.StdEncoding.EncodeToString(image)})
				}
				result["data"] = data
				c.JSON(http.StatusOK, result)
				return
			}
			data, contentType, err := service.RawMediaContent(c.Request.Context(), userID, keyID, res.JobID, protocol)
			if err != nil {
				status, code, message := generationErrorDetails(err)
				c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}, "task_id": res.JobID})
				return
			}
			if _, err := media.ValidateImage(data); err != nil {
				generationError(c, generation.ErrEvidence)
				return
			}
			writeEncodedImage(result, protocol, data, contentType)
		}
	}
	c.JSON(status, result)
}

func rawResultURL(c *gin.Context, service RawMediaService, user, key, job string) (string, bool) {
	links, ok := service.(interface {
		MediaURL(context.Context, string, string, string) (string, error)
	})
	if !ok {
		generationError(c, generation.ErrServiceUnavailable)
		return "", false
	}
	link, err := links.MediaURL(c.Request.Context(), user, key, job)
	if err != nil {
		generationError(c, err)
		return "", false
	}
	return link, true
}

func writeEncodedImage(result gin.H, protocol generation.RawMediaProtocol, data []byte, contentType string) {
	encoded := base64.StdEncoding.EncodeToString(data)
	if protocol == generation.RawGeminiImage {
		result["candidates"] = []gin.H{{"content": gin.H{"role": "model", "parts": []gin.H{{"inlineData": gin.H{"mimeType": contentType, "data": encoded}}}}}}
	} else {
		result["data"] = []gin.H{{"b64_json": encoded}}
	}
}
