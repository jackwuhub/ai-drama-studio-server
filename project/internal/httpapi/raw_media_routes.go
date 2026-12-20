package httpapi

import (
	"bytes"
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

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

const (
	rawMediaBodyLimit           = 1 << 20
	rawVideoMultipartMax        = 24 << 20
	rawVideoFilePartMax         = 20 << 20
	rawVideoTextPartMax         = 64 << 10
	rawVideoMultipartParts      = aicost.MaxVideoMultipartParts
	rawVideoUpscaleMultipartMax = generation.VideoUpscaleMaxFileBytes + 1<<20
)

var errRawVideoPartTooLarge = errors.New("video multipart part too large")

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
	group.GET("/images/generations/:id", rawMediaStatus(service, generation.RawImageGeneration))
	group.GET("/images/generations/:id/content", rawMediaDownload(service, generation.RawImageGeneration))
	group.GET("/videos/:id", rawMediaStatus(service, generation.RawVideo))
	group.GET("/videos/:id/content", rawMediaDownload(service, generation.RawVideo))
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
	return rawMediaSubmitForModel(service, protocol, "")
}

// Gemini's combined gateway has already authorized the resolved model ID.
func rawMediaSubmitForModel(service RawMediaService, protocol generation.RawMediaProtocol, resolvedGeminiModel string) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, keyID, ok := rawMediaActor(c)
		if !ok {
			return
		}
		idem := "media_" + rand.Text()
		if values := c.Request.Header.Values("Idempotency-Key"); len(values) != 0 {
			if len(values) != 1 || values[0] == "" || len(values[0]) > 128 || strings.TrimSpace(values[0]) != values[0] || strings.ContainsAny(values[0], "\r\n\x00,") {
				generationError(c, generation.ErrStoreInput)
				return
			}
			idem = values[0]
		}
		modelID := resolvedGeminiModel
		if protocol == generation.RawGeminiImage && modelID == "" {
			var found bool
			modelID, found = strings.CutSuffix(c.Param("action"), ":generateContent")
			if !found || modelID == "" || strings.Contains(modelID, ":") {
				generationError(c, jobs.ErrNotFound)
				return
			}
			var err error
			modelID, err = resolvePublicModelName(c, modelID)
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
		var payload []byte
		var videoFiles []aicost.VideoUpload
		var responseFormat string
		bodyLimit, limitMessage := int64(rawMediaBodyLimit), "媒体请求不得超过 1 MiB"
		videoMultipart := contentType == "multipart/form-data" && protocol == generation.RawVideo
		if videoMultipart {
			bodyLimit, limitMessage = rawVideoUpscaleMultipartMax, "超分视频表单请求不得超过 80 MB 加 1 MiB 表单开销"
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, bodyLimit)
		switch contentType {
		case "application/json":
			if protocol == generation.RawImageEdit {
				authError(c, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "该图片编辑协议需要 multipart/form-data")
				return
			}
			payload, err = io.ReadAll(c.Request.Body)
		case "multipart/form-data":
			if !videoMultipart && protocol != generation.RawImageEdit {
				authError(c, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "此接口不接受文件代上传，请使用已有公网素材地址")
				return
			}
			if params["boundary"] == "" || len(params["boundary"]) > 70 {
				authError(c, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "multipart/form-data 缺少有效的 boundary")
				return
			}
			if videoMultipart {
				if c.Request.ContentLength > bodyLimit {
					err = &http.MaxBytesError{Limit: bodyLimit}
				} else {
					payload, videoFiles, err = readRawVideoMultipart(c.Request.Body, params["boundary"], c.Request.ContentLength, func(model string) (string, error) {
						return resolvePublicModelName(c, model)
					})
				}
			} else {
				payload, err = readRawImageEdit(c.Request.Body, params["boundary"])
			}
		default:
			authError(c, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "此接口不接受该内容类型")
			return
		}
		if err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				if videoMultipart && limit.Limit == rawVideoMultipartMax {
					limitMessage = "普通视频表单请求不得超过 24 MiB；超分大文件须先提交 model 字段"
				}
				authError(c, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", limitMessage)
			} else if errors.Is(err, errRawVideoPartTooLarge) {
				authError(c, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "视频表单分段过大")
			} else if errors.Is(err, models.ErrCatalogStorage) || errors.Is(err, models.ErrPublicModelNotFound) {
				generationError(c, err)
			} else {
				generationError(c, generation.ErrStoreInput)
			}
			return
		}
		fields, err := generation.DecodeRawMediaObject(payload)
		if err != nil {
			generationError(c, err)
			return
		}
		skill, err := takeGatewaySkill(fields)
		if err != nil {
			generationError(c, generation.ErrStoreInput)
			return
		}
		// For the OpenAI-shaped protocols, the raw submitter expects the ID in
		// the body. Video multipart already resolved it before checking limits.
		rewrite := skill != nil
		if protocol != generation.RawGeminiImage && !videoMultipart {
			var name string
			if json.Unmarshal(fields["model"], &name) == nil && validRawMediaModelName(name) {
				internal, err := resolvePublicModelName(c, name)
				if err != nil {
					generationError(c, err)
					return
				}
				if internal != name {
					fields["model"], _ = json.Marshal(internal)
					rewrite = true
				}
			}
		}
		if rewrite {
			payload, _ = json.Marshal(fields)
		}
		_ = json.Unmarshal(fields["response_format"], &responseFormat)
		c.Header("Idempotency-Key", idem)
		res, err := service.SubmitRawMedia(c.Request.Context(), generation.RawMediaRequest{UserID: userID,
			KeyID: keyID, IdempotencyKey: idem, ModelID: modelID, Protocol: protocol, Body: payload, VideoFiles: videoFiles, VideoMultipart: videoMultipart, Skill: skill})
		if res.JobID != "" && !res.Replayed {
			c.Set(operationResource, res.JobID)
		}
		writeRawMedia(c, service, userID, keyID, protocol, res, err, responseFormat)
	}
}

func rawVideoMultipartReference(field string) (reference, list bool) {
	switch field {
	case "image", "start_frame", "end_frame":
		return true, false
	case "images", "reference_images", "videos", "audios", "audio_reference":
		return true, true
	default:
		return false, false
	}
}

func validRawMediaModelName(name string) bool {
	return name != "" && len(name) <= 160 && strings.TrimSpace(name) == name && !strings.ContainsRune(name, 0)
}

// Keep the legacy wire cap until the parser has read an exact upscale model.
// A form that needs the enlarged limits must send model before the large file.
type rawVideoMultipartBody struct {
	input        io.Reader
	limit, count int64
	overflow     bool
}

func (r *rawVideoMultipartBody) Read(p []byte) (int, error) {
	if r.overflow {
		return 0, &http.MaxBytesError{Limit: r.limit}
	}
	remaining := r.limit - r.count
	if int64(len(p)) > remaining+1 {
		p = p[:remaining+1]
	}
	n, err := r.input.Read(p)
	if int64(n) > remaining {
		r.count = r.limit
		r.overflow = true
		return int(remaining), &http.MaxBytesError{Limit: r.limit}
	}
	var exceeded *http.MaxBytesError
	if errors.As(err, &exceeded) {
		r.overflow = true
	}
	r.count += int64(n)
	return n, err
}

func readRawVideoMultipart(input io.Reader, boundary string, contentLength int64, resolveModel func(string) (string, error)) (_ []byte, _ []aicost.VideoUpload, resultErr error) {
	bounded := &rawVideoMultipartBody{input: input, limit: rawVideoMultipartMax}
	defer func() {
		// The multipart parser can replace a read error with a syntax error.
		// Preserve the HTTP 413 result if the reader hit the wire cap.
		if bounded.overflow {
			resultErr = &http.MaxBytesError{Limit: bounded.limit}
		}
	}()
	reader := multipart.NewReader(bounded, boundary)
	fields := make(map[string]any)
	fileFields := make(map[string]bool)
	var files []aicost.VideoUpload
	var upscale bool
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
			limit = rawVideoFilePartMax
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
		if len(data) == 0 {
			return nil, nil, generation.ErrStoreInput
		}
		if file {
			fileFields[field] = true
			// Leave the media type, file contents and model limits to the service.
			files = append(files, aicost.VideoUpload{Field: field, Filename: filename, ContentType: part.Header.Get("Content-Type"), Data: data})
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
			if upscale {
				for name := range fields {
					if name != "model" && name != "resolution" && name != "fps" {
						return nil, nil, generation.ErrStoreInput
					}
				}
				if len(files) > 1 || len(files) == 1 && files[0].Field != "videos" {
					return nil, nil, generation.ErrStoreInput
				}
				bounded.limit = rawVideoUpscaleMultipartMax
			} else if contentLength > rawVideoMultipartMax {
				return nil, nil, &http.MaxBytesError{Limit: rawVideoMultipartMax}
			}
		case "prompt", "size", "aspect_ratio", "resolution", "response_format", "fps":
			fields[field] = value
		case "skill":
			if !json.Valid(data) {
				return nil, nil, generation.ErrStoreInput
			}
			fields[field] = json.RawMessage(data)
		case "seconds", "duration":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return nil, nil, generation.ErrStoreInput
			}
			fields[field] = n
		default:
			raw, _ := json.Marshal(value)
			if !generation.ValidRawMediaExtension(field, raw) {
				return nil, nil, generation.ErrStoreInput
			}
			fields[field] = value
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
	// already been counted by bounded, and need not be visited again.
	if _, err := io.Copy(io.Discard, bounded); err != nil {
		return nil, nil, err
	}
	payload, err := json.Marshal(fields)
	return payload, files, err
}

func readRawImageEdit(input io.Reader, boundary string) ([]byte, error) {
	reader := multipart.NewReader(input, boundary)
	fields := make(map[string]json.RawMessage)
	for {
		p, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(fields) >= 24 || len(p.Header.Values("Content-Transfer-Encoding")) != 0 || len(p.Header.Values("Content-Disposition")) != 1 {
			return nil, generation.ErrStoreInput
		}
		disposition, params, err := mime.ParseMediaType(p.Header.Get("Content-Disposition"))
		if err != nil || disposition != "form-data" {
			return nil, generation.ErrStoreInput
		}
		field := params["name"]
		filename, file := params["filename"]
		if field == "image[]" {
			field = "image"
		}
		if !generation.ValidRawMediaFieldName(field) || fields[field] != nil {
			return nil, generation.ErrStoreInput
		}
		limit := int64(64 << 10)
		if field == "image" {
			limit = (rawMediaBodyLimit * 3 / 4) - 4096
		}
		data, err := io.ReadAll(io.LimitReader(p, limit+1))
		if err != nil {
			return nil, err
		}
		if len(data) == 0 || int64(len(data)) > limit {
			return nil, generation.ErrStoreInput
		}
		if field == "image" && file && filename != "" {
			// The service validates bytes and chooses its own outgoing filename.
			fields[field], _ = json.Marshal(base64.StdEncoding.EncodeToString(data))
		} else if !file && field != "image" && utf8.Valid(data) {
			if field == "skill" {
				if !json.Valid(data) {
					return nil, generation.ErrStoreInput
				}
				fields[field] = json.RawMessage(data)
			} else if field == "n" && string(data) == "1" {
				fields[field] = json.RawMessage(`1`)
			} else {
				fields[field], _ = json.Marshal(string(data))
			}
		} else {
			return nil, generation.ErrStoreInput
		}
	}
	if fields["image"] == nil {
		return nil, generation.ErrStoreInput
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

func rawMediaDownload(service RawMediaService, protocol generation.RawMediaProtocol) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, keyID, ok := rawMediaActor(c)
		if !ok {
			return
		}
		id := c.Param("id")
		if !requiredID(c, id) {
			return
		}
		data, mime, err := service.RawMediaContent(c.Request.Context(), userID, keyID, id, protocol)
		if err != nil {
			generationError(c, err)
			return
		}
		c.Header("Content-Type", mime)
		c.Header("X-Content-Type-Options", "nosniff")
		http.ServeContent(c.Writer, c.Request, "", time.Time{}, bytes.NewReader(data))
	}
}

func writeRawMedia(c *gin.Context, service RawMediaService, userID, keyID string, protocol generation.RawMediaProtocol, res generation.SubmitResult, err error, responseFormat string) {
	knownPending := errors.Is(err, generation.ErrReconciliation) && (res.Status == "running" || res.Status == "settlement_pending")
	if res.JobID == "" || err != nil && !knownPending {
		if err == nil {
			err = generation.ErrServiceUnavailable
		}
		if res.JobID != "" {
			status, code, message := generationErrorDetails(err)
			c.Header("X-Generation-Job-Id", res.JobID)
			c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}, "task_id": res.JobID, "status": res.Status})
		} else {
			generationError(c, err)
		}
		return
	}
	c.Header("X-Generation-Job-Id", res.JobID)
	phase, progress := "processing", 0
	switch res.Status {
	case "submitting":
		phase = "queued"
	case "submit_unknown":
		phase = "submit_unknown"
	case "succeeded":
		phase, progress = "succeeded", 100
	case "failed":
		phase = "failed"
	}
	result := gin.H{"task_id": res.JobID, "status": phase}
	status := http.StatusOK
	if c.Request.Method == http.MethodPost && (phase == "queued" || phase == "processing") {
		status = http.StatusAccepted
	}
	var available struct {
		Download bool `json:"download_available"`
	}
	_ = json.Unmarshal(res.Output, &available)
	if protocol == generation.RawVideo {
		result["id"], result["object"], result["progress"] = res.JobID, "video", progress
		if phase == "succeeded" && available.Download {
			result["result_url"] = "/v1/videos/" + res.JobID + "/content"
		}
	} else if phase == "succeeded" && available.Download {
		if protocol != generation.RawGeminiImage && responseFormat == "url" {
			result["data"] = []gin.H{{"url": "/v1/images/generations/" + res.JobID + "/content"}}
		} else {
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
			encoded := base64.StdEncoding.EncodeToString(data)
			if protocol == generation.RawGeminiImage {
				result["candidates"] = []gin.H{{"content": gin.H{"role": "model", "parts": []gin.H{{"inlineData": gin.H{"mimeType": contentType, "data": encoded}}}}}}
			} else {
				result["data"] = []gin.H{{"b64_json": encoded}}
			}
		}
	}
	c.JSON(status, result)
}
