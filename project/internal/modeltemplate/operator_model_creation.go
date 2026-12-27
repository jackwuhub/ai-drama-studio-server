package modeltemplate

import (
	"context"
	"encoding/json"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
)

type CreateOperatorModelInput struct {
	ModelID                 string        `json:"model_id"`
	RequestProtocol         string        `json:"request_protocol"`
	SnapshotID              string        `json:"snapshot_id,omitempty"`
	MarkupPercent           *string       `json:"markup_percent,omitempty"`
	PriceMode               string        `json:"price_mode,omitempty"`
	PricingRule             *pricing.Rule `json:"pricing_rule,omitempty"`
	ExpectedRevision        *int64        `json:"expected_revision,omitempty"`
	ExpectedToken           string        `json:"expected_config_token,omitempty"`
	ExpectedCatalogSequence int64         `json:"expected_catalog_sequence,omitempty"`
	RemovedProtocols        []string      `json:"removed_request_protocols,omitempty"`
	Template                Template      `json:"template"`
	PublicDescription       *string       `json:"public_description,omitempty"`
	// Retained for internal callers/tests only. The HTTP entry requires an
	// explicit operator choice and cannot supply either legacy price payload.
	CatalogPrice     *models.PriceDraftInput
	OperatorDeclared *models.ManualAICostModel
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
	if s.xiaoxiaoOnly && (scope != models.XiaoxiaoCatalogScope && scope != models.AICostCatalogScope || input.RequestProtocol == "") {
		return result, ErrInvalid
	}
	if scope == models.AICostCatalogScope && (input.RequestProtocol == "" || !input.Template.PlatformOwned || input.SnapshotID != "" ||
		input.ExpectedCatalogSequence != 0 || !validAICostPriceEdit(input.PriceMode, input.PricingRule, input.MarkupPercent)) {
		return result, ErrInvalid
	}
	description := ""
	if input.PublicDescription != nil {
		var ok bool
		description, ok = models.NormalizeOperatorPublicDescription(*input.PublicDescription)
		if !ok {
			return result, ErrInvalid
		}
	}
	var candidate models.PreparedOperatorModelCreation
	var err error
	if input.RequestProtocol != "" {
		if input.ExpectedRevision != nil && (*input.ExpectedRevision < 0 || *input.ExpectedRevision > 0 && input.ExpectedToken == "") ||
			input.ExpectedRevision == nil && len(input.RemovedProtocols) != 0 ||
			input.CatalogPrice != nil || input.OperatorDeclared != nil || input.MarkupPercent != nil && input.PricingRule != nil &&
			input.PriceMode != "follow" && scope != models.AICostCatalogScope {
			return result, ErrInvalid
		}
		candidate, err = catalog.PrepareExplicitOperatorModelCreation(ctx, operator, scope, input.ModelID, input.SnapshotID, input.RequestProtocol, input.ExpectedRevision != nil)
	} else {
		candidate, err = catalog.PrepareOperatorModelCreation(ctx, operator, scope, input.CatalogPrice, input.OperatorDeclared)
	}
	if err != nil {
		return result, err
	}
	template := input.Template
	publicID := candidate.PublicModelID()
	if input.RequestProtocol == "" && template.ModelID != "" && template.ModelID != publicID {
		return result, ErrInvalid
	}
	template.ModelID = publicID
	if err := ValidateOperatorFields(template); err != nil {
		return result, err
	}
	if input.RequestProtocol != "" {
		if err := validateSelectedRequestProtocol(template, input.RequestProtocol); err != nil {
			return result, err
		}
	}
	raw, err := marshalOperatorTemplate(template, input.RequestProtocol)
	if err != nil || len(raw) > 128<<10 {
		return result, ErrInvalid
	}
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var err error
		executable := len(template.Capabilities) > 0
		if input.RequestProtocol != "" {
			result.Configuration, err = candidate.WriteInitialConfiguration(ctx, tx, raw, description, executable, models.OperatorModelReadd{
				ExpectedRevision: input.ExpectedRevision, ExpectedToken: input.ExpectedToken, MarkupPercent: input.MarkupPercent,
				ExpectedCatalogSequence: input.ExpectedCatalogSequence,
				PriceMode:               input.PriceMode, PricingRule: input.PricingRule,
				KeepDescription: input.PublicDescription == nil,
				PrepareTemplate: func(existing models.CurrentConfiguration) ([]byte, error) {
					var previous Template
					if len(existing.Specification) > 0 && json.Unmarshal(existing.Specification, &previous) != nil {
						return nil, ErrStorage
					}
					merged, err := prepareReaddTemplate(previous, template, input.RequestProtocol, input.RemovedProtocols)
					if err != nil {
						return nil, err
					}
					if err := ValidateOperatorFields(merged); err != nil {
						return nil, err
					}
					prepared, err := marshalOperatorTemplate(merged, input.RequestProtocol)
					if err != nil || len(prepared) > 128<<10 {
						return nil, ErrInvalid
					}
					return prepared, nil
				},
			})
		} else {
			result.Configuration, err = candidate.WriteInitialConfiguration(ctx, tx, raw, description, executable)
		}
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
		description = identity.description
		result.View, err = operatorModelView(ctx, tx, identity, result.Configuration, "")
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
