package modeltemplate

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("capability template not found")
	ErrConflict = errors.New("capability template version conflict")
	ErrStorage  = errors.New("capability template storage unavailable")
)

type Draft struct {
	CurrentConfigurationToken string             `json:"-"`
	Version                   int64              `json:"version"`
	Status                    string             `json:"status"`
	Source                    string             `json:"source"`
	ModelType                 string             `json:"model_type"`
	Template                  Template           `json:"template"`
	UpdatedAt                 time.Time          `json:"updated_at"`
	CatalogDefault            *CatalogSuggestion `json:"catalog_default,omitempty"`
	PublicDescription         *string            `json:"public_description,omitempty"`
}
type Service struct {
	pool         *pgxpool.Pool
	platformOnly bool
	xiaoxiaoOnly bool
}

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// PlatformOnly disables the legacy editor for not-yet-imported model IDs.
func (s *Service) PlatformOnly() *Service {
	return &Service{pool: s.pool, platformOnly: true, xiaoxiaoOnly: s.xiaoxiaoOnly}
}

// XiaoxiaoOnly keeps retired supplier data out of operator lookups by ID.
func (s *Service) XiaoxiaoOnly() *Service {
	return &Service{pool: s.pool, platformOnly: true, xiaoxiaoOnly: true}
}

type modelTypeReader interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// A platform model is authoritative once it exists. Read its revision and
// type without touching the optional provider catalog at all.
const platformConfigurationSQL = `SELECT CASE o.capability WHEN 'text' THEN 'text' WHEN 'video_generation' THEN 'video'
	WHEN 'image_generation' THEN 'image' WHEN 'image_edit' THEN 'image' ELSE 'other' END,
	COALESCE(v.version,0),v.specification,v.created_at
	FROM public.model_offerings o LEFT JOIN LATERAL (
		SELECT version,specification,created_at FROM public.model_capability_template_versions
		WHERE model_id=$1 AND (offering_id=o.id OR offering_id IS NULL) ORDER BY version DESC LIMIT 1
	) v ON true WHERE o.id=public.offering_id_for_legacy_model_key($1) AND o.status<>'retired'`

const offeringTemplateHistorySQL = `SELECT CASE o.capability WHEN 'text' THEN 'text' WHEN 'video_generation' THEN 'video'
	WHEN 'image_generation' THEN 'image' WHEN 'image_edit' THEN 'image' ELSE 'other' END,
	COALESCE(v.version,0),v.specification,v.created_at,v.model_id
	FROM public.model_offerings o LEFT JOIN LATERAL (
		SELECT version,specification,created_at,model_id FROM public.model_capability_template_versions
		WHERE offering_id=o.id ORDER BY version DESC LIMIT 1
	) v ON true WHERE o.id=$1::uuid AND o.status<>'retired'`

func readOfferingTemplateHistory(ctx context.Context, db modelTypeReader, offeringID string) (Draft, error) {
	d := Draft{Status: "draft", Source: "empty", Template: Template{SchemaVersion: SchemaVersion, ModelID: offeringID, Capabilities: []Capability{}}}
	var raw []byte
	var updated *time.Time
	var marker *string
	err := db.QueryRow(ctx, offeringTemplateHistorySQL, offeringID).Scan(&d.ModelType, &d.Version, &raw, &updated, &marker)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, ErrStorage
	}
	if d.Version > 0 {
		if updated == nil || marker == nil || json.Unmarshal(raw, &d.Template) != nil || d.Template.ModelID != *marker {
			return Draft{}, ErrStorage
		}
		d.Template.ModelID = offeringID
		d.Source, d.UpdatedAt = "saved", *updated
		d.Template = editableLegacyDraft(d.Template)
	}
	return d, nil
}

func readPlatformConfiguration(ctx context.Context, db modelTypeReader, model string) (Draft, error) {
	d := Draft{Status: "draft", Source: "empty", Template: Template{SchemaVersion: SchemaVersion, ModelID: model, Capabilities: []Capability{}}}
	var raw []byte
	var updated *time.Time
	err := db.QueryRow(ctx, platformConfigurationSQL, model).Scan(&d.ModelType, &d.Version, &raw, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, ErrStorage
	}
	if d.Version > 0 {
		if updated == nil || json.Unmarshal(raw, &d.Template) != nil || d.Template.ModelID != model {
			return Draft{}, ErrStorage
		}
		d.Source, d.UpdatedAt = "saved", *updated
		d.Template = editableLegacyDraft(d.Template)
	}
	return d, nil
}

const currentCatalogAndOfferingTypes = `WITH latest AS (
		SELECT id::text AS id, payload FROM public.upstream_catalog_snapshots
		WHERE fetch_status='succeeded' AND source_scope=$2 AND catalog_version IS DISTINCT FROM $3
		ORDER BY fetched_at DESC,id DESC LIMIT 1
	), offering_types AS (
		SELECT DISTINCT CASE capability WHEN 'text' THEN 'text' WHEN 'video_generation' THEN 'video'
			WHEN 'image_generation' THEN 'image' WHEN 'image_edit' THEN 'image' ELSE 'other' END AS kind
		FROM public.model_offerings WHERE id=public.offering_id_for_legacy_model_key($1) AND status<>'retired'
	)`

const offeringModelType = `(SELECT CASE WHEN count(*)=1 THEN min(kind) WHEN count(*)>1 THEN 'other' ELSE '' END FROM offering_types)`

func currentModelType(ctx context.Context, db modelTypeReader, model string) (string, error) {
	var raw []byte
	var fallback string
	err := db.QueryRow(ctx, currentCatalogAndOfferingTypes+`
	SELECT (SELECT model FROM latest CROSS JOIN LATERAL jsonb_array_elements(latest.payload->'data'->'models') AS entries(model)
		WHERE model->>'model_name'=$1 LIMIT 1), `+offeringModelType, model, models.AICostPrimaryScope, models.ManualCatalogVersion).Scan(&raw, &fallback)
	if err != nil {
		return "", ErrStorage
	}
	if fallback != "" {
		return fallback, nil
	}
	if len(raw) > 0 {
		return models.DraftModelType(raw), nil
	}
	return fallback, nil
}

func (s *Service) Read(ctx context.Context, model string) (Draft, error) {
	if err := validateModelID(model); err != nil {
		return Draft{}, err
	}
	if s == nil || s.pool == nil {
		return Draft{}, ErrStorage
	}
	if s.xiaoxiaoOnly {
		if id, err := readOperatorModelIdentity(ctx, s.pool, model, false); err != nil {
			return Draft{}, err
		} else if id.scope != models.XiaoxiaoCatalogScope {
			return Draft{}, ErrNotFound
		}
		draft, found, err := readCurrentTemplate(ctx, s.pool, model)
		if !found && err == nil {
			return Draft{}, ErrNotFound
		}
		return draft, err
	}
	if draft, found, err := readCurrentTemplate(ctx, s.pool, model); found || err != nil {
		return draft, err
	}
	var offering pgtype.UUID
	if offering.Scan(model) == nil && offering.Valid {
		return readOfferingTemplateHistory(ctx, s.pool, model)
	}
	d, err := readPlatformConfiguration(ctx, s.pool, model)
	if s.platformOnly || !errors.Is(err, ErrNotFound) {
		return d, err
	}
	return readDraft(ctx, s.pool, model) // Legacy catalog-only editor.
}

// ReadSavedDraft reads only the latest explicit revision, not the catalog
// suggestion returned by the editor. The caller can reuse its transaction.
func ReadSavedDraft(ctx context.Context, db modelTypeReader, model string) (Draft, error) {
	return readSavedDraft(ctx, db, model, false)
}

func ReadSavedPlatformConfiguration(ctx context.Context, db modelTypeReader, model string) (Draft, error) {
	return readSavedDraft(ctx, db, model, true)
}

// ReadSavedProbeConfiguration keeps old evidence readable but selects the sole
// current revision when one exists. A current row with no template is an
// explicit absence; never consult a superseded template for that row.
func ReadSavedProbeConfiguration(ctx context.Context, db modelTypeReader, model string, platformOnly bool, operatorFields ...bool) (Draft, error) {
	if err := validateModelID(model); err != nil {
		return Draft{}, err
	}
	validate := Validate
	if len(operatorFields) != 0 && operatorFields[0] {
		validate = ValidateOperatorFields
	}
	if draft, found, err := readCurrentTemplateWithValidation(ctx, db, model, validate); found || err != nil {
		return draft, err
	}
	var offering pgtype.UUID
	if offering.Scan(model) == nil && offering.Valid {
		// A UUID names a saved offering, never an upstream catalog candidate.
		d, err := readOfferingTemplateHistory(ctx, db, model)
		if err != nil || d.Version == 0 {
			return d, err
		}
		if err := ValidateModelType(d.Template, d.ModelType); err != nil {
			return Draft{}, err
		}
		return d, nil
	}
	return readSavedDraft(ctx, db, model, platformOnly)
}

func readCurrentTemplate(ctx context.Context, db modelTypeReader, model string) (Draft, bool, error) {
	return readCurrentTemplateWithValidation(ctx, db, model, Validate)
}

func readCurrentTemplateWithValidation(ctx context.Context, db modelTypeReader, model string, validate func(Template) error) (Draft, bool, error) {
	available, err := models.CurrentConfigurationAvailable(ctx, db)
	if err != nil {
		return Draft{}, false, ErrStorage
	}
	if !available {
		return Draft{}, false, nil
	}
	d := Draft{Status: "draft", Source: "empty", Template: Template{SchemaVersion: SchemaVersion, ModelID: model, Capabilities: []Capability{}}}
	var specification []byte
	var upstreamID string
	var storedModelID, storedOfferingID string
	predicate := `o.id=public.offering_id_for_legacy_model_key($1)`
	var offering pgtype.UUID
	if offering.Scan(model) == nil && offering.Valid {
		predicate = `o.id=$1::uuid`
	}
	err = db.QueryRow(ctx, `SELECT c.revision,c.config_token::text,c.specification,c.updated_at,o.upstream_model_id,
		CASE o.capability WHEN 'text' THEN 'text' WHEN 'video_generation' THEN 'video'
		WHEN 'image_generation' THEN 'image' WHEN 'image_edit' THEN 'image' ELSE 'other' END,
		CASE WHEN o.status='published' THEN 'published' ELSE 'draft' END,o.id::text,public.offering_legacy_model_key(o.id)
		FROM public.model_current_configurations c JOIN public.model_offerings o ON o.id=c.offering_id
		WHERE `+predicate+` AND o.status<>'retired'`, model).
		Scan(&d.Version, &d.CurrentConfigurationToken, &specification, &d.UpdatedAt, &upstreamID, &d.ModelType, &d.Status, &storedOfferingID, &storedModelID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, false, nil
	}
	if err != nil {
		return Draft{}, false, ErrStorage
	}
	if len(specification) == 0 {
		return d, true, nil
	}
	if json.Unmarshal(specification, &d.Template) != nil || d.Template.ModelID != storedModelID && d.Template.ModelID != storedOfferingID {
		return Draft{}, true, ErrStorage
	}
	d.Template.ModelID = model
	if err := validate(d.Template); err != nil {
		return Draft{}, true, err
	}
	for _, capability := range d.Template.Capabilities {
		if !allowsCapability(d.ModelType, upstreamID, capability.ID) {
			return Draft{}, true, invalid(capability.ID, "该能力与当前模型分类不符，请移除后重试")
		}
	}
	d.Source = "saved"
	return d, true, nil
}

func readSavedDraft(ctx context.Context, db modelTypeReader, model string, platformOnly bool) (Draft, error) {
	if err := validateModelID(model); err != nil {
		return Draft{}, err
	}
	var raw []byte
	d := Draft{Status: "draft", Source: "saved"}
	err := db.QueryRow(ctx, `SELECT version,specification FROM public.model_capability_template_versions
		WHERE model_id=$1 ORDER BY version DESC LIMIT 1`, model).Scan(&d.Version, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, nil
	}
	if err != nil || json.Unmarshal(raw, &d.Template) != nil || d.Template.ModelID != model {
		return Draft{}, ErrStorage
	}
	if err := Validate(d.Template); err != nil {
		return Draft{}, err
	}
	if platformOnly {
		var platform Draft
		platform, err = readPlatformConfiguration(ctx, db, model)
		d.ModelType = platform.ModelType
	} else {
		d.ModelType, err = modelTypeForConfiguration(ctx, db, model)
	}
	if err != nil {
		return Draft{}, err
	}
	if d.ModelType == "" {
		return Draft{}, ErrNotFound
	}
	if err = ValidateModelType(d.Template, d.ModelType); err != nil {
		return Draft{}, err
	}
	return d, nil
}

func modelTypeForConfiguration(ctx context.Context, db modelTypeReader, model string) (string, error) {
	p, err := readPlatformConfiguration(ctx, db, model)
	if !errors.Is(err, ErrNotFound) {
		return p.ModelType, err
	}
	return currentModelType(ctx, db, model)
}

// A read never creates a revision. Only explicit saves append operator history;
// even a deliberately empty saved template overrides the catalog baseline.
func readDraft(ctx context.Context, db modelTypeReader, model string) (Draft, error) {
	d := Draft{Status: "draft", Source: "empty", Template: Template{SchemaVersion: SchemaVersion, ModelID: model, Capabilities: []Capability{}}}
	var snapshotID, modelType string
	var catalog, saved []byte
	var updatedAt *time.Time
	err := db.QueryRow(ctx, currentCatalogAndOfferingTypes+`, saved AS (
		SELECT version, specification, created_at FROM public.model_capability_template_versions
		WHERE model_id=$1 ORDER BY version DESC LIMIT 1
	)
	SELECT COALESCE((SELECT id FROM latest),''), (SELECT payload FROM latest), `+offeringModelType+`,
		COALESCE((SELECT version FROM saved),0), (SELECT specification FROM saved), (SELECT created_at FROM saved)`,
		model, models.AICostPrimaryScope, models.ManualCatalogVersion).Scan(&snapshotID, &catalog, &modelType, &d.Version, &saved, &updatedAt)
	if err != nil {
		return Draft{}, ErrStorage
	}
	if snapshotID != "" {
		baseline, err := SuggestFromCatalog(snapshotID, model, catalog)
		if err != nil {
			return Draft{}, err
		}
		if !baseline.modelMissing {
			if modelType == "" {
				modelType = baseline.ModelType
			}
			d.CatalogDefault = &baseline
			if len(baseline.Capabilities) != 0 {
				d.Source = "catalog"
				d.Template.Capabilities = baseline.Capabilities
			}
		}
	}
	if modelType == "" {
		modelType = "other"
	}
	d.ModelType = modelType
	if d.Version > 0 {
		var t Template
		if updatedAt == nil || json.Unmarshal(saved, &t) != nil || t.ModelID != model {
			return Draft{}, ErrStorage
		}
		t = editableLegacyDraft(t)
		d.Source, d.Template, d.UpdatedAt = "saved", t, *updatedAt
	}
	return d, nil
}

// Present compatible legacy modes in the editor without changing revision
// history. Keep conflicting parameter/rule contracts for explicit review.
func editableLegacyDraft(t Template) Template {
	if len(t.Capabilities) == 1 {
		c := &t.Capabilities[0]
		switch c.ID {
		case "image_edit":
			c.ID, c.Label = "image_generation", "图片生成"
		case "video_image_to_video", "video_to_video":
			c.ID, c.Label = "video_generation", "视频生成"
		}
		return t
	}
	combined := Capability{}
	var inputs []MediaInput
	var transport string
	for _, c := range t.Capabilities {
		if len(c.Rules) != 0 {
			return t
		}
		switch c.ID {
		case "image_generation", "video_generation":
			if combined.ID != "" || len(c.Inputs) != 0 {
				return t
			}
			combined = c
		case "image_edit", "video_image_to_video", "video_to_video":
		default:
			return t
		}
	}
	if combined.ID == "" {
		return t // Multiple media-only modes would need an at-least-one rule.
	}
	for _, c := range t.Capabilities {
		if c.ID == combined.ID {
			continue
		}
		if !reflect.DeepEqual(c.Parameters, combined.Parameters) || c.Adapter != combined.Adapter || len(c.Inputs) != 1 ||
			((c.ID == "image_edit") != (combined.ID == "image_generation")) {
			return t
		}
		modeTransport := c.MediaInputTransport
		if modeTransport == "" {
			modeTransport = "multipart"
		}
		if transport != "" && modeTransport != transport {
			return t
		}
		transport = modeTransport
		in := c.Inputs[0]
		in.Required = false
		inputs = append(inputs, in)
	}
	combined.Inputs, combined.MediaInputTransport = inputs, transport
	combined.FieldOrder = nil // Legacy presets had no cross-field ordering.
	combined.Label = "图片生成"
	if combined.ID == "video_generation" {
		combined.Label = "视频生成"
	}
	// The split legacy forms never accepted both source groups in one request.
	if len(inputs) == 2 {
		combined.Rules = []Rule{{Type: "exclusive", Fields: []string{inputs[0].Name, inputs[1].Name}}}
	}
	merged := Template{SchemaVersion: t.SchemaVersion, ModelID: t.ModelID, Capabilities: []Capability{combined}}
	if ValidateEditable(merged) != nil {
		return t
	}
	return merged
}

func (s *Service) Save(ctx context.Context, operator string, expected int64, t Template) (Draft, error) {
	return s.SaveWithStatus(ctx, operator, expected, "", t)
}

func (s *Service) SaveWithStatus(ctx context.Context, operator string, expected int64, expectedStatus string, t Template) (Draft, error) {
	return s.SaveWithDescription(ctx, operator, expected, expectedStatus, t, nil)
}

func (s *Service) SaveWithDescription(ctx context.Context, operator string, expected int64, expectedStatus string, t Template, description *string) (Draft, error) {
	if s != nil && s.xiaoxiaoOnly {
		return Draft{}, ErrConflict // The combined current editor is the only writer.
	}
	if description != nil {
		value, valid := models.NormalizeOperatorPublicDescription(*description)
		if !valid {
			return Draft{}, ErrInvalid
		}
		description = &value
	}
	if err := ValidateEditable(t); err != nil {
		return Draft{}, err
	}
	if expected < 0 || expectedStatus != "" && expectedStatus != "published" && expectedStatus != "draft" {
		return Draft{}, ErrInvalid
	}
	if s == nil || s.pool == nil {
		return Draft{}, ErrStorage
	}
	raw, err := json.Marshal(t)
	if err != nil || len(raw) > 128<<10 {
		return Draft{}, ErrInvalid
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Draft{}, ErrStorage
	}
	defer tx.Rollback(ctx)
	combined, err := models.CurrentConfigurationAvailable(ctx, tx)
	if err != nil {
		return Draft{}, ErrStorage
	}
	if combined {
		return Draft{}, ErrConflict // The combined current configuration is now the only write path.
	}
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('model-capability-template:'||$1,0))`, t.ModelID); err != nil {
		return Draft{}, ErrStorage
	}
	var offeringID, status string
	if err = tx.QueryRow(ctx, `SELECT id::text,status FROM public.model_offerings WHERE id=public.offering_id_for_legacy_model_key($1) FOR UPDATE`, t.ModelID).Scan(&offeringID, &status); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrStorage
	}
	if status == "retired" {
		return Draft{}, ErrNotFound
	}
	if description != nil && offeringID == "" {
		return Draft{}, ErrNotFound
	}
	if expectedStatus != "" && (expectedStatus == "published") != (status == "published") {
		return Draft{}, ErrConflict
	}
	var modelType string
	if s.platformOnly {
		var stored Draft
		stored, err = readPlatformConfiguration(ctx, tx, t.ModelID)
		modelType = stored.ModelType
	} else {
		modelType, err = modelTypeForConfiguration(ctx, tx, t.ModelID)
	}
	if err != nil {
		return Draft{}, err
	}
	if modelType == "" {
		return Draft{}, ErrNotFound
	}
	if err := ValidateModelType(t, modelType); err != nil {
		return Draft{}, err
	}
	var current int64
	if err = tx.QueryRow(ctx, `SELECT COALESCE(MAX(version),0) FROM public.model_capability_template_versions WHERE model_id=$1`, t.ModelID).Scan(&current); err != nil {
		return Draft{}, ErrStorage
	}
	if current != expected {
		return Draft{}, ErrConflict
	}
	d := Draft{Version: current + 1, Status: "draft", Source: "saved", ModelType: modelType, Template: t}
	err = tx.QueryRow(ctx, `INSERT INTO public.model_capability_template_versions(model_id,version,specification,created_by,offering_id)
		SELECT $1,$2,$3,$4,NULLIF($5::text,'')::uuid
		FROM public.operators WHERE id=$4 AND status='active' RETURNING created_at`, t.ModelID, d.Version, raw, operator, offeringID).Scan(&d.UpdatedAt)
	if err != nil {
		return Draft{}, ErrStorage
	}
	if status == "published" {
		if err := models.ApplyPublishedConfiguration(ctx, tx, operator, offeringID, d.Version, raw); err != nil {
			return Draft{}, err
		}
		d.Status = "published"
	}
	if description != nil {
		if _, err := tx.Exec(ctx, `UPDATE public.model_offerings SET operator_public_description=$2 WHERE id=$1`, offeringID, *description); err != nil {
			return Draft{}, ErrStorage
		}
		d.PublicDescription = description
	}
	if tx.Commit(ctx) != nil {
		return Draft{}, ErrStorage
	}
	return d, nil
}

// Presets are editable starting points. Their sample ranges are not a claim
// about any specific upstream model and do not make a model callable.
func Presets() []Capability {
	prompt := Field{Name: "prompt", Label: "提示词", Type: "text"}
	size := Field{Name: "size", Label: "尺寸", Type: "enum", Options: []string{"1024x1024"}}
	ratio := Field{Name: "aspect_ratio", Label: "比例", Type: "enum", Options: []string{"1:1", "16:9", "9:16"}}
	duration := Field{Name: "duration_seconds", Label: "时长（秒）", Type: "integer"}
	video := MediaInput{Name: "videos", Label: "源视频", Required: true, MaxCount: 1, MaxBytes: 80_000_000, MIMETypes: []string{"video/mp4", "video/quicktime"}}
	generate := Capability{ID: "image_generation", Label: "图片生成", Adapter: "openai_image", Parameters: []Field{prompt, size}, Inputs: []MediaInput{}, Rules: []Rule{}}
	movie := Capability{ID: "video_generation", Label: "视频生成", Adapter: "aicost_video", Parameters: []Field{prompt, duration, ratio}, Inputs: []MediaInput{starterImageInput(false)}, Rules: []Rule{}}
	upscale := Capability{ID: "video_upscale", Label: "视频超分", Adapter: "aicost_video", Parameters: []Field{{Name: "resolution", Label: "目标分辨率", Type: "enum", Options: []string{"720p", "1080p"}}, {Name: "fps", Label: "帧率", Type: "integer"}}, Inputs: []MediaInput{video}, Rules: []Rule{}}
	return append([]Capability{generate, movie, upscale}, textPresets(prompt)...)
}

// One PNG/JPEG is an editable starting limit, not a verified upstream limit.
func starterImageInput(required bool) MediaInput {
	return MediaInput{Name: "images", Label: "参考图片", Required: required, MaxCount: 1, MaxBytes: 8 << 20, MIMETypes: []string{"image/png", "image/jpeg"}}
}

func textPresets(prompt Field) []Capability {
	return []Capability{
		{ID: "text_chat", Label: "文本 · Chat Completions", Adapter: "openai_chat", Parameters: []Field{prompt}, Inputs: []MediaInput{}, Rules: []Rule{}},
		{ID: "text_responses", Label: "文本 · Responses", Adapter: "openai_responses", Parameters: []Field{prompt}, Inputs: []MediaInput{}, Rules: []Rule{}},
		{ID: "text_claude", Label: "文本 · Claude Messages", Adapter: "claude_messages", Parameters: []Field{prompt}, Inputs: []MediaInput{}, Rules: []Rule{}},
		{ID: "text_gemini", Label: "文本 · Gemini", Adapter: "gemini_text", Parameters: []Field{prompt}, Inputs: []MediaInput{}, Rules: []Rule{}},
	}
}
