// Package skills manages private, revisioned Markdown instructions. Its public
// selection result must only be used inside the trusted server-side pipeline.
package skills

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid          = errors.New("invalid skill")
	ErrMissing          = errors.New("skill not found")
	ErrModelUnavailable = errors.New("one or more applicable models are not publicly approved")
)

type ModelIDValidator func(context.Context, []string) (bool, error)

type Draft struct {
	Name, Category, Purpose, Markdown string
	Tags                              []string
	ApplicableModels                  []string
	ApplicableCapabilities            []string
}
type Skill struct {
	ID, Name, Category, Purpose, Status, Markdown string
	Revision                                      int
	Tags                                          []string
	ApplicableModels                              []string
	ApplicableCapabilities                        []string
	CreatedAt, UpdatedAt                          time.Time
}
type Service struct {
	repo          repository
	modelValidate ModelIDValidator
}

func NewPostgresService(pool *pgxpool.Pool) Service {
	if pool == nil {
		return Service{}
	}
	return Service{repo: postgresRepository{pool: pool}}
}

func (s Service) Available() bool { return s.repo != nil }

func (s Service) repository() repository { return s.repo }

// WithModelIDValidator binds the reviewed public catalog check used by
// operator CRUD. A Skill with model-scoped applicability cannot be persisted
// unless this validator is configured and approves every public model ID.
func (s Service) WithModelIDValidator(validate ModelIDValidator) Service {
	s.modelValidate = validate
	return s
}

func (s Service) validateModels(ctx context.Context, modelIDs []string) error {
	if len(modelIDs) == 0 {
		return nil
	}
	if s.modelValidate == nil {
		return ErrModelUnavailable
	}
	approved, err := s.modelValidate(ctx, modelIDs)
	if err != nil {
		return err
	}
	if !approved {
		return ErrModelUnavailable
	}
	return nil
}

func valid(d Draft) error {
	if !utf8.ValidString(d.Markdown) || strings.TrimSpace(d.Markdown) == "" || len(d.Markdown) > 128*1024 || strings.TrimSpace(d.Name) == "" || len(d.Name) > 160 || strings.TrimSpace(d.Purpose) == "" || len(d.Purpose) > 4096 || (d.Category != "photography" && d.Category != "xianxia" && d.Category != "filter") || len(d.Tags) > 32 {
		return ErrInvalid
	}
	for _, tag := range d.Tags {
		if strings.TrimSpace(tag) == "" || len(tag) > 80 {
			return ErrInvalid
		}
	}
	for _, r := range d.Markdown {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return ErrInvalid
		}
	}
	if len(d.ApplicableModels) > 128 {
		return ErrInvalid
	}
	seenModels := map[string]bool{}
	for _, model := range d.ApplicableModels {
		if !validPromptToken(model) || seenModels[model] {
			return ErrInvalid
		}
		seenModels[model] = true
	}
	if len(d.ApplicableCapabilities) > 8 {
		return ErrInvalid
	}
	seenCapabilities := map[string]bool{}
	for _, capability := range d.ApplicableCapabilities {
		if !validCapability(capability) || seenCapabilities[capability] {
			return ErrInvalid
		}
		seenCapabilities[capability] = true
	}
	return nil
}

func validCapability(value string) bool {
	switch value {
	case "text", "image_generation", "image_edit", "video_generation":
		return true
	default:
		return false
	}
}

// ValidateDraft exposes the same validation contract for transport adapters
// and tests without exposing persistence details.
func ValidateDraft(d Draft) error { return valid(d) }
func normalizedTags(tags []string) []string {
	if tags == nil {
		return []string{}
	}
	return tags
}
func uuid() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func (s Service) Create(ctx context.Context, operatorID string, d Draft) (string, error) {
	return s.CreateWithStatus(ctx, operatorID, d, false)
}
func (s Service) CreateWithStatus(ctx context.Context, operatorID string, d Draft, publish bool) (string, error) {
	if !s.Available() {
		return "", ErrMissing
	}
	if err := valid(d); err != nil {
		return "", err
	}
	if err := s.validateModels(ctx, d.ApplicableModels); err != nil {
		return "", err
	}
	id, err := uuid()
	if err != nil {
		return "", err
	}
	status := "draft"
	if publish {
		status = "published"
	}
	if err = s.repository().create(ctx, id, operatorID, d, status); err != nil {
		return "", err
	}
	return id, nil
}
func (s Service) Update(ctx context.Context, operatorID, id string, d Draft) error {
	return s.UpdateWithStatus(ctx, operatorID, id, d, false)
}
func (s Service) UpdateWithStatus(ctx context.Context, operatorID, id string, d Draft, publish bool) error {
	_, err := s.UpdateAndGet(ctx, operatorID, id, d, publish)
	return err
}

// UpdateAndGet commits the new immutable revision and returns that exact
// revision from within the same transaction. The controller must return this
// value directly instead of doing a second read that can observe a later edit.
func (s Service) UpdateAndGet(ctx context.Context, operatorID, id string, d Draft, publish bool) (Skill, error) {
	if !s.Available() {
		return Skill{}, ErrMissing
	}
	if err := valid(d); err != nil {
		return Skill{}, err
	}
	if err := s.validateModels(ctx, d.ApplicableModels); err != nil {
		return Skill{}, err
	}
	next := "draft"
	if publish {
		next = "published"
	}
	return s.repository().update(ctx, operatorID, id, d, next)
}
func (s Service) List(ctx context.Context, limit, offset int) ([]Skill, error) {
	if !s.Available() {
		return nil, ErrMissing
	}
	if limit < 1 || limit > 100 || offset < 0 || offset > 100000 {
		return nil, ErrInvalid
	}
	return s.repository().list(ctx, limit, offset)
}
func (s Service) Detail(ctx context.Context, id string) (Skill, error) {
	if !s.Available() {
		return Skill{}, ErrMissing
	}
	return s.repository().detail(ctx, id)
}

// Select preserves the original smoke/service call surface. It remains a
// server-internal helper and must not be used for generation admission because
// it does not receive a resolved model ID for applicable_models checks.
func (s Service) Select(ctx context.Context, category, description string) (string, []Skill, error) {
	if !s.Available() {
		return "", nil, ErrMissing
	}
	if !validPromptToken(category) || (category != "photography" && category != "xianxia" && category != "filter") {
		return "", nil, ErrInvalid
	}
	candidates, err := s.repository().selectPublished(ctx, category)
	if err != nil {
		return "", nil, err
	}
	selected := selectPromptSkillsForCategory(description, category, candidates)
	if len(selected) == 0 {
		return description, nil, nil
	}
	return description, selected, nil
}

func (s Service) SetStatus(ctx context.Context, operatorID, id, action string) error {
	if !s.Available() {
		return ErrMissing
	}
	var next, allowed string
	switch action {
	case "publish":
		next, allowed = "published", "draft,unpublished"
	case "unpublish":
		next, allowed = "unpublished", "published"
	case "delete":
		next, allowed = "deleted", "draft,published,unpublished"
	default:
		return ErrInvalid
	}
	return s.repository().setStatus(ctx, operatorID, id, next, allowed)
}

func Match(description string, candidates []Skill) *Skill {
	input := strings.ToLower(description)
	for i := range candidates {
		if candidates[i].Status != "published" {
			continue
		}
		for _, tag := range candidates[i].Tags {
			if strings.TrimSpace(tag) != "" && strings.Contains(input, strings.ToLower(tag)) {
				return &candidates[i]
			}
		}
	}
	return nil
}
