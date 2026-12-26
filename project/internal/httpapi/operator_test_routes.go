package httpapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"time"
	"unicode/utf8"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/operatortest"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/tempassets"
	"github.com/gin-gonic/gin"
)

func registerOperatorTestRoutes(admin *gin.RouterGroup, service *operatortest.Service, stores ...*tempassets.Store) {
	if service == nil {
		// A missing feature route misleadingly looks like an unknown model.
		unavailable := func(c *gin.Context) {
			authError(c, http.StatusServiceUnavailable, "MODEL_TEST_STORAGE_UNAVAILABLE", "模型测试服务未配置，请配置 APP_OPERATOR_TEST_DIR 后重启 API")
		}
		admin.GET("/model-tests/options", unavailable)
		admin.GET("/model-tests/skill-options", unavailable)
		admin.POST("/model-tests", unavailable)
		admin.GET("/model-tests", unavailable)
		admin.GET("/model-tests/:id", unavailable)
		admin.GET("/model-tests/:id/url", unavailable)
		return
	}
	admin.GET("/model-tests/options", func(c *gin.Context) {
		query, err := operatorTestQuery(c)
		if err != nil {
			operatorTestError(c, err)
			return
		}
		options, err := service.Options(c.Request.Context(), query.Get("model_id"))
		if err != nil {
			operatorTestError(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, gin.H{"modes": options.Modes, "template_version": options.TemplateVersion, "capabilities": options.Capabilities, "routes": options.Routes})
	})
	admin.GET("/model-tests/skill-options", func(c *gin.Context) {
		query, err := operatorTestQuery(c)
		if err != nil {
			operatorTestError(c, err)
			return
		}
		if len(query["mode"]) != 1 || query.Get("mode") == "" || len(query["stage"]) > 1 || (query.Has("stage") && query.Get("stage") == "") || len(query.Get("mode")) > 48 || len(query.Get("stage")) > 48 {
			operatorTestError(c, generation.ErrOperatorProbeSkill)
			return
		}
		options, err := service.SkillOptions(c.Request.Context(), query.Get("mode"), query.Get("stage"))
		if err != nil {
			operatorTestError(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, options)
	})
	// A corrupt or slow multipart upload must not allow unbounded concurrent
	// in-memory buffers. No ParseMultipartForm: it can spool raw files to disk.
	uploadSlots := make(chan struct{}, 2)
	admin.POST("/model-tests", func(c *gin.Context) {
		if _, err := operatorTestQuery(c); err != nil {
			operatorTestError(c, err)
			return
		}
		key := idempotency(c)
		if key == "" {
			return
		}
		select {
		case uploadSlots <- struct{}{}:
			defer func() { <-uploadSlots }()
		default:
			operatorTestError(c, operatortest.ErrBusy)
			return
		}
		// Bound slow uploads, without imposing a timeout on other routes or
		// relying solely on the proxy to release an occupied upload slot.
		controller := http.NewResponseController(c.Writer)
		if controller.SetReadDeadline(time.Now().Add(110*time.Second)) == nil {
			defer controller.SetReadDeadline(time.Time{})
		}
		in, err := readOperatorTestRequest(c)
		if err != nil {
			operatorTestError(c, err)
			return
		}
		result, err := service.StartConfigured(c.Request.Context(), OperatorID(c), key, in.model, in.mode, in.input)
		if err != nil {
			operatorTestError(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusAccepted, result)
	})
	admin.GET("/model-tests", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		values := c.QueryArray("attempt_key")
		if len(values) != 1 || values[0] == "" || len(values[0]) > 128 {
			authError(c, http.StatusUnprocessableEntity, "INVALID_INPUT", "测试编号无效")
			return
		}
		result, err := service.Lookup(OperatorID(c), values[0])
		if err != nil {
			operatorTestError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	admin.GET("/model-tests/:id", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		result, err := service.Status(OperatorID(c), c.Param("id"))
		if err != nil {
			operatorTestError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	admin.GET("/model-tests/:id/url", func(c *gin.Context) {
		if len(stores) == 0 || stores[0] == nil {
			authError(c, http.StatusServiceUnavailable, "MODEL_TEST_STORAGE_UNAVAILABLE", "测试结果链接托管未配置")
			return
		}
		owner, id := OperatorID(c), c.Param("id")
		data, mime, expires, err := service.Preview(owner, id)
		if err != nil {
			operatorTestError(c, err)
			return
		}
		// Journal IDs are hashes. Use a separate deterministic UUID for the
		// signed asset namespace, after checking the operator's journal access.
		hash := sha256.Sum256([]byte("operator-preview:" + id))
		job := fmt.Sprintf("%x-%x-%x-%x-%x", hash[0:4], hash[4:6], hash[6:8], hash[8:10], hash[10:16])
		asset, err := stores[0].ResultForJob(c.Request.Context(), owner, job, mime)
		if err != nil {
			assets, putErr := stores[0].PutResultUntil(c.Request.Context(), owner, job, tempassets.Upload{Field: "preview", MIME: mime, Data: data}, expires)
			if putErr != nil {
				generationError(c, generation.ErrServiceUnavailable)
				return
			}
			asset = assets[0]
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, gin.H{"url": asset.URL})
	})
}

const (
	operatorTestMaxFileBytes    = 80_000_000
	operatorTestMaxBodyBytes    = requestlimit.GenerationBytes
	operatorTestMaxRequestBytes = 128 << 10
	operatorTestMaxParts        = 501 // 5 supported file field types, up to 100 each, plus request
)

var errOperatorTestPriceUnsupported = errors.New("operator connectivity test does not accept a price version")

type operatorTestRequest struct {
	model, mode string
	input       generation.ConfiguredProbeInput
}

func operatorTestQuery(c *gin.Context) (url.Values, error) {
	// URL.Query drops malformed values. Do not let an invalid explicit price
	// query be silently treated as a price-free request.
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if query.Has("price_version_id") {
		return nil, errOperatorTestPriceUnsupported
	}
	if err != nil || query.Has("candidate_channel") {
		return nil, generation.ErrOperatorProbeInput
	}
	return query, nil
}

func readOperatorTestRequest(c *gin.Context) (operatorTestRequest, error) {
	var request operatorTestRequest
	if c.Request.ContentLength > operatorTestMaxBodyBytes {
		return request, &http.MaxBytesError{Limit: operatorTestMaxBodyBytes}
	}
	contentType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || contentType != "multipart/form-data" {
		return request, generation.ErrOperatorProbeInput
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, operatorTestMaxBodyBytes)
	reader, err := c.Request.MultipartReader()
	if err != nil {
		return request, generation.ErrOperatorProbeInput
	}
	var metadata []byte
	files := make(map[string][][]byte)
	var totalFileBytes int64
	for count := 0; ; count++ {
		// NextRawPart avoids implicit transfer decoding: input identity binds
		// the exact uploaded bytes, not a MIME header or client filename.
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return request, operatorTestMultipartError(err)
		}
		if count >= operatorTestMaxParts || part.Header.Get("Content-Transfer-Encoding") != "" {
			return request, generation.ErrOperatorProbeInput
		}
		dispositions := part.Header.Values("Content-Disposition")
		if len(dispositions) != 1 {
			return request, generation.ErrOperatorProbeInput
		}
		disposition, params, err := mime.ParseMediaType(dispositions[0])
		if err != nil || disposition != "form-data" {
			return request, generation.ErrOperatorProbeInput
		}
		field, filename := params["name"], params["filename"]
		if field == "price_version_id" {
			return request, errOperatorTestPriceUnsupported
		}
		if field == "request" {
			if _, isFile := params["filename"]; metadata != nil || isFile {
				return request, generation.ErrOperatorProbeInput
			}
			metadata, err = readOperatorTestPart(part, operatorTestMaxRequestBytes)
			if err != nil {
				return request, err
			}
			continue
		}
		if field == "" || len(field) > 48 || filename == "" || len(files[field]) >= 100 {
			return request, generation.ErrOperatorProbeInput
		}
		file, err := readOperatorTestPart(part, operatorTestMaxFileBytes-totalFileBytes)
		if err != nil {
			return request, err
		}
		files[field] = append(files[field], file) // repetition order within a field is significant
		totalFileBytes += int64(len(file))
	}
	// For chunked bodies, enforce the cap even if a final boundary is
	// followed by an epilogue. The underlying reader counts buffered bytes.
	if _, err := io.Copy(io.Discard, c.Request.Body); err != nil {
		return request, operatorTestMultipartError(err)
	}
	request, err = decodeOperatorTestRequest(metadata)
	request.input.Files = files
	return request, err
}

func readOperatorTestPart(part io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(part, limit+1))
	if err != nil {
		return nil, operatorTestMultipartError(err)
	}
	if int64(len(data)) > limit {
		return nil, &http.MaxBytesError{Limit: limit}
	}
	return data, nil
}

func operatorTestMultipartError(err error) error {
	var limit *http.MaxBytesError
	if errors.As(err, &limit) || errors.Is(err, multipart.ErrMessageTooLarge) {
		return &http.MaxBytesError{Limit: operatorTestMaxBodyBytes}
	}
	return generation.ErrOperatorProbeInput
}

func decodeOperatorTestRequest(data []byte) (operatorTestRequest, error) {
	var request operatorTestRequest
	obj, err := operatorTestJSONObject(data)
	if err != nil {
		return request, err
	}
	if _, explicit := obj["price_version_id"]; explicit {
		return request, errOperatorTestPriceUnsupported
	}
	for key := range obj {
		switch key {
		case "model_id", "mode", "template_version", "template", "parameters", "stream", "skill", "candidate_channel":
		default:
			return request, generation.ErrOperatorProbeInput
		}
	}
	maxModelBytes := 160
	if raw := obj["candidate_channel"]; raw != nil {
		if json.Unmarshal(raw, &request.input.CandidateChannel) != nil || request.input.CandidateChannel == "" || len(request.input.CandidateChannel) > 48 || obj["template"] == nil {
			return request, generation.ErrOperatorProbeInput
		}
		maxModelBytes = 200
	}
	if json.Unmarshal(obj["model_id"], &request.model) != nil || request.model == "" || len(request.model) > maxModelBytes ||
		json.Unmarshal(obj["mode"], &request.mode) != nil || request.mode == "" || len(request.mode) > 48 {
		return request, generation.ErrOperatorProbeInput
	}
	if raw := obj["stream"]; raw != nil {
		if !generation.IsConfiguredTextProbeMode(request.mode) || json.Unmarshal(raw, &request.input.Stream) != nil || request.input.Stream == nil {
			return request, generation.ErrOperatorProbeInput
		}
	}
	if raw := obj["skill"]; raw != nil {
		request.input.Skill, err = decodeOperatorTestSkill(raw)
		if err != nil {
			return request, err
		}
	}
	if raw := obj["template"]; raw != nil {
		if obj["template_version"] != nil {
			return request, generation.ErrOperatorProbeInput
		}
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if err := d.Decode(&request.input.Template); err != nil || request.input.Template == nil || request.input.Template.ModelID != request.model {
			return request, generation.ErrOperatorProbeInput
		}
	} else if err := json.Unmarshal(obj["template_version"], &request.input.TemplateVersion); err != nil || request.input.TemplateVersion <= 0 {
		return request, generation.ErrOperatorProbeTemplate
	}
	request.input.Parameters, err = operatorTestJSONObject(obj["parameters"])
	return request, err
}

func decodeOperatorTestSkill(data []byte) (*generation.OperatorProbeSkill, error) {
	obj, err := operatorTestJSONObject(data)
	if err != nil {
		return nil, generation.ErrOperatorProbeSkill
	}
	var skill generation.OperatorProbeSkill
	for key, raw := range obj {
		var field *string
		switch key {
		case "stage":
			field = &skill.Stage
		case "asset_kind":
			field = &skill.AssetKind
		case "source_mode":
			field = &skill.SourceMode
		case "option_ids":
			if json.Unmarshal(raw, &skill.OptionIDs) != nil || skill.OptionIDs == nil || len(skill.OptionIDs) > 4 {
				return nil, generation.ErrOperatorProbeSkill
			}
			for _, id := range skill.OptionIDs {
				if id == "" || len(id) > 100 {
					return nil, generation.ErrOperatorProbeSkill
				}
			}
			continue
		default:
			return nil, generation.ErrOperatorProbeSkill
		}
		if json.Unmarshal(raw, field) != nil || *field == "" || len(*field) > 48 {
			return nil, generation.ErrOperatorProbeSkill
		}
	}
	if skill.Stage == "" {
		return nil, generation.ErrOperatorProbeSkill
	}
	return &skill, nil
}

// Decode exact object keys without Go's permissive last-wins behavior. All
// nested parameter values are passed to the shared template validator.
func operatorTestJSONObject(data []byte) (map[string]json.RawMessage, error) {
	if !utf8.Valid(data) {
		return nil, generation.ErrOperatorProbeInput
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, generation.ErrOperatorProbeInput
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] != nil {
			return nil, generation.ErrOperatorProbeInput
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, generation.ErrOperatorProbeInput
		}
		fields[name] = value
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return nil, generation.ErrOperatorProbeInput
	}
	return fields, nil
}

func operatorTestError(c *gin.Context, err error) {
	var blocker *models.ActivationBlocker
	var problem *modeltemplate.Problem
	var limit *http.MaxBytesError
	switch {
	case errors.As(err, &limit):
		authError(c, 413, "REQUEST_TOO_LARGE", "测试素材或表单超过上传大小限制")
	case errors.Is(err, operatortest.ErrNotFound):
		authError(c, 404, "NOT_FOUND", "测试记录或结果不存在")
	case errors.Is(err, operatortest.ErrConflict):
		authError(c, 409, "IDEMPOTENCY_CONFLICT", "测试请求编号已用于其他请求")
	case errors.Is(err, operatortest.ErrBusy):
		authError(c, 429, "MODEL_TEST_BUSY", "当前有测试正在执行，请稍后再试")
	case errors.Is(err, generation.ErrOperatorProbeMode):
		authError(c, 422, "MODEL_TEST_MODE_UNAVAILABLE", "该模型当前配置不支持此测试模式")
	case errors.Is(err, generation.ErrOperatorProbeSkill):
		authError(c, 422, "MODEL_TEST_SKILL_INVALID", "Skill 阶段或选项不可用，或缺少提示词；没有发起上游测试")
	case errors.Is(err, generation.ErrOperatorProbeSkillCatalog):
		authError(c, 503, "MODEL_TEST_SKILL_UNAVAILABLE", "Skill 目录或内容暂不可用；没有发起上游测试")
	case errors.Is(err, generation.ErrOperatorProbeSource):
		authError(c, 422, "MODEL_TEST_SOURCE_REQUIRED", "此模式需要测试源素材及已配置的临时 HTTPS 托管；没有发起上游测试")
	case errors.Is(err, generation.ErrOperatorProbeChannel):
		authError(c, 422, "MODEL_TEST_CHANNEL_UNAVAILABLE", "所选上游渠道不可用于此测试；没有发起上游测试")
	case errors.Is(err, generation.ErrOperatorProbeModelInvisible):
		authError(c, 422, "MODEL_TEST_MODEL_NOT_VISIBLE", "所选上游渠道看不到此模型 ID；没有发起上游测试")
	case errors.Is(err, generation.ErrOperatorProbeVisibilityUnavailable):
		authError(c, 502, "MODEL_TEST_VISIBILITY_UNAVAILABLE", "暂时无法验证所选渠道中的模型；没有发起上游测试")
	case errors.Is(err, errOperatorTestPriceUnsupported):
		authError(c, 409, "MODEL_TEST_PRICE_UNAVAILABLE", "连通性测试不接受价格版本；没有发起上游测试")
	case errors.Is(err, generation.ErrOperatorProbeTemplate), errors.Is(err, modeltemplate.ErrConflict):
		authError(c, 409, "MODEL_TEST_TEMPLATE_UNAVAILABLE", "请加载或保存当前模型能力模板后重试；没有发起上游测试")
	case errors.As(err, &problem):
		c.JSON(422, gin.H{"error": gin.H{"code": "MODEL_TEST_INPUT_INVALID", "message": problem.Message, "field": problem.Field}})
	case errors.Is(err, generation.ErrOperatorProbeInput), errors.Is(err, modeltemplate.ErrInvalid):
		authError(c, 422, "MODEL_TEST_INPUT_INVALID", "请使用当前模型能力模板提交参数和测试素材")
	case errors.Is(err, modeltemplate.ErrNotFound):
		authError(c, 404, "MODEL_NOT_FOUND", "模型尚未同步或不存在")
	case errors.Is(err, modeltemplate.ErrStorage):
		authError(c, 503, "TEMPLATE_STORAGE_UNAVAILABLE", "能力模板存储不可用，请检查迁移33及数据库连接")
	case errors.As(err, &blocker):
		authError(c, 422, "MODEL_TEST_MODE_UNAVAILABLE", blocker.Reason)
	case errors.Is(err, models.ErrCatalogForbidden):
		authError(c, 403, "FORBIDDEN", "无权启动此测试")
	case errors.Is(err, models.ErrCatalogInput):
		authError(c, 422, "INVALID_INPUT", "模型无效")
	case errors.Is(err, models.ErrCatalogStorage):
		authError(c, 503, "MODEL_TEST_STORAGE_UNAVAILABLE", "测试所需的模型配置暂不可用")
	case errors.Is(err, operatortest.ErrStorage):
		authError(c, 503, "MODEL_TEST_STORAGE_UNAVAILABLE", "运营测试记录暂不可用")
	default:
		generationError(c, err)
	}
}
