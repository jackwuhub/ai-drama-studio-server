package modeltemplate

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("capability template not found")
	ErrConflict = errors.New("capability template version conflict")
	ErrStorage  = errors.New("capability template storage unavailable")
)

type Draft struct {
	Version   int64     `json:"version"`
	Status    string    `json:"status"`
	Template  Template  `json:"template"`
	UpdatedAt time.Time `json:"updated_at"`
}
type Service struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }
func (s *Service) Read(ctx context.Context, model string) (Draft, error) {
	if s == nil || s.pool == nil {
		return Draft{}, ErrStorage
	}
	var d Draft
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT version,specification,created_at FROM public.model_capability_template_versions WHERE model_id=$1 ORDER BY version DESC LIMIT 1`, model).Scan(&d.Version, &raw, &d.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{Status: "draft", Template: Template{SchemaVersion: SchemaVersion, ModelID: model, Capabilities: []Capability{}}}, nil
	}
	if err != nil || json.Unmarshal(raw, &d.Template) != nil {
		return Draft{}, ErrStorage
	}
	d.Status = "draft"
	return d, nil
}
func (s *Service) Save(ctx context.Context, operator string, expected int64, t Template) (Draft, error) {
	if err := Validate(t); err != nil {
		return Draft{}, err
	}
	if expected < 0 {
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
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('model-capability-template:'||$1,0))`, t.ModelID); err != nil {
		return Draft{}, ErrStorage
	}
	var exists bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.model_offerings WHERE upstream_model_id=$1)
		OR EXISTS(SELECT 1 FROM public.upstream_catalog_snapshots s CROSS JOIN LATERAL jsonb_array_elements(s.payload->'data'->'models') m WHERE m->>'model_name'=$1)`, t.ModelID).Scan(&exists)
	if err != nil {
		return Draft{}, ErrStorage
	}
	if !exists {
		return Draft{}, ErrNotFound
	}
	var current int64
	if err = tx.QueryRow(ctx, `SELECT COALESCE(MAX(version),0) FROM public.model_capability_template_versions WHERE model_id=$1`, t.ModelID).Scan(&current); err != nil {
		return Draft{}, ErrStorage
	}
	if current != expected {
		return Draft{}, ErrConflict
	}
	d := Draft{Version: current + 1, Status: "draft", Template: t}
	err = tx.QueryRow(ctx, `INSERT INTO public.model_capability_template_versions(model_id,version,specification,created_by)
		SELECT $1,$2,$3,$4 FROM public.operators WHERE id=$4 AND status='active' RETURNING created_at`, t.ModelID, d.Version, raw, operator).Scan(&d.UpdatedAt)
	if err != nil {
		return Draft{}, ErrStorage
	}
	if tx.Commit(ctx) != nil {
		return Draft{}, ErrStorage
	}
	return d, nil
}

// Presets are editable starting points. Their sample ranges are not a claim
// about any specific upstream model and do not make a model callable.
func Presets() []Capability {
	prompt := Field{Name: "prompt", Label: "提示词", Type: "text", Required: true}
	size := Field{Name: "size", Label: "尺寸", Type: "enum", Options: []string{"1024x1024"}}
	ratio := Field{Name: "aspect_ratio", Label: "比例", Type: "enum", Options: []string{"1:1", "16:9", "9:16"}}
	duration := Field{Name: "duration_seconds", Label: "时长（秒）", Type: "integer"}
	image := MediaInput{Name: "images", Label: "参考图片", MaxCount: 1, MaxBytes: 8 << 20, MIMETypes: []string{"image/png", "image/jpeg"}}
	video := MediaInput{Name: "videos", Label: "源视频", Required: true, MaxCount: 1, MaxBytes: 80 << 20, MIMETypes: []string{"video/mp4", "video/quicktime"}}
	generate := Capability{ID: "image_generation", Label: "文生图", Adapter: "openai_image", Parameters: []Field{prompt, size}, Inputs: []MediaInput{}, Rules: []Rule{}}
	edit := Capability{ID: "image_edit", Label: "图生图", Adapter: "openai_image", Parameters: []Field{prompt, size}, Inputs: []MediaInput{image}, Rules: []Rule{}}
	edit.Inputs[0].Required = true
	movie := Capability{ID: "video_generation", Label: "视频生成", Adapter: "aicost_video", Parameters: []Field{prompt, duration, ratio}, Inputs: []MediaInput{image}, Rules: []Rule{}}
	upscale := Capability{ID: "video_upscale", Label: "视频超分", Adapter: "aicost_video", Parameters: []Field{{Name: "resolution", Label: "目标分辨率", Type: "enum", Options: []string{"720p", "1080p"}}, {Name: "fps", Label: "帧率", Type: "integer"}}, Inputs: []MediaInput{video}, Rules: []Rule{}}
	return []Capability{generate, edit, movie, upscale}
}
