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

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid          = errors.New("invalid skill")
	ErrMissing          = errors.New("skill not found")
	ErrModelUnavailable = errors.New("one or more applicable models are not publicly approved")
)

type modelIDResolver func(context.Context, string, time.Time) (string, error)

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
	repo         repository
	resolveModel modelIDResolver
}

func NewPostgresService(pool *pgxpool.Pool) Service {
	if pool == nil {
		return Service{}
	}
	catalog := models.NewPublicStore(pool)
	return Service{repo: postgresRepository{pool: pool}, resolveModel: func(ctx context.Context, input string, now time.Time) (string, error) {
		// The operator can select an offering UUID, or supply an exact legacy
		// platform ID. Never turn a mutable call name into a saved grant.
		var item models.PublicModel
		var err error
		if snapshotUUID.MatchString(input) {
			item, err = catalog.FindPublicByOffering(ctx, "", nil, now, input)
		} else {
			item, err = catalog.FindPublic(ctx, "", nil, now, input)
		}
		if errors.Is(err, models.ErrPublicModelNotFound) {
			return "", ErrModelUnavailable
		}
		return item.OfferingID, err
	}}
}

func (s Service) Available() bool { return s.repo != nil }

func (s Service) repository() repository { return s.repo }

func (s Service) normalizeModels(ctx context.Context, modelIDs []string) ([]string, error) {
	if len(modelIDs) == 0 {
		return nil, nil
	}
	if s.resolveModel == nil {
		return nil, ErrModelUnavailable
	}
	now := time.Now().UTC()
	result := make([]string, 0, len(modelIDs))
	seen := make(map[string]bool, len(modelIDs))
	for _, input := range modelIDs {
		offeringID, err := s.resolveModel(ctx, input, now)
		if err != nil {
			return nil, err
		}
		if !snapshotUUID.MatchString(offeringID) {
			return nil, ErrModelUnavailable
		}
		offeringID = strings.ToLower(offeringID)
		if snapshotUUID.MatchString(input) && !strings.EqualFold(input, offeringID) {
			return nil, ErrModelUnavailable
		}
		if seen[offeringID] {
			return nil, ErrInvalid
		}
		seen[offeringID] = true
		result = append(result, offeringID)
	}
	return result, nil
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
	applicableModels, err := s.normalizeModels(ctx, d.ApplicableModels)
	if err != nil {
		return "", err
	}
	d.ApplicableModels = applicableModels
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
	applicableModels, err := s.normalizeModels(ctx, d.ApplicableModels)
	if err != nil {
		return Skill{}, err
	}
	d.ApplicableModels = applicableModels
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
// it only considers unrestricted Skills without a resolved offering UUID.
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
	selected := selectPromptSkillsForCategory(description, category, unrestrictedSkills(candidates))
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
		if candidates[i].Status != "published" || !candidates[i].appliesToOffering("") {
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
