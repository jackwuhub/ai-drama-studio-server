package models

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ResolveCallName is the legacy/history helper. It does not authorize an
// offering; public catalog and generation entry points must use strict name
// resolution on schemas with offering-bound call names.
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

// ResolveCallNameOffering is an exact lookup of the recorded name (primary or
// alias), without accepting internal IDs or making any admission decision.
// The caller must still enforce publication, capability and Key access.
func (s PublicStore) ResolveCallNameOffering(ctx context.Context, input string) (string, error) {
	if !validIdentifier(input, 160) {
		return "", ErrPublicModelNotFound
	}
	if !s.Available() {
		return "", ErrCatalogStorage
	}
	available, err := s.repo.offeringCallNamesAvailable(ctx)
	if err != nil {
		return "", ErrCatalogStorage
	}
	if !available {
		return "", ErrReviewUnavailable
	}
	offering, err := s.repo.offeringIDByCallName(ctx, input)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrPublicModelNotFound
	}
	if err != nil || !validCatalogUUID(offering) {
		return "", ErrCatalogStorage
	}
	return offering, nil
}

// AcceptedModel is a server-side resolution, not a public request field.
// LegacyID preserves the existing request fingerprint and protocol shape; it
// does not select the model when OfferingID is populated. Older schema
// fallback has no OfferingID or CallName.
type AcceptedModel struct {
	OfferingID, LegacyID, CallName string
	UpscaleResolution              string
}

func (s PublicStore) ResolveAcceptedModel(ctx context.Context, input string) (AcceptedModel, error) {
	if !validIdentifier(input, 160) {
		return AcceptedModel{}, ErrPublicModelNotFound
	}
	if !s.Available() {
		if s.repo.xiaoxiaoOnly {
			return AcceptedModel{}, ErrCatalogStorage
		}
		return AcceptedModel{LegacyID: input}, nil
	}
	available, err := s.repo.offeringCallNamesAvailable(ctx)
	if err != nil {
		return AcceptedModel{}, ErrCatalogStorage
	}
	if !available {
		if s.repo.xiaoxiaoOnly {
			return AcceptedModel{}, ErrPublicModelNotFound
		}
		id, err := s.ResolveCallName(ctx, input)
		return AcceptedModel{LegacyID: id}, err
	}
	target, rawModel, scope, err := s.repo.resolveAcceptedModel(ctx, input)
	if errors.Is(err, pgx.ErrNoRows) {
		return AcceptedModel{}, ErrPublicModelNotFound
	}
	if err != nil || !validCatalogUUID(target.OfferingID) || !validIdentifier(target.LegacyID, 160) || target.CallName != input {
		return AcceptedModel{}, ErrCatalogStorage
	}
	if scope == AICostCatalogScope && !aicostRuntimeEnabled(ctx) ||
		s.repo.xiaoxiaoOnly && scope != XiaoxiaoCatalogScope && scope != AICostCatalogScope {
		return AcceptedModel{}, ErrPublicModelNotFound
	}
	if scope == AICostPrimaryScope {
		target.UpscaleResolution = VideoUpscaleResolution(rawModel)
	}
	return target, nil
}

// VideoUpscale selects the special protocol affinity from the resolved
// offering's trusted upstream model and channel, not the requested alias.
func (m AcceptedModel) VideoUpscale(legacyID string) string {
	if m.OfferingID != "" {
		return m.UpscaleResolution
	}
	return VideoUpscaleResolution(legacyID)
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

// PublicCallNamesByOffering uses the stored offering identity, never the current
// owner of a historically used name. A retired offering without a primary name
// has no entry. On pre-72 installations only, use the legacy catalog projection.
func (s PublicStore) PublicCallNamesByOffering(ctx context.Context, offerings []string) (map[string]string, error) {
	ids := make([]string, 0, len(offerings))
	for _, id := range offerings {
		if !validCatalogUUID(id) {
			return nil, ErrCatalogInput
		}
		ids = append(ids, strings.ToLower(id))
	}
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	if !s.Available() {
		return nil, ErrCatalogStorage
	}
	available, err := s.repo.offeringCallNamesAvailable(ctx)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	query := offeringCallNamesSQL
	if !available {
		legacy, err := s.repo.publicCallNamesAvailable(ctx)
		if err != nil {
			return nil, ErrCatalogStorage
		}
		query = preCallNamesOfferingSQL
		if legacy {
			query = legacyOfferingCallNamesSQL
		}
	}
	names, err := s.repo.readPublicCallNames(ctx, query, ids)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	result := make(map[string]string, len(names))
	for i, id := range ids {
		if name := names[id]; name != "" && !legacyOpaqueCatalogID(name) && (available || !validCatalogUUID(name)) {
			result[offerings[i]] = name
		}
	}
	return result, nil
}

func (s PublicStore) PublicCallNameByOffering(ctx context.Context, offering string) (string, error) {
	names, err := s.PublicCallNamesByOffering(ctx, []string{offering})
	return names[offering], err
}

func legacyOpaqueCatalogID(id string) bool {
	lower := strings.ToLower(id)
	return strings.HasPrefix(lower, "mdl-") || strings.HasPrefix(lower, "mdl_")
}
