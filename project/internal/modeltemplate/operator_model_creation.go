package modeltemplate

import (
	"context"
	"encoding/json"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
)

type CreateOperatorModelInput struct {
	CatalogPrice      *models.PriceDraftInput
	OperatorDeclared  *models.ManualAICostModel
	Template          Template
	PublicDescription *string
}

type CreatedOperatorModel struct {
	Configuration models.CurrentConfiguration
	Template      Draft
	PublicModelID string
	View          OperatorModelConfigurationView
}

// CreateOperatorModel confirms the operator's complete first save. No price,
// template, or offering is saved until all parts can commit together.
func (s *Service) CreateOperatorModel(ctx context.Context, catalog models.CatalogStore, operator, scope string, input CreateOperatorModelInput) (CreatedOperatorModel, error) {
	var result CreatedOperatorModel
	if s == nil || s.pool == nil {
		return result, ErrStorage
	}
	description := ""
	if input.PublicDescription != nil {
		var ok bool
		description, ok = models.NormalizeOperatorPublicDescription(*input.PublicDescription)
		if !ok {
			return result, ErrInvalid
		}
	}
	candidate, err := catalog.PrepareOperatorModelCreation(ctx, operator, scope, input.CatalogPrice, input.OperatorDeclared)
	if err != nil {
		return result, err
	}
	template := input.Template
	publicID := candidate.PublicModelID()
	if template.ModelID != "" && template.ModelID != publicID {
		return result, ErrInvalid
	}
	template.ModelID = publicID
	if err := ValidateOperatorFields(template); err != nil {
		return result, err
	}
	raw, err := json.Marshal(template)
	if err != nil || len(raw) > 128<<10 {
		return result, ErrInvalid
	}
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var err error
		executable := Validate(template) == nil && ValidateModelType(Template{ModelID: candidate.UpstreamModelID(), Capabilities: template.Capabilities}, candidate.ModelType()) == nil
		result.Configuration, err = candidate.WriteInitialConfiguration(ctx, tx, raw, description, executable)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(result.Configuration.Specification, &template); err != nil {
			return ErrStorage
		}
		if template.ModelID != result.Configuration.OfferingID {
			return ErrStorage
		}
		identity, err := readOperatorModelIdentity(ctx, tx, result.Configuration.OfferingID, false)
		if err != nil {
			return err
		}
		publicID = identity.modelID
		result.View, err = operatorModelView(operatorModelIdentity{
			offeringID: result.Configuration.OfferingID, modelID: publicID, upstreamID: candidate.UpstreamModelID(),
			status: "unpublished", modelType: candidate.ModelType(), description: description,
		}, result.Configuration, "")
		return err
	})
	if err != nil {
		return CreatedOperatorModel{}, err
	}
	result.PublicModelID = publicID
	template.ModelID = publicID // Legacy editor DTO; persisted configuration stores only the offering UUID.
	result.Template = Draft{
		Version: result.Configuration.Revision, Status: "draft", Source: "saved", ModelType: candidate.ModelType(), Template: template,
		UpdatedAt: result.Configuration.SavedAt, PublicDescription: &description,
	}
	return result, nil
}
