package generation

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/videoduration"
)

var (
	ErrOperatorProbeTemplate = errors.New("operator probe requires the latest saved capability template")
	ErrOperatorProbeInput    = errors.New("invalid operator probe input")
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
	Stream           *bool // text only; a nil value preserves the streaming default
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
	capability modeltemplate.Capability
	templateID string
	config     operatorProbeConfig
	mode, wire string
	route      modeltemplate.Route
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
	if err != nil {
		return draft, nil, err
	}
	if draft.Version < 1 || wantVersion != 0 && wantVersion != draft.Version || len(draft.Template.Capabilities) == 0 {
		return draft, nil, ErrOperatorProbeTemplate
	}
	target, err := configuredProbeIdentity(ctx, tx, model)
	if err != nil {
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
			// Legacy evidence is indexed by raw model ID. A channel alias
			// must not write evidence for a different platform model.
			if input.Skill == nil && choice.config.target.Scope == models.AICostPrimaryScope && choice.config.target.Model == model && !(choice.mode == ProbeText && plan.ReferenceImage) {
				if err := plan.attachExecutionEvidence(choice, draft.Version, input.Files); err != nil {
					return OperatorProbePlan{}, err
				}
				if draft.CurrentConfigurationToken != "" {
					plan.prepared.configuredEvidence.ModelID = draft.Template.ModelID
					plan.prepared.configuredEvidence.CurrentConfigurationToken = draft.CurrentConfigurationToken
				}
			}
			return plan, nil
		}
	}
	return OperatorProbePlan{}, ErrOperatorProbeMode
}

func (s *Service) planUnsavedProbe(ctx context.Context, model, mode string, input ConfiguredProbeInput) (OperatorProbePlan, error) {
	t := *input.Template
	if err := modeltemplate.Validate(t); err != nil {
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
	modelType := map[string]string{"text": "text", "image_generation": "image", "image_edit": "image", "video_generation": "video"}[target.Capability]
	if modelType == "" {
		return OperatorProbePlan{}, ErrOperatorProbeMode
	}
	if err := modeltemplate.ValidateModelType(t, modelType); err != nil {
		return OperatorProbePlan{}, err
	}
	return s.planDraftProbe(ctx, t, mode, target, input)
}

func (s *Service) planDraftProbe(ctx context.Context, t modeltemplate.Template, mode string, target dispatchRecord, input ConfiguredProbeInput) (OperatorProbePlan, error) {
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
			return s.buildConfiguredProbeWithContext(ctx, t, choice, input) // Diagnostic only: never attach execution evidence.
		}
	}
	return OperatorProbePlan{}, ErrOperatorProbeMode
}

// BindConfiguredProbeSource only gives a durable diagnostic receipt a private
// temporary-storage namespace. It does not record publication evidence.
func (s *Service) BindConfiguredProbeSource(plan OperatorProbePlan, operator, receipt string) error {
	p := plan.prepared
	if s == nil || p == nil || p.owner != s || p.connectivity != nil || p.configuredEvidence != nil {
		return ErrServiceUnavailable
	}
	if p.contract.MediaInputTransport != "url" {
		return nil
	}
	if !storeUUID.MatchString(operator) || len(receipt) != 64 || !isLowerHex(receipt) {
		return ErrOperatorProbeSource
	}
	p.sourceOwner, p.sourceReceipt = operator, receipt
	return nil
}

func isLowerHex(value string) bool {
	return strings.Trim(value, "0123456789abcdef") == ""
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
	clients, ok := s.upstreamClients(target.Scope)
	if !ok || capability == "text" && clients.Text == nil || capability != "text" && clients.Media == nil {
		return choice, ErrServiceUnavailable
	}
	config := operatorProbeConfig{target: dispatchRecord{Capability: capability, Model: model, Scope: target.Scope},
		contract: dispatchContract{MaxOutputTokens: 4096, ResultHosts: []string{"aicost.me"}}, clients: probeClients(clients), text: clients.Text}
	config.contract.Billing.QuotaPerUSD = s.OperatorProbeQuotaPerUSD
	config.contract.MediaInputTransport = c.MediaInputTransport
	switch choice.mode {
	case ProbeTextToImage, ProbeImageToImage:
		if adapter == "gemini_image" {
			config.contract.ImageWireProtocol = choice.wire
		}
	case ProbeTextToVideo, ProbeImageToVideo, "video_to_video":
		config.contract.VideoDurationAs = "duration"
		config.contract.RawVideoSources = map[string]int{"images": rawVideoSourceMaximum["images"], "start_frame": 1, "end_frame": 1, "videos": rawVideoSourceMaximum["videos"]}
		switch model {
		case "minimax-h3-768p-930-8-22":
			delete(config.contract.RawVideoSources, "images")
			config.contract.RawVideoSources["reference_images"] = 5
		}
		if slices.ContainsFunc(c.Inputs, func(in modeltemplate.MediaInput) bool { return in.Name == "audios" }) {
			config.contract.RawVideoSources["audios"] = rawVideoSourceMaximum["audios"]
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

func (plan *OperatorProbePlan) attachExecutionEvidence(choice configuredProbeChoice, version int64, files map[string][][]byte) error {
	p := plan.prepared
	if p == nil || version <= 0 || choice.route.Path == "" {
		return ErrOperatorProbeInput
	}
	endpoint := p.target.Capability
	if endpoint == "text" {
		endpoint = "chat"
	}
	mapping := struct {
		Mode                string            `json:"mode"`
		MediaInputTransport string            `json:"media_input_transport,omitempty"`
		VideoDurationAs     string            `json:"video_duration_as,omitempty"`
		VideoUpscale        string            `json:"video_upscale,omitempty"`
		VideoInputs         map[string]string `json:"video_inputs,omitempty"`
		VideoInputCounts    map[string]int    `json:"video_input_counts,omitempty"`
	}{Mode: choice.savedID()}
	if plan.ReferenceImage || plan.ReferenceVideo {
		mapping.MediaInputTransport = p.contract.MediaInputTransport
		if mapping.MediaInputTransport == "" {
			mapping.MediaInputTransport = "multipart"
		}
	}
	if endpoint == "video_generation" {
		mapping.VideoUpscale = p.contract.VideoUpscale
		mapping.VideoDurationAs = p.contract.VideoDurationAs
		for _, input := range choice.capability.Inputs {
			if count := len(files[input.Name]); count != 0 {
				if mapping.VideoInputs == nil {
					mapping.VideoInputs = make(map[string]string)
					mapping.VideoInputCounts = make(map[string]int)
				}
				mapping.VideoInputs[input.Name] = videoProbeInputField(p.contract, input.Name)
				mapping.VideoInputCounts[input.Name] = count
			}
		}
	}
	parameters := make(map[string]json.RawMessage)
	if endpoint == "chat" {
		parameters["max_output_tokens"], _ = json.Marshal(p.testedTextLimit)
		if p.testedTextTemperature != nil {
			parameters["temperature"] = p.testedTextTemperature
		}
	} else {
		// Only declared wire settings can enter evidence: never keep prompts,
		// credentials, user uploads, upstream URLs or generated content here.
		for _, key := range []string{"n", "size", "resolution", "quality", "output_format", "moderation", "aspect_ratio", "fps"} {
			if value := p.body[key]; value != nil {
				parameters[key] = value
			}
		}
		if key := mapping.VideoDurationAs; key != "" && p.body[key] != nil {
			parameters["count"] = p.body[key]
		}
		if p.contract.ImageWireProtocol == "gemini_generate_content" {
			parameters["n"] = json.RawMessage("1")
		}
	}
	mapJSON, err := json.Marshal(mapping)
	if err != nil {
		return ErrOperatorProbeInput
	}
	paramJSON, err := json.Marshal(parameters)
	if err != nil {
		return ErrOperatorProbeInput
	}
	p.configuredEvidence = &models.ConfiguredConnectivityTarget{ModelID: p.target.Model, Endpoint: endpoint, Wire: choice.wire,
		Scope: p.target.Scope, TemplateVersion: version, Mapping: mapJSON, Parameters: paramJSON}
	plan.RecordsConnectivity = true
	return nil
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
	values := modeltemplate.Values{Capability: choice.savedID(), Parameters: input.Parameters}
	var files []aicost.VideoUpload
	var textImages []aicost.VideoUpload
	var reference []byte
	var extension string
	for role := range input.Files {
		if !slices.ContainsFunc(c.Inputs, func(in modeltemplate.MediaInput) bool { return in.Name == role }) {
			return OperatorProbePlan{}, probeProblem(role, "能力配置没有此素材项")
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
		if len(group) > in.MaxCount || choice.mode == ProbeImageToImage && len(group) > 1 {
			return OperatorProbePlan{}, probeProblem(in.Name, "素材数量超出配置或请求适配器限制")
		}
		for _, data := range group {
			if len(data) == 0 || int64(len(data)) > in.MaxBytes {
				return OperatorProbePlan{}, probeProblem(in.Name, "素材大小不符合配置限制")
			}
			var mime string
			var err error
			suffix := ""
			if in.Name == "videos" {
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
			} else if in.Name == "audios" {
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
			} else if choice.mode == ProbeText {
				if in.Name != "images" || choice.wire != wireOpenAIChat && choice.wire != wireOpenAIResponses {
					return OperatorProbePlan{}, probeProblem(in.Name, "此文本协议不支持内联图片测试")
				}
				textImages = append(textImages, aicost.VideoUpload{Field: in.Name, ContentType: mime, Data: data})
			} else {
				field := videoProbeInputField(config.contract, in.Name)
				files = append(files, aicost.VideoUpload{Field: field, ContentType: mime, Filename: "reference." + suffix, Data: data})
			}
		}
	}
	checked, err := modeltemplate.Check(t, values)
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
	if c.ID == "video_generation" {
		if plan.ReferenceVideo {
			mode = "video_to_video"
		} else if plan.ReferenceImage {
			mode = ProbeImageToVideo
		}
	}
	prepared := &operatorProbePrepared{owner: s, mode: mode, target: config.target, contract: config.contract,
		connectivity: config.connectivity, upstream: config.clients, reference: reference, extension: extension, videoFile: files, textImages: textImages,
		nonStreamingText: nonStreamingText}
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
	// Free-form configuration may omit prompt; an actual test must still
	// send content, and a media input is enough for a reference-based probe.
	if strings.TrimSpace(prompt) == "" && (p.mode == ProbeTextToImage || p.mode == ProbeText && len(p.textImages) == 0 || p.mode == ProbeTextToVideo && len(p.videoFile) == 0) {
		return probeProblem("prompt", "此测试没有文字或参考素材。请填写提示词，或在模型配置中添加可用的输入字段")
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
	p.body["model"], _ = json.Marshal(p.target.Model)
	p.payload, err = json.Marshal(p.body)
	if err != nil || len(p.payload) > 1<<20 {
		return ErrOperatorProbeInput
	}
	if p.mode == ProbeImageToImage && p.contract.MediaInputTransport != "url" {
		wireSize := len(p.reference)
		if p.contract.ImageWireProtocol != "" {
			wireSize = base64.StdEncoding.EncodedLen(wireSize)
		}
		if wireSize+len(p.payload)+4096 > 1<<20 {
			return probeProblem("images", "图片与参数的请求体超过当前图片适配器的 1 MiB 限制")
		}
	}
	return nil
}

func (p *operatorProbePrepared) prepareConfiguredText(choice configuredProbeChoice, fields map[string]json.RawMessage, prompt, system string) error {
	limit := p.contract.MaxOutputTokens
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
	p.testedTextLimit = limit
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
		p.testedTextTemperature = raw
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
			case "prompt", "resolution", "aspect_ratio", "size":
				allowed = true
			case "duration_seconds":
				allowed, key = true, "count" // Validate the frozen pricing dimension before binding the wire.
			}
		case p.contract.ImageWireProtocol == "gemini_generate_content":
			// This native adapter only sends 1K / 1:1. Reject any other
			// configured value instead of silently changing the operator's input.
			switch name {
			case "size", "resolution":
				allowed = rawStringIn(raw, aicost.GeminiImageSize, "1024x1024")
			case "aspect_ratio":
				allowed = rawStringIn(raw, aicost.GeminiImageAspectRatio)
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
		if key != "count" && key != "n" && key != "fps" {
			var value string
			if json.Unmarshal(raw, &value) != nil || strings.TrimSpace(value) == "" || key != "prompt" && len(value) > 160 {
				return probeProblem(name, "此参数需要有效的字符串")
			}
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
		if raw := p.body["count"]; raw != nil {
			var seconds int
			if json.Unmarshal(raw, &seconds) != nil || !videoduration.Valid(seconds) {
				return probeProblem("duration_seconds", "视频时长必须为 5–15 秒的整数")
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
