package apikey

import (
	"context"
	"errors"
	"time"

	"ai-drama-studio-server/internal/models"
)

var ErrCatalogUnavailable = errors.New("platform key model catalog unavailable")
var ErrPublicModelNotFound = errors.New("model is not available for platform key")

// ModelEntry is the narrow, public model listing projection. It intentionally
// has no upstream identifier, price, internal reference or Skill. Media controls
// are selected by name from the already sanitized published specification.
type ModelEntry struct {
	MaxOutputTokens uint64                 `json:"max_output_tokens,omitempty"`
	ID              string                 `json:"id"`
	Object          string                 `json:"object"`
	Created         int64                  `json:"created"`
	OwnedBy         string                 `json:"owned_by"`
	Name            string                 `json:"-"`
	Published       time.Time              `json:"-"`
	Capability      string                 `json:"capability"`
	Modes           []string               `json:"modes"`
	API             []models.APICapability `json:"api"`
	Parameters      map[string]any         `json:"parameters,omitempty"`
}

// ListModelsWithSecret authenticates the platform Key and intersects its
// current offering whitelist with independently reviewed public models. This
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
	result := make([]ModelEntry, 0, len(public))
	for _, item := range public {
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
	entry := ModelEntry{ID: item.ID, Object: "model", OwnedBy: "platform", Created: created,
		Name: item.Name, Published: item.PublishedAt, Capability: item.Capability, Modes: item.Modes, API: item.API, MaxOutputTokens: item.MaxOutputTokens}
	switch item.Capability {
	case "image_generation", "image_edit", "video_generation":
		entry.Parameters = make(map[string]any)
		for _, name := range []string{"count", "n", "size", "quality", "output_format", "moderation", "seconds", "duration", "resolution", "aspect_ratio"} {
			if value, ok := item.Parameters[name]; ok {
				entry.Parameters[name] = value
			}
		}
		// Optional video wire fields accepted by the gateway even when no
		// per-model quote spec exists. These are not verified upstream choices.
		if item.Capability == "video_generation" {
			if _, ok := entry.Parameters["count"]; !ok && item.Price.Unit == "request" {
				entry.Parameters["count"] = map[string]any{"minimum": 1, "maximum": 30, "gateway_only": true}
			}
			for name, values := range map[string][]string{
				"resolution":   {"480p", "720p", "1080p", "1440P", "1k", "2k"},
				"aspect_ratio": {"16:9", "9:16", "1:1", "4:3", "3:4", "21:9", "2:3", "3:2"},
			} {
				if _, ok := entry.Parameters[name]; !ok {
					entry.Parameters[name] = map[string]any{"values": values, "gateway_only": true}
				}
			}
		}
	}
	return entry
}

// FindModelWithSecret never looks up an unreviewed upstream identifier or
// exposes whether an unavailable model exists in another Key's whitelist.
func (s *Service) FindModelWithSecret(ctx context.Context, secret, publicID string, catalog models.PublicStore) (ModelEntry, error) {
	key, allowed, err := s.catalogAccess(ctx, secret, catalog)
	if err != nil {
		return ModelEntry{}, err
	}
	item, err := catalog.FindPublic(ctx, key.ID, allowed, time.Now().UTC(), publicID)
	if errors.Is(err, models.ErrPublicModelNotFound) {
		return ModelEntry{}, ErrPublicModelNotFound
	}
	if err != nil {
		return ModelEntry{}, ErrCatalogUnavailable
	}
	return catalogEntry(item), nil
}
