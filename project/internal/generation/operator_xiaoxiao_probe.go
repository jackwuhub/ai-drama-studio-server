package generation

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/xiaoxiao"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

const xiaoxiaoProbePollingInterval = 5 * time.Second

// The configured connectivity test is separate from production settlement and
// publication verification. Its transport still uses the configured provider.
type xiaoxiaoConfiguredProbe interface {
	ProbeChat(context.Context, json.RawMessage, bool, func([]byte) error) (textstream.Result, error)
	ProbeImage(context.Context, json.RawMessage, []upstreammedia.ImageEditReference) (upstreammedia.ImageResult, error)
	ProbeVideo(context.Context, json.RawMessage) (upstreammedia.VideoResult, error)
	ProbeVideoStatus(context.Context, string) (upstreammedia.VideoStatus, error)
	ProbeVideoContent(context.Context, string) ([]byte, error)
}

func (p *operatorProbePrepared) prepareXiaoxiaoConfigured(fields map[string]json.RawMessage, prompt, system string) error {
	p.body = make(map[string]json.RawMessage, len(fields)+3)
	for key, raw := range fields {
		wire := key
		if p.mode == ProbeText {
			switch key {
			case "prompt":
				continue
			case "max_output_tokens":
				wire = "max_tokens"
			case "stream", "messages":
				return probeProblem(key, "请使用测试表单的提示词、素材和流式开关")
			}
		} else if p.target.Capability == "video_generation" && key == "duration_seconds" {
			wire = "seconds"
		} else if p.target.Capability != "video_generation" && key == "count" {
			wire = "n"
		}
		if wire == "model" || p.body[wire] != nil {
			return probeProblem(key, "参数与模型或另一个请求字段重复")
		}
		name := strings.ToLower(wire)
		if p.mode != ProbeText && (models.IsVideoMaterial(name) || name == "mask" || name == "first_frame" || name == "last_frame" || name == "media") {
			return probeProblem(key, "参考素材请通过已配置的上传字段提交")
		}
		p.body[wire] = raw
	}
	if p.target.Capability == "video_generation" {
		// The template has already validated these values. Record them for
		// recovery without applying supplier catalog limits.
		_ = json.Unmarshal(p.body["seconds"], &p.requestedVideoSeconds)
		_ = json.Unmarshal(p.body["aspect_ratio"], &p.requestedVideoAspect)
		_ = json.Unmarshal(p.body["resolution"], &p.requestedVideoResolution)
	}
	if p.mode != ProbeText {
		return nil
	}
	var content any = prompt
	if len(p.textImages) != 0 {
		parts := []any{map[string]any{"type": "text", "text": prompt}}
		for _, image := range p.textImages {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:" + image.ContentType + ";base64," + base64.StdEncoding.EncodeToString(image.Data)}})
		}
		content = parts
	}
	messages := []map[string]any{}
	if system != "" {
		messages = append(messages, map[string]any{"role": "system", "content": system})
	}
	messages = append(messages, map[string]any{"role": "user", "content": content})
	p.body["messages"], _ = json.Marshal(messages)
	p.body["stream"], _ = json.Marshal(!p.nonStreamingText)
	p.upstream.stream = func(ctx context.Context, body []byte, emit func([]byte) error) (textstream.Result, error) {
		return p.xiaoxiaoProbe.ProbeChat(ctx, body, !p.nonStreamingText, emit)
	}
	return nil
}

func validXiaoxiaoProbeHosts(hosts []string) bool {
	return media.ValidateURL(xiaoxiao.BaseURL, hosts) == nil
}

func supportedXiaoxiaoProbe(model, mode, wire string, catalog json.RawMessage) bool {
	switch mode {
	case ProbeText:
		return (wire == wireOpenAIChat || wire == "") && models.XiaoxiaoExecutionProtocol(model, "text", catalog) == wireOpenAIChat
	case ProbeTextToImage:
		return (wire == "openai_images" || wire == "") && models.XiaoxiaoExecutionProtocol(model, "image_generation", catalog) == "openai_images"
	case ProbeTextToVideo:
		if wire != "openai_videos" {
			return false
		}
		_, ok := models.XiaoxiaoVideoExecutionContract(model, catalog)
		return ok || model == xiao.LegacyVideoModel
	default:
		return false
	}
}

func validBoundXiaoxiaoProbe(p *operatorProbePrepared) bool {
	switch p.mode {
	case ProbeText:
		return xiao.ValidChatRequest(p.body)
	case ProbeTextToImage:
		return models.XiaoxiaoApprovedImageSizes(p.target.Catalog, []string{p.requestedImageSize})
	case ProbeTextToVideo:
		return true // prepareXiaoxiaoProbeMedia enforces the video wire contract.
	}
	return false
}

// Both legacy publication diagnostics and configured tests use the published
// subset of the supplier's media API, before any diagnostic dispatch is allowed.
func (p *operatorProbePrepared) prepareXiaoxiaoProbeMedia() error {
	var prompt string
	if json.Unmarshal(p.body["prompt"], &prompt) != nil || strings.TrimSpace(prompt) == "" {
		return probeProblem("prompt", "笑笑媒体测试需要填写提示词")
	}
	switch p.mode {
	case ProbeTextToImage:
		for field := range p.body {
			switch field {
			case "prompt", "n", "size", "quality":
			default:
				return probeProblem(field, "笑笑图片测试不支持此参数")
			}
		}
		if p.body["size"] == nil {
			p.body["size"], _ = json.Marshal(xiao.DefaultImageSize)
		}
		_ = json.Unmarshal(p.body["size"], &p.requestedImageSize)
		if w, _ := xiao.ImageDimensions(p.requestedImageSize); w == 0 {
			return probeProblem("size", "笑笑图片测试仅支持目录明确列出的像素尺寸")
		}
		if raw := p.body["n"]; raw != nil && string(raw) != "1" {
			return probeProblem("count", "笑笑图片测试只支持单张图片")
		}
		p.body["n"] = json.RawMessage(`1`)
		return p.checkXiaoxiaoProbeImageQuality()
	case ProbeTextToVideo:
		if p.contract.XiaoxiaoVideo != nil {
			return p.prepareBoundXiaoxiaoVideo()
		}
		if !xiao.ValidVideoPrompt(prompt) {
			return probeProblem("prompt", "笑笑视频提示词最多 8000 字，且不得包含空字符")
		}
		for field := range p.body {
			switch field {
			case "prompt", "duration", "resolution", "aspect_ratio":
			default:
				return probeProblem(field, "笑笑视频测试不支持此参数")
			}
		}
		if json.Unmarshal(p.body["duration"], &p.requestedVideoSeconds) != nil || p.requestedVideoSeconds < xiao.MinVideoSeconds || p.requestedVideoSeconds > xiao.MaxVideoSeconds {
			return probeProblem("duration_seconds", "笑笑视频测试需要 4–30 的整数秒")
		}
		if raw := p.body["resolution"]; raw != nil && !rawStringIn(raw, xiao.VideoResolution) {
			return probeProblem("resolution", "笑笑视频测试只支持 480p")
		}
		if p.body["aspect_ratio"] == nil {
			p.body["aspect_ratio"], _ = json.Marshal(xiao.DefaultVideoRatio)
		}
		if json.Unmarshal(p.body["aspect_ratio"], &p.requestedVideoAspect) != nil || !xiao.ValidVideoAspect(p.requestedVideoAspect) {
			return probeProblem("aspect_ratio", "笑笑视频测试仅支持目录明确列出的画幅")
		}
		p.body["resolution"], _ = json.Marshal(xiao.VideoResolution)
	default:
		return ErrOperatorProbeMode
	}
	return nil
}

func (p *operatorProbePrepared) prepareBoundXiaoxiaoVideo() error {
	p.body["model"], _ = json.Marshal(p.target.Model)
	body, settings, ok := p.contract.XiaoxiaoVideo.Normalize(p.body)
	if !ok {
		return probeProblem("duration_seconds", "提示词、时长、分辨率或画幅不符合此型号已核实的视频协议。")
	}
	p.body = body
	p.requestedVideoSeconds, p.requestedVideoAspect, p.requestedVideoResolution = settings.Seconds, settings.AspectRatio, settings.Resolution
	return nil
}

func (p *operatorProbePrepared) checkXiaoxiaoProbeImageQuality() error {
	if raw := p.body["quality"]; raw != nil {
		catalog := p.target.Catalog
		if p.target.xiaoxiaoProbeCatalog != nil {
			catalog = p.target.xiaoxiaoProbeCatalog
		}
		if !rawStringIn(raw, models.XiaoxiaoImageQualityOptions(p.target.Model, catalog)...) {
			return probeProblem("quality", "此型号的目录未确认所选的同步单张出图质量。")
		}
		if count := p.body["n"]; count != nil && string(count) != "1" {
			return probeProblem("count", "此质量选项的测试仅支持单张图片。")
		}
		p.body["n"] = json.RawMessage(`1`)
	}
	return nil
}

func readXiaoxiaoImageQualityContract(d dispatchRecord, contract *dispatchContract) error {
	var input struct {
		Quote struct {
			Parameters map[string]json.RawMessage `json:"parameters"`
		} `json:"quote_contract"`
	}
	if json.Unmarshal(d.Constraints, &input) != nil {
		return ErrAdmission
	}
	if raw, ok := input.Quote.Parameters["quality"]; ok {
		var quality pricing.ParameterSpec
		if json.Unmarshal(raw, &quality) != nil || !validXiaoxiaoImageQualityContract(d, quality) {
			return ErrAdmission
		}
		contract.xiaoxiaoImageQuality = &quality
	}
	return nil
}

func validXiaoxiaoImageQualityContract(d dispatchRecord, spec pricing.ParameterSpec) bool {
	options := models.XiaoxiaoImageQualityOptions(d.Model, d.Catalog)
	if len(spec.Values) == 0 || spec.Boolean || spec.Minimum != 0 || spec.Maximum != 0 || spec.Step != 0 || len(spec.Numbers) != 0 ||
		spec.Default != "" && (!spec.Optional || !slices.Contains(spec.Values, spec.Default)) {
		return false
	}
	for i, value := range spec.Values {
		if !slices.Contains(options, value) || slices.Contains(spec.Values[:i], value) {
			return false
		}
	}
	return true
}

func bindXiaoxiaoImageQuality(body map[string]json.RawMessage, spec *pricing.ParameterSpec) error {
	raw, present := body["quality"]
	if spec == nil {
		if present {
			return ErrStoreInput
		}
		return nil
	}
	if present {
		if !rawStringIn(raw, spec.Values...) {
			return ErrStoreInput
		}
	} else if spec.Default != "" {
		body["quality"], _ = json.Marshal(spec.Default)
	} else if !spec.Optional {
		return ErrStoreInput
	}
	return nil
}

func validateXiaoxiaoMediaRequest(capability string, body map[string]json.RawMessage, specs ...*xiao.VideoContract) error {
	if capability == "video_generation" {
		if len(specs) > 0 && specs[0] != nil {
			fields, _, ok := specs[0].Normalize(body)
			if !ok {
				return ErrStoreInput
			}
			clear(body)
			for key, value := range fields {
				body[key] = value
			}
			return nil
		}
		if _, ok := xiao.VideoRequestSeconds(body); !ok {
			return ErrStoreInput
		}
		return nil
	}
	if capability == "image_generation" || capability == "image_edit" {
		fields, valid := xiao.NormalizeSingleImageRequest(body, capability == "image_generation")
		if !valid {
			return ErrStoreInput
		}
		body["n"], body["size"] = fields["n"], fields["size"]
		return nil
	}
	return ErrStoreInput
}
