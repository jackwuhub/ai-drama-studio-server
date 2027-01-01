package apikey

import (
	"context"
	"errors"
	"strings"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
)

var ErrCatalogUnavailable = errors.New("platform key model catalog unavailable")
var ErrPublicModelNotFound = errors.New("model is not available for platform key")

// ModelEntry is the narrow, public model listing projection. It intentionally
// has no upstream identifier, internal reference or private prompt. Media controls
// are selected by name from the already sanitized published specification.
type ModelEntry struct {
	ParameterPairs []pricing.ParameterPairRule `json:"parameter_pairs,omitempty"`
	ID             string                      `json:"id"`
	Object         string                      `json:"object"`
	Created        int64                       `json:"created"`
	OwnedBy        string                      `json:"owned_by"`
	Name           string                      `json:"name"`
	Description    string                      `json:"description,omitempty"`
	Icon           string                      `json:"icon,omitempty"`
	Published      time.Time                   `json:"-"`
	Capability     string                      `json:"capability"`
	Modes          []string                    `json:"modes"`
	API            []models.APICapability      `json:"api"`
	Price          models.PublicPrice          `json:"price"`
	Parameters     map[string]any              `json:"parameters,omitempty"`
}

// ListModelsWithSecret authenticates the platform Key and intersects its
// current model authorization with independently reviewed public models. This
// read grants no generation, quote or membership entitlement.
func (s *Service) ListModelsWithSecret(ctx context.Context, secret string, catalog models.PublicStore) ([]ModelEntry, error) {
	key, allowed, err := s.catalogAccess(ctx, secret, catalog)
	if err != nil {
		return nil, err
	}
	public, err := catalog.ListPublic(ctx, key.ID, allowed, time.Now().UTC())
	if err != nil {
		return nil, ErrCatalogUnavailable
	}
	ids := make([]string, 0, len(public))
	for _, item := range public {
		ids = append(ids, item.OfferingID)
	}
	names, err := catalog.PublicCallNamesByOffering(ctx, ids)
	if err != nil {
		return nil, ErrCatalogUnavailable
	}
	result := make([]ModelEntry, 0, len(public))
	for _, item := range public {
		item.ID = names[item.OfferingID]
		if item.ID == "" {
			continue
		}
		result = append(result, catalogEntry(item))
	}
	return result, nil
}

func (s *Service) catalogAccess(ctx context.Context, secret string, catalog models.PublicStore) (Key, map[string]bool, error) {
	key, err := s.Authenticate(ctx, secret)
	if err != nil {
		return Key{}, nil, err
	}
	if !catalog.Available() {
		return Key{}, nil, ErrCatalogUnavailable
	}
	offerings, err := s.AllowedOfferings(ctx, key.UserID, key.ID)
	if err != nil {
		return Key{}, nil, ErrCatalogUnavailable
	}
	allowed := make(map[string]bool, len(offerings))
	for _, id := range offerings {
		allowed[id] = true
	}
	return key, allowed, nil
}

func catalogEntry(item models.PublicModel) ModelEntry {
	created := int64(0)
	if !item.PublishedAt.IsZero() {
		created = item.PublishedAt.Unix()
	}
	entry := ModelEntry{
		ID: item.ID, Object: "model", OwnedBy: "platform", Created: created,
		Name: item.Name, Description: item.Description, Icon: item.Icon, Published: item.PublishedAt,
		Capability: item.Capability, Modes: item.Modes, API: item.API, Price: item.Price,
		ParameterPairs: item.ParameterPairs,
	}
	// PublicStore supplies the reviewed projection. Exclude internal fields
	// defensively if a caller ever supplies an unreviewed parameter map.
	entry.Parameters = make(map[string]any, len(item.Parameters))
	for name, value := range item.Parameters {
		key := strings.ToLower(name)
		if key == "count" || strings.Contains(key, "internal") || strings.Contains(key, "secret") ||
			strings.Contains(key, "provider") || strings.Contains(key, "credential") || strings.Contains(key, "cost") {
			continue
		}
		entry.Parameters[name] = value
	}
	return entry
}

// FindModelWithSecret never looks up an unreviewed upstream identifier or
// exposes whether an unavailable model is authorized for another Key.
func (s *Service) FindModelWithSecret(ctx context.Context, secret, publicID string, catalog models.PublicStore) (ModelEntry, error) {
	key, allowed, err := s.catalogAccess(ctx, secret, catalog)
	if err != nil {
		return ModelEntry{}, err
	}
	item, err := catalog.FindPublicByCallName(ctx, key.ID, allowed, time.Now().UTC(), publicID)
	if errors.Is(err, models.ErrPublicModelNotFound) {
		return ModelEntry{}, ErrPublicModelNotFound
	}
	if err != nil {
		return ModelEntry{}, ErrCatalogUnavailable
	}
	item.ID, err = catalog.PublicCallNameByOffering(ctx, item.OfferingID)
	if err != nil {
		return ModelEntry{}, ErrCatalogUnavailable
	}
	if item.ID == "" {
		return ModelEntry{}, ErrPublicModelNotFound
	}
	return catalogEntry(item), nil
}
