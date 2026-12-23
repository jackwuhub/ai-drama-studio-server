package generation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/skills"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstream"
	"github.com/jackc/pgx/v5"
)

var (
	ErrServiceUnavailable = errors.New("generation service unavailable")
	ErrReconciliation     = errors.New("generation awaits reconciliation")
	ErrValidationSkill    = errors.New("validation skill unavailable")
)

type Service struct {
	TemporaryAssets *tempassets.Store
	AsyncText       *AsyncTextOptions
	DB              interface {
		Begin(context.Context) (pgx.Tx, error)
	}
	Media           *aicost.Client
	Text            *textstream.Client
	Ledger          *aicosttest.Client
	Manuals         *skills.ManualStore
	CredentialScope string
	Exits           map[string]UpstreamClients
	// EnableSettledLedgerAdjustments is opt-in. It never enables new submissions.
	EnableSettledLedgerAdjustments bool
	// OperatorProbeQuotaPerUSD is the configured diagnostic exit's ledger
	// conversion; publication tests read the exact saved price conversion.
	OperatorProbeQuotaPerUSD uint64
	DisableModelImports      bool
	refreshes                sync.Map // task IDs currently being refreshed by this API process
	realtimeTextQueues       sync.Map // quota bucket -> *realtimeTextQueue
	realtimeTextMetrics      realtimeTextMetrics
}

const PrimaryCredentialScope = "primary-token"

type UpstreamClients struct {
	Media      MediaUpstream
	Text       TextUpstream
	Ledger     UsageLedger
	Visibility interface {
		FetchModelIDs(context.Context) ([]string, error)
	}
}

// MediaUpstream is the current gateway media contract. Suppliers implement
// this port; request/response quirks are handled by their adapters.
type MediaUpstream interface {
	CreateImage(context.Context, json.RawMessage) (aicost.ImageResult, error)
	EditImage(context.Context, map[string]json.RawMessage, []byte, string) (aicost.ImageResult, error)
	EditImageByURL(context.Context, map[string]json.RawMessage) (aicost.ImageResult, error)
	CreateGeminiImage(context.Context, string, string) (aicost.ImageResult, error)
	CreateGeminiImageWithReference(context.Context, string, string, []byte) (aicost.ImageResult, error)
	GetImageStatus(context.Context, string) (aicost.ImageResult, error)
	GetImageResult(context.Context, string) (aicost.ImageResult, error)
	CreateVideoTracked(context.Context, json.RawMessage) (aicost.VideoResult, error)
	CreateVideoMultipartTracked(context.Context, json.RawMessage, []aicost.VideoUpload) (aicost.VideoResult, error)
	GetVideoStatus(context.Context, string) (aicost.VideoStatus, error)
	GetVideoContent(context.Context, string) ([]byte, error)
}

// TextUpstream and UsageLedger are capability-based ports, separate from
// public HTTP protocols. A new supplier can provide adapters without changing
// API-Key auth or the client-facing request handlers.
type TextUpstream interface {
	Stream(context.Context, []byte, func([]byte) error) (textstream.Result, error)
	StreamMessages(context.Context, []byte, func([]byte) error) (textstream.Result, error)
	Native(context.Context, []byte, bool, bool, func([]byte) error) (textstream.Result, error)
	Responses(context.Context, []byte, bool, func([]byte) error) (textstream.Result, error)
	Gemini(context.Context, []byte, bool, func([]byte) error) (textstream.Result, error)
}

type UsageLedger interface {
	ReconcileUsage(context.Context, string, string) (aicosttest.UsageSummary, error)
}

func (s *Service) upstreamClients(scope string) (UpstreamClients, bool) {
	if clients, ok := s.Exits[scope]; ok && scope != "" {
		return clients, true
	}
	if scope != "" && scope == s.CredentialScope {
		var clients UpstreamClients
		if s.Media != nil {
			clients.Media = s.Media
		}
		if s.Text != nil {
			clients.Text = s.Text
		}
		if s.Ledger != nil {
			clients.Ledger = s.Ledger
		}
		return clients, true
	}
	return UpstreamClients{}, false
}

type SkillContext struct {
	Stage       string   `json:"stage"`
	Phase       string   `json:"phase,omitempty"`
	Profile     string   `json:"profile,omitempty"`
	Episode     int      `json:"episode,omitempty"`
	SourceMode  string   `json:"source_mode,omitempty"`
	StoryStyle  string   `json:"story_style,omitempty"`
	CinemaStyle string   `json:"cinema_style,omitempty"`
	OptionIDs   []string `json:"option_ids,omitempty"`
	AssetKind   string   `json:"asset_kind,omitempty"`
}

type SubmitRequest struct {
	UserID, KeyID, ModelID, Capability, QuoteID, IdempotencyKey string
	AcceptedModel                                               models.AcceptedModel `json:"-"` // ModelID remains the fingerprint input.
	Body                                                        json.RawMessage
	Skill                                                       *SkillContext
	// TextProtocol selects the standard API Gateway input/output; empty keeps the platform API unchanged.
	TextProtocol TextProtocol
	// TextProtocolJob runs after committing admission and before dispatch.
	TextProtocolJob func(jobID string)
	// TextOutputCapped reports the applied Chat limit after admission commits.
	TextOutputCapped func(limit uint64)
	// TextStreamBytesWritten reports downstream body bytes when the emitter can
	// consume a frame without writing it (for example, a filtered usage event).
	// Without it, a successful streaming emitter call must forward the frame.
	TextStreamBytesWritten func() int
	// ValidationSkillID selects a Skill only for a new operator validation job.
	ValidationSkillID      string
	autoQuote              bool
	rawMedia               RawMediaProtocol
	videoFiles             []aicost.VideoUpload
	rawVideoFormExtensions bool
	rawGeminiImageBody     json.RawMessage
	validationDigest       string
}

type SubmitResult struct {
	JobID    string          `json:"job_id"`
	Replayed bool            `json:"replayed"`
	Status   string          `json:"status"`
	Output   json.RawMessage `json:"output,omitempty"`
	// TextProtocolComplete means the upstream text response completed and the
	// observation was saved. Worker reconciliation may still be pending.
	TextProtocolComplete bool `json:"-"`
	// InlineImage is available only on the original native media response.
	// Never persist it or include it in job/status JSON.
	InlineImage []byte `json:"-"`
	// MediaError contains only a normalized terminal code. The native media
	// surface maps it to fixed public copy; never expose raw provider errors.
	MediaError string `json:"-"`
	// MediaDeliveryUnconfirmed preserves the underlying submit_unknown phase,
	// while the native media surface can distinguish known-ID delivery review.
	MediaDeliveryUnconfirmed bool `json:"-"`
}

type dispatchContract struct {
	BillingMode         string       `json:"billing_mode"`
	ResponseUnit        pricing.Unit `json:"response_billing_unit"`
	MediaInputTransport string       `json:"media_input_transport"`
	Billing             struct {
		Group       string `json:"group"`
		QuotaPerUSD uint64 `json:"quota_per_usd"`
		LedgerOnly  bool   `json:"ledger_only"`
	} `json:"aicost_billing"`
	ResultHosts                []string                              `json:"result_hosts"`
	VideoReferenceImage        bool                                  `json:"video_reference_image"`
	VideoImageField            string                                `json:"video_image_field"`
	VideoDurationAs            string                                `json:"video_duration_as"`
	VideoUpscale               string                                `json:"video_upscale"`
	PlatformUpscaleFPS         []int                                 `json:"platform_upscale_fps"`
	MaxOutputTokens            uint64                                `json:"activation_max_output_tokens"`
	DefaultOutputTokens        uint64                                `json:"platform_text_default_output_tokens"`
	TextWireProtocol           string                                `json:"text_wire_protocol"`
	TextWireProtocols          []string                              `json:"text_wire_protocols"`
	PlatformTextVersion        int64                                 `json:"platform_text_config_version"`
	PlatformTextImages         map[string]models.TextImageInput      `json:"platform_text_images"`
	PlatformTextTemperature    map[string]models.TextTemperatureRule `json:"platform_text_temperature"`
	ImageWireProtocol          string                                `json:"image_wire_protocol"`
	PlatformImageModes         []string                              `json:"platform_image_modes"`
	RawVideoSources            map[string]int                        `json:"raw_video_sources"`
	PlatformVideoUploads       map[string]models.VideoUploadInput    `json:"platform_video_uploads"`
	PlatformVideoPrompt        string                                `json:"platform_video_prompt"`
	PlatformVideoPromptDefault string                                `json:"platform_video_prompt_default"`
	VideoQuote                 struct {
		OptionalSeconds bool `json:"optional_seconds"`
	} `json:"quote_contract"`
	PlatformImageUpload *models.VideoUploadInput `json:"platform_image_upload"`
}

func readContract(d dispatchRecord) (dispatchContract, models.AICostUSDPricing, error) {
	var contract dispatchContract
	if json.Unmarshal(d.Constraints, &contract) != nil || contract.Billing.Group == "" || contract.Billing.QuotaPerUSD == 0 {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if d.BillingMode != "" {
		contract.BillingMode = d.BillingMode
	}
	if !models.MatchesAICostExitScope(d.Scope, d.Capability, contract.Billing.Group) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.DefaultOutputTokens != 0 && (d.Capability != "text" || contract.PlatformTextVersion < 1 || contract.DefaultOutputTokens > contract.MaxOutputTokens) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.TextWireProtocol != "" && (d.Capability != "text" || !validTextWire(contract.TextWireProtocol)) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.TextWireProtocols != nil {
		if d.Capability != "text" || contract.TextWireProtocol != "" || len(contract.TextWireProtocols) == 0 || len(contract.TextWireProtocols) > 4 {
			return contract, models.AICostUSDPricing{}, ErrAdmission
		}
		seen := make(map[string]bool)
		for _, wire := range contract.TextWireProtocols {
			if seen[wire] || (wire != wireOpenAIChat && !validTextWire(wire)) {
				return contract, models.AICostUSDPricing{}, ErrAdmission
			}
			seen[wire] = true
		}
	}
	if contract.ImageWireProtocol != "" && (d.Capability != "image_generation" && d.Capability != "image_edit" || contract.ImageWireProtocol != "gemini_generate_content") {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.VideoImageField != "" && (d.Capability != "video_generation" || !contract.VideoReferenceImage || contract.VideoImageField != "images") {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.VideoDurationAs != "" && (d.Capability != "video_generation" || contract.VideoDurationAs != "duration") {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if expected := models.VideoUpscaleResolution(d.Model); expected != contract.VideoUpscale || expected != "" &&
		(d.Capability != "video_generation" || !d.LedgerPriced || contract.MediaInputTransport != "url" ||
			contract.VideoReferenceImage || contract.VideoDurationAs != "" || len(contract.RawVideoSources) != 1 || contract.RawVideoSources["videos"] != 1) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.PlatformUpscaleFPS != nil && (contract.VideoUpscale == "" || !models.ValidUpscaleFPSChoices(contract.PlatformUpscaleFPS)) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	for field, limit := range contract.RawVideoSources {
		maxCount := rawVideoSourceMaximum[field]
		if contract.PlatformVideoUploads != nil {
			maxCount = models.ConfiguredVideoSlotCount(field)
		}
		if d.Capability != "video_generation" || limit < 1 || limit > maxCount {
			return contract, models.AICostUSDPricing{}, ErrAdmission
		}
	}
	if contract.PlatformVideoUploads != nil {
		if d.Capability != "video_generation" || contract.VideoUpscale != "" || contract.VideoReferenceImage || len(contract.RawVideoSources) != len(contract.PlatformVideoUploads) {
			return contract, models.AICostUSDPricing{}, ErrAdmission
		}
		for name, input := range contract.PlatformVideoUploads {
			if name != input.Name || !input.ValidConfiguredVideo() || input.MaxCount != contract.RawVideoSources[name] {
				return contract, models.AICostUSDPricing{}, ErrAdmission
			}
		}
	}
	if contract.PlatformVideoPrompt != "" && (contract.PlatformVideoUploads == nil ||
		!slices.Contains([]string{"required", "optional", "disabled"}, contract.PlatformVideoPrompt) ||
		contract.PlatformVideoPrompt == "disabled" && contract.PlatformVideoPromptDefault != "") {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if modes := contract.PlatformImageModes; modes != nil &&
		((d.Capability != "image_generation" && d.Capability != "image_edit") || !slices.Contains(modes, d.Capability) ||
			(slices.Contains(modes, "image_edit") != (contract.PlatformImageUpload != nil))) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if slot := contract.PlatformImageUpload; slot != nil && (!slot.Valid() || slot.Name != "image" || !slot.Required || slot.MaxCount != 1 ||
		(contract.PlatformImageModes == nil && (d.Capability != "image_edit" || slot.MaxBytes > models.MaxImageEditBytes))) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.Billing.LedgerOnly && (!d.LedgerPriced || d.Capability != "text") {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	p, err := models.DecodeAICostDispatchPricing(d.Catalog, contract.Billing.Group, contract.Billing.QuotaPerUSD, contract.Billing.LedgerOnly)
	if err != nil || contract.VideoUpscale != "" && p.Unit() != pricing.Second {
		return contract, p, ErrAdmission
	}
	return contract, p, nil
}

func applyActivationTextLimit(body map[string]json.RawMessage, limit uint64) error {
	_, err := constrainChatOutput(body, limit, false)
	return err
}

func constrainChatOutput(body map[string]json.RawMessage, limit uint64, clamp bool) (bool, error) {
	if limit == 0 {
		return false, ErrAdmission
	}
	var selected string
	var tokens uint64
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		if raw, ok := body[field]; ok {
			if selected != "" || json.Unmarshal(raw, &tokens) != nil || tokens == 0 {
				return false, &TextParameterError{field, "Specify one positive integer output token limit."}
			}
			selected = field
		}
	}
	if selected == "" {
		body["max_tokens"], _ = json.Marshal(limit)
	} else if tokens > limit {
		if !clamp {
			return false, &TextParameterError{selected, "Output token limit must be no greater than " + strconv.FormatUint(limit, 10) + " for this model."}
		}
		body[selected], _ = json.Marshal(limit)
		return true, nil
	}
	return false, nil
}

func prepareGeneration(req SubmitRequest) (map[string]json.RawMessage, PostpayRequest, error) {
	var body map[string]json.RawMessage
	if req.Skill != nil && !skillStageMatchesCapability(req.Capability, req.Skill.Stage) {
		return nil, PostpayRequest{}, ErrStoreInput
	}
	if req.Skill != nil && (req.Skill.Profile != "" || req.Skill.Episode != 0) &&
		(!skills.ValidSkillInvocation(req.Skill.Profile, req.Skill.Stage, req.Skill.Phase, req.Skill.SourceMode, req.Skill.Episode) || req.Capability != "text") {
		return nil, PostpayRequest{}, ErrStoreInput
	}
	if req.Skill != nil && req.Capability != "text" && (req.Skill.Phase != "" || req.Skill.SourceMode != "" || req.Skill.StoryStyle != "" || req.Skill.CinemaStyle != "") {
		return nil, PostpayRequest{}, ErrStoreInput // media uses option IDs, not legacy text overrides
	}
	if req.ValidationSkillID != "" && (!storeUUID.MatchString(req.ValidationSkillID) || req.KeyID != "" || req.Skill != nil) {
		return nil, PostpayRequest{}, ErrStoreInput
	}
	if req.TextProtocol != "" && (req.Capability != "text" || req.KeyID == "" || req.ValidationSkillID != "" ||
		!validTextProtocol(req.TextProtocol)) {
		return nil, PostpayRequest{}, ErrStoreInput
	}
	if len(req.Body) > requestlimit.GenerationBytes || json.Unmarshal(req.Body, &body) != nil || body == nil || body["model"] != nil {
		return nil, PostpayRequest{}, ErrStoreInput
	}
	params := make(map[string]json.RawMessage)
	endpoint := req.Capability
	upscale := req.AcceptedModel.VideoUpscale(req.ModelID)
	if upscale != "" && (req.rawMedia != RawVideo || req.Capability != "video_generation" || req.KeyID == "" ||
		req.QuoteID != "" || req.Skill != nil || req.ValidationSkillID != "" || len(req.videoFiles) != 1) {
		return nil, PostpayRequest{}, ErrStoreInput
	}
	switch req.Capability {
	case "text":
		endpoint = "chat"
		if req.TextProtocol == TextResponses {
			if validateResponsesInput(body) != nil {
				return nil, PostpayRequest{}, ErrStoreInput
			}
			break
		}
		if req.TextProtocol == TextGemini {
			if validateGeminiInput(body) != nil {
				return nil, PostpayRequest{}, ErrStoreInput
			}
			break
		}
		var stream bool
		var messages []json.RawMessage
		if json.Unmarshal(body["stream"], &stream) != nil || (req.TextProtocol == "" && !stream) || json.Unmarshal(body["messages"], &messages) != nil || len(messages) == 0 {
			return nil, PostpayRequest{}, ErrStoreInput
		}
		if req.TextProtocol == "" {
			body["stream_options"] = json.RawMessage(`{"include_usage":true}`)
		}
	case "image_generation", "image_edit", "video_generation":
		if upscale != "" {
			if len(body) != 2 || body["resolution"] == nil || body["fps"] == nil || validateVideoUpscaleSettings(body, upscale) != nil {
				return nil, PostpayRequest{}, ErrStoreInput
			}
			params = body
			break
		}
		var prompt string
		if (body["prompt"] != nil && json.Unmarshal(body["prompt"], &prompt) != nil) ||
			req.Capability != "video_generation" && strings.TrimSpace(prompt) == "" {
			return nil, PostpayRequest{}, ErrStoreInput
		}
		for name, value := range body {
			if req.rawMedia != "" && rawMediaNonQuoteField(req.rawMedia, name) {
				continue
			}
			if name == "prompt" || ((req.Capability == "image_edit" || req.Capability == "video_generation") && name == "image") {
				continue
			}
			if req.Capability == "video_generation" && (name == "seconds" || name == "duration") {
				name = "count"
			}
			if params[name] != nil {
				return nil, PostpayRequest{}, ErrStoreInput
			}
			params[name] = value
		}
		if req.rawMedia == "" && req.Capability == "video_generation" && params["count"] != nil {
			delete(body, "seconds")
			delete(body, "count")
			body["duration"] = params["count"]
		}
	default:
		return nil, PostpayRequest{}, ErrAdmission
	}
	intent := struct {
		Model, Capability string
		Body              map[string]json.RawMessage
		Skill             *SkillContext            `json:"skill,omitempty"`
		ValidationSkillID string                   `json:"validation_skill_id,omitempty"`
		TextProtocol      TextProtocol             `json:"text_protocol,omitempty"`
		RawMedia          RawMediaProtocol         `json:"raw_media_protocol,omitempty"`
		VideoFiles        []videoUploadFingerprint `json:"video_files,omitempty"`
		RawGeminiImage    json.RawMessage          `json:"raw_gemini_image,omitempty"`
		RawVideoForm      bool                     `json:"raw_video_form,omitempty"`
	}{Model: req.ModelID, Capability: req.Capability, Body: body, Skill: req.Skill, ValidationSkillID: req.ValidationSkillID, TextProtocol: req.TextProtocol, RawMedia: req.rawMedia, VideoFiles: fingerprintVideoUploads(req.videoFiles), RawGeminiImage: req.rawGeminiImageBody, RawVideoForm: req.rawVideoFormExtensions && len(req.videoFiles) == 0}
	digestIntent := func() string {
		canonical, _ := json.Marshal(intent)
		digest := sha256.Sum256(canonical)
		return hex.EncodeToString(digest[:])
	}
	fingerprint, legacy := digestIntent(), ""
	if req.AcceptedModel.OfferingID != "" && req.AcceptedModel.OfferingID != intent.Model {
		legacy = fingerprint
		intent.Model = req.AcceptedModel.OfferingID
		fingerprint = digestIntent()
	}
	if req.validationDigest != "" {
		fingerprint, legacy = req.validationDigest, ""
	}
	parameters, _ := json.Marshal(params)
	return body, PostpayRequest{ModelID: req.ModelID, AcceptedModel: req.AcceptedModel, Capability: req.Capability, Endpoint: endpoint, autoQuote: req.autoQuote && upscale == "", rawMedia: req.rawMedia != "", videoUpscale: upscale, legacyRequestFingerprint: legacy, ReserveRequest: ReserveRequest{
		UserID: req.UserID, KeyID: req.KeyID, QuoteID: req.QuoteID, IdempotencyKey: req.IdempotencyKey,
		RequestFingerprint: fingerprint, RequestParameters: parameters,
	}}, nil
}

func putVideoReference(body map[string]json.RawMessage, contract dispatchContract, reference []byte, extension string) {
	uri := "data:image/" + extension + ";base64," + base64.StdEncoding.EncodeToString(reference)
	if contract.VideoImageField == "images" {
		body["images"], _ = json.Marshal([]string{uri})
		return
	}
	body["image"], _ = json.Marshal(uri)
}

func decodeEditImage(raw json.RawMessage) ([]byte, string, error) {
	var encoded string
	if json.Unmarshal(raw, &encoded) != nil || strings.ContainsAny(encoded, "\r\n") {
		return nil, "", ErrStoreInput
	}
	image, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, "", ErrStoreInput
	}
	kind, err := media.ValidateImage(image)
	if err != nil {
		return nil, "", ErrStoreInput
	}
	switch kind {
	case "image/png", "image/jpeg", "image/webp":
		return image, strings.TrimPrefix(kind, "image/"), nil
	}
	return nil, "", ErrStoreInput
}

func skillStageMatchesCapability(capability, stage string) bool {
	switch capability {
	case "text":
		return stage != "" // The text assembler validates the complete stage contract.
	case "image_generation", "image_edit":
		return stage == "asset_prompt"
	case "video_generation":
		return stage == "video_prompt"
	}
	return false
}

func applyMediaSkill(ctx context.Context, manuals stageAssembler, body map[string]json.RawMessage, skill SkillContext, trace *skills.SkillTrace) error {
	var original string
	if json.Unmarshal(body["prompt"], &original) != nil || strings.TrimSpace(original) == "" {
		return ErrStoreInput
	}
	// Media gateways have no system-message role. Use the same validated stage
	// and versioned documents, but send their composition only to the model.
	assembled, err := manuals.AssembleTextSystem(ctx, skills.StageRequest{
		Stage: skill.Stage, OptionIDs: skill.OptionIDs, AssetKind: skill.AssetKind, Trace: trace,
		HardRules: "\n\n本次任务直接生成媒体。以下是实际生成描述；只参考与此任务相关的风格和规则，不输出文档或解释。\n\n" + original,
	})
	if errors.Is(err, skills.ErrInvalidManual) {
		return ErrStoreInput
	}
	if errors.Is(err, skills.ErrWailsOptionUnavailable) {
		return err
	}
	if err != nil || strings.TrimSpace(assembled) == "" {
		return ErrServiceUnavailable
	}
	body["prompt"], _ = json.Marshal(assembled)
	return nil
}

func applySkill(ctx context.Context, manuals stageAssembler, body map[string]json.RawMessage, skill SkillContext, trace *skills.SkillTrace) error {
	var messages []json.RawMessage
	if json.Unmarshal(body["messages"], &messages) != nil || skill.Stage == "" {
		return ErrStoreInput
	}
	var story strings.Builder
	for _, raw := range messages {
		var message struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw, &message) != nil || message.Role == "" {
			return ErrStoreInput
		}
		if message.Role == "user" {
			var text string
			if json.Unmarshal(message.Content, &text) == nil {
				story.WriteString(text)
				story.WriteByte('\n')
			}
		}
	}
	prompt, err := assembleTextSkill(ctx, manuals, skill, story.String(), trace)
	if err != nil {
		return err
	}
	if prompt == "" {
		return nil
	}
	system, _ := json.Marshal(map[string]string{"role": "system", "content": prompt})
	body["messages"], _ = json.Marshal(append([]json.RawMessage{system}, messages...))
	return nil
}

func assembleTextSkill(ctx context.Context, manuals stageAssembler, skill SkillContext, story string, trace *skills.SkillTrace) (string, error) {
	prompt, err := manuals.AssembleTextSystem(ctx, skills.StageRequest{
		Stage: skill.Stage, Phase: skill.Phase, Profile: skill.Profile, Episode: skill.Episode, SourceMode: skill.SourceMode, StoryStyle: skill.StoryStyle,
		CinemaStyle: skill.CinemaStyle, StoryText: story,
		OptionIDs: skill.OptionIDs, AssetKind: skill.AssetKind, Trace: trace,
	})
	if errors.Is(err, skills.ErrInvalidManual) {
		return "", ErrStoreInput
	}
	if errors.Is(err, skills.ErrWailsOptionUnavailable) {
		return "", err
	}
	if err == nil && prompt == "" && skill.Profile == skills.WailsRemoteProfile && skill.Stage == "storyboard" && skill.Phase == "draft" {
		return "", nil
	}
	if err != nil || strings.TrimSpace(prompt) == "" {
		return "", ErrServiceUnavailable
	}
	return prompt, nil
}

func (s *Service) Submit(ctx context.Context, req SubmitRequest, emit func([]byte) error) (SubmitResult, error) {
	return s.submit(ctx, nil, req, emit)
}

func (s *Service) submit(ctx context.Context, tx pgx.Tx, req SubmitRequest, emit func([]byte) error) (SubmitResult, error) {
	return s.submitWithHandoff(ctx, tx, req, emit, nil)
}

type asyncAdmissionHandoff struct {
	jobID  string
	check  func(context.Context, pgx.Tx, PostpayJob) error
	result func(context.Context) error
}

func (s *Service) submitWithHandoff(ctx context.Context, tx pgx.Tx, req SubmitRequest, emit func([]byte) error, handoff *asyncAdmissionHandoff) (SubmitResult, error) {
	if s == nil || s.DB == nil || (req.Capability == "text" && emit == nil) {
		return SubmitResult{}, ErrServiceUnavailable
	}
	body, admission, err := prepareGeneration(req)
	if err != nil {
		return SubmitResult{}, err
	}
	var reference []byte
	var extension string
	if req.Capability == "image_edit" || (req.rawMedia == "" && req.Capability == "video_generation" && body["image"] != nil) {
		reference, extension, err = decodeEditImage(body["image"])
		if err != nil {
			return SubmitResult{}, err
		}
		delete(body, "image")
	}
	if tx == nil {
		tx, err = s.DB.Begin(ctx)
		if err != nil {
			return SubmitResult{}, err
		}
		defer tx.Rollback(context.WithoutCancel(ctx))
	}
	if handoff != nil {
		if req.Capability != "text" || req.TextProtocol != TextOpenAI || handoff.check == nil || !storeUUID.MatchString(handoff.jobID) {
			return SubmitResult{}, ErrStoreInput
		}
		admission.asyncJobID = handoff.jobID
	}
	job, err := (Store{}).AdmitPostpayTx(ctx, tx, admission)
	if err != nil {
		return SubmitResult{}, err
	}
	r := repository{tx: tx}
	if job.Replayed {
		if handoff != nil {
			return SubmitResult{}, ErrStoreConflict
		}
		d, err := r.readDispatch(ctx, req.UserID, req.KeyID, job.JobID, false)
		if err != nil {
			return SubmitResult{}, err
		}
		return d.result(true), nil
	}
	var validationPrompt string
	if req.ValidationSkillID != "" {
		validationPrompt, err = readValidationSkill(ctx, tx, req.ValidationSkillID, job.Price.OfferingID, req.Capability)
		if err != nil {
			return SubmitResult{}, err
		}
	}
	d := dispatchRecord{JobID: job.JobID, CallID: job.CallID, Capability: req.Capability, Model: job.UpstreamModel,
		Scope: job.CredentialScope, Catalog: job.catalogModel, Constraints: job.constraints, Status: "submitting",
		LedgerPriced: job.priceSource.PriceMultiplier != "" && job.priceSource.BillingMode != models.BillingResponseUsage,
		BillingMode:  job.priceSource.BillingMode}
	contract, upstreamPrice, err := readContract(d)
	responseBilling := contract.BillingMode == models.BillingResponseUsage
	contract.ResponseUnit = job.Price.Rule.Unit
	validBilling := models.SupportsDispatchBilling(req.Capability, upstreamPrice.Unit(), d.LedgerPriced)
	if responseBilling {
		validBilling = models.SupportsResponseBilling(req.Capability, job.Price.Rule.Unit)
	}
	if job.priceSource.BillingMode == models.BillingProviderLedger && !d.LedgerPriced {
		validBilling = false
	}
	if err != nil || !validBilling || !responseBilling && upstreamPrice.Unit() != job.Price.Rule.Unit {
		return SubmitResult{}, ErrAdmission
	}
	if req.Capability == "video_generation" && contract.VideoUpscale == "" {
		if err := bindVideoPrompt(body, contract, req.Skill != nil); err != nil {
			return SubmitResult{}, err
		}
	}
	if req.rawMedia == "" && contract.PlatformVideoUploads != nil {
		// The legacy JSON route cannot supply a validated local media part.
		if len(reference) > 0 {
			return SubmitResult{}, ErrAdmission
		}
		if err := validatePublishedVideoUploads(body, nil, contract); err != nil {
			return SubmitResult{}, err
		}
	}
	if req.Capability == "image_edit" {
		if req.rawMedia == RawImageEdit && contract.PlatformImageModes == nil && len(reference) > models.MaxImageEditBytes {
			return SubmitResult{}, aicost.ErrImageRequestTooLarge
		}
		if err := validatePublishedImageUpload(reference, extension, contract.PlatformImageUpload); err != nil {
			return SubmitResult{}, err
		}
	}
	if req.rawMedia != "" {
		if err := bindRawMediaContract(ctx, req, body, job.rawParameters, contract); err != nil {
			return SubmitResult{}, err
		}
	}
	if contract.VideoUpscale != "" && s.TemporaryAssets == nil {
		return SubmitResult{}, ErrTemporaryHosting
	}
	var outputCapped bool
	if job.activationID != "" && req.Capability == "text" {
		if err := validateTextTemperature(req.TextProtocol, body, contract.PlatformTextTemperature); err != nil {
			return SubmitResult{}, err
		}
		if err := applyPublishedTextDefault(req.TextProtocol, body, contract.DefaultOutputTokens); err != nil {
			return SubmitResult{}, err
		}
		limit := applyActivationTextLimit
		if req.TextProtocol == TextOpenAI {
			limit = func(body map[string]json.RawMessage, cap uint64) error {
				var err error
				outputCapped, err = constrainChatOutput(body, cap, true)
				return err
			}
		}
		if req.TextProtocol == TextResponses {
			limit = applyResponsesLimit
		}
		if req.TextProtocol == TextGemini {
			limit = applyGeminiLimit
		}
		if err := limit(body, contract.MaxOutputTokens); err != nil {
			return SubmitResult{}, err
		}
	}
	if req.Capability == "video_generation" && len(reference) > 0 {
		if !contract.VideoReferenceImage {
			return SubmitResult{}, ErrAdmission
		}
		putVideoReference(body, contract, reference, extension)
	}
	clients, ok := s.upstreamClients(d.Scope)
	if !ok || !responseBilling && clients.Ledger == nil || (d.Capability == "text" && clients.Text == nil) ||
		(d.Capability != "text" && clients.Media == nil) {
		return SubmitResult{}, ErrServiceUnavailable
	}
	var skillTrace skills.SkillTrace
	if req.Skill != nil {
		if s.Manuals == nil {
			return SubmitResult{}, ErrServiceUnavailable
		}
		if err := applyGenerationSkill(ctx, skills.ManualStore{DB: tx}, body, req, &skillTrace); err != nil {
			return SubmitResult{}, err
		}
	}
	if req.ValidationSkillID != "" {
		if req.Capability == "text" {
			var messages []json.RawMessage
			if json.Unmarshal(body["messages"], &messages) != nil {
				return SubmitResult{}, ErrStoreInput
			}
			system, _ := json.Marshal(map[string]string{"role": "system", "content": validationPrompt})
			body["messages"], _ = json.Marshal(append([]json.RawMessage{system}, messages...))
		} else {
			var userPrompt string
			_ = json.Unmarshal(body["prompt"], &userPrompt)
			body["prompt"], _ = json.Marshal(validationPrompt + "\n\n" + userPrompt)
		}
	}
	body["model"], _ = json.Marshal(job.UpstreamModel)
	var textWire textProtocolDispatch
	upstreamWire, err := contract.textWire(req.TextProtocol)
	if err != nil {
		return SubmitResult{}, err
	}
	if d.Capability == "text" && nativeTextImageWire(req.TextProtocol, upstreamWire) {
		if err := validatePublishedTextImages(req.TextProtocol, body, contract.PlatformTextImages); err != nil {
			return SubmitResult{}, err
		}
	}
	if upstreamWire == wireOpenAIResponses && ((req.TextProtocol != TextResponses && req.TextProtocol != TextOpenAI) || !d.LedgerPriced) {
		return SubmitResult{}, ErrAdmission
	}
	if upstreamWire == wireGeminiText && ((req.TextProtocol != TextGemini && req.TextProtocol != TextOpenAI) || !d.LedgerPriced || !textstream.ValidGeminiModel(job.UpstreamModel)) {
		return SubmitResult{}, ErrAdmission
	}
	if req.TextProtocol != "" {
		textWire, body, err = prepareTextProtocol(req.TextProtocol, upstreamWire, body)
		if err != nil {
			return SubmitResult{}, err
		}
	}
	if d.Capability != "text" {
		settings := mediaRequestSettings(d.Capability, body, contract, len(reference) > 0, req.rawMedia == RawVideo, req.videoFiles)
		if err := r.recordMediaRequestSettings(ctx, job.JobID, d.Capability, settings); err != nil {
			return SubmitResult{}, err
		}
	}
	var stagedInputIDs []string
	keepStagedInputs := false
	defer func() {
		if len(stagedInputIDs) > 0 && !keepStagedInputs {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if e := s.TemporaryAssets.Discard(cleanup, stagedInputIDs); e != nil {
				slog.WarnContext(cleanup, "temporary staged input cleanup deferred")
			}
		}
	}()
	if contract.MediaInputTransport == "url" && d.Capability != "text" {
		stagedInputIDs, err = stageHostedInputs(ctx, s.TemporaryAssets, req.UserID, job.JobID, d.Capability, body, req.videoFiles, reference, extension)
		if err != nil {
			return SubmitResult{}, err
		}
		req.videoFiles = nil
	}
	payload, _ := json.Marshal(body)
	if len(payload) > requestlimit.GenerationBytes {
		if req.rawMedia == RawImageEdit || req.rawMedia == RawImageGeneration || req.rawMedia == RawGeminiImage {
			return SubmitResult{}, aicost.ErrImageRequestTooLarge
		}
		return SubmitResult{}, ErrStoreInput
	}
	var nativeGemini geminiImageNativeUpstream
	var geminiPayload json.RawMessage
	if req.rawGeminiImageBody != nil {
		nativeGemini, _ = clients.Media.(geminiImageNativeUpstream)
		if nativeGemini == nil || !aicost.ValidGeminiImageModel(job.UpstreamModel, len(reference) > 0) {
			return SubmitResult{}, ErrAdmission
		}
		geminiPayload, err = nativeGeminiImagePayload(req.rawGeminiImageBody, body["prompt"])
		if err != nil {
			return SubmitResult{}, err
		}
	}
	submitVideoForm := len(req.videoFiles) > 0 || req.rawVideoFormExtensions && contract.MediaInputTransport != "url"
	if submitVideoForm {
		if err := validateVideoMultipartFields(body); err != nil {
			return SubmitResult{}, err
		}
	}
	if upstreamWire == wireAnthropic {
		if !d.LedgerPriced {
			return SubmitResult{}, ErrStoreInput
		}
		if !textWire.nativeAnthropic && textstream.ValidateMessages(payload) != nil {
			if req.TextProtocol == TextOpenAI {
				return SubmitResult{}, &TextParameterError{"messages", "This model's Chat adapter expects plain text messages using system, user or assistant roles; put system instructions first. If supplied, stop must be a nonempty string or up to four nonempty strings."}
			}
			return SubmitResult{}, ErrStoreInput
		}
	}
	if req.Skill != nil {
		if err := skills.SaveSkillRun(ctx, tx, skills.SkillRun{
			JobID: job.JobID, Stage: req.Skill.Stage, OptionIDs: req.Skill.OptionIDs, AssetKind: req.Skill.AssetKind, SkillTrace: skillTrace,
		}); err != nil {
			return SubmitResult{}, err
		}
	}
	if handoff != nil {
		if textWire.streaming {
			return SubmitResult{}, ErrStoreInput
		}
		if err := handoff.check(ctx, tx, job); err != nil {
			return SubmitResult{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		// The commit result may be unknown. Retain inputs until the normal
		// lifecycle check can determine whether the durable task exists.
		keepStagedInputs = true
		return SubmitResult{}, err
	}
	keepStagedInputs = true
	if req.TextProtocol != "" && req.TextProtocolJob != nil {
		req.TextProtocolJob(d.JobID)
	}
	if outputCapped && req.TextOutputCapped != nil {
		req.TextOutputCapped(contract.MaxOutputTokens)
	}

	var work context.Context
	var cancel context.CancelFunc
	if d.Capability == "text" && handoff == nil && req.TextProtocol != "" {
		work, cancel = s.liveTextContext(ctx, d)
	} else if d.Capability == "text" {
		// Async handoffs and legacy session routes keep a bounded budget.
		work, cancel = context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	} else {
		// Media retains its existing execution budget.
		work, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	}
	defer cancel()
	if d.Capability == "text" {
		work = s.textDispatchGate(work, ctx, d.Scope, d.Model, handoff != nil)
	}
	if responseBilling {
		work = upstream.WithResponseBilling(work)
	}
	work = upstream.WithLedgerRequestObserver(work, func(requestID string) {
		persist, stop := context.WithTimeout(context.WithoutCancel(work), 2*time.Second)
		defer stop()
		if err := s.updateDispatch(persist, func(r repository) error { return r.recordRequestID(persist, d, requestID) }); err != nil {
			slog.WarnContext(work, "upstream request ID not persisted at response headers", "job_id", d.JobID)
		}
	})
	var img aicost.ImageResult
	var text textstream.Result
	var textOutputErr error
	var upstreamStatus, failureCode string
	var textResponseSeen, runningRecorded bool
	switch d.Capability {
	case "text":
		var onForwarded func()
		if req.TextProtocol == "" || textWire.streaming {
			onForwarded = func() {
				progress := d
				progress.Status = "running"
				persist, stop := context.WithTimeout(context.WithoutCancel(work), 2*time.Second)
				defer stop()
				if err := s.updateDispatch(persist, func(r repository) error { return r.recordDispatch(persist, progress, "running", nil) }); err != nil {
					slog.WarnContext(work, "text stream progress not persisted", "job_id", d.JobID)
					return
				}
				runningRecorded = true
			}
		}
		stream := clients.Text.Stream
		if upstreamWire == wireAnthropic {
			stream = clients.Text.StreamMessages
		}
		if req.TextProtocol != "" {
			stream = textWire.stream(clients.Text, stream)
		}
		relayContext := ctx
		if handoff != nil {
			// A signal stops new claims, not result delivery for a task that
			// already crossed the durable handoff. Its sink is storage, not a
			// live HTTP connection; keep it alive for the upstream work budget.
			relayContext = work
		}
		relay := textRelay{ctx: relayContext, emit: emit, bytesWritten: req.TextStreamBytesWritten, onForwarded: onForwarded}
		text, err = stream(work, payload, relay.forward)
		textResponseSeen = relay.responseSeen
		if errors.Is(err, ErrTextProtocolOutput) && text.Complete {
			// A projection error does not erase completed upstream evidence.
			// Continue persisting observation and reconciling as for native text.
			textOutputErr, err = err, nil
		}
		d.RequestID = text.RequestID
		logTextBillingEvidence(work, d, upstreamWire, text)
		if err != nil {
			kind := "unclassified"
			switch {
			case errors.Is(err, textstream.ErrTransport):
				kind = "transport"
			case errors.Is(err, textstream.ErrProtocolConversion):
				kind = "upstream_protocol_conversion"
			case errors.Is(err, textstream.ErrStatus):
				kind = "upstream_http_status"
			case errors.Is(err, textstream.ErrResponse):
				kind = "invalid_or_incomplete_response"
			case errors.Is(err, textstream.ErrRequest):
				kind = "local_request_validation"
			case errors.Is(err, textstream.ErrCredential):
				kind = "upstream_client_configuration"
			}
			slog.WarnContext(work, "text dispatch failed", "job_id", d.JobID, "cause", kind, "wire", upstreamWire, "protocol", req.TextProtocol, "diagnostic", text.Diagnostic, "frames", text.Frames, "has_upstream_request_id", d.RequestID != "")
		}
		if handoff != nil && handoff.result != nil && text.Complete && err == nil && textOutputErr == nil && !relay.deliveryFailed {
			persist, stop := context.WithTimeout(context.WithoutCancel(work), 5*time.Second)
			if saveErr := handoff.result(persist); saveErr != nil {
				slog.WarnContext(work, "async result not persisted", "job_id", d.JobID)
			}
			stop()
		}
	case "image_generation", "image_edit":
		if nativeGemini != nil {
			img, err = nativeGemini.CreateGeminiImageNative(work, job.UpstreamModel, geminiPayload, len(reference) > 0)
		} else if contract.ImageWireProtocol == "gemini_generate_content" {
			var prompt string
			_ = json.Unmarshal(body["prompt"], &prompt)
			if d.Capability == "image_edit" {
				img, err = clients.Media.CreateGeminiImageWithReference(work, job.UpstreamModel, prompt, reference)
			} else {
				img, err = clients.Media.CreateGeminiImage(work, job.UpstreamModel, prompt)
			}
		} else if d.Capability == "image_edit" && contract.MediaInputTransport == "url" {
			img, err = clients.Media.EditImageByURL(work, body)
		} else if d.Capability == "image_edit" {
			img, err = clients.Media.EditImage(work, body, reference, extension)
		} else {
			img, err = clients.Media.CreateImage(work, payload)
		}
		d.RequestID, d.TaskID, upstreamStatus = img.RequestID, img.TaskID, img.Status
		failureCode = img.FailureCode
	case "video_generation":
		var video aicost.VideoResult
		if submitVideoForm {
			video, err = clients.Media.CreateVideoMultipartTracked(work, payload, req.videoFiles)
		} else {
			video, err = clients.Media.CreateVideoTracked(work, payload)
		}
		d.RequestID, d.TaskID, upstreamStatus = video.RequestID, video.TaskID, video.Status
		failureCode = video.FailureCode
	}
	if !textResponseSeen && definitivePreSendFailure(d, err) {
		persist, stop := context.WithTimeout(context.WithoutCancel(work), 10*time.Second)
		defer stop()
		if saveErr := s.updateDispatch(persist, func(r repository) error { return r.failUnsentDispatch(persist, d) }); saveErr != nil {
			slog.WarnContext(work, "generation pre-send failure not persisted", "job_id", d.JobID)
			d.Status = "submitting"
			return d.result(false), ErrReconciliation
		}
		d.Status = "failed"
		d.ErrorCode = "UPSTREAM_NOT_SENT"
		if d.Capability != "text" {
			return d.result(false), err
		}
		if errors.Is(err, ErrTextQuota) {
			return d.result(false), err
		}
		return d.result(false), ErrServiceUnavailable
	}
	callStatus := "accepted"
	d.Status = "running"
	submitErr := err
	terminalMedia := isGeneratedMedia(d.Capability) && submitErr == nil && d.TaskID != "" && failedUpstream(upstreamStatus)
	terminalText := d.Capability == "text" && errors.Is(submitErr, textstream.ErrTerminalResponse) && text.FailureCode != ""
	if terminalText {
		failureCode = text.FailureCode
	}
	if submitErr != nil && !terminalText {
		d.Status, callStatus = "submit_unknown", "unknown"
		if d.Capability != "text" {
			slog.WarnContext(work, "media dispatch outcome unconfirmed", "job_id", d.JobID, "capability", d.Capability,
				"cause", mediaSubmissionDiagnostic(submitErr), "has_upstream_request_id", d.RequestID != "", "has_upstream_task_id", d.TaskID != "")
		}
	}
	var observation *observedGeneration
	var observationErr error
	if submitErr == nil && !terminalMedia {
		observation, observationErr = synchronousObservation(d, contract, upstreamPrice.Unit(), img, text, req.rawMedia != "")
		if observationErr != nil && d.TaskID == "" {
			d.Status, callStatus = "submit_unknown", "unknown"
		}
	}
	persistDispatch, stopDispatch := context.WithTimeout(context.WithoutCancel(work), 10*time.Second)
	saveErr := s.updateDispatch(persistDispatch, func(r repository) error {
		if terminalMedia || terminalText {
			return r.recordFailedMediaSubmit(persistDispatch, d, upstreamFailureCode(upstreamStatus, failureCode))
		}
		raw, err := r.encodeObservation(persistDispatch, observation)
		if err != nil {
			return err
		}
		return r.recordDispatch(persistDispatch, d, callStatus, raw)
	})
	stopDispatch()
	if saveErr != nil {
		// A lost acknowledgement must not be mistaken for a ledger outage.
		// Do not log SQL values or provider payloads.
		slog.WarnContext(work, "generation dispatch acknowledgement not persisted", "job_id", d.JobID, "capability", d.Capability)
		d.Status = "submitting"
		if runningRecorded {
			d.Status = "running"
		}
		return d.result(false), ErrReconciliation
	}
	if terminalText {
		d.Status, d.ErrorCode = "failed", upstreamFailureCode("rejected", failureCode)
		return d.result(false), &VerifiedTextUpstreamError{Code: d.ErrorCode}
	}
	if submitErr != nil || observationErr != nil {
		return d.result(false), ErrReconciliation
	}
	if terminalMedia {
		d.Status, d.ErrorCode = "failed", upstreamFailureCode(upstreamStatus, failureCode)
		return d.result(false), nil
	}
	d.Downloadable = observation != nil && observation.Expires != nil && observation.Expires.After(time.Now())
	if responseBilling && observation != nil && !observation.UsageUnavailable {
		// The observation is durable first. A transient accounting failure must
		// not turn a completed generation into a retry or erase its evidence.
		chargeCtx, stop := context.WithTimeout(context.WithoutCancel(work), 2*time.Second)
		settled, settleErr := s.reconcile(chargeCtx, req.UserID, d, *observation, contract, upstreamPrice, nil, false)
		stop()
		if settleErr == nil {
			d = settled
		} else {
			slog.WarnContext(work, "observed usage settlement deferred", "job_id", d.JobID, "model", d.Model)
		}
	}
	result := d.result(false)
	if textOutputErr != nil {
		return result, textOutputErr
	}
	result.TextProtocolComplete = req.TextProtocol != "" && text.Complete
	if observation != nil && observation.InlineResponse {
		result.InlineImage = img.ImageBytes()
	}
	// The durable observation is picked up by the reconciliation worker.
	return result, nil
}

func synchronousObservation(d dispatchRecord, contract dispatchContract, unit pricing.Unit, img aicost.ImageResult, text textstream.Result, inlineResponse bool) (*observedGeneration, error) {
	var observation observedGeneration
	switch d.Capability {
	case "text":
		if !text.Complete {
			return nil, ErrEvidence
		}
		// The optional user-facing totals are independent of the billing unit.
		// Persist only counts from a complete, internally consistent response.
		if u := text.Usage; text.Complete && u != nil && u.PromptTokens >= 0 && u.CompletionTokens >= 0 &&
			u.TotalTokens >= u.CompletionTokens && u.TotalTokens-u.CompletionTokens == u.PromptTokens {
			observation.InputTokens, observation.OutputTokens = &u.PromptTokens, &u.CompletionTokens
		}
		if d.LedgerPriced {
			if unit == pricing.Request {
				observation.Usage = pricing.Usage{Requests: 1}
			} else if usage, usageErr := textUsage(text); usageErr == nil {
				observation.Usage = usage
			}
		} else {
			var err error
			observation.Usage, err = textUsage(text)
			// Preserve completion but never infer billable units from missing usage.
			observation.UsageUnavailable = err != nil
			if contract.BillingMode == models.BillingResponseUsage && unit == pricing.Token {
				observation.UsageUnavailable = observation.UsageUnavailable || !explicitResponseCacheUsage(text)
			}
		}
	case "image_generation", "image_edit":
		if img.ResultReference() == "" && len(img.ImageBytes()) == 0 {
			if d.TaskID == "" {
				return nil, ErrEvidence
			}
			return nil, nil
		}
		var err error
		observation, err = imageObservation(d, contract, img)
		if err != nil {
			return nil, err
		}
		if d.TaskID == "" && observation.Reference == "inline-image" {
			// Without a task or URL, only the original native response can
			// deliver the bytes. Do not advertise a download or retain the bytes.
			if !inlineResponse && contract.BillingMode == models.BillingResponseUsage {
				return nil, ErrEvidence
			}
			observation.Reference = ""
			observation.InlineResponse = inlineResponse
		}
	case "video_generation":
		if d.TaskID == "" {
			return nil, ErrEvidence
		}
		return nil, nil
	}
	return &observation, nil
}

func mediaSubmissionDiagnostic(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, aicost.ErrTransport):
		return "transport"
	case errors.Is(err, aicost.ErrStatus):
		return "upstream_http_status"
	case errors.Is(err, aicost.ErrResponse):
		return "invalid_or_incomplete_response"
	case errors.Is(err, aicost.ErrImageInput) || errors.Is(err, aicost.ErrVideoInput):
		return "local_request_validation"
	default:
		return "unclassified"
	}
}

func (s *Service) updateDispatch(ctx context.Context, update func(repository) error) error {
	release, err := acquireBillingDBSlot(ctx)
	if err != nil {
		return err
	}
	if release != nil {
		defer release()
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if err := update(repository{tx: tx}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) lookup(ctx context.Context, userID, keyID, jobID string, content bool) (dispatchRecord, error) {
	if s == nil || s.DB == nil {
		return dispatchRecord{}, ErrServiceUnavailable
	}
	if !storeUUID.MatchString(userID) || !storeUUID.MatchString(jobID) || (keyID != "" && !storeUUID.MatchString(keyID)) {
		return dispatchRecord{}, jobs.ErrInvalid
	}
	release, err := acquireBillingDBSlot(ctx)
	if err != nil {
		return dispatchRecord{}, err
	}
	if release != nil {
		defer release()
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return dispatchRecord{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	return (repository{tx: tx}).readDispatch(ctx, userID, keyID, jobID, content)
}

func (d dispatchRecord) result(replayed bool) SubmitResult {
	result := SubmitResult{JobID: d.JobID, Status: d.Status, Replayed: replayed}
	if isGeneratedMedia(d.Capability) && (d.Status == "failed" || d.Status == "expired") {
		result.MediaError = d.ErrorCode
	}
	result.MediaDeliveryUnconfirmed = d.Capability == "video_generation" && d.Status == "submit_unknown" && d.ErrorCode == mediaDeliveryUnconfirmedCode
	if d.Downloadable {
		result.Output = json.RawMessage(`{"download_available":true}`)
	}
	return result
}

func textUsage(result textstream.Result) (pricing.Usage, error) {
	if !result.Complete || result.Usage == nil {
		return pricing.Usage{}, ErrEvidence
	}
	var details struct {
		Prompt struct {
			Cached        uint64  `json:"cached_tokens"`
			CacheWrite    *uint64 `json:"cache_write_tokens"`
			CacheCreation *uint64 `json:"cached_creation_tokens"`
		} `json:"prompt_tokens_details"`
	}
	u := result.Usage
	if json.Unmarshal(u.Raw, &details) != nil || u.PromptTokens < 0 || u.CompletionTokens < 0 || u.TotalTokens < u.CompletionTokens ||
		u.TotalTokens-u.CompletionTokens != u.PromptTokens || details.Prompt.Cached > uint64(u.PromptTokens) ||
		bytes.Equal(bytes.TrimSpace(u.Raw), []byte("null")) {
		return pricing.Usage{}, ErrEvidence
	}
	var cacheWrite uint64
	if details.Prompt.CacheCreation != nil {
		cacheWrite = *details.Prompt.CacheCreation
	}
	if details.Prompt.CacheWrite != nil {
		if details.Prompt.CacheCreation != nil && *details.Prompt.CacheWrite != cacheWrite {
			return pricing.Usage{}, ErrEvidence
		}
		cacheWrite = *details.Prompt.CacheWrite
	}
	uncached := uint64(u.PromptTokens) - details.Prompt.Cached
	if cacheWrite > uncached {
		return pricing.Usage{}, ErrEvidence
	}
	return pricing.Usage{UncachedInput: uncached - cacheWrite,
		Output: uint64(u.CompletionTokens), CacheRead: details.Prompt.Cached, CacheWrite: cacheWrite}, nil
}
