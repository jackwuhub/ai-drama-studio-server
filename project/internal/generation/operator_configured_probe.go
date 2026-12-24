package generation

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstreammedia"
)

var (
	ErrOperatorProbeTemplate = errors.New("operator probe requires the latest saved capability template")
	ErrOperatorProbeInput    = errors.New("invalid operator probe input")
	ErrOperatorProbePrice    = errors.New("operator probe does not accept a price version")
)

type ConfiguredProbeOptions struct {
	Modes           []string                       `json:"modes"`
	TemplateVersion int64                          `json:"template_version"`
	Capabilities    []modeltemplate.Capability     `json:"capabilities"`
	Routes          map[string]modeltemplate.Route `json:"routes"`
}

type ConfiguredProbeInput struct {
	TemplateVersion  int64
	Template         *modeltemplate.Template
	CandidateChannel string // optional server-configured channel ID; model is the exact upstream ID when set
	Parameters       map[string]json.RawMessage
	Files            map[string][][]byte
	Stream           *bool // text only; nil selects the bound provider's default
	Skill            *OperatorProbeSkill
}

func IsConfiguredTextProbeMode(mode string) bool {
	switch mode {
	case "text_chat", "text_responses", "text_claude", "text_gemini":
		return true
	default:
		return false
	}
}

type configuredProbeChoice struct {
	capability    modeltemplate.Capability
	templateID    string
	config        operatorProbeConfig
	mode, wire    string
	route         modeltemplate.Route
	xiaoxiaoProbe xiaoxiaoConfiguredProbe
}

type savedProbeRevision struct {
	model, token string
	version      int64
}

func (s *Service) configuredProbeChoices(ctx context.Context, model, price string, wantVersion int64) (modeltemplate.Draft, []configuredProbeChoice, error) {
	if price != "" {
		return modeltemplate.Draft{}, nil, ErrOperatorProbePrice
	}
	if s == nil || s.DB == nil {
		return modeltemplate.Draft{}, nil, ErrServiceUnavailable
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return modeltemplate.Draft{}, nil, models.ErrCatalogStorage
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	draft, err := modeltemplate.ReadSavedProbeConfiguration(ctx, tx, model, s.DisableModelImports)
	var target dispatchRecord
	var schemaProblem *modeltemplate.Problem
	if errors.As(err, &schemaProblem) {
		if bound, bindErr := configuredProbeIdentity(ctx, tx, model); bindErr == nil && bound.Scope == models.XiaoxiaoCatalogScope {
			target = bound
			draft, err = modeltemplate.ReadSavedProbeConfiguration(ctx, tx, model, s.DisableModelImports, true)
		}
	}
	if err != nil {
		return draft, nil, err
	}
	if draft.Version < 1 || wantVersion != 0 && wantVersion != draft.Version || len(draft.Template.Capabilities) == 0 {
		return draft, nil, ErrOperatorProbeTemplate
	}
	if target.Scope == "" {
		target, err = configuredProbeIdentity(ctx, tx, model)
		if err != nil {
			return draft, nil, err
		}
	}
	if target.Scope != models.XiaoxiaoCatalogScope {
		draft.Template = draft.Template.WithoutTextImageInputs()
	}
	if hasConfiguredProbeImageQuality(draft.Template) {
		if err := bindConfiguredProbeImageCatalog(ctx, tx, model, &target); err != nil {
			return draft, nil, err
		}
	}
	if err := bindConfiguredProbeVideoCatalog(ctx, tx, model, &target); err != nil {
		return draft, nil, err
	}
	var choices []configuredProbeChoice
	lastErr := ErrOperatorProbeMode
	hasLegacyImageEdit := slices.ContainsFunc(draft.Template.Capabilities, func(c modeltemplate.Capability) bool { return c.ID == "image_edit" })
	for _, capability := range draft.Template.Capabilities {
		for _, projected := range configuredProbeForms(capability, hasLegacyImageEdit) {
			choice, err := s.configuredProbeChoice(model, target, projected)
			if err == nil {
				choice.templateID = capability.ID
				choices = append(choices, choice)
			} else if !errors.Is(err, ErrOperatorProbeMode) {
				lastErr = err
			}
		}
	}
	if len(choices) == 0 {
		return draft, nil, lastErr
	}
	return draft, choices, nil
}

// Image generation and editing have different dispatch/activation endpoints.
// Both test forms are projections of the same saved image template.
func configuredProbeForms(c modeltemplate.Capability, hasLegacyImageEdit bool) []modeltemplate.Capability {
	if c.ID != "image_generation" {
		return []modeltemplate.Capability{c}
	}
	var forms []modeltemplate.Capability
	if slices.ContainsFunc(c.Parameters, func(f modeltemplate.Field) bool { return f.Name == "prompt" }) &&
		!slices.ContainsFunc(c.Inputs, func(in modeltemplate.MediaInput) bool { return in.Required }) {
		text := c
		text.Label, text.MediaInputTransport, text.Inputs = "文生图", "", nil
		text.FieldOrder = nil
		for _, name := range c.FieldOrder {
			if name != "images" {
				text.FieldOrder = append(text.FieldOrder, name)
			}
		}
		text.Rules = nil
		for _, r := range c.Rules {
			if !slices.Contains(r.Fields, "images") {
				text.Rules = append(text.Rules, r)
			}
		}
		forms = append(forms, text)
	}
	if len(c.Inputs) != 0 && !hasLegacyImageEdit {
		edit := c
		edit.ID, edit.Label = "image_edit", "图生图"
		edit.Inputs = slices.Clone(c.Inputs)
		edit.Inputs[0].Required = true
		forms = append(forms, edit)
	}
	return forms
}

func (s *Service) ConfiguredProbeOptions(ctx context.Context, model, price string) (ConfiguredProbeOptions, error) {
	draft, choices, err := s.configuredProbeChoices(ctx, model, price, 0)
	if err != nil {
		return ConfiguredProbeOptions{}, err
	}
	options := ConfiguredProbeOptions{TemplateVersion: draft.Version, Routes: make(map[string]modeltemplate.Route, len(choices))}
	for _, choice := range choices {
		c := choice.capability
		if c.Inputs == nil {
			c.Inputs = []modeltemplate.MediaInput{}
		}
		if c.Parameters == nil {
			c.Parameters = []modeltemplate.Field{}
		}
		if c.Rules == nil {
			c.Rules = []modeltemplate.Rule{}
		}
		options.Modes = append(options.Modes, c.ID)
		options.Capabilities = append(options.Capabilities, c)
		options.Routes[c.ID] = choice.route
	}
	return options, nil
}

func (s *Service) PlanConfiguredProbe(ctx context.Context, model, price, mode string, input ConfiguredProbeInput) (OperatorProbePlan, error) {
	if input.Template != nil {
		if price != "" {
			return OperatorProbePlan{}, ErrOperatorProbePrice
		}
		if input.TemplateVersion != 0 || input.Template.ModelID != model {
			return OperatorProbePlan{}, ErrOperatorProbeInput
		}
		if input.CandidateChannel != "" {
			return s.planCandidateProbe(ctx, model, mode, input)
		}
		return s.planUnsavedProbe(ctx, model, mode, input)
	}
	if input.CandidateChannel != "" {
		return OperatorProbePlan{}, ErrOperatorProbeInput
	}
	if input.TemplateVersion < 1 {
		return OperatorProbePlan{}, ErrOperatorProbeTemplate
	}
	draft, choices, err := s.configuredProbeChoices(ctx, model, price, input.TemplateVersion)
	if err != nil {
		return OperatorProbePlan{}, err
	}
	for _, choice := range choices {
		if choice.capability.ID == mode {
			plan, err := s.buildConfiguredProbeWithContext(ctx, draft.Template, choice, input)
			if err != nil {
				return OperatorProbePlan{}, err
			}
			plan.prepared.savedRevision = &savedProbeRevision{model: model, version: draft.Version, token: draft.CurrentConfigurationToken}
			return plan, nil
		}
	}
	return OperatorProbePlan{}, ErrOperatorProbeMode
}

func (s *Service) planUnsavedProbe(ctx context.Context, model, mode string, input ConfiguredProbeInput) (OperatorProbePlan, error) {
	t := *input.Template
	if err := modeltemplate.ValidateOperatorFields(t); err != nil {
		return OperatorProbePlan{}, err
	}
	if s == nil || s.DB == nil {
		return OperatorProbePlan{}, ErrServiceUnavailable
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return OperatorProbePlan{}, models.ErrCatalogStorage
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	target, err := configuredProbeIdentity(ctx, tx, model)
	if err != nil {
		return OperatorProbePlan{}, err
	}
	if target.Status == "" {
		return OperatorProbePlan{}, ErrOperatorProbeMode
	} // Never trust an unbound request model.
	if target.Scope != models.XiaoxiaoCatalogScope {
		if err := modeltemplate.Validate(t); err != nil {
			return OperatorProbePlan{}, err
		}
	}
	modelType := map[string]string{"text": "text", "image_generation": "image", "image_edit": "image", "video_generation": "video"}[target.Capability]
	if modelType == "" {
		return OperatorProbePlan{}, ErrOperatorProbeMode
	}
	if err := modeltemplate.ValidateModelType(t, modelType); err != nil {
		return OperatorProbePlan{}, err
	}
	if mode == "image_generation" && hasConfiguredProbeImageQuality(t) {
		if err := bindConfiguredProbeImageCatalog(ctx, tx, model, &target); err != nil {
			return OperatorProbePlan{}, err
		}
	}
	if err := bindConfiguredProbeVideoCatalog(ctx, tx, model, &target); err != nil {
		return OperatorProbePlan{}, err
	}
	return s.planDraftProbe(ctx, t, mode, target, input)
}

func hasConfiguredProbeImageQuality(t modeltemplate.Template) bool {
	return slices.ContainsFunc(t.Capabilities, func(c modeltemplate.Capability) bool {
		return c.ID == "image_generation" && slices.ContainsFunc(c.Parameters, func(f modeltemplate.Field) bool { return f.Name == "quality" })
	})
}

func (s *Service) planDraftProbe(ctx context.Context, t modeltemplate.Template, mode string, target dispatchRecord, input ConfiguredProbeInput) (OperatorProbePlan, error) {
	if target.Scope != models.XiaoxiaoCatalogScope {
		t = t.WithoutTextImageInputs()
	}
	hasLegacyEdit := slices.ContainsFunc(t.Capabilities, func(c modeltemplate.Capability) bool { return c.ID == "image_edit" })
	for _, capability := range t.Capabilities {
		for _, form := range configuredProbeForms(capability, hasLegacyEdit) {
			if form.ID != mode {
				continue
			}
			model := t.ModelID
			if input.CandidateChannel != "" && (form.Adapter == "gemini_text" || form.Adapter == "gemini_image") {
				model = target.Model // Native Gemini routes include the exact upstream ID in the path.
			}
			choice, err := s.configuredProbeChoice(model, target, form)
			if err != nil {
				return OperatorProbePlan{}, err
			}
			choice.templateID = capability.ID
			return s.buildConfiguredProbeWithContext(ctx, t, choice, input)
		}
	}
	return OperatorProbePlan{}, ErrOperatorProbeMode
}

// BindConfiguredProbeReceipt binds a durable local receipt to the plan and
// gives hosted media a private temporary-storage namespace. Saved plans also
// recheck the current business configuration without any diagnostic storage.
func (s *Service) BindConfiguredProbeReceipt(ctx context.Context, plan OperatorProbePlan, operator, receipt string) error {
	p := plan.prepared
	if s == nil || p == nil || p.owner != s {
		return ErrServiceUnavailable
	}
	if !storeUUID.MatchString(operator) || len(receipt) != 64 || !isLowerHex(receipt) {
		return ErrOperatorProbeSource
	}
	if revision := p.savedRevision; revision != nil {
		if err := s.recheckSavedProbeConfiguration(ctx, *revision, p.target, operator); err != nil {
			return err
		}
	}
	p.sourceOwner, p.sourceReceipt = operator, receipt
	return nil
}

func isLowerHex(value string) bool {
	return strings.Trim(value, "0123456789abcdef") == ""
}

func (p *operatorProbePrepared) stageSource(ctx context.Context) ([]string, error) {
	operator, receipt := p.sourceOwner, p.sourceReceipt
	if !storeUUID.MatchString(operator) || len(receipt) != 64 {
		return nil, ErrOperatorProbeSource
	}
	// This names private metadata only; signed URLs use independent random IDs.
	job := receipt[:8] + "-" + receipt[8:12] + "-" + receipt[12:16] + "-" + receipt[16:20] + "-" + receipt[20:32]
	ids, err := stageHostedInputs(ctx, p.owner.TemporaryAssets, strings.ToLower(operator), job, p.target.Capability,
		p.body, p.videoFile, p.reference, p.extension)
	if err != nil || len(ids) == 0 {
		return nil, ErrOperatorProbeSource
	}
	p.payload, err = json.Marshal(p.body)
	if err != nil {
		return nil, ErrOperatorProbeSource
	}
	return ids, nil
}

func (s *Service) configuredProbeChoice(publicID string, target dispatchRecord, c modeltemplate.Capability) (configuredProbeChoice, error) {
	model := target.Model
	choice := configuredProbeChoice{capability: c, templateID: c.ID}
	route, err := modeltemplate.ResolveRoute(c, publicID)
	if err != nil {
		return choice, err
	}
	if c.Adapter == "gemini_text" {
		route.Path = strings.TrimSuffix(route.Path, ":generateContent") + ":streamGenerateContent?alt=sse"
	}
	choice.route = route
	var capability, adapter string
	switch c.ID {
	case "text_chat":
		choice.mode, capability, choice.wire, adapter = ProbeText, "text", wireOpenAIChat, "openai_chat"
	case "text_claude":
		choice.mode, capability, choice.wire, adapter = ProbeText, "text", wireAnthropic, "claude_messages"
	case "text_responses":
		choice.mode, capability, choice.wire, adapter = ProbeText, "text", wireOpenAIResponses, "openai_responses"
	case "text_gemini":
		choice.mode, capability, choice.wire, adapter = ProbeText, "text", wireGeminiText, "gemini_text"
	case "image_generation", "image_edit":
		capability, adapter, choice.wire = c.ID, c.Adapter, "openai_images"
		choice.mode = ProbeTextToImage
		if c.ID == "image_edit" {
			choice.mode = ProbeImageToImage
		}
		if adapter == "gemini_image" {
			choice.wire = "gemini_generate_content"
			switch model {
			case "gemini-3-pro-image-preview", "gemini-3.1-flash-image-preview":
			case "gemini-nano-banana-2.1":
				if choice.mode == ProbeImageToImage {
					return choice, ErrOperatorProbeMode
				}
			default:
				return choice, ErrOperatorProbeMode
			}
		} else if adapter != "openai_image" {
			return choice, ErrOperatorProbeMode
		}
	case "video_generation", "video_image_to_video", "video_to_video", "video_upscale":
		capability, choice.wire, adapter = "video_generation", "openai_videos", "aicost_video"
		choice.mode = map[string]string{"video_generation": ProbeTextToVideo, "video_image_to_video": ProbeImageToVideo, "video_to_video": "video_to_video", "video_upscale": ProbeVideoUpscale}[c.ID]
	default:
		return choice, ErrOperatorProbeMode
	}
	if adapter != c.Adapter || choice.wire == wireGeminiText && !textstream.ValidGeminiModel(model) ||
		capability == "video_generation" && (choice.mode == ProbeVideoUpscale) != (models.VideoUpscaleResolution(model) != "") {
		return choice, ErrOperatorProbeMode
	}
	isXiaoxiao := target.Scope == models.XiaoxiaoCatalogScope
	if isXiaoxiao && (choice.mode == ProbeVideoUpscale || choice.wire != wireOpenAIChat && choice.wire != "openai_images" && choice.wire != "openai_videos") {
		return choice, ErrOperatorProbeMode
	}
	clients, ok := s.upstreamClients(target.Scope)
	if !ok || capability == "text" && clients.Text == nil || capability != "text" && clients.Media == nil {
		return choice, ErrServiceUnavailable
	}
	if isXiaoxiao {
		choice.xiaoxiaoProbe, _ = clients.Media.(xiaoxiaoConfiguredProbe)
		if choice.xiaoxiaoProbe == nil && (!supportedXiaoxiaoProbe(model, choice.mode, choice.wire, target.Catalog) ||
			slices.ContainsFunc(c.Inputs, func(in modeltemplate.MediaInput) bool { return in.Required })) {
			return choice, ErrOperatorProbeMode
		}
	}
	config := operatorProbeConfig{target: dispatchRecord{Capability: capability, Model: model, Scope: target.Scope, Catalog: target.Catalog, xiaoxiaoProbeCatalog: target.xiaoxiaoProbeCatalog},
		contract: dispatchContract{MaxOutputTokens: 4096}, clients: probeClients(clients), text: clients.Text}
	if isXiaoxiao {
		config.clients.ledger = nil
		if choice.mode == ProbeTextToVideo {
			catalog := target.Catalog
			if target.xiaoxiaoProbeCatalog != nil {
				catalog = target.xiaoxiaoProbeCatalog
			}
			if spec, confirmed := models.XiaoxiaoVideoExecutionContract(model, catalog); confirmed &&
				(spec.FramesOnly || !slices.ContainsFunc(c.Inputs, func(in modeltemplate.MediaInput) bool { return in.Required })) {
				if _, ok := clients.Media.(xiaoxiaoContractVideoUpstream); !ok {
					return choice, ErrServiceUnavailable
				}
				config.contract.XiaoxiaoVideo = &spec
			}
		}
		if capability != "text" {
			config.contract.ResultHosts, err = models.XiaoxiaoResultHosts()
			if err != nil {
				return choice, err
			}
			if !validXiaoxiaoProbeHosts(config.contract.ResultHosts) {
				return choice, models.ErrActivationConfiguration
			}
		}
	} else {
		config.contract.ResultHosts = []string{"aicost.me"}
		config.contract.Billing.QuotaPerUSD = s.OperatorProbeQuotaPerUSD
	}
	config.contract.MediaInputTransport = c.MediaInputTransport
	if choice.xiaoxiaoProbe != nil {
		if capability == "video_generation" {
			config.contract.MediaInputTransport = "url"
		} else {
			config.contract.MediaInputTransport = ""
		}
	}
	switch choice.mode {
	case ProbeTextToImage, ProbeImageToImage:
		if adapter == "gemini_image" {
			config.contract.ImageWireProtocol = choice.wire
		}
	case ProbeTextToVideo, ProbeImageToVideo, "video_to_video":
		config.contract.VideoDurationAs = "duration"
		config.contract.RawVideoSources = make(map[string]int)
		config.contract.PlatformVideoUploads = make(map[string]models.VideoUploadInput)
		for _, in := range c.Inputs {
			// The explicit operator slot is already a provider wire name. Do
			// not choose a different role based on the bound model name.
			config.contract.RawVideoSources[in.Name] = in.MaxCount
		}
	case ProbeVideoUpscale:
		config.contract.VideoUpscale = models.VideoUpscaleResolution(model)
		config.contract.MediaInputTransport = "url"
		config.contract.RawVideoSources = map[string]int{"videos": 1}
	}
	choice.config = config
	contract := choice.config.contract
	if (contract.VideoUpscale != "") != (choice.mode == ProbeVideoUpscale) {
		return choice, ErrOperatorProbeMode
	}
	if contract.MediaInputTransport == "url" && s.TemporaryAssets == nil && slices.ContainsFunc(c.Inputs, func(in modeltemplate.MediaInput) bool { return in.Required }) {
		return choice, ErrOperatorProbeSource
	}
	for _, in := range c.Inputs {
		if capability == "video_generation" && videoProbeInputField(contract, in.Name) == "" {
			return choice, &models.ActivationBlocker{Reason: "当前调用配置未适配能力中的「" + in.Label + "」素材，请核对能力配置。"}
		}
	}
	return choice, nil
}

func videoProbeInputField(contract dispatchContract, name string) string {
	if contract.RawVideoSources[name] > 0 {
		return name
	}
	if name == "images" && contract.RawVideoSources["reference_images"] > 0 {
		return "reference_images"
	}
	if name == "images" && contract.VideoReferenceImage {
		if contract.VideoImageField == "images" {
			return "images"
		}
		return "image"
	}
	return ""
}

func probeProblem(field, message string) error {
	return &modeltemplate.Problem{Field: field, Message: message}
}

func (c configuredProbeChoice) savedID() string {
	if c.templateID != "" {
		return c.templateID
	}
	return c.capability.ID
}

func (s *Service) buildConfiguredProbe(t modeltemplate.Template, choice configuredProbeChoice, input ConfiguredProbeInput) (OperatorProbePlan, error) {
	return s.buildConfiguredProbeWithContext(context.Background(), t, choice, input)
}

func (s *Service) buildConfiguredProbeWithContext(ctx context.Context, t modeltemplate.Template, choice configuredProbeChoice, input ConfiguredProbeInput) (OperatorProbePlan, error) {
	c, config := choice.capability, choice.config
	if input.Stream != nil && choice.mode != ProbeText {
		return OperatorProbePlan{}, ErrOperatorProbeInput
	}
	nonStreamingText := input.Stream != nil && !*input.Stream
	diagnostic := choice.xiaoxiaoProbe
	if config.target.Scope == models.XiaoxiaoCatalogScope {
		nonStreamingText = input.Stream == nil || !*input.Stream
		if diagnostic == nil {
			if choice.mode == ProbeText && !nonStreamingText {
				return OperatorProbePlan{}, probeProblem("stream", "此测试传输不支持流式响应")
			}
			for role, files := range input.Files {
				if len(files) > 0 {
					return OperatorProbePlan{}, probeProblem(role, "此测试传输不支持参考素材")
				}
			}
		}
	}
	values := modeltemplate.Values{Capability: choice.savedID(), Parameters: input.Parameters}
	var files []upstreammedia.VideoUpload
	var textImages []upstreammedia.VideoUpload
	var reference []byte
	var imageReferences []upstreammedia.ImageEditReference
	var extension string
	for role := range input.Files {
		if !slices.ContainsFunc(c.Inputs, func(in modeltemplate.MediaInput) bool { return in.Name == role }) {
			return OperatorProbePlan{}, probeProblem(role, "能力配置没有此素材项")
		}
		if config.contract.XiaoxiaoVideo != nil && !config.contract.XiaoxiaoVideo.FramesOnly && len(input.Files[role]) != 0 {
			// Explicit operator connectivity tests for source-media wire mappings
			// remain separate from the reviewed prompt-only execution contract.
			if diagnostic == nil {
				return OperatorProbePlan{}, probeProblem(role, "此测试传输不支持参考素材")
			}
			config.contract.XiaoxiaoVideo = nil
		}
	}
	plan := OperatorProbePlan{Mode: c.ID}
	if route := choice.route; route.Path != "" {
		if nonStreamingText && choice.wire == wireGeminiText {
			if root, ok := strings.CutSuffix(route.Path, ":streamGenerateContent?alt=sse"); ok {
				route.Path = root + ":generateContent"
			}
		}
		plan.Route = &route
	}
	for _, in := range c.Inputs {
		group := input.Files[in.Name]
		if in.Required && len(group) == 0 {
			return OperatorProbePlan{}, probeProblem(in.Name, "缺少必填素材")
		}
		if len(group) > in.MaxCount || diagnostic == nil && choice.mode == ProbeImageToImage && len(group) > 1 &&
			(len(group) > upstreammedia.MaxImageEditReferences || choice.wire != "openai_images" || config.contract.MediaInputTransport == "url") {
			return OperatorProbePlan{}, probeProblem(in.Name, "素材数量超出配置或请求适配器限制")
		}
		for _, data := range group {
			if len(data) == 0 || int64(len(data)) > in.MaxBytes {
				return OperatorProbePlan{}, probeProblem(in.Name, "素材大小不符合配置限制")
			}
			var mime string
			var err error
			suffix := ""
			kind, _ := models.VideoMaterialSlot(in.Name)
			if kind == "video" {
				mime, err = media.ValidateVideoSource(data)
				switch mime {
				case "video/mp4":
					suffix = "mp4"
				case "video/quicktime":
					if choice.mode == ProbeVideoUpscale {
						suffix = "mov"
					}
				}
				plan.ReferenceVideo = true
			} else if kind == "audio" {
				if validUploadedWAV(data) {
					mime, suffix = "audio/wav", "wav"
				} else if validUploadedMP3(data) {
					mime, suffix = "audio/mpeg", "mp3"
				}
			} else {
				mime, err = media.ValidateImage(data)
				switch mime {
				case "image/png", "image/jpeg", "image/webp":
					suffix = strings.TrimPrefix(mime, "image/")
				}
				plan.ReferenceImage = true
			}
			if err != nil || suffix == "" {
				return OperatorProbePlan{}, probeProblem(in.Name, "文件内容不是此调用适配器支持的格式")
			}
			values.Files = append(values.Files, modeltemplate.File{Field: in.Name, MIME: mime, Bytes: int64(len(data))})
			if choice.mode == ProbeImageToImage {
				reference, extension = data, suffix
				imageReferences = append(imageReferences, upstreammedia.ImageEditReference{Data: data, Extension: suffix})
			} else if choice.mode == ProbeText {
				if in.Name != "images" || choice.wire != wireOpenAIChat && choice.wire != wireOpenAIResponses {
					return OperatorProbePlan{}, probeProblem(in.Name, "此文本协议不支持内联图片测试")
				}
				textImages = append(textImages, upstreammedia.VideoUpload{Field: in.Name, ContentType: mime, Data: data})
			} else {
				field := videoProbeInputField(config.contract, in.Name)
				if diagnostic != nil {
					switch in.Name {
					case "reference_images":
						field = "images"
					case "reference_videos":
						field = "videos"
					case "reference_audios":
						field = "audios"
					default:
						field = in.Name
					}
				}
				files = append(files, upstreammedia.VideoUpload{Field: field, ContentType: mime, Filename: "reference." + suffix, Data: data})
			}
		}
	}
	check := modeltemplate.Check
	if diagnostic != nil {
		check = modeltemplate.CheckDiagnostic
	}
	checked, err := check(t, values)
	if err != nil {
		return OperatorProbePlan{}, err
	}
	if config.contract.MediaInputTransport == "url" && len(values.Files) != 0 && s.TemporaryAssets == nil {
		return OperatorProbePlan{}, ErrOperatorProbeSource
	}
	if choice.mode == ProbeImageToImage && len(reference) == 0 || choice.mode == ProbeImageToVideo && !plan.ReferenceImage ||
		(choice.mode == ProbeVideoUpscale || choice.mode == "video_to_video") && !plan.ReferenceVideo {
		return OperatorProbePlan{}, ErrOperatorProbeInput
	}
	mode := choice.mode
	if c.ID == "video_generation" && diagnostic == nil {
		if plan.ReferenceVideo {
			mode = "video_to_video"
		} else if plan.ReferenceImage {
			mode = ProbeImageToVideo
		}
	}
	prepared := &operatorProbePrepared{owner: s, mode: mode, target: config.target, contract: config.contract,
		upstream: config.clients, reference: reference, extension: extension, videoFile: files, textImages: textImages,
		imageReferences: imageReferences, nonStreamingText: nonStreamingText, xiaoxiaoProbe: diagnostic}
	var composed string
	if input.Skill != nil {
		if s.Manuals == nil || s.Manuals.DB == nil {
			return OperatorProbePlan{}, ErrOperatorProbeSkillCatalog
		}
		var prompt string
		if json.Unmarshal(checked.Parameters["prompt"], &prompt) != nil {
			return OperatorProbePlan{}, ErrOperatorProbeSkill
		}
		composed, err = resolveOperatorProbeSkill(ctx, s.Manuals, c.ID, prompt, *input.Skill)
		if err != nil {
			return OperatorProbePlan{}, err
		}
		if mode != ProbeText {
			checked.Parameters["prompt"], _ = json.Marshal(composed)
			composed = ""
		}
	}
	if err := prepared.prepareConfiguredPayload(choice, checked.Parameters, composed); err != nil {
		return OperatorProbePlan{}, err
	}
	plan.prepared = prepared
	return plan, nil
}

func (p *operatorProbePrepared) prepareConfiguredPayload(choice configuredProbeChoice, fields map[string]json.RawMessage, system string) error {
	var prompt string
	if raw := fields["prompt"]; raw != nil && json.Unmarshal(raw, &prompt) != nil {
		return probeProblem("prompt", "提示词必须是文本")
	}
	// Video probes follow configured required fields; the supplier determines
	// whether a call with omitted optional inputs is usable.
	if strings.TrimSpace(prompt) == "" && (p.mode == ProbeTextToImage || p.mode == ProbeText && len(p.textImages) == 0) {
		return probeProblem("prompt", "此测试没有文字或参考素材。请填写提示词，或在模型配置中添加可用的输入字段")
	}
	if p.xiaoxiaoProbe != nil {
		if p.mode == ProbeImageToImage && len(p.imageReferences) == 0 {
			return probeProblem("images", "图生图测试需要至少一张有效源图")
		}
		if p.mode != ProbeText && strings.TrimSpace(prompt) == "" {
			return probeProblem("prompt", "笑笑媒体测试需要填写提示词")
		}
		if err := p.prepareXiaoxiaoConfigured(fields, prompt, system); err != nil {
			return err
		}
		p.body["model"], _ = json.Marshal(p.target.Model)
		if p.contract.XiaoxiaoVideo != nil {
			frames := p.contract.XiaoxiaoVideo.FramesOnly
			if frames {
				// The actual file is hosted by stageSource before submission.
				p.body["start_frame"] = json.RawMessage(`"pending-hosting"`)
			}
			if err := p.prepareBoundXiaoxiaoVideo(); err != nil {
				return err
			}
			if frames {
				delete(p.body, "start_frame")
			}
		}
		payload, err := json.Marshal(p.body)
		wireSize := len(payload) + 4096
		for _, image := range p.imageReferences {
			wireSize += len(image.Data)
		}
		if err != nil || wireSize > requestlimit.GenerationBytes {
			return ErrOperatorProbeInput
		}
		p.payload = payload
		return nil
	}
	var err error
	if p.mode == ProbeText {
		err = p.prepareConfiguredText(choice, fields, prompt, system)
	} else {
		err = p.prepareConfiguredMedia(fields)
	}
	if err != nil {
		return err
	}
	if p.target.Scope == models.XiaoxiaoCatalogScope && p.mode != ProbeText {
		for _, candidate := range choice.capability.Parameters {
			if candidate.Name != "size" && candidate.Name != "aspect_ratio" || p.body[candidate.Name] != nil {
				continue
			}
			if len(candidate.Options) != 1 {
				return probeProblem(candidate.Name, "请选择启用的参数值，或在配置中设置默认值")
			}
			p.body[candidate.Name], _ = json.Marshal(candidate.Options[0])
		}
		if err := p.prepareXiaoxiaoProbeMedia(); err != nil {
			return err
		}
	}
	p.body["model"], _ = json.Marshal(p.target.Model)
	if p.target.Scope == models.XiaoxiaoCatalogScope && !validBoundXiaoxiaoProbe(p) {
		return ErrOperatorProbeInput
	}
	p.payload, err = json.Marshal(p.body)
	if err != nil || len(p.payload) > requestlimit.GenerationBytes {
		return ErrOperatorProbeInput
	}
	if p.mode == ProbeImageToImage && p.contract.MediaInputTransport != "url" {
		wireSize := len(p.reference)
		if len(p.imageReferences) > 1 {
			if _, ok := p.upstream.media.(multiImageEditUpstream); !ok {
				return ErrOperatorProbeMode
			}
			wireSize = 0
			for _, image := range p.imageReferences {
				wireSize += len(image.Data)
			}
		}
		if p.contract.ImageWireProtocol != "" {
			wireSize = base64.StdEncoding.EncodedLen(wireSize)
		}
		if wireSize+len(p.payload)+4096 > requestlimit.GenerationBytes {
			return probeProblem("images", upstreammedia.ImageRequestTooLargeMessage)
		}
	}
	if p.contract.ImageWireProtocol == "gemini_generate_content" && geminiImageHasNonDefaultOptions(p.body) {
		if _, ok := p.upstream.media.(geminiImageNativeUpstream); !ok {
			return ErrOperatorProbeMode
		}
		p.geminiImagePayload, err = configuredGeminiImagePayload(p.body, p.reference)
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *operatorProbePrepared) prepareConfiguredText(choice configuredProbeChoice, fields map[string]json.RawMessage, prompt, system string) error {
	if p.target.Scope == models.XiaoxiaoCatalogScope {
		for name := range fields {
			switch name {
			case "prompt", "max_output_tokens", "temperature":
			default:
				return probeProblem(name, "笑笑文本测试不支持此参数")
			}
		}
	}
	limit := p.contract.MaxOutputTokens
	if p.target.Scope == models.XiaoxiaoCatalogScope {
		for _, field := range choice.capability.Parameters {
			if field.Name == "max_output_tokens" && field.Maximum != nil {
				if ceiling := *field.Maximum; ceiling < 1 || ceiling > float64(limit) || float64(uint64(ceiling)) != ceiling {
					return probeProblem(field.Name, "输出 Token 上限必须在平台安全范围内")
				} else {
					limit = uint64(ceiling)
				}
			}
		}
	}
	if limit == 0 {
		return models.ErrActivationConfiguration
	}
	if raw := fields["max_output_tokens"]; raw != nil {
		var supplied uint64
		if json.Unmarshal(raw, &supplied) != nil || supplied == 0 || supplied > limit {
			return probeProblem("max_output_tokens", "输出 Token 数超出当前调用限制")
		}
		limit = supplied
	}
	stream := !p.nonStreamingText
	p.body = map[string]json.RawMessage{"stream": json.RawMessage(strconv.FormatBool(stream))}
	p.body["messages"], _ = json.Marshal([]map[string]string{{"role": "user", "content": prompt}})
	p.body["max_tokens"], _ = json.Marshal(limit)
	if raw := fields["temperature"]; raw != nil {
		var value float64
		maxTemp := 2.0
		if choice.wire == wireAnthropic {
			maxTemp = 1
		}
		if json.Unmarshal(raw, &value) != nil || value < 0 || value > maxTemp {
			return probeProblem("temperature", "采样温度超出当前协议允许范围")
		}
		p.body["temperature"] = raw
	}
	wire := choice.wire
	if len(p.textImages) > 0 {
		return p.prepareConfiguredTextImages(choice, prompt, system, limit)
	}
	if wire == wireAnthropic {
		// The native route supports the configured temperature; unlike the
		// legacy Chat translation it need not discard it.
		p.nativeClaude = true
		if system != "" {
			p.body["system"], _ = json.Marshal(system)
		}
		p.upstream.stream = func(ctx context.Context, body []byte, emit func([]byte) error) (textstream.Result, error) {
			return choice.config.text.Native(ctx, body, true, stream, emit)
		}
		return nil
	}
	if system != "" {
		p.body["messages"], _ = json.Marshal([]map[string]string{{"role": "system", "content": system}, {"role": "user", "content": prompt}})
	}
	if wire == wireOpenAIChat {
		wire = ""
	}
	adapter, body, err := prepareTextProtocol(TextOpenAI, wire, p.body)
	if err != nil {
		return ErrOperatorProbeInput
	}
	p.body, p.upstream.stream = body, adapter.stream(choice.config.text, choice.config.text.Stream)
	return nil
}

func (p *operatorProbePrepared) prepareConfiguredTextImages(choice configuredProbeChoice, prompt, system string, limit uint64) error {
	var slot models.TextImageInput
	for _, in := range choice.capability.Inputs {
		if in.Name == "images" {
			slot = models.TextImageInput{Name: in.Name, MaxCount: uint(in.MaxCount), MaxBytes: int(in.MaxBytes), MIMETypes: in.MIMETypes, Required: in.Required}
			break
		}
	}
	if !slot.Valid() || len(p.textImages) > int(slot.MaxCount) {
		return probeProblem("images", "图片限制不符合已适配的文本协议")
	}
	var protocol TextProtocol
	var field string
	parts := make([]map[string]any, 0, len(p.textImages)+1)
	if choice.wire == wireOpenAIResponses {
		protocol, field = TextResponses, "input"
		parts = append(parts, map[string]any{"type": "input_text", "text": prompt})
		delete(p.body, "max_tokens")
		p.body["max_output_tokens"], _ = json.Marshal(limit)
	} else {
		protocol, field = TextOpenAI, "messages"
		parts = append(parts, map[string]any{"type": "text", "text": prompt})
	}
	for _, f := range p.textImages {
		uri := "data:" + f.ContentType + ";base64," + base64.StdEncoding.EncodeToString(f.Data)
		if protocol == TextResponses {
			parts = append(parts, map[string]any{"type": "input_image", "image_url": uri})
		} else {
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": uri}})
		}
	}
	messages := []map[string]any{{"role": "user", "content": parts}}
	if protocol == TextResponses {
		delete(p.body, "messages")
		if system != "" {
			p.body["instructions"], _ = json.Marshal(system)
		}
	} else if system != "" {
		messages = append([]map[string]any{{"role": "system", "content": system}}, messages...)
	}
	p.body[field], _ = json.Marshal(messages)
	if err := validatePublishedTextImages(protocol, p.body, map[string]models.TextImageInput{choice.wire: slot}); err != nil {
		return probeProblem("images", "图片不符合已适配的文本协议限制")
	}
	upstreamWire := choice.wire
	if protocol == TextOpenAI {
		upstreamWire = ""
	}
	adapter, body, err := prepareTextProtocol(protocol, upstreamWire, p.body)
	if err != nil {
		return err
	}
	p.body = body
	if protocol == TextResponses {
		p.upstream.stream = bridgeChatOutput(choice.config.text.Responses, wireOpenAIResponses, adapter.streaming)
	} else {
		p.upstream.stream = adapter.stream(choice.config.text, choice.config.text.Stream)
	}
	return nil
}

func (p *operatorProbePrepared) prepareConfiguredMedia(fields map[string]json.RawMessage) error {
	p.body = make(map[string]json.RawMessage, len(fields)+1)
	for name, raw := range fields {
		if name == "prompt" && p.mode != ProbeVideoUpscale {
			var prompt string
			if json.Unmarshal(raw, &prompt) == nil && strings.TrimSpace(prompt) == "" {
				continue
			}
		}
		key := name
		var allowed bool
		switch {
		case p.mode == ProbeVideoUpscale:
			allowed = name == "resolution" || name == "fps"
		case p.target.Capability == "video_generation":
			switch name {
			case "prompt", "resolution", "aspect_ratio", "size", "quality", "reference_mode":
				allowed = true
			case "audio":
				allowed = string(raw) == "true" || string(raw) == "false"
			case "duration_seconds":
				allowed, key = true, "count" // Validate the frozen pricing dimension before binding the wire.
			}
		case p.contract.ImageWireProtocol == "gemini_generate_content":
			switch name {
			case "size", "resolution":
				allowed, key = validGeminiImageChoice(raw), "size"
				if rawStringIn(raw, "1024x1024") {
					raw = json.RawMessage(`"1K"`)
				}
			case "aspect_ratio":
				allowed = validGeminiImageChoice(raw)
			case "count":
				allowed, key = string(raw) == "1", "n"
			case "prompt":
				allowed = true
			}
		default:
			switch name {
			case "prompt", "size", "quality", "output_format", "moderation":
				allowed = true
			case "count":
				allowed, key = string(raw) == "1", "n"
			}
		}
		if !allowed {
			return probeProblem(name, "当前请求适配器不支持此参数或选项，不会替换输入后提交")
		}
		if key != "count" && key != "n" && key != "fps" && key != "audio" {
			var value string
			if json.Unmarshal(raw, &value) != nil || strings.TrimSpace(value) == "" || key != "prompt" && len(value) > 160 {
				return probeProblem(name, "此参数需要有效的字符串")
			}
		}
		if p.body[key] != nil {
			return probeProblem(name, "此字段与另一个已填写的参数使用同一个请求字段")
		}
		p.body[key] = raw
	}
	if p.mode == ProbeVideoUpscale {
		if validateVideoUpscaleSettings(p.body, p.contract.VideoUpscale) != nil {
			return probeProblem("resolution", "请填写当前型号支持的分辨率及帧率")
		}
		if validateVideoUpscaleUpload(p.videoFile) != nil {
			return probeProblem("videos", "请上传一个不超过 80 MB 的有效 MP4 或 MOV 视频")
		}
		return nil
	}
	if (p.mode == ProbeImageToImage || p.mode == ProbeTextToImage) && p.contract.ImageWireProtocol == "" && p.body["n"] == nil {
		p.body["n"] = json.RawMessage("1") // This adapter verifies exactly one image per test.
	}
	if raw := p.body["output_format"]; raw != nil {
		var format string
		_ = json.Unmarshal(raw, &format)
		switch format {
		case "png", "jpeg", "webp", "gif":
			p.expectedImageMIME = "image/" + format
		case "jpg":
			p.expectedImageMIME = "image/jpeg"
		default:
			return probeProblem("output_format", "目前只能验证 PNG、JPEG、WebP 或 GIF 图片输出")
		}
	}
	if p.target.Capability == "video_generation" {
		if err := validateVideoSettings(p.body); err != nil {
			return probeProblem("parameters", "视频参数格式无效")
		}
		if raw := p.body["count"]; raw != nil {
			var seconds int
			if json.Unmarshal(raw, &seconds) != nil || seconds < 1 {
				return probeProblem("duration_seconds", "视频时长必须为正整数")
			}
			key := "seconds"
			if p.contract.VideoDurationAs == "duration" {
				key = "duration"
			}
			p.body[key] = raw
			delete(p.body, "count")
		}
		if validateVideoUploads(p.videoFile) != nil || validateVideoWithFiles(p.body, p.videoFile, p.contract) != nil {
			return probeProblem("files", "视频素材的格式、大小、数量或组合不符合当前调用配置")
		}
	}
	return nil
}
