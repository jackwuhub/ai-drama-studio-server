package httpapi

import (
	"context"
	"regexp"
	"strings"

	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

const publicModelNamesContext = "catalog.public-model-names"

type publicModelNames interface {
	ResolveCallName(ctx context.Context, input string) (string, error)
	PublicCallName(ctx context.Context, internal string) (string, error)
}

func withPublicModelNames(catalog models.PublicStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		if catalog.Available() {
			c.Set(publicModelNamesContext, catalog)
		}
	}
}

func resolvePublicModelName(c *gin.Context, input string) (string, error) {
	value, _ := c.Get(publicModelNamesContext)
	if names, ok := value.(publicModelNames); ok {
		return names.ResolveCallName(c.Request.Context(), input)
	}
	return input, nil
}

func resolveAcceptedPublicModel(c *gin.Context, input string) (models.AcceptedModel, error) {
	value, _ := c.Get(publicModelNamesContext)
	if resolver, ok := value.(interface {
		ResolveAcceptedModel(context.Context, string) (models.AcceptedModel, error)
	}); ok {
		return resolver.ResolveAcceptedModel(c.Request.Context(), input)
	}
	id, err := resolvePublicModelName(c, input)
	return models.AcceptedModel{LegacyID: id}, err
}

func displayPublicModelName(c *gin.Context, input, internal string) (string, error) {
	value, _ := c.Get(publicModelNamesContext)
	names, ok := value.(publicModelNames)
	if !ok {
		if modelUUID.MatchString(input) {
			return "model", nil
		}
		return input, nil
	}
	name := input
	if input == internal {
		var err error
		name, err = names.PublicCallName(c.Request.Context(), internal)
		if err != nil {
			return "", err
		}
	}
	// Old catalog rows may not yet have an alias. Never echo an opaque ID.
	if name == "" || legacyOpaqueModelName(name) || (name == internal && modelUUID.MatchString(name)) {
		name = "model"
	}
	return name, nil
}

// For current requests, resolution already authenticated the exact registered
// name. Do not look it up again by a compatibility ID after a potential rebind.
func displayAcceptedModelName(c *gin.Context, input string, target models.AcceptedModel) (string, error) {
	if target.OfferingID != "" && target.CallName == input && target.CallName != "" {
		return target.CallName, nil
	}
	return displayPublicModelName(c, input, target.LegacyID)
}

func opaqueModelName(name string) bool {
	return modelUUID.MatchString(name) || legacyOpaqueModelName(name)
}

var modelUUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func legacyOpaqueModelName(name string) bool {
	name = strings.ToLower(name)
	return strings.HasPrefix(name, "mdl-") || strings.HasPrefix(name, "mdl_")
}
