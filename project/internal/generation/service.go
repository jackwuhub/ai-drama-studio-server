package generation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/jobs"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/requestdiag"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/skills"
	"ai-drama-studio-server/internal/tempassets"
	"ai-drama-studio-server/internal/textstream"
	"ai-drama-studio-server/internal/upstream"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/xiaoxiao"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
	"github.com/jackc/pgx/v5"
)

var (
	ErrServiceUnavailable = errors.New("generation service unavailable")
	ErrReconciliation     = errors.New("generation awaits reconciliation")
	ErrValidationSkill    = errors.New("validation skill unavailable")
)

type Service struct {
	rawSourceResolver func(context.Context, string) ([]net.IPAddr, error) // optional resolver for isolated tests
	TemporaryAssets   *tempassets.Store
	ResultAssets      *tempassets.Store
	DB                interface {
		Begin(context.Context) (pgx.Tx, error)
	}
	Media           MediaUpstream
	Text            *textstream.Client
	Ledger          UsageLedger
	Manuals         *skills.ManualStore
	CredentialScope string
	Exits           map[string]UpstreamClients
	XiaoxiaoOnly    bool
	// OperatorProbeQuotaPerUSD is the configured diagnostic exit's ledger
	// conversion; publication tests read the exact saved price conversion.
	OperatorProbeQuotaPerUSD uint64
	DisableModelImports      bool
	refreshes                sync.Map // independent delivery and billing refreshes
	billingQueueOnce         sync.Once
	billingQueue             chan pendingDispatch
	xiaoxiaoStatus           xiaoxiaoStatusCache
	admissions               admissionGate
}

// Billing notifications are an optimization. The database scan recovers work
// after a restart or when the bounded queue is full.
func (s *Service) xiaoxiaoBillingQueue() chan pendingDispatch {
	s.billingQueueOnce.Do(func() { s.billingQueue = make(chan pendingDispatch, billingBatchSize) })
	return s.billingQueue
}

func (s *Service) queueXiaoxiaoBilling(userID, jobID string) {
	if userID == "" || jobID == "" {
		return
	}
	select {
	case s.xiaoxiaoBillingQueue() <- pendingDispatch{UserID: userID, JobID: jobID}:
	default:
	}
}

const PrimaryCredentialScope = "primary-token"

type UpstreamClients struct {
	Media               MediaUpstream
	Text                TextUpstream
	Ledger              UsageLedger
	XiaoxiaoStatement   XiaoxiaoStatementReader
	XiaoxiaoQuotaPerCNY uint64
	Visibility          interface {
		FetchModelIDs(context.Context) ([]string, error)
	}
}

// MediaUpstream is the current gateway media contract. Suppliers implement
// this port; request/response quirks are handled by their adapters.
type MediaUpstream interface {
	CreateImage(context.Context, json.RawMessage) (upstreammedia.ImageResult, error)
	EditImage(context.Context, map[string]json.RawMessage, []byte, string) (upstreammedia.ImageResult, error)
	EditImageByURL(context.Context, map[string]json.RawMessage) (upstreammedia.ImageResult, error)
	CreateGeminiImage(context.Context, string, string) (upstreammedia.ImageResult, error)
	CreateGeminiImageWithReference(context.Context, string, string, []byte) (upstreammedia.ImageResult, error)
	GetImageStatus(context.Context, string) (upstreammedia.ImageResult, error)
	GetImageResult(context.Context, string) (upstreammedia.ImageResult, error)
	CreateVideoTracked(context.Context, json.RawMessage) (upstreammedia.VideoResult, error)
	CreateVideoMultipartTracked(context.Context, json.RawMessage, []upstreammedia.VideoUpload) (upstreammedia.VideoResult, error)
	GetVideoStatus(context.Context, string) (upstreammedia.VideoStatus, error)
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
	ReconcileUsage(context.Context, string, string) (upstream.UsageSummary, error)
}

type XiaoxiaoStatementReader interface {
	BillingConsumption(ctx context.Context, requestID, model string) (xiaoxiao.BillingEvidence, error)
	BillingStatus(context.Context) (xiaoxiao.BillingStatus, error)
}

func (s *Service) upstreamClients(scope string) (UpstreamClients, bool) {
	if s.XiaoxiaoOnly && scope != models.XiaoxiaoCatalogScope {
		return UpstreamClients{}, false
	}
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
	recognitionKey                                              string
	autoContinuity                                              bool
	UserID, KeyID, ModelID, Capability, QuoteID, IdempotencyKey string
	AcceptedModel                                               models.AcceptedModel `json:"-"` // ModelID remains the fingerprint input.
	Body                                                        json.RawMessage
	Skill                                                       *SkillContext
	CreativeContext                                             *CreativeContext
	// TextProtocol selects the standard API Gateway input/output; empty keeps the platform API unchanged.
	TextProtocol TextProtocol
	// TextProtocolJob runs after committing admission and before dispatch.
	TextProtocolJob func(jobID string)
	// TextSkillManifest reports the assembled art identity before any response
	// bytes are written. Values contain only the selected medium identity.
	TextSkillManifest func(map[string]string)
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
	rawMediaPassthrough    bool
	rawSourceResolver      func(context.Context, string) ([]net.IPAddr, error)
	videoFiles             []upstreammedia.VideoUpload
	rawVideoFormExtensions bool
	rawGeminiImageBody     json.RawMessage
	validationDigest       string
}

type SubmitResult struct {
	JobID              string          `json:"job_id"`
	Replayed           bool            `json:"replayed"`
	Status             string          `json:"status"`
	UpstreamHTTPStatus int             `json:"-"`
	UpstreamErrorBody  []byte          `json:"-"`
	Output             json.RawMessage `json:"output,omitempty"`
	// TextProtocolComplete means the upstream text response completed and the
	// observation was saved. Worker reconciliation may still be pending.
	TextProtocolComplete bool `json:"-"`
	// InlineImage is available only on the original native media response.
	// Never persist it or include it in job/status JSON.
	InlineImage  []byte   `json:"-"`
	InlineImages [][]byte `json:"-"`
	ImageURLs    []string `json:"-"`
	VideoURL     string   `json:"-"`
}

type dispatchContract struct {
	PlatformOwned           bool                    `json:"platform_owned"`
	ChannelMapping          *channelmap.Config      `json:"channel_mapping,omitempty"`
	BillingMode             string                  `json:"billing_mode"`
	ResponseUnit            pricing.Unit            `json:"response_billing_unit"`
	XiaoxiaoStatement       *xiaoxiaoStatementTerms `json:"xiaoxiao_statement,omitempty"`
	XiaoxiaoVideo           *xiao.VideoContract     `json:"xiaoxiao_video_contract,omitempty"`
	XiaoxiaoFlexibleVideo   bool                    `json:"xiaoxiao_flexible_video,omitempty"`
	XiaoxiaoConfiguredVideo bool                    `json:"xiaoxiao_configured_video,omitempty"`
	MediaInputTransport     string                  `json:"media_input_transport"`
	Billing                 struct {
		Group       string `json:"group"`
		QuotaPerUSD uint64 `json:"quota_per_usd"`
		LedgerOnly  bool   `json:"ledger_only"`
	} `json:"aicost_billing"`
	ResultHosts                 []string `json:"result_hosts"`
	VideoReferenceImage         bool     `json:"video_reference_image"`
	videoValidateSyntaxOnly     bool
	VideoImageField             string                                `json:"video_image_field"`
	VideoDurationAs             string                                `json:"video_duration_as"`
	VideoUpscale                string                                `json:"video_upscale"`
	PlatformUpscaleFPS          []int                                 `json:"platform_upscale_fps"`
	MaxOutputTokens             uint64                                `json:"activation_max_output_tokens"`
	XiaoxiaoUnlimitedTextOutput bool                                  `json:"xiaoxiao_unlimited_text_output"`
	PlatformUnlimitedTextOutput bool                                  `json:"platform_text_unlimited_output"`
	DefaultOutputTokens         uint64                                `json:"platform_text_default_output_tokens"`
	TextWireProtocol            string                                `json:"text_wire_protocol"`
	TextWireProtocols           []string                              `json:"text_wire_protocols"`
	PlatformTextVersion         int64                                 `json:"platform_text_config_version"`
	PlatformTextImages          map[string]models.TextImageInput      `json:"platform_text_images"`
	PlatformTextTemperature     map[string]models.TextTemperatureRule `json:"platform_text_temperature"`
	XiaoxiaoTemperatureDefault  *float64                              `json:"xiaoxiao_text_temperature_default"`
	ImageWireProtocol           string                                `json:"image_wire_protocol"`
	PlatformImageModes          []string                              `json:"platform_image_modes"`
	XiaoxiaoImageBatchMax       int                                   `json:"xiaoxiao_image_batch_max"`
	RawVideoSources             map[string]int                        `json:"raw_video_sources"`
	PlatformVideoUploads        map[string]models.VideoUploadInput    `json:"platform_video_uploads"`
	PlatformVideoPresence       []models.VideoPresenceRule            `json:"platform_video_presence_rules"`
	PlatformVideoPrompt         string                                `json:"platform_video_prompt"`
	PlatformVideoPromptDefault  string                                `json:"platform_video_prompt_default"`
	VideoQuote                  struct {
		OptionalSeconds bool `json:"optional_seconds"`
	} `json:"quote_contract"`
	PlatformImageUpload  *models.VideoUploadInput `json:"platform_image_upload"`
	xiaoxiaoImageQuality *pricing.ParameterSpec
}

func readContract(d dispatchRecord) (dispatchContract, models.AICostUSDPricing, error) {
	return readDispatchContract(d, false)
}

// Diagnostics use the published wire contract without admitting a priced job.
func readDiagnosticContract(d dispatchRecord) (dispatchContract, models.AICostUSDPricing, error) {
	return readDispatchContract(d, true)
}

func readDispatchContract(d dispatchRecord, diagnostic bool) (dispatchContract, models.AICostUSDPricing, error) {
	var contract dispatchContract
	if json.Unmarshal(d.Constraints, &contract) != nil {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.ChannelMapping != nil && (!contract.PlatformOwned || contract.ChannelMapping.Validate() != nil) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if d.BillingMode != "" {
		contract.BillingMode = d.BillingMode
	}
	contract.XiaoxiaoStatement = d.XiaoxiaoTerms
	if d.XiaoxiaoTerms != nil {
		if !d.XiaoxiaoTerms.valid() || contract.BillingMode != "" && contract.BillingMode != models.BillingXiaoxiaoStatement {
			return contract, models.AICostUSDPricing{}, ErrAdmission
		}
		contract.BillingMode = models.BillingXiaoxiaoStatement
	}
	statement := contract.BillingMode == models.BillingXiaoxiaoStatement
	if statement && (d.Scope != models.XiaoxiaoCatalogScope || d.XiaoxiaoTerms == nil && !diagnostic) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	localResponse := (d.Scope == models.XiaoxiaoCatalogScope || contract.PlatformOwned) && contract.BillingMode == models.BillingResponseUsage
	if contract.XiaoxiaoVideo != nil {
		frameUploads := contract.XiaoxiaoVideo.FramesOnly && contract.MediaInputTransport == "url" &&
			len(contract.PlatformVideoUploads) > 0 && contract.PlatformVideoUploads["start_frame"].Required &&
			len(contract.RawVideoSources) == len(contract.PlatformVideoUploads)
		if frameUploads {
			for name, input := range contract.PlatformVideoUploads {
				if (name != "start_frame" && name != "end_frame") || input.Name != name || input.MaxCount != 1 ||
					!input.ValidConfiguredVideo() || contract.RawVideoSources[name] != 1 {
					frameUploads = false
				}
			}
		}
		flexibleUploads := statement && contract.XiaoxiaoVideo.Flexible && contract.MediaInputTransport == "url" &&
			len(contract.PlatformVideoUploads) == len(contract.RawVideoSources)
		if flexibleUploads {
			for name, input := range contract.PlatformVideoUploads {
				if name != input.Name || !input.ValidConfiguredVideo() || input.MaxCount != contract.RawVideoSources[name] {
					flexibleUploads = false
				}
			}
		}
		if !localResponse && !statement || d.Capability != "video_generation" || !contract.XiaoxiaoVideo.Valid() || contract.XiaoxiaoVideo.Model != d.Model ||
			contract.ResponseUnit != "" && contract.ResponseUnit != contract.XiaoxiaoVideo.BillingUnit ||
			contract.VideoReferenceImage || !frameUploads && !flexibleUploads && (len(contract.RawVideoSources) != 0 || len(contract.PlatformVideoUploads) != 0 ||
			contract.MediaInputTransport != "") || contract.VideoDurationAs != "" || len(contract.PlatformVideoPresence) != 0 {
			return contract, models.AICostUSDPricing{}, ErrAdmission
		}
		expected, ok := models.XiaoxiaoVideoExecutionContract(d.Model, d.Catalog)
		if contract.XiaoxiaoVideo.Flexible && !statement {
			return contract, models.AICostUSDPricing{}, ErrAdmission
		}
		if !ok || !contract.XiaoxiaoVideo.Equal(expected) {
			return contract, models.AICostUSDPricing{}, ErrAdmission
		}
		contract.ResponseUnit = contract.XiaoxiaoVideo.BillingUnit
	} else if statement && !contract.PlatformOwned {
		contract.ResponseUnit = models.XiaoxiaoExecutionBillingUnit(d.Capability)
	}
	if contract.XiaoxiaoFlexibleVideo && (!statement || d.Capability != "video_generation" ||
		!(contract.XiaoxiaoConfiguredVideo || contract.XiaoxiaoVideo != nil && contract.XiaoxiaoVideo.Flexible)) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.XiaoxiaoConfiguredVideo && ((!statement && !contract.PlatformOwned) || d.Capability != "video_generation" || contract.XiaoxiaoVideo != nil ||
		contract.PlatformVideoPrompt == "" || contract.MediaInputTransport != "url") {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if (localResponse || statement) && d.Capability == "video_generation" && contract.XiaoxiaoVideo == nil && !contract.XiaoxiaoConfiguredVideo && !contract.PlatformOwned && d.Model != xiao.LegacyVideoModel {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if localResponse && ((!contract.PlatformOwned && contract.XiaoxiaoVideo == nil && models.XiaoxiaoExecutionProtocol(d.Model, d.Capability, d.Catalog) == "") ||
		!contract.PlatformOwned && contract.ResponseUnit != "" && contract.ResponseUnit != contract.xiaoxiaoBillingUnit(d.Capability)) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if statement && !contract.PlatformOwned && !contract.XiaoxiaoConfiguredVideo && models.XiaoxiaoStatementExecutionProtocol(d.Model, d.Capability, d.Catalog) == "" {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if !localResponse && !statement && (contract.Billing.Group == "" || contract.Billing.QuotaPerUSD == 0 || !models.MatchesAICostExitScope(d.Scope, d.Capability, contract.Billing.Group)) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.DefaultOutputTokens != 0 && (d.Capability != "text" || contract.PlatformTextVersion < 1 || !contract.XiaoxiaoUnlimitedTextOutput && !contract.PlatformUnlimitedTextOutput && contract.DefaultOutputTokens > contract.MaxOutputTokens) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if temp := contract.XiaoxiaoTemperatureDefault; temp != nil && (!localResponse && !statement || d.Capability != "text" || *temp < 0 || *temp > 2) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if (localResponse || statement) && d.Capability == "image_generation" && !contract.PlatformOwned {
		if err := readXiaoxiaoImageQualityContract(d, &contract); err != nil {
			return contract, models.AICostUSDPricing{}, err
		}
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
	if contract.PlatformImageModes != nil && !slices.Contains(contract.PlatformImageModes, d.Capability) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.XiaoxiaoImageBatchMax != 0 && (d.Scope != models.XiaoxiaoCatalogScope ||
		(d.Capability != "image_generation" && d.Capability != "image_edit") ||
		contract.XiaoxiaoImageBatchMax < 1 || contract.XiaoxiaoImageBatchMax > 16) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if (localResponse || statement) && d.Capability == "image_edit" && contract.PlatformImageUpload == nil {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if slot := contract.PlatformImageUpload; slot != nil && (!slot.Valid() || slot.Name != "image" || !slot.Required ||
		(contract.PlatformImageModes == nil && (d.Capability != "image_edit" || slot.MaxBytes > models.MaxImageEditBytes))) {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if contract.Billing.LedgerOnly && (!d.LedgerPriced || d.Capability != "text") {
		return contract, models.AICostUSDPricing{}, ErrAdmission
	}
	if localResponse || statement {
		return contract, models.AICostUSDPricing{}, nil
	}
	p, err := models.DecodeAICostDispatchPricing(d.Catalog, contract.Billing.Group, contract.Billing.QuotaPerUSD, contract.Billing.LedgerOnly)
	if err != nil || contract.VideoUpscale != "" && p.Unit() != pricing.Second {
		return contract, p, ErrAdmission
	}
	return contract, p, nil
}

func (c dispatchContract) xiaoxiaoBillingUnit(capability string) pricing.Unit {
	if c.PlatformOwned && c.ResponseUnit != "" {
		return c.ResponseUnit
	}
	if capability == "video_generation" && c.XiaoxiaoVideo != nil {
		return c.XiaoxiaoVideo.BillingUnit
	}
	return models.XiaoxiaoExecutionBillingUnit(capability)
}

type xiaoxiaoContractVideoUpstream interface {
	CreateVideoWithContract(context.Context, xiao.VideoContract, json.RawMessage) (upstreammedia.VideoResult, error)
	GetVideoStatusWithContract(context.Context, xiao.VideoContract, []string, string) (upstreammedia.VideoStatus, error)
	GetVideoContentWithContract(context.Context, xiao.VideoContract, []string, string) ([]byte, error)
}

type xiaoxiaoNativeMediaUpstream interface {
	SubmitNativeVideo(context.Context, json.RawMessage) (upstreammedia.VideoResult, error)
	SubmitNativeImage(context.Context, json.RawMessage, []upstreammedia.ImageEditReference) (upstreammedia.ImageResult, error)
}

type xiaoxiaoConfiguredVideoUpstream interface {
	CreateConfiguredVideo(context.Context, json.RawMessage) (upstreammedia.VideoResult, error)
	GetConfiguredVideoStatus(context.Context, []string, string) (upstreammedia.VideoStatus, error)
	GetConfiguredVideoContent(context.Context, []string, string) ([]byte, error)
}

func applyActivationTextLimit(body map[string]json.RawMessage, limit uint64) error {
	_, err := constrainChatOutput(body, limit, false)
	return err
}

// Xiaoxiao receives the caller's requested output length unchanged. When it
// is absent the provider chooses its default. Historical activation ceilings
// are retained in snapshots for audit and do not constrain these requests.
func applyPlatformTextOutputLimits(scope string, protocol TextProtocol, body map[string]json.RawMessage, contract dispatchContract) (bool, error) {
	if contract.PlatformUnlimitedTextOutput && contract.MaxOutputTokens == 0 || scope == models.XiaoxiaoCatalogScope && !contract.PlatformOwned {
		return false, nil
	}
	if err := applyPublishedTextDefault(protocol, body, contract.DefaultOutputTokens); err != nil {
		return false, err
	}
	switch protocol {
	case TextOpenAI:
		return constrainChatOutput(body, contract.MaxOutputTokens, true)
	case TextResponses:
		return false, applyResponsesLimit(body, contract.MaxOutputTokens)
	case TextGemini:
		return false, applyGeminiLimit(body, contract.MaxOutputTokens)
	default:
		return false, applyActivationTextLimit(body, contract.MaxOutputTokens)
	}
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
	if req.CreativeContext != nil && (req.TextProtocol != TextOpenAI || req.Capability != "text" || !req.CreativeContext.Valid() ||
		(req.Skill != nil && (req.CreativeContext.Stage != "" && req.CreativeContext.Stage != req.Skill.Stage ||
			req.CreativeContext.Phase != "" && req.Skill.Phase != "" && req.CreativeContext.Phase != req.Skill.Phase ||
			req.CreativeContext.Episode != 0 && req.Skill.Episode != 0 && req.CreativeContext.Episode != req.Skill.Episode))) {
		return nil, PostpayRequest{}, ErrStoreInput
	}
	if req.TextProtocol != "" && (req.Capability != "text" || req.KeyID == "" || req.ValidationSkillID != "" ||
		!validTextProtocol(req.TextProtocol)) {
		return nil, PostpayRequest{}, ErrStoreInput
	}
	if len(req.Body) > requestlimit.GenerationBytes || json.Unmarshal(req.Body, &body) != nil || body == nil || body["model"] != nil {
		return nil, PostpayRequest{}, ErrStoreInput
	}
	if body["reference_video"] != nil || body["reference_video_seconds"] != nil ||
		body["first_frame"] != nil || body["last_frame"] != nil || body["reference_image"] != nil || body["reference_audio"] != nil {
		return nil, PostpayRequest{}, ErrStoreInput
	}
	referenceVideoPresent := false
	materialPricePresence := map[string]bool{}
	if req.Capability == "video_generation" {
		for name, raw := range body {
			if dimension := models.VideoMaterialPriceDimension(name); dimension != "" {
				var single string
				var list []json.RawMessage
				present := json.Unmarshal(raw, &single) == nil && strings.TrimSpace(single) != "" ||
					json.Unmarshal(raw, &list) == nil && len(list) > 0
				materialPricePresence[dimension] = materialPricePresence[dimension] || present
			}
			if kind, list := models.VideoMaterialSlot(name); kind == "video" {
				if list {
					var values []json.RawMessage
					referenceVideoPresent = referenceVideoPresent || json.Unmarshal(raw, &values) == nil && len(values) > 0
				} else {
					var value string
					referenceVideoPresent = referenceVideoPresent || json.Unmarshal(raw, &value) == nil && strings.TrimSpace(value) != ""
				}
			}
		}
		for _, file := range req.videoFiles {
			kind, _ := models.VideoMaterialSlot(file.Field)
			referenceVideoPresent = referenceVideoPresent || kind == "video"
			if dimension := models.VideoMaterialPriceDimension(file.Field); dimension != "" {
				materialPricePresence[dimension] = true
			}
		}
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
		if req.rawMedia == "" && ((body["prompt"] != nil && json.Unmarshal(body["prompt"], &prompt) != nil) ||
			req.Capability != "video_generation" && strings.TrimSpace(prompt) == "") {
			return nil, PostpayRequest{}, ErrStoreInput
		}
		if req.rawMedia == "" && req.Capability == "image_generation" && (body["image"] != nil || body["images"] != nil || body["image[]"] != nil) {
			return nil, PostpayRequest{}, ErrStoreInput // choose the explicit edit route; never ignore an attached image
		}
		for name, value := range body {
			if req.Capability == "video_generation" && models.IsVideoMaterial(name) || req.rawMedia != "" && rawMediaNonQuoteField(req.rawMedia, name) {
				continue
			}
			if name == "prompt" || ((req.Capability == "image_edit" || req.Capability == "video_generation") && name == "image") {
				continue
			}
			if req.rawMedia == RawVideo && (name == "seconds" || name == "duration") {
				continue // Select the pricing alias deterministically below.
			}
			if req.Capability == "video_generation" && (name == "seconds" || name == "duration") {
				name = "count"
			}
			if params[name] != nil {
				if req.rawMedia == RawVideo {
					continue // Keep aliases in the dispatch body; quote one value.
				}
				return nil, PostpayRequest{}, ErrStoreInput
			}
			params[name] = value
		}
		if req.rawMedia == RawVideo {
			for _, name := range []string{"seconds", "duration"} {
				if body[name] != nil {
					params["count"] = body[name]
					break
				}
			}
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
		Model, Capability   string
		Body                map[string]json.RawMessage
		Skill               *SkillContext            `json:"skill,omitempty"`
		CreativeContext     *CreativeContext         `json:"context_attributes,omitempty"`
		ContextPathsPresent bool                     `json:"context_paths_present,omitempty"`
		ValidationSkillID   string                   `json:"validation_skill_id,omitempty"`
		TextProtocol        TextProtocol             `json:"text_protocol,omitempty"`
		RawMedia            RawMediaProtocol         `json:"raw_media_protocol,omitempty"`
		VideoFiles          []videoUploadFingerprint `json:"video_files,omitempty"`
		RawGeminiImage      json.RawMessage          `json:"raw_gemini_image,omitempty"`
		RawVideoForm        bool                     `json:"raw_video_form,omitempty"`
	}{Model: req.ModelID, Capability: req.Capability, Body: body, Skill: req.Skill, CreativeContext: req.CreativeContext, ContextPathsPresent: req.CreativeContext != nil && req.CreativeContext.SkillPaths != nil, ValidationSkillID: req.ValidationSkillID, TextProtocol: req.TextProtocol, RawMedia: req.rawMedia, VideoFiles: fingerprintVideoUploads(req.videoFiles), RawGeminiImage: req.rawGeminiImageBody, RawVideoForm: req.rawVideoFormExtensions && len(req.videoFiles) == 0}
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
	return body, PostpayRequest{ModelID: req.ModelID, AcceptedModel: req.AcceptedModel, Capability: req.Capability, Endpoint: endpoint, referenceVideoPresent: referenceVideoPresent, materialPricePresence: materialPricePresence, autoQuote: req.autoQuote && upscale == "", rawMedia: req.rawMedia != "", rawGeminiImage: req.rawMedia == RawGeminiImage, videoUpscale: upscale, legacyRequestFingerprint: legacy, ReserveRequest: ReserveRequest{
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

type multiImageEditUpstream interface {
	EditImageReferences(context.Context, map[string]json.RawMessage, []upstreammedia.ImageEditReference) (upstreammedia.ImageResult, error)
}

func decodeRawImageReferences(single, multiple json.RawMessage) ([]upstreammedia.ImageEditReference, error) {
	var fields []json.RawMessage
	if single != nil || json.Unmarshal(multiple, &fields) != nil || len(fields) < 2 || len(fields) > upstreammedia.MaxImageEditReferences {
		return nil, ErrStoreInput
	}
	result := make([]upstreammedia.ImageEditReference, 0, len(fields))
	for _, raw := range fields {
		data, kind, err := decodeEditImage(raw)
		if err != nil {
			return nil, err
		}
		result = append(result, upstreammedia.ImageEditReference{Data: data, Extension: kind})
	}
	return result, nil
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
	if s != nil && s.DB != nil && needsContinuityRecognition(req) {
		matched, err := s.recognizeContinuity(ctx, req, emit)
		if err != nil {
			return SubmitResult{}, err
		}
		req.autoContinuity = matched
	}
	return s.submit(ctx, nil, req, emit)
}

func (s *Service) submit(ctx context.Context, tx pgx.Tx, req SubmitRequest, emit func([]byte) error) (SubmitResult, error) {
	if s == nil || s.DB == nil || (req.Capability == "text" && emit == nil) {
		return SubmitResult{}, ErrServiceUnavailable
	}
	body, admission, err := prepareGeneration(req)
	if err != nil {
		return SubmitResult{}, err
	}
	if req.CreativeContext != nil {
		stage := req.CreativeContext.Stage
		if stage == "" && req.Skill != nil {
			stage = req.Skill.Stage
		}
		req.CreativeContext, err = resolveWailsContext(req.CreativeContext, stage)
		if err != nil {
			return SubmitResult{}, err
		}
	}
	var referenceSnapshots map[string][]byte
	if admission.referenceVideoPresent {
		enabled, err := s.referenceDurationTariff(ctx, admission)
		if err != nil {
			return SubmitResult{}, err
		}
		if enabled {
			admission.referenceVideoSeconds, referenceSnapshots, err = measureReferenceVideos(ctx, body, req.videoFiles)
			if err != nil {
				// Duration is provisional. Missing media metadata must not
				// prevent submission or final supplier-statement reconciliation.
				admission.referenceVideoSeconds, referenceSnapshots = 0, nil
			}
		}
	}
	if exit, ok := s.upstreamClients(models.XiaoxiaoCatalogScope); ok && exit.XiaoxiaoStatement != nil {
		admission.xiaoxiaoQuotaPerCNY = exit.XiaoxiaoQuotaPerCNY
		// A transient startup check failure must not disable all subsequent
		// statement-priced requests until the process is restarted.
		if admission.xiaoxiaoQuotaPerCNY == 0 {
			if verifier, ok := exit.XiaoxiaoStatement.(interface {
				VerifiedQuotaPerCNY(context.Context) (uint64, error)
			}); ok {
				check, cancel := context.WithTimeout(ctx, 10*time.Second)
				factor, err := verifier.VerifiedQuotaPerCNY(check)
				cancel()
				if err == nil {
					admission.xiaoxiaoQuotaPerCNY = factor
				}
			}
		}
	}
	var reference []byte
	var extension string
	var imageReferences []upstreammedia.ImageEditReference
	if req.rawMedia == RawImageEdit && body["images"] != nil {
		imageReferences, err = decodeRawImageReferences(body["image"], body["images"])
		if err != nil {
			return SubmitResult{}, err
		}
		delete(body, "images")
	} else if req.Capability == "image_edit" || (req.rawMedia == "" && req.Capability == "video_generation" && body["image"] != nil) {
		reference, extension, err = decodeEditImage(body["image"])
		if err != nil {
			return SubmitResult{}, err
		}
		delete(body, "image")
	}
	finishAdmission := func() {}
	if tx == nil {
		// Wait before acquiring a pool connection. The database remains the
		// authority for wallet and key locks across processes. Text admissions
		// now write a hold, so they also take the exclusive accounting path.
		release, wait, err := s.admissions.acquire(ctx, strings.ToLower(req.UserID))
		if err != nil {
			return SubmitResult{}, err
		}
		started := time.Now()
		var once sync.Once
		finishAdmission = func() {
			once.Do(func() {
				elapsed := time.Since(started)
				release()
				s.admissions.observe(req.Capability, wait, elapsed)
			})
		}
		defer finishAdmission()
		tx, err = s.DB.Begin(ctx)
		if err != nil {
			return SubmitResult{}, err
		}
		defer tx.Rollback(context.WithoutCancel(ctx))
	}
	job, err := (Store{}).AdmitPostpayTx(ctx, tx, admission)
	if err != nil {
		return SubmitResult{}, err
	}
	r := repository{tx: tx}
	if job.Replayed {
		d, err := r.readDispatch(ctx, req.UserID, req.KeyID, job.JobID, false)
		if err != nil {
			return SubmitResult{}, err
		}
		if s.XiaoxiaoOnly && d.Scope != models.XiaoxiaoCatalogScope {
			return SubmitResult{}, ErrAdmission
		}
		return d.result(true), nil
	}
	if req.recognitionKey != "" {
		if err := r.attachContinuityChild(ctx, req.recognitionKey, job.JobID); err != nil {
			return SubmitResult{}, err
		}
	}
	if s.XiaoxiaoOnly && job.CredentialScope != models.XiaoxiaoCatalogScope {
		return SubmitResult{}, ErrAdmission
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
		BillingMode:  job.priceSource.BillingMode, XiaoxiaoTerms: job.xiaoxiaoTerms}
	contract, upstreamPrice, err := readContract(d)
	if s.XiaoxiaoOnly && job.priceSource.BillingMode != models.BillingXiaoxiaoStatement &&
		!(contract.PlatformOwned && job.priceSource.BillingMode == models.BillingResponseUsage) {
		return SubmitResult{}, ErrAdmission
	}
	responseBilling := contract.BillingMode == models.BillingResponseUsage
	statementBilling := contract.XiaoxiaoStatement != nil
	contract.ResponseUnit = job.Price.Rule.Unit
	validBilling := models.SupportsDispatchBilling(req.Capability, upstreamPrice.Unit(), d.LedgerPriced)
	if responseBilling {
		if contract.PlatformOwned {
			validBilling = models.SupportsResponseBilling(req.Capability, job.Price.Rule.Unit)
		} else {
			validBilling = job.Price.Rule.Unit == contract.xiaoxiaoBillingUnit(req.Capability)
		}
	}
	if statementBilling {
		validBilling = models.SupportsResponseBilling(req.Capability, job.Price.Rule.Unit) || req.Capability == "text" && job.Price.Rule.Unit == pricing.Tiered
		if req.Capability == "video_generation" {
			validBilling = validBilling && job.Price.Rule.Unit == contract.xiaoxiaoBillingUnit(req.Capability)
		}
	}
	if job.priceSource.BillingMode == models.BillingProviderLedger && !d.LedgerPriced {
		validBilling = false
	}
	if err != nil || !validBilling || !responseBilling && !statementBilling && upstreamPrice.Unit() != job.Price.Rule.Unit {
		return SubmitResult{}, ErrAdmission
	}
	if req.Capability == "video_generation" && contract.VideoUpscale == "" && !(req.rawMedia != "" && d.Scope == models.XiaoxiaoCatalogScope) {
		if err := validateVideoSettings(body); err != nil {
			return SubmitResult{}, err
		}
		if err := bindVideoPrompt(body, contract, req.Skill != nil); err != nil {
			return SubmitResult{}, err
		}
	}
	if req.rawMedia == "" && contract.PlatformVideoUploads != nil && !contract.XiaoxiaoFlexibleVideo {
		// The legacy JSON route cannot supply a validated local media part.
		if len(reference) > 0 {
			return SubmitResult{}, ErrAdmission
		}
		if err := validatePublishedVideoUploads(body, nil, contract); err != nil {
			return SubmitResult{}, err
		}
		if err := validateVideoPresenceRules(body, nil, contract.PlatformVideoPresence); err != nil {
			return SubmitResult{}, err
		}
	}
	if req.Capability == "image_edit" && !(req.rawMedia == RawImageEdit && d.Scope == models.XiaoxiaoCatalogScope) {
		if d.Scope == models.XiaoxiaoCatalogScope {
			// No URL handoff or multiple references on the single-photo adapter.
			if len(reference) == 0 || len(imageReferences) != 0 || contract.ImageWireProtocol != "" ||
				contract.MediaInputTransport != "" && contract.MediaInputTransport != "multipart" {
				return SubmitResult{}, ErrAdmission
			}
			if len(reference) > xiao.MaxImageEditBytes {
				return SubmitResult{}, upstreammedia.ErrImageRequestTooLarge
			}
		}
		if req.rawMedia == RawImageEdit && contract.PlatformImageModes == nil && len(reference) > models.MaxImageEditBytes {
			return SubmitResult{}, upstreammedia.ErrImageRequestTooLarge
		}
		if len(imageReferences) > 0 {
			if err := validatePublishedImageReferences(imageReferences, contract); err != nil {
				return SubmitResult{}, err
			}
		} else if err := validatePublishedImageUpload(reference, extension, contract.PlatformImageUpload); err != nil {
			return SubmitResult{}, err
		}
	}
	if contract.PlatformOwned && job.Price.Rule.Unit == pricing.Image {
		var frozen map[string]json.RawMessage
		if json.Unmarshal(job.rawParameters, &frozen) != nil || frozen["count"] == nil {
			return SubmitResult{}, ErrAdmission
		}
		body["n"] = frozen["count"]
		delete(body, "count")
	}
	if req.rawMedia != "" {
		req.rawMediaPassthrough = d.Scope == models.XiaoxiaoCatalogScope && req.rawMedia != RawGeminiImage
		req.rawSourceResolver = s.rawSourceResolver
		if err := bindRawMediaContract(ctx, req, body, job.rawParameters, contract); err != nil {
			return SubmitResult{}, err
		}
	}
	if contract.VideoUpscale != "" && s.TemporaryAssets == nil {
		return SubmitResult{}, ErrTemporaryHosting
	}
	var outputCapped bool
	if job.activationID != "" && req.Capability == "text" {
		if contract.XiaoxiaoTemperatureDefault != nil && body["temperature"] == nil {
			body["temperature"], _ = json.Marshal(*contract.XiaoxiaoTemperatureDefault)
		}
		if d.Scope != models.XiaoxiaoCatalogScope || req.TextProtocol == "" {
			if err := validateTextTemperature(req.TextProtocol, body, contract.PlatformTextTemperature); err != nil {
				return SubmitResult{}, err
			}
		}
		outputCapped, err = applyPlatformTextOutputLimits(d.Scope, req.TextProtocol, body, contract)
		if err != nil {
			return SubmitResult{}, err
		}
	}
	if req.Capability == "video_generation" && len(reference) > 0 && contract.XiaoxiaoFlexibleVideo {
		body["image"], _ = json.Marshal("data:image/" + extension + ";base64," + base64.StdEncoding.EncodeToString(reference))
		reference = nil
	}
	if req.Capability == "video_generation" && len(reference) > 0 {
		if !contract.VideoReferenceImage {
			return SubmitResult{}, ErrAdmission
		}
		putVideoReference(body, contract, reference, extension)
	}
	clients, ok := s.upstreamClients(d.Scope)
	videoWithContract, _ := clients.Media.(xiaoxiaoContractVideoUpstream)
	if contract.XiaoxiaoVideo != nil && videoWithContract == nil {
		return SubmitResult{}, ErrServiceUnavailable
	}
	if contract.XiaoxiaoConfiguredVideo || platformOwnedXiaoxiaoVideo(d, contract) {
		if _, ok := clients.Media.(xiaoxiaoConfiguredVideoUpstream); !ok {
			return SubmitResult{}, ErrServiceUnavailable
		}
	}
	multiImageEditor, _ := clients.Media.(multiImageEditUpstream)
	if len(imageReferences) > 0 && multiImageEditor == nil && !req.rawMediaPassthrough {
		return SubmitResult{}, ErrServiceUnavailable
	}
	if !ok || statementBilling && clients.XiaoxiaoStatement == nil || !responseBilling && !statementBilling && clients.Ledger == nil || (d.Capability == "text" && clients.Text == nil) ||
		(d.Capability != "text" && clients.Media == nil) {
		return SubmitResult{}, ErrServiceUnavailable
	}
	var skillTrace skills.SkillTrace
	if req.CreativeContext != nil || req.Skill != nil && req.TextProtocol != "" {
		skillTrace.EnableContextManifest()
	}
	// An explicitly supplied path list is authoritative, including an empty
	// list. The legacy Skill still supplies stage metadata.
	useLegacySkill := req.Skill != nil && (req.CreativeContext == nil || req.CreativeContext.SkillPaths == nil)
	if useLegacySkill {
		if s.Manuals == nil {
			return SubmitResult{}, ErrServiceUnavailable
		}
		if err := applyGenerationSkill(ctx, skills.ManualStore{DB: tx}, body, req, &skillTrace); err != nil {
			return SubmitResult{}, err
		}
	}
	if req.autoContinuity {
		if err := prependSkillInstruction(body, req.TextProtocol, continuityInstruction); err != nil {
			return SubmitResult{}, err
		}
	}
	if req.CreativeContext != nil {
		if len(req.CreativeContext.SkillPaths) > 0 && s.Manuals == nil {
			return SubmitResult{}, ErrServiceUnavailable
		}
		stage := req.CreativeContext.Stage
		if stage == "" && req.Skill != nil {
			stage = req.Skill.Stage
		}
		if err := applyCreativeContext(ctx, skills.ManualStore{DB: tx}, body, req.CreativeContext, stage, &skillTrace); err != nil {
			return SubmitResult{}, err
		}
		// A successful context request must be able to return its receipt.
		if len(skillTrace.ManifestHeaders()) == 0 {
			return SubmitResult{}, ErrStoreInput
		}
	}
	if req.Skill != nil && req.TextProtocol != "" && len(skillTrace.ManifestHeaders()) == 0 {
		return SubmitResult{}, ErrStoreInput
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
	if d.Scope == models.XiaoxiaoCatalogScope && d.Capability != "text" && !req.rawMediaPassthrough {
		if d.Capability == "image_generation" {
			if err := bindXiaoxiaoImageQuality(body, contract.xiaoxiaoImageQuality); err != nil {
				return SubmitResult{}, err
			}
		}
		if contract.XiaoxiaoFlexibleVideo {
			syntax := contract
			syntax.PlatformVideoUploads = map[string]models.VideoUploadInput{}
			syntax.videoValidateSyntaxOnly = true
			validationBody := maps.Clone(body)
			if err := validateVideoWithFiles(validationBody, req.videoFiles, syntax); err != nil {
				return SubmitResult{}, err
			}
			if err := checkRawSourceDNS(ctx, validationBody, net.DefaultResolver.LookupIPAddr); err != nil {
				return SubmitResult{}, err
			}
			if contract.XiaoxiaoVideo != nil {
				if _, ok := contract.XiaoxiaoVideo.Settings(body); !ok {
					return SubmitResult{}, ErrStoreInput
				}
			}
		} else if !contract.XiaoxiaoConfiguredVideo && !platformOwnedXiaoxiaoVideo(d, contract) {
			validationBody := body
			if contract.XiaoxiaoVideo != nil && contract.XiaoxiaoVideo.FramesOnly {
				validationBody = maps.Clone(body)
				for _, file := range req.videoFiles {
					if file.Field == "start_frame" || file.Field == "end_frame" {
						validationBody[file.Field] = json.RawMessage(`"https://example.com/frame"`)
					}
				}
			}
			if err := validateXiaoxiaoMediaRequest(d.Capability, validationBody, contract.XiaoxiaoVideo); err != nil {
				return SubmitResult{}, err
			}
			if contract.XiaoxiaoVideo != nil && contract.XiaoxiaoVideo.FramesOnly {
				for _, key := range []string{"seconds", "resolution", "aspect_ratio"} {
					if value := validationBody[key]; value != nil {
						body[key] = value
					}
				}
			}
		}
		if contract.XiaoxiaoVideo != nil && !contract.XiaoxiaoVideo.Flexible && !contract.XiaoxiaoVideo.FramesOnly && (len(req.videoFiles) != 0 || req.rawVideoFormExtensions || len(reference) != 0) {
			return SubmitResult{}, ErrAdmission // No confirmed source-media wire mapping in this contract.
		}
		if contract.XiaoxiaoVideo != nil && contract.ResponseUnit == pricing.Second {
			settings, valid := contract.XiaoxiaoVideo.Settings(body)
			if !valid || settings.Seconds != job.QuotedUsage.Seconds {
				return SubmitResult{}, ErrAdmission
			}
		}
	}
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
	platformBilling := contract.PlatformOwned && responseBilling
	if upstreamWire == wireOpenAIResponses && ((req.TextProtocol != TextResponses && req.TextProtocol != TextOpenAI) || !d.LedgerPriced && !platformBilling) {
		return SubmitResult{}, ErrAdmission
	}
	if upstreamWire == wireGeminiText && ((req.TextProtocol != TextGemini && req.TextProtocol != TextOpenAI) || !d.LedgerPriced && !platformBilling || !textstream.ValidGeminiModel(job.UpstreamModel)) {
		return SubmitResult{}, ErrAdmission
	}
	if req.TextProtocol != "" {
		textWire, body, err = prepareTextProtocol(req.TextProtocol, upstreamWire, body)
		if err != nil {
			return SubmitResult{}, err
		}
	}
	if d.Scope == models.XiaoxiaoCatalogScope && d.Capability == "text" && !contract.PlatformOwned {
		if err := validateXiaoxiaoProductionChat(d.Model, req.TextProtocol, textWire, statementBilling, body); err != nil {
			return SubmitResult{}, err
		}
	}
	if d.Capability != "text" {
		settings := mediaRequestSettings(d.Capability, body, contract, len(reference) > 0, req.rawMedia == RawVideo, req.videoFiles)
		if len(imageReferences) > 0 {
			settings.ReferenceImageCount = uint64(len(imageReferences))
		}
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
	if len(referenceSnapshots) > 0 {
		if s.TemporaryAssets != nil {
			stagedInputIDs, _ = stageReferenceSnapshots(ctx, s.TemporaryAssets, req.UserID, job.JobID, body, referenceSnapshots)
		}
	}
	if (contract.MediaInputTransport == "url" && d.Capability != "text" || req.rawMediaPassthrough && d.Capability == "video_generation") && !(req.rawMediaPassthrough && d.Capability == "image_edit") {
		var additional []string
		additional, err = stageHostedInputs(ctx, s.TemporaryAssets, req.UserID, job.JobID, d.Capability, body, req.videoFiles, reference, extension)
		stagedInputIDs = append(stagedInputIDs, additional...)
		if err != nil {
			return SubmitResult{}, err
		}
		req.videoFiles = nil
	}
	payload, _ := json.Marshal(body)
	if len(payload) > requestlimit.GenerationBytes {
		if req.rawMedia == RawImageEdit || req.rawMedia == RawImageGeneration || req.rawMedia == RawGeminiImage {
			return SubmitResult{}, upstreammedia.ErrImageRequestTooLarge
		}
		return SubmitResult{}, ErrStoreInput
	}
	var nativeGemini geminiImageNativeAdmissionUpstream
	var geminiPayload json.RawMessage
	if req.rawGeminiImageBody != nil {
		nativeGemini, _ = clients.Media.(geminiImageNativeAdmissionUpstream)
		if nativeGemini == nil || !nativeGemini.SupportsGeminiImage(job.UpstreamModel, len(reference) > 0) {
			return SubmitResult{}, ErrAdmission
		}
		geminiPayload, err = nativeGeminiImagePayload(req.rawGeminiImageBody, body["prompt"])
		if err != nil {
			return SubmitResult{}, err
		}
	} else if contract.ImageWireProtocol == "gemini_generate_content" && geminiImageHasNonDefaultOptions(body) {
		nativeGemini, _ = clients.Media.(geminiImageNativeAdmissionUpstream)
		if nativeGemini == nil || !nativeGemini.SupportsGeminiImage(job.UpstreamModel, len(reference) > 0) {
			return SubmitResult{}, ErrAdmission
		}
		geminiPayload, err = configuredGeminiImagePayload(body, reference)
		if err != nil {
			return SubmitResult{}, err
		}
	}
	submitVideoForm := !req.rawMediaPassthrough && (len(req.videoFiles) > 0 || req.rawVideoFormExtensions && contract.MediaInputTransport != "url")
	if d.Scope == models.XiaoxiaoCatalogScope && (submitVideoForm || d.Capability != "image_edit" && len(reference) > 0 || !req.rawMediaPassthrough && len(imageReferences) > 0 || nativeGemini != nil) {
		return SubmitResult{}, ErrAdmission
	}
	if submitVideoForm {
		if err := validateVideoMultipartFields(body); err != nil {
			return SubmitResult{}, err
		}
	}
	if upstreamWire == wireAnthropic {
		if !d.LedgerPriced && !platformBilling {
			return SubmitResult{}, ErrStoreInput
		}
		if !textWire.nativeAnthropic && textstream.ValidateMessages(payload) != nil {
			if req.TextProtocol == TextOpenAI {
				return SubmitResult{}, &TextParameterError{"messages", "This model's Chat adapter expects plain text messages using system, user or assistant roles; put system instructions first. If supplied, stop must be a nonempty string or up to four nonempty strings."}
			}
			return SubmitResult{}, ErrStoreInput
		}
	}
	if req.CreativeContext != nil && len(req.CreativeContext.SkillPaths) > 0 {
		stage := req.CreativeContext.Stage
		if stage == "" && req.Skill != nil {
			stage = req.Skill.Stage
		}
		if err := skills.SaveSkillRun(ctx, tx, skills.SkillRun{JobID: job.JobID, Stage: stage, SkillTrace: skillTrace}); err != nil {
			return SubmitResult{}, err
		}
	}
	if useLegacySkill {
		if err := skills.SaveSkillRun(ctx, tx, skills.SkillRun{
			JobID: job.JobID, Stage: req.Skill.Stage, OptionIDs: req.Skill.OptionIDs, AssetKind: req.Skill.AssetKind, SkillTrace: skillTrace,
		}); err != nil {
			return SubmitResult{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		// The commit result may be unknown. Retain inputs until the normal
		// lifecycle check can determine whether the durable task exists.
		keepStagedInputs = true
		return SubmitResult{}, err
	}
	// Generation and streaming must never hold the admission slot.
	finishAdmission()
	keepStagedInputs = true
	if req.TextProtocol != "" && req.TextProtocolJob != nil {
		req.TextProtocolJob(d.JobID)
	}
	if req.TextProtocol != "" && (req.Skill != nil || req.CreativeContext != nil) && req.TextSkillManifest != nil {
		if headers := skillTrace.ManifestHeaders(); len(headers) != 0 {
			req.TextSkillManifest(headers)
		}
	}
	if outputCapped && req.TextOutputCapped != nil {
		req.TextOutputCapped(contract.MaxOutputTokens)
	}

	var work context.Context
	var cancel context.CancelFunc
	if d.Capability == "text" && req.TextProtocol != "" {
		work, cancel = s.liveTextContext(ctx, d)
	} else if d.Capability == "image_generation" || d.Capability == "image_edit" {
		work, cancel = s.liveImageContext(ctx, d)
	} else if d.Capability == "text" {
		// Legacy session routes keep a bounded budget.
		work, cancel = context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	} else {
		// Media retains its existing execution budget.
		work, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	}
	defer cancel()
	if contract.ChannelMapping != nil {
		work = channelmap.With(work, *contract.ChannelMapping)
	}
	if req.rawMediaPassthrough {
		work = upstreammedia.WithImageBatch(work, 16)
	} else if job.Price.Rule.Unit == pricing.Image {
		work = upstreammedia.WithImageBatch(work, 16)
	} else if contract.XiaoxiaoImageBatchMax > 0 {
		work = upstreammedia.WithImageBatch(work, contract.XiaoxiaoImageBatchMax)
	}
	if responseBilling || statementBilling {
		work = upstream.WithResponseBilling(work)
	}
	if statementBilling {
		work = xiaoxiao.WithStatementIdentity(work)
	}
	work = upstream.WithLedgerRequestObserver(work, func(requestID string) {
		persist, stop := context.WithTimeout(context.WithoutCancel(work), 2*time.Second)
		defer stop()
		if err := s.updateDispatch(persist, func(r repository) error { return r.recordRequestID(persist, d, requestID) }); err != nil {
			slog.WarnContext(work, "upstream request ID not persisted at response headers", "job_id", d.JobID)
		}
	})
	var img upstreammedia.ImageResult
	var text textstream.Result
	var videoHTTPStatus int
	var videoErrorBody []byte
	var textOutputErr error
	var upstreamStatus, failureCode string
	var textResponseSeen, textDeliveryFailed, runningRecorded bool
	if d.Capability != "text" && s.ResultAssets != nil {
		s.recordProgress(work, d.JobID, "generating", nil, true)
	}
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
		relay := textRelay{ctx: ctx, emit: emit, bytesWritten: req.TextStreamBytesWritten, onForwarded: onForwarded}
		text, err = stream(work, payload, relay.forward)
		textResponseSeen = relay.responseSeen
		textDeliveryFailed = relay.deliveryFailed || ctx.Err() != nil
		if errors.Is(err, ErrTextProtocolOutput) && text.Complete {
			// A projection error does not erase completed upstream evidence.
			// Continue persisting observation and reconciling as for native text.
			textOutputErr, err = err, nil
		}
		d.RequestID = text.RequestID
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
	case "image_generation", "image_edit":
		if req.rawMediaPassthrough && contract.ImageWireProtocol == "" {
			native, ok := clients.Media.(xiaoxiaoNativeMediaUpstream)
			if !ok {
				return SubmitResult{}, ErrServiceUnavailable
			}
			refs := imageReferences
			if len(reference) > 0 {
				refs = []upstreammedia.ImageEditReference{{Data: reference, Extension: extension}}
			}
			img, err = native.SubmitNativeImage(work, payload, refs)
		} else if nativeGemini != nil {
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
			if len(imageReferences) > 0 {
				img, err = multiImageEditor.EditImageReferences(work, body, imageReferences)
			} else {
				img, err = clients.Media.EditImage(work, body, reference, extension)
			}
		} else {
			img, err = clients.Media.CreateImage(work, payload)
		}
		d.RequestID, d.TaskID, upstreamStatus = img.RequestID, img.TaskID, img.Status
		failureCode = img.FailureCode
	case "video_generation":
		var video upstreammedia.VideoResult
		if req.rawMediaPassthrough && contract.VideoUpscale == "" && !submitVideoForm {
			native, ok := clients.Media.(xiaoxiaoNativeMediaUpstream)
			if !ok {
				return SubmitResult{}, ErrServiceUnavailable
			}
			video, err = native.SubmitNativeVideo(work, payload)
		} else if contract.XiaoxiaoConfiguredVideo || platformOwnedXiaoxiaoVideo(d, contract) {
			client, ok := clients.Media.(xiaoxiaoConfiguredVideoUpstream)
			if !ok {
				return SubmitResult{}, ErrServiceUnavailable
			}
			video, err = client.CreateConfiguredVideo(work, payload)
		} else if contract.XiaoxiaoVideo != nil {
			video, err = videoWithContract.CreateVideoWithContract(work, *contract.XiaoxiaoVideo, payload)
		} else if submitVideoForm {
			video, err = clients.Media.CreateVideoMultipartTracked(work, payload, req.videoFiles)
		} else {
			video, err = clients.Media.CreateVideoTracked(work, payload)
		}
		d.RequestID, d.TaskID, upstreamStatus = video.RequestID, video.TaskID, video.Status
		failureCode = video.FailureCode
		videoHTTPStatus, videoErrorBody = video.HTTPStatus, bytes.Clone(video.ErrorBody)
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
		if d.Capability != "text" {
			return d.result(false), err
		}
		return d.result(false), ErrServiceUnavailable
	}
	var upstreamHTTPStatus int
	var upstreamErrorBody []byte
	if d.Capability == "text" && errors.Is(err, textstream.ErrStatus) {
		upstreamHTTPStatus, upstreamErrorBody = text.HTTPStatus, bytes.Clone(text.ErrorBody)
	} else if d.Capability == "image_generation" || d.Capability == "image_edit" {
		upstreamHTTPStatus, upstreamErrorBody = img.HTTPStatus, bytes.Clone(img.ErrorBody)
	} else if d.Capability == "video_generation" {
		upstreamHTTPStatus, upstreamErrorBody = videoHTTPStatus, bytes.Clone(videoErrorBody)
	}
	callStatus := "accepted"
	d.Status = "running"
	responseAt := time.Now().UTC()
	submitErr := err
	if submitErr != nil || failedUpstream(upstreamStatus) {
		slog.WarnContext(work, "generation dispatch diagnostic",
			"job_id", d.JobID, "call_id", d.CallID, "model", billingLogID(d.Model),
			"capability", d.Capability, "protocol", req.TextProtocol, "media_protocol", req.rawMedia,
			"wire", upstreamWire, "upstream_http_status", upstreamHTTPStatus,
			"upstream_error", requestdiag.ErrorSummary(upstreamErrorBody),
			"cause_type", fmt.Sprintf("%T", submitErr), "text_diagnostic", text.Diagnostic,
			"request", requestdiag.Snapshot(payload))
	}
	if submitErr != nil {
		d.Status, callStatus = "submit_unknown", "unknown"
		if d.Capability != "text" {
			slog.WarnContext(work, "media dispatch outcome unconfirmed", "job_id", d.JobID, "capability", d.Capability,
				"cause", mediaSubmissionDiagnostic(submitErr), "has_upstream_request_id", d.RequestID != "", "has_upstream_task_id", d.TaskID != "")
		}
	}
	var imageHostingFailed bool
	if submitErr == nil && (d.Capability == "image_generation" || d.Capability == "image_edit") {
		if stored, storeErr := s.storeGeneratedImages(work, req.UserID, d.JobID, img); storeErr == nil {
			img = stored
		} else {
			imageHostingFailed = len(img.ImageBytes()) > 0
			for _, output := range img.AdditionalImages() {
				imageHostingFailed = imageHostingFailed || len(output.Bytes) > 0
			}
			if imageHostingFailed {
				slog.WarnContext(work, "generated image hosting unavailable", "job_id", d.JobID)
			}
		}
	}
	var observation *observedGeneration
	var observationErr error
	if submitErr == nil && !failedUpstream(upstreamStatus) {
		observation, observationErr = synchronousObservation(d, contract, job.Price.Rule, img, text, req.rawMedia != "")
		if imageHostingFailed {
			observation, observationErr = nil, ErrEvidence
		}
		if observation != nil && d.Capability == "text" {
			streaming := req.TextProtocol == "" || textWire.streaming
			observation.Stream = &streaming
		}
		// A complete native stream with a verified billing ID remains eligible
		// for statement settlement even after the downstream client disconnects.
		completedXiaoxiaoStream := textWire.streaming && text.Complete && d.RequestID != ""
		if statementBilling && d.Capability == "text" && (textOutputErr != nil || textDeliveryFailed || !textResponseSeen) && !completedXiaoxiaoStream {
			observation, observationErr = nil, ErrEvidence
		}

		if observationErr != nil && d.TaskID == "" {
			d.Status, callStatus = "submit_unknown", "unknown"
		}
	}
	// Preserve the verified image response before downloading its resources.
	// The same pending record lets billing proceed and delivery retry independently.
	var pendingImage *observedGeneration
	if observation != nil && (d.Capability == "image_generation" || d.Capability == "image_edit") {
		sources := imageSources(img)
		if len(sources) == 0 || len(sources) > 16 {
			observation, observationErr = nil, ErrEvidence
		} else if statementBilling {
			observation.ImageCachePending = true
			observation.ImageSources = sources
			observation.Reference, observation.URLDelivered = "", false
			pendingImage = observation
		} else {
			cacheCtx, stopCache := context.WithTimeout(work, 8*time.Second)
			links, expiry, cacheErr := s.cacheImageOutputs(cacheCtx, req.UserID, d.JobID, sources,
				func(ctx context.Context, source string) ([]byte, error) {
					data, _, err := downloadBoundImage(ctx, d.Model, source, contract.ResultHosts, clients.Media)
					return data, err
				})
			stopCache()
			if cacheErr == nil {
				observation.setHostedImages(links, expiry)
				if data, mime, readErr := s.ResultAssets.ReadResult(links[0]); readErr == nil {
					observation.ResultWidth, observation.ResultHeight = media.ImageSize(data, mime)
				}
			} else {
				observation.ImageCachePending = true
				observation.ImageSources = sources
				observation.Reference = ""
				observation.URLDelivered = false
				slog.WarnContext(work, "generated image cache deferred", "job_id", d.JobID)
			}
		}
	}
	if statementBilling && observation != nil && !observation.ImageCachePending {
		// Delivery is complete even while the statement is still pending.
		d.Status, callStatus = string(Succeeded), "succeeded"
	}
	persistDispatch, stopDispatch := context.WithTimeout(context.WithoutCancel(work), 10*time.Second)
	saveErr := s.updateDispatch(persistDispatch, func(r repository) error {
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
	if observation != nil {
		logGenerationResponse(work, d, job.Price.ID, string(job.Price.Rule.Unit), responseAt, observation)
	}

	if submitErr != nil && (upstreamHTTPStatus >= 400 || statementBilling && d.RequestID == "" && d.TaskID == "") {
		persist, stop := context.WithTimeout(context.WithoutCancel(work), 10*time.Second)
		defer stop()
		if !textResponseSeen && definitiveUpstreamRejection(upstreamHTTPStatus, upstreamErrorBody) {
			var failed bool
			err = s.updateDispatch(persist, func(r repository) error {
				var saveErr error
				failed, saveErr = r.markDispatchFailure(persist, d, "upstream_rejected", true)
				return saveErr
			})
			if err == nil && failed {
				d.Status = "failed"
			}
		} else {
			code := "upstream_rejected"
			if statementBilling && d.Capability == "text" && !textResponseSeen && upstreamHTTPStatus == 502 {
				code = upstreamBadGatewayCode
			}
			d, err = s.recordUpstreamFailure(persist, d, "rejected", code)
		}
		if err == nil && statementBilling && (d.RequestID != "" || d.TaskID != "") {
			s.queueXiaoxiaoBilling(req.UserID, d.JobID)
		}
		result := d.result(false)
		result.UpstreamHTTPStatus, result.UpstreamErrorBody = upstreamHTTPStatus, bytes.Clone(upstreamErrorBody)
		return result, errors.Join(ErrReconciliation, err)
	}
	// The billing lane can start as soon as the receipt is durable.
	if statementBilling && (d.RequestID != "" || d.TaskID != "") {
		s.queueXiaoxiaoBilling(req.UserID, d.JobID)
	}
	if pendingImage != nil {
		// Best-effort fast delivery preserves the synchronous image API. The
		// persisted response already lets the billing worker proceed.
		cacheCtx, stopCache := context.WithTimeout(work, 8*time.Second)
		if cached, cacheErr := s.finishPendingImageCache(cacheCtx, req.UserID, d, *pendingImage, contract, clients); cacheErr == nil {
			observation, d.Status = &cached, string(Succeeded)
		} else {
			slog.WarnContext(work, "generated image cache deferred", "job_id", d.JobID)
		}
		stopCache()
	}
	if submitErr != nil || observationErr != nil {
		result := d.result(false)
		result.UpstreamHTTPStatus, result.UpstreamErrorBody = upstreamHTTPStatus, bytes.Clone(upstreamErrorBody)
		return result, ErrReconciliation
	}
	if failedUpstream(upstreamStatus) {
		persist, stop := context.WithTimeout(context.WithoutCancel(work), 10*time.Second)
		defer stop()
		d, err = s.recordUpstreamFailure(persist, d, upstreamStatus, failureCode)
		result := d.result(false)
		result.UpstreamHTTPStatus, result.UpstreamErrorBody = upstreamHTTPStatus, bytes.Clone(upstreamErrorBody)
		return result, err
	}
	d.Downloadable = observation != nil && observation.Expires != nil && observation.Expires.After(time.Now())
	result := d.result(false)
	result.UpstreamHTTPStatus, result.UpstreamErrorBody = upstreamHTTPStatus, upstreamErrorBody
	if textOutputErr != nil {
		return result, textOutputErr
	}
	result.TextProtocolComplete = text.Complete
	if observation != nil && !observation.ImageCachePending {
		result.ImageURLs = append(result.ImageURLs, observation.HostedImages...)
	}
	if observation != nil && !observation.ImageCachePending &&
		(req.rawMedia == RawImageGeneration || req.rawMedia == RawImageEdit) {
		var options map[string]json.RawMessage
		_ = json.Unmarshal(req.Body, &options)
		var format string
		_ = json.Unmarshal(options["response_format"], &format)
		if format == "b64_json" {
			for _, link := range observation.HostedImages {
				data, _, readErr := s.ResultAssets.ReadResult(link)
				if readErr != nil {
					result.InlineImages = nil
					return result, readErr
				}
				result.InlineImages = append(result.InlineImages, data)
			}
		}
	}
	if observation != nil && !observation.ImageCachePending && observation.InlineResponse {
		result.InlineImage = img.ImageBytes()
	}
	// The durable observation is picked up by the reconciliation worker.
	return result, nil
}

func synchronousObservation(d dispatchRecord, contract dispatchContract, rule pricing.Rule, img upstreammedia.ImageResult, text textstream.Result, inlineResponse bool) (*observedGeneration, error) {
	var observation observedGeneration
	switch d.Capability {
	case "text":
		if !text.Complete {
			return nil, ErrEvidence
		}
		// The optional user-facing totals are independent of the billing unit.
		// Persist only counts from a complete, internally consistent response.
		if u := text.Usage; validTextUsageTotals(u) {
			observation.InputTokens, observation.OutputTokens = &u.PromptTokens, &u.CompletionTokens
		}
		if rule.Unit == pricing.Request {
			observation.Usage = pricing.Usage{Requests: 1}
		} else if d.LedgerPriced {
			if usage, usageErr := textUsage(text); usageErr == nil {
				observation.Usage = usage
			}
		} else {
			var err error
			observation.Usage, err = textUsage(text)
			if err != nil && d.Scope == models.XiaoxiaoCatalogScope && contract.BillingMode == models.BillingResponseUsage &&
				rule.IsTwoRateToken() && observation.InputTokens != nil && observation.OutputTokens != nil {
				// The two-rate contract prices total input. When cache details cannot
				// be partitioned, put the whole observed input in one bucket rather
				// than guessing a split or adding cache tokens to the prompt total.
				observation.Usage = pricing.Usage{UncachedInput: uint64(*observation.InputTokens), Output: uint64(*observation.OutputTokens)}
				err = nil
			}
			// Preserve completion but never infer billable units from missing usage.
			observation.UsageUnavailable = err != nil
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
		if rule.Unit == pricing.Image {
			observation.Usage = pricing.Usage{Images: uint64(1 + len(img.AdditionalImages()))}
		}
		if d.TaskID == "" && observation.Reference == "inline-image" {
			// Without a task or URL, only the original native response can
			// deliver the bytes. Do not advertise a download or retain the bytes.
			if !inlineResponse && (contract.BillingMode == models.BillingResponseUsage || contract.XiaoxiaoStatement != nil) {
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
	case errors.Is(err, upstreammedia.ErrTransport):
		return "transport"
	case errors.Is(err, upstreammedia.ErrStatus):
		return "upstream_http_status"
	case errors.Is(err, upstreammedia.ErrResponse):
		return "invalid_or_incomplete_response"
	case errors.Is(err, upstreammedia.ErrImageInput) || errors.Is(err, upstreammedia.ErrVideoInput):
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
	internal, err := (repository{tx: tx}).isContinuityChild(ctx, jobID)
	if err != nil {
		return dispatchRecord{}, err
	}
	if internal {
		return dispatchRecord{}, jobs.ErrNotFound
	}
	return (repository{tx: tx}).readDispatch(ctx, userID, keyID, jobID, content)
}

func (d dispatchRecord) result(replayed bool) SubmitResult {
	result := SubmitResult{JobID: d.JobID, Status: d.Status, Replayed: replayed}
	if d.Downloadable {
		result.Output = json.RawMessage(`{"download_available":true}`)
		if d.Capability == "image_generation" || d.Capability == "image_edit" {
			var observation observedGeneration
			if json.Unmarshal(d.Observation, &observation) == nil && !observation.ImageCachePending &&
				observation.HostedExpires != nil && observation.HostedExpires.After(time.Now()) {
				result.ImageURLs = append(result.ImageURLs, observation.HostedImages...)
			}
		}
		if d.Capability == "video_generation" {
			var observation observedGeneration
			if json.Unmarshal(d.Observation, &observation) == nil && observation.HostedExpires != nil && observation.HostedExpires.After(time.Now()) {
				result.VideoURL = observation.HostedURL
			}
		}
	}
	return result
}

func validTextUsageTotals(u *textstream.Usage) bool {
	return u != nil && u.PromptTokens >= 0 && u.CompletionTokens >= 0 &&
		u.TotalTokens >= u.CompletionTokens && u.TotalTokens-u.CompletionTokens == u.PromptTokens
}

func textUsage(result textstream.Result) (pricing.Usage, error) {
	if !result.Complete || !validTextUsageTotals(result.Usage) {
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
	if json.Unmarshal(u.Raw, &details) != nil || details.Prompt.Cached > uint64(u.PromptTokens) ||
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

// storeGeneratedImages persists decoded images and retains bytes for explicit
// base64 responses. Remote URLs are subsequently handled by the image cache.
func (s *Service) storeGeneratedImages(ctx context.Context, owner, job string, img upstreammedia.ImageResult) (upstreammedia.ImageResult, error) {
	outputs := append([]upstreammedia.ImageOutput{{Reference: img.ResultReference(), Bytes: img.ImageBytes()}}, img.AdditionalImages()...)
	var uploads []tempassets.Upload
	var indices []int
	for i, output := range outputs {
		if len(output.Bytes) == 0 {
			continue
		}
		mime, err := media.ValidateImage(output.Bytes)
		if err != nil {
			return img, err
		}
		uploads = append(uploads, tempassets.Upload{Field: "image", MIME: mime, Data: output.Bytes})
		indices = append(indices, i)
	}
	if len(uploads) == 0 {
		return img, nil
	}
	if s.ResultAssets == nil {
		return img, tempassets.ErrUnavailable
	}
	assets, err := s.ResultAssets.PutBatch(ctx, owner, job, uploads)
	if err != nil {
		return img, err
	}
	for i, index := range indices {
		outputs[index].Reference = assets[i].URL
	}
	return img.WithPayload(outputs[0].Reference, outputs[0].Bytes).WithAdditionalImages(outputs[1:]), nil
}
