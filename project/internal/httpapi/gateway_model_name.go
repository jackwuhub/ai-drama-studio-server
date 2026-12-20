package httpapi

import (
	"context"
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

func displayPublicModelName(c *gin.Context, input, internal string) (string, error) {
	value, _ := c.Get(publicModelNamesContext)
	names, ok := value.(publicModelNames)
	if !ok {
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
	if name == "" || opaqueModelName(name) {
		name = "model"
	}
	return name, nil
}

func opaqueModelName(name string) bool {
	name = strings.ToLower(name)
	return strings.HasPrefix(name, "mdl-") || strings.HasPrefix(name, "mdl_")
}
