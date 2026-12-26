package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
	"github.com/jackc/pgx/v5"
)

const xiaoxiaoPriceProvider = "xiaoxiao"

// xiaoxiaoLegacyPriceProtocol interprets pilot-only observations recorded
// before observations included their exact protocol and billing basis.
func xiaoxiaoLegacyPriceProtocol(model string) (protocol, capability string, unit pricing.Unit) {
	switch model {
	case "glm-5.3-flash":
		return "openai_chat", "text", pricing.Token
	case "gpt-image-2.6":
		return "openai_images", "image_generation", pricing.Request
	case "h3-video":
		return "openai_videos", "video_generation", pricing.Second
	default:
		return "", "", ""
	}
}

func xiaoxiaoCapabilityBillingUnit(capability string) pricing.Unit {
	switch capability {
	case "text":
		return pricing.Token
	case "image_generation", "image_edit":
		return pricing.Request
	case "video_generation":
		return pricing.Second
	}
	return ""
}

func xiaoxiaoOperatorTerms(source PriceSource, capability string, rule pricing.Rule) (CurrentConfiguration, error) {
	unit := xiaoxiaoCapabilityBillingUnit(capability)
	if video, ok := XiaoxiaoVideoExecutionContract(source.ModelID, source.Specification); capability == "video_generation" && ok {
		unit = video.BillingUnit
	}
	// Calculate strictly validates the selected tariff shape. Two-rate token
	// pricing uses aggregate input; the historical shape still requires all four.
	amount, err := pricing.Calculate(rule, pricing.Usage{})
	if err != nil || unit == "" || rule.Unit != unit || !validPoints(amount.String()) {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	source.Provider = xiaoxiaoPriceProvider
	if source.BillingMode != BillingXiaoxiaoStatement {
		source.BillingMode = BillingResponseUsage
		source.XiaoxiaoStatementMarkup = ""
	} else if _, ok := source.XiaoxiaoStatementPercent(); !ok {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	rawRule, err := json.Marshal(rule)
	if err != nil {
		return CurrentConfiguration{}, ErrCatalogStorage
	}
	rawSource, err := json.Marshal(source)
	if err != nil {
		return CurrentConfiguration{}, ErrCatalogStorage
	}
	return CurrentConfiguration{BillingUnit: string(rule.Unit), PricingRule: rawRule, UpstreamReference: rawSource}, nil
}

func xiaoxiaoCurrentPriceSource(ctx context.Context, db quoteReader, current CurrentConfiguration) (PriceSource, string, error) {
	var source PriceSource
	var capability string
	if len(current.UpstreamReference) > 0 {
		if strictJSON(current.UpstreamReference, &source) != nil || source.Provider != xiaoxiaoPriceProvider || current.VerifiedChannelScope != XiaoxiaoCatalogScope {
			return PriceSource{}, "", ErrCatalogInput
		}
		err := db.QueryRow(ctx, `SELECT capability FROM public.model_offerings WHERE id=$1 AND channel_scope=$2
			AND upstream_model_id=$3 AND upstream_snapshot_id=$4`, current.OfferingID, XiaoxiaoCatalogScope, source.ModelID, source.SnapshotID).Scan(&capability)
		if errors.Is(err, pgx.ErrNoRows) {
			return PriceSource{}, "", ErrCatalogNotFound
		}
		if err != nil {
			return PriceSource{}, "", err
		}
	} else {
		err := db.QueryRow(ctx, `SELECT o.upstream_snapshot_id::text,o.upstream_model_id,s.catalog_version,o.capability,
			(SELECT m FROM jsonb_array_elements(s.payload#>'{data,models}') m WHERE m->>'model_name'=o.upstream_model_id)
			FROM public.model_offerings o JOIN public.upstream_catalog_snapshots s ON s.id=o.upstream_snapshot_id
			WHERE o.id=$1 AND o.channel_scope=$2 AND s.source_scope=$2 AND s.fetch_status='succeeded'`, current.OfferingID, XiaoxiaoCatalogScope).
			Scan(&source.SnapshotID, &source.ModelID, &source.CatalogVersion, &capability, &source.Specification)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && !isConfigObject(source.Specification) {
			return PriceSource{}, "", ErrCatalogNotFound
		}
		if err != nil {
			return PriceSource{}, "", err
		}
	}
	return source, capability, nil
}

// XiaoxiaoResultHosts returns the exact server-configured media host allowlist.
func XiaoxiaoResultHosts() ([]string, error) {
	hosts := []string{"xiaoxiao.lat", "api.xiaoxiao.lat"}
	for _, host := range strings.FieldsFunc(os.Getenv("XIAOXIAO_MEDIA_HOSTS"), func(r rune) bool { return r == ',' || r == ' ' }) {
		host = strings.ToLower(strings.TrimSpace(host))
		if len(host) > 253 || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
			return nil, ErrActivationConfiguration
		}
		for _, label := range strings.Split(host, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' || strings.IndexFunc(label, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-')
			}) >= 0 {
				return nil, ErrActivationConfiguration
			}
		}
		if !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	return hosts, nil
}

// The verified video route exposes text prompts only. Optional reference slots
// in an older editor template can remain saved without being exposed at runtime.
func xiaoxiaoPromptVideoOptionalInputs(inputs []json.RawMessage) bool {
	seen := map[string]bool{}
	for _, raw := range inputs {
		var input VideoUploadInput
		if json.Unmarshal(raw, &input) != nil || input.Required || seen[input.Name] {
			return false
		}
		switch input.Name {
		case "reference_images", "reference_videos", "reference_audios":
			seen[input.Name] = true
		default:
			return false
		}
	}
	return true
}

func prepareXiaoxiaoExecution(c activationCandidate, next CurrentConfiguration, source PriceSource, rule pricing.Rule) (preparedActivation, error) {
	invalid := preparedActivation{}
	capability := c.Capability
	protocol := XiaoxiaoExecutionProtocol(c.UpstreamModel, capability, source.Specification)
	_, statement := source.XiaoxiaoStatementPercent()
	video, fixedVideo := XiaoxiaoVideoExecutionContract(c.UpstreamModel, source.Specification)
	fixedVideo = fixedVideo && capability == "video_generation"
	if capability == "video_generation" && !fixedVideo && len(source.XiaoxiaoCatalogVideoRates) > 0 {
		return prepareConfiguredXiaoxiaoVideo(c, next, source, rule)
	}
	unit := XiaoxiaoExecutionBillingUnit(capability)
	if fixedVideo {
		unit = video.BillingUnit
	}
	if statement {
		protocol = XiaoxiaoStatementExecutionProtocol(c.UpstreamModel, capability, source.Specification)
	}
	if source.Provider != xiaoxiaoPriceProvider || c.Scope != XiaoxiaoCatalogScope ||
		len(source.XiaoxiaoCatalogVideoRates) != 0 && (!statement || !fixedVideo || unit != pricing.Second) ||
		len(source.XiaoxiaoCatalogVideoTariffs) != 0 && (!statement || !fixedVideo) ||
		!statement && (source.BillingMode != BillingResponseUsage || source.XiaoxiaoStatementMarkup != "") || source.AICostBilling != nil ||
		source.LedgerOnly || source.PriceMultiplier != "" || source.ModelID != c.UpstreamModel || rule.Unit != unit {
		return invalid, ErrActivationConfiguration
	}
	if protocol == "" {
		return invalid, &ActivationBlocker{Reason: "此上游型号暂无可验证的请求协议及计费口径，可以保存草稿，但不能上架。"}
	}
	var template struct {
		Protocol      string `json:"operator_request_protocol"`
		SchemaVersion int    `json:"schema_version"`
		Capabilities  []struct {
			ID, Adapter string
			Inputs      []json.RawMessage
			Rules       []json.RawMessage
			Transport   string `json:"media_input_transport"`
			Parameters  []xiaoxiaoParameter
		} `json:"capabilities"`
	}
	isImage := capability == "image_generation" || capability == "image_edit"
	if json.Unmarshal(next.Specification, &template) != nil || template.SchemaVersion != 1 || len(template.Capabilities) != 1 ||
		template.Protocol != protocol && !(isImage && (template.Protocol == "openai_images" || template.Protocol == "openai_image_edit")) {
		return invalid, &ActivationBlocker{Reason: "保存的配置须与此型号已确认的请求接口一致。"}
	}
	selected := template.Capabilities[0]
	if fixedVideo && video.FramesOnly && !statement {
		var inputs []VideoUploadInput
		for _, raw := range selected.Inputs {
			var input VideoUploadInput
			if json.Unmarshal(raw, &input) != nil || (input.Name != "start_frame" && input.Name != "end_frame") || input.MaxCount != 1 {
				return invalid, ErrActivationConfiguration
			}
			inputs = append(inputs, input)
		}
		if len(inputs) == 0 || !slices.ContainsFunc(inputs, func(i VideoUploadInput) bool { return i.Name == "start_frame" && i.Required }) {
			return invalid, &ActivationBlocker{Reason: "首尾帧模型须配置必填首帧。"}
		}
	} else if fixedVideo && !statement && !xiaoxiaoPromptVideoOptionalInputs(selected.Inputs) {
		return invalid, &ActivationBlocker{Reason: "此型号已接通文生视频，参考素材的上游字段尚未接通。"}
	}
	if !isImage && capability != "text" && len(selected.Inputs) != 0 && !fixedVideo {
		return invalid, &ActivationBlocker{Reason: "此平台执行配置尚未接通参考素材。"}
	}
	if selected.Transport != "" && !(isImage && selected.Transport == "multipart") && !(fixedVideo && statement && selected.Transport == "url") || len(selected.Rules) != 0 && !(fixedVideo && statement) {
		return invalid, &ActivationBlocker{Reason: "当前笑笑接口不支持参考素材或组合规则。"}
	}
	contract, public := map[string]any{}, map[string]any{}
	if statement {
		contract["xiaoxiao_statement_billing"] = true
	}
	endpoint, label, maximum := capability, "", ""
	var usage pricing.Usage
	if capability != "text" {
		hosts, err := XiaoxiaoResultHosts()
		if err != nil {
			return invalid, err
		}
		contract["result_hosts"] = hosts
	}
	switch capability {
	case "text":
		if selected.ID != "text_chat" || selected.Adapter != "openai_chat" {
			return invalid, ErrActivationConfiguration
		}
		endpoint, label = "chat", publicTokenRateRule(rule)
		contract["text_wire_protocols"] = []string{"openai_chat"}
		contract["platform_text_nonstream_only"] = true
		contract["xiaoxiao_unlimited_text_output"] = true
		for _, f := range selected.Parameters {
			if f.Name != "temperature" {
				continue
			}
			for _, raw := range []json.RawMessage{f.Minimum, f.Maximum, f.Default} {
				var value *float64
				if !readTemperatureValue(raw, &value) || value != nil && (*value < 0 || *value > 2) {
					return invalid, &ActivationBlocker{Reason: "笑笑文本采样温度必须在 0–2 范围内。"}
				}
			}
			if f.Default != nil {
				contract["xiaoxiao_text_temperature_default"] = f.Default
			}
		}
		public["stream"] = false
	case "image_generation", "image_edit":
		if (selected.ID != "image_generation" && selected.ID != "image_edit") || selected.Adapter != "openai_image" || len(selected.Inputs) > 1 {
			return invalid, ErrActivationConfiguration
		}
		var modes []string
		var input VideoUploadInput
		if len(selected.Inputs) == 1 {
			if json.Unmarshal(selected.Inputs[0], &input) != nil || input.Name != "images" || input.MaxCount != 1 ||
				!XiaoxiaoCatalogSupportsImageEdit(c.UpstreamModel, source.Specification) {
				return invalid, ErrActivationConfiguration
			}
		}
		if (input.Name == "" || !input.Required && selected.ID == "image_generation") &&
			(statement && XiaoxiaoStatementExecutionProtocol(c.UpstreamModel, "image_generation", source.Specification) != "" ||
				!statement && XiaoxiaoExecutionProtocol(c.UpstreamModel, "image_generation", source.Specification) != "") {
			modes = append(modes, "image_generation")
		}
		if input.Name != "" {
			modes = append(modes, "image_edit")
			input.Name, input.Required = "image", true
			if !ValidImageEditSlot(&input, true, false) || input.MaxBytes > MaxImageEditBytes {
				return invalid, ErrActivationConfiguration
			}
			contract["platform_image_upload"] = input
		}
		if len(modes) == 0 {
			return invalid, ErrActivationConfiguration
		}
		usage.Requests = 1
		label = fmt.Sprintf("%s 积分 / 次", rule.PerRequest)
		contract["platform_image_modes"] = modes
		contract["platform_media_config_version"] = next.Revision + 1
		contract["platform_image_sync_only"] = true
		public["n"], public["prompt"] = 1, "text"
		params, err := xiaoxiaoMediaParameters("image_generation", selected.Parameters, contract, public, XiaoxiaoImageQualityOptions(c.UpstreamModel, source.Specification))
		if err != nil {
			return invalid, err
		}
		if !XiaoxiaoApprovedImageSizes(source.Specification, params["size"].Values) {
			return invalid, &ActivationBlocker{Reason: "选中的图片尺寸未在该上游型号的接口规格中确认。"}
		}
		maximum := XiaoxiaoImageBatchMaximum(source.Specification)
		if maximum == 0 {
			maximum = 1
		} else {
			contract["xiaoxiao_image_batch_max"] = maximum
		}
		params["n"] = pricing.ParameterSpec{Minimum: 1, Maximum: uint64(maximum), Default: "1"}
		contract["quote_contract"] = map[string]any{"fixed_maximum": 1, "platform_maximum": 1, "parameters": params}
	case "video_generation":
		if selected.ID != capability || selected.Adapter != "aicost_video" {
			return invalid, ErrActivationConfiguration
		}
		label = fmt.Sprintf("%s 积分 / 秒（480p）", rule.PerSecond)
		contract["platform_video_prompt"] = "required"
		contract["platform_video_uploads"] = map[string]any{}
		contract["platform_media_config_version"] = next.Revision + 1
		public["prompt"] = "text"
		if fixedVideo {
			if statement {
				video.Flexible = true
				var inputs []VideoUploadInput
				seen := map[string]bool{}
				for _, raw := range selected.Inputs {
					var input VideoUploadInput
					if json.Unmarshal(raw, &input) != nil || seen[input.Name] || !IsVideoMaterial(input.Name) {
						return invalid, ErrActivationConfiguration
					}
					if input.MaxCount == 0 {
						input.MaxCount = ConfiguredVideoSlotCount(input.Name)
					}
					if input.MaxBytes == 0 {
						input.MaxBytes = 20 << 20
					}
					if len(input.MIMETypes) == 0 {
						kind, _ := VideoMaterialSlot(input.Name)
						switch kind {
						case "image":
							input.MIMETypes = []string{"image/png", "image/jpeg", "image/webp"}
						case "video":
							input.MIMETypes = []string{"video/mp4"}
						case "audio":
							input.MIMETypes = []string{"audio/mpeg", "audio/wav"}
						}
					}
					inputs = append(inputs, input)
					seen[input.Name] = true
				}
				frozen, _ := json.Marshal(contract)
				var uploads map[string]json.RawMessage
				_ = json.Unmarshal(frozen, &uploads)
				if !freezeConfiguredVideoUploads(uploads, inputs, "url") {
					return invalid, ErrActivationConfiguration
				}
				contract["platform_video_uploads"] = uploads["platform_video_uploads"]
				contract["raw_video_sources"] = uploads["raw_video_sources"]
				contract["media_input_transport"] = "url"
				contract["xiaoxiao_flexible_video"] = true
			} else if video.FramesOnly {
				var inputs []VideoUploadInput
				for _, raw := range selected.Inputs {
					var input VideoUploadInput
					_ = json.Unmarshal(raw, &input)
					inputs = append(inputs, input)
				}
				frozen, _ := json.Marshal(contract)
				var uploadContract map[string]json.RawMessage
				_ = json.Unmarshal(frozen, &uploadContract)
				if !freezeConfiguredVideoUploads(uploadContract, inputs, "url") {
					return invalid, ErrActivationConfiguration
				}
				contract["platform_video_uploads"] = uploadContract["platform_video_uploads"]
				contract["raw_video_sources"] = uploadContract["raw_video_sources"]
				contract["media_input_transport"] = "url"
			}
			params, pairs, ok := xiaoxiaoVideoSelections(video, selected.Parameters)
			if !ok {
				return invalid, &ActivationBlocker{Reason: "所选视频参数或参数组合超出此笑笑型号的已确认规格。"}
			}
			if len(source.XiaoxiaoCatalogVideoTariffs) != 0 {
				reserve, valid := xiaoxiaoCompositeReserveRule(source.XiaoxiaoCatalogVideoTariffs, params["resolution"].Values, source.XiaoxiaoStatementMarkup)
				if !valid || !equalXiaoxiaoRules(reserve, rule) {
					return invalid, ErrActivationConfiguration
				}
				selectedTariffs := make(map[string]pricing.VideoTariff, len(params["resolution"].Values))
				for _, resolution := range params["resolution"].Values {
					selectedTariffs[strings.ToLower(resolution)] = source.XiaoxiaoCatalogVideoTariffs[strings.ToLower(resolution)]
				}
				contract["xiaoxiao_video_tariffs"] = xiaoxiaoVideoTariffs{Tariffs: selectedTariffs, Markup: source.XiaoxiaoStatementMarkup}
			}
			for _, f := range selected.Parameters {
				if f.Name == "prompt" && len(f.Default) != 0 {
					contract["platform_video_prompt_default"] = f.Default
				}
			}
			_, video.AudioControl = params["audio"]
			contract["xiaoxiao_video_contract"] = video
			xiaoxiaoProjectMediaParameters(public, params)
			switch rule.Unit {
			case pricing.Request:
				label, usage.Requests = fmt.Sprintf("%s 积分 / 次", rule.PerRequest), 1
				contract["quote_contract"] = map[string]any{"fixed_maximum": 1, "platform_maximum": 1, "parameters": params, "parameter_pairs": pairs}
			case pricing.Second:
				label, usage.Seconds = fmt.Sprintf("%s 积分 / 秒", rule.PerSecond), params["count"].Maximum
				contract["quote_contract"] = map[string]any{"fixed_maximum": usage.Seconds, "platform_maximum": usage.Seconds,
					"request_seconds": true, "parameters": params, "parameter_pairs": pairs}
				if len(source.XiaoxiaoCatalogVideoRates) != 0 {
					highest, complete := xiaoxiaoHighestVideoRate(params["resolution"].Values, source.XiaoxiaoCatalogVideoRates)
					reserveRule, valid := xiaoxiaoVideoReserveRule(highest, source.XiaoxiaoStatementMarkup)
					if !complete || !valid || !equalXiaoxiaoRules(reserveRule, rule) {
						return invalid, ErrActivationConfiguration
					}
					contract["xiaoxiao_video_quote_rates"] = xiaoxiaoVideoQuoteRates{Rates: source.XiaoxiaoCatalogVideoRates, Markup: source.XiaoxiaoStatementMarkup}
					label = "根据所选分辨率显示目录预估；预占按可选档最高报价计算。"
				}
			}
			break
		}
		params, err := xiaoxiaoMediaParameters(capability, selected.Parameters, contract, public, nil)
		if err != nil {
			return invalid, err
		}
		usage.Seconds = params["count"].Maximum
		contract["quote_contract"] = map[string]any{"fixed_maximum": usage.Seconds, "platform_maximum": xiao.MaxVideoSeconds,
			"request_seconds": true, "parameters": params}
	}
	price, err := pricing.Calculate(rule, usage)
	if err != nil || !validPoints(price.String()) {
		return invalid, ErrActivationConfiguration
	}
	if capability != "text" {
		maximum = price.String()
	}
	if statement {
		// Media stores the provisional computation for request validation only.
		// The public quote writer never turns it into a monetary ceiling.
		label = xiaoxiaoStatementDisplay + label
	}
	rawContract, _ := json.Marshal(contract)
	if capability == "text" {
		rawContract, err = freezeTextConfiguration(rawContract, next.Revision+1, next.Specification)
		if err != nil {
			return invalid, err
		}
		var limits struct {
			Temperature map[string]TextTemperatureRule `json:"platform_text_temperature"`
		}
		_ = json.Unmarshal(rawContract, &limits)
		if t, ok := limits.Temperature["openai_chat"]; ok {
			low, high := 0.0, 2.0
			if t.Minimum == nil {
				t.Minimum = &low
			}
			if t.Maximum == nil {
				t.Maximum = &high
			}
			limits.Temperature["openai_chat"] = t
			var projection map[string]json.RawMessage
			_ = json.Unmarshal(rawContract, &projection)
			projection["platform_text_temperature"], _ = json.Marshal(limits.Temperature)
			rawContract, _ = json.Marshal(projection)
		}
	}
	rawPublic, _ := json.Marshal(public)
	return preparedActivation{OfferingConnectivityTarget: OfferingConnectivityTarget{Activation: Activation{
		Capability: capability, Endpoint: endpoint, CredentialScope: c.Scope, UpstreamModel: c.UpstreamModel,
		Constraints: rawContract, MaxPoints: maximum, Price: pricing.Version{ID: c.PriceID, OfferingID: c.OfferingID, Rule: rule},
	}}, params: rawPublic, publicRule: label}, nil
}

type xiaoxiaoParameter struct {
	Name, Type             string
	Required               bool
	Options                []string
	Default                json.RawMessage
	Minimum, Maximum, Step json.RawMessage
	AllowedValues          []uint64 `json:"allowed_values"`
}

func xiaoxiaoMediaParameters(capability string, fields []xiaoxiaoParameter, contract, public map[string]any, imageQuality []string) (map[string]pricing.ParameterSpec, error) {
	image := capability == "image_generation"
	params := map[string]pricing.ParameterSpec{}
	choices := map[string]struct {
		baseline string
		valid    func(string) bool
	}{
		"size":         {xiao.DefaultImageSize, func(s string) bool { w, _ := xiao.ImageDimensions(s); return w != 0 }},
		"resolution":   {xiao.VideoResolution, func(s string) bool { return s == xiao.VideoResolution }},
		"aspect_ratio": {xiao.DefaultVideoRatio, xiao.ValidVideoAspect},
	}
	if image {
		delete(choices, "resolution")
		delete(choices, "aspect_ratio")
	} else {
		delete(choices, "size")
		params["count"] = pricing.ParameterSpec{Minimum: xiao.MinVideoSeconds, Maximum: xiao.MaxVideoSeconds}
	}
	for name, choice := range choices {
		params[name] = pricing.ParameterSpec{Values: []string{choice.baseline}, Default: choice.baseline}
	}
	seen := map[string]bool{}
	for _, f := range fields {
		block := &ActivationBlocker{Reason: "当前平台的笑笑调用配置无法执行此参数或所选值：" + f.Name}
		if seen[f.Name] {
			return nil, block
		}
		seen[f.Name] = true
		hasBounds := f.Minimum != nil || f.Maximum != nil || f.Step != nil || len(f.AllowedValues) > 0
		switch f.Name {
		case "prompt":
			if f.Type != "text" || hasBounds || len(f.Options) != 0 {
				return nil, block
			}
			if f.Default != nil {
				var prompt string
				if image || json.Unmarshal(f.Default, &prompt) != nil || !xiao.ValidVideoPrompt(prompt) {
					return nil, block
				}
				contract["platform_video_prompt_default"] = prompt
			}
		case "duration_seconds":
			if image || f.Type != "integer" || len(f.Options) != 0 {
				return nil, block
			}
			spec, ok := xiaoxiaoDuration(f)
			if !ok {
				return nil, &ActivationBlocker{Reason: "笑笑视频时长必须是 4–30 内的整数；默认值必须属于允许选项。"}
			}
			params["count"] = spec
		case "quality":
			if !image || f.Type != "enum" || hasBounds || len(f.Options) == 0 {
				return nil, block
			}
			for i, value := range f.Options {
				if !slices.Contains(imageQuality, value) || slices.Contains(f.Options[:i], value) {
					return nil, &ActivationBlocker{Reason: "选中的图片质量未在该上游型号的同步单张出图规格中确认。"}
				}
			}
			spec := pricing.ParameterSpec{Values: f.Options, Optional: !f.Required}
			if f.Default != nil {
				if json.Unmarshal(f.Default, &spec.Default) != nil || !slices.Contains(spec.Values, spec.Default) {
					return nil, block
				}
				spec.Optional = true // A trusted default can be bound during dispatch.
			}
			params[f.Name] = spec
		default:
			choice, ok := choices[f.Name]
			if !ok || f.Type != "enum" || hasBounds || len(f.Options) == 0 {
				return nil, block
			}
			spec := pricing.ParameterSpec{Values: f.Options}
			for i, value := range spec.Values {
				if !choice.valid(value) || slices.Contains(spec.Values[:i], value) {
					return nil, block
				}
			}
			if f.Default != nil {
				if json.Unmarshal(f.Default, &spec.Default) != nil || !slices.Contains(spec.Values, spec.Default) {
					return nil, block
				}
			} else if len(spec.Values) == 1 {
				spec.Default = spec.Values[0]
			}
			params[f.Name] = spec
		}
	}
	xiaoxiaoProjectMediaParameters(public, params)
	return params, nil
}

func xiaoxiaoProjectMediaParameters(public map[string]any, params map[string]pricing.ParameterSpec) {
	for name, spec := range params {
		if spec.Boolean {
			value := map[string]any{"type": "boolean", "required": !spec.Optional && spec.Default == ""}
			if spec.Default != "" {
				value["default"] = spec.Default == "true"
			}
			public[name] = value
		} else if name == "count" {
			value := map[string]any{"minimum": spec.Minimum, "maximum": spec.Maximum, "required": spec.Default == ""}
			if spec.Step != 0 {
				value["step"] = spec.Step
			}
			if len(spec.Numbers) != 0 {
				value["values"] = spec.Numbers
			}
			if spec.Default != "" {
				value["default"], _ = strconv.ParseUint(spec.Default, 10, 64)
			}
			public[name] = value
		} else if name != "quality" && len(spec.Values) == 1 && !spec.Optional {
			public[name] = spec.Values[0]
		} else {
			value := map[string]any{"values": spec.Values, "required": !spec.Optional && spec.Default == ""}
			if spec.Default != "" {
				value["default"] = spec.Default
			}
			public[name] = value
		}
	}
}

func xiaoxiaoDuration(f xiaoxiaoParameter) (pricing.ParameterSpec, bool) {
	return xiaoxiaoDurationInRange(f, xiao.MinVideoSeconds, xiao.MaxVideoSeconds)
}

func xiaoxiaoDurationInRange(f xiaoxiaoParameter, minimum, maximum uint64) (pricing.ParameterSpec, bool) {
	spec := pricing.ParameterSpec{Minimum: minimum, Maximum: maximum}
	for _, pair := range []struct {
		raw  json.RawMessage
		dest *uint64
	}{{f.Minimum, &spec.Minimum}, {f.Maximum, &spec.Maximum}, {f.Step, &spec.Step}} {
		if pair.raw != nil {
			var v *uint64
			if json.Unmarshal(pair.raw, &v) != nil || v == nil || *v == 0 {
				return spec, false
			}
			*pair.dest = *v
		}
	}
	if spec.Minimum < minimum || spec.Maximum > maximum || spec.Maximum < spec.Minimum || spec.Step > max(1, maximum-minimum) {
		return spec, false
	}
	if len(f.AllowedValues) != 0 {
		// As in modeltemplate.Check, explicit options replace inherited range
		// and step settings rather than intersecting with them.
		spec.Minimum, spec.Maximum, spec.Step = minimum, maximum, 0
		for i, n := range f.AllowedValues {
			if !spec.AcceptsNumber(n) || slices.Contains(f.AllowedValues[:i], n) {
				return spec, false
			}
		}
		spec.Numbers = f.AllowedValues
		spec.Minimum, spec.Maximum = slices.Min(spec.Numbers), slices.Max(spec.Numbers)
	} else if spec.Step != 0 {
		if f.Minimum == nil {
			// The operator template's step is relative to zero without a minimum.
			spec.Minimum = (spec.Minimum + spec.Step - 1) / spec.Step * spec.Step
			if spec.Minimum > spec.Maximum {
				return spec, false
			}
		}
		spec.Maximum -= (spec.Maximum - spec.Minimum) % spec.Step
	}
	if f.Default != nil {
		var value uint64
		if json.Unmarshal(f.Default, &value) != nil || !spec.AcceptsNumber(value) {
			return spec, false
		}
		spec.Default = strconv.FormatUint(value, 10)
	}
	return spec, true
}
