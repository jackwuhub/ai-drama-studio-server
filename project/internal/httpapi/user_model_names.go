package httpapi

import (
	"context"
	"regexp"
)

var internalUserModelToken = regexp.MustCompile(`(?i)\bmdl[-_][a-z0-9]`)

func projectUserModelLabel(label, callName string) string {
	if internalUserModelToken.MatchString(label) {
		if callName != "" {
			return callName
		}
		return "model"
	}
	return label
}

type offeringNameCatalog interface {
	Available() bool
	PublicCallNamesByOffering(context.Context, []string) (map[string]string, error)
}

func firstOfferingNameCatalog(catalogs []offeringNameCatalog) offeringNameCatalog {
	if len(catalogs) == 0 || catalogs[0] == nil || !catalogs[0].Available() {
		return nil
	}
	return catalogs[0]
}

func projectOfferingHistory[T any](ctx context.Context, catalog offeringNameCatalog, rows []T, fields func(*T) (string, *string, *string)) error {
	ids := make([]string, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for i := range rows {
		id, _, _ := fields(&rows[i])
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	var names map[string]string
	if catalog != nil && catalog.Available() && len(ids) != 0 {
		var err error
		names, err = catalog.PublicCallNamesByOffering(ctx, ids)
		if err != nil {
			return err
		}
	}
	for i := range rows {
		id, name, label := fields(&rows[i])
		*name = names[id]
		if opaqueModelName(*name) {
			*name = ""
		}
		if label != nil {
			if walletModelUUID.MatchString(*label) {
				*label = "model"
			}
			*label = projectUserModelLabel(*label, *name)
		}
	}
	return nil
}
