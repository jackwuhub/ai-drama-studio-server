package httpapi

import (
	"context"
	"regexp"
)

type userModelNameCatalog interface {
	Available() bool
	PublicCallNames(context.Context, []string) (map[string]string, error)
	ResolveCallName(context.Context, string) (string, error)
}

var internalUserModelToken = regexp.MustCompile(`(?i)\bmdl[-_][a-z0-9]`)

func activeUserModelCatalog(catalogs []userModelNameCatalog) userModelNameCatalog {
	if len(catalogs) == 0 || catalogs[0] == nil || !catalogs[0].Available() {
		return nil
	}
	return catalogs[0]
}

// Keep the internal ID out of user responses even if a historical model has
// no call name. Do not turn it into another model's lookup key.
func projectUserModelID(id string, names map[string]string) string {
	if name, ok := names[id]; ok && name != "" {
		id = name
	}
	if opaqueModelName(id) {
		return ""
	}
	return id
}

func projectUserModelLabel(label, callName string) string {
	if internalUserModelToken.MatchString(label) {
		if callName != "" {
			return callName
		}
		return "model"
	}
	return label
}

func projectUserModelRows[T any](ctx context.Context, catalog userModelNameCatalog, rows []T, fields func(*T) (*string, *string)) error {
	if catalog == nil || len(rows) == 0 {
		return nil
	}
	ids := make([]string, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for i := range rows {
		id, _ := fields(&rows[i])
		if *id != "" && !seen[*id] {
			seen[*id] = true
			ids = append(ids, *id)
		}
	}
	var names map[string]string
	if len(ids) > 0 {
		var err error
		names, err = catalog.PublicCallNames(ctx, ids)
		if err != nil {
			return err
		}
	}
	for i := range rows {
		id, label := fields(&rows[i])
		projected := projectUserModelID(*id, names)
		if label != nil {
			*label = projectUserModelLabel(*label, projected)
		}
		*id = projected
	}
	return nil
}
