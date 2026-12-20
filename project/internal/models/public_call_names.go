package models

import "context"

// ResolveCallName converts a public name to the stable internal identifier.
// It does not authorize an offering: the caller must still check its normal
// publication, capability and credential rules.
func (s PublicStore) ResolveCallName(ctx context.Context, input string) (string, error) {
	if input == "" {
		return input, nil
	}
	enabled, err := s.repo.publicCallNamesAvailable(ctx)
	if err != nil {
		return "", ErrCatalogStorage
	}
	if !enabled {
		return input, nil
	}
	result, err := s.repo.resolveCallName(ctx, input)
	if err != nil {
		return "", ErrCatalogStorage
	}
	return result, nil
}

// PublicCallNames projects presentation identifiers without changing any
// underlying offering, ACL, quote, task or pricing references.
func (s PublicStore) PublicCallNames(ctx context.Context, ids []string) (map[string]string, error) {
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	enabled, err := s.repo.publicCallNamesAvailable(ctx)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	if !enabled {
		names := make(map[string]string, len(ids))
		for _, id := range ids {
			names[id] = id
		}
		return names, nil
	}
	names, err := s.repo.publicCallNames(ctx, ids)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	return names, nil
}

func (s PublicStore) PublicCallName(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	names, err := s.PublicCallNames(ctx, []string{id})
	return names[id], err
}
