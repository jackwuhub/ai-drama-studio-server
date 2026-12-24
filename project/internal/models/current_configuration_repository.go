package models

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// CurrentConfiguration is the single mutable configuration for a formal offering.
// Revision is only an editor compare-and-swap value. Token identifies the exact
// save used at admission; neither can be used to look up an earlier configuration.
// The optional durable price pointer is maintained by the database alongside
// this row, independently from the configuration revision and token.
type CurrentConfiguration struct {
	OfferingID, Token              string
	Revision                       int64
	Specification                  []byte
	BillingUnit                    string
	PricingRule, UpstreamReference []byte
	VerifiedChannelScope           string
	EndpointType                   string
	ExecutionConstraints           []byte
	PublicParameters               []byte
	PublicPriceRule, MaxPoints     string
	SavedAt                        time.Time
	SavedBy                        string
}

var ErrCurrentConfigurationConflict = errors.New("current model configuration changed")

// Storage expansion alone is not sufficient: cutover also requires admission
// snapshots and the current-configuration publication guards.
const currentConfigurationAvailabilityQuery = `SELECT to_regclass('public.model_current_configurations') IS NOT NULL
	AND (SELECT count(*) FROM public.schema_migrations WHERE version IN (66,67,68))=3`

func currentConfigurationAvailable(ctx context.Context, db quoteReader) (bool, error) {
	var available bool
	err := db.QueryRow(ctx, currentConfigurationAvailabilityQuery).Scan(&available)
	return available, err
}

// CurrentConfigurationAvailable reports whether configuration and admission storage are installed.
func CurrentConfigurationAvailable(ctx context.Context, db quoteReader) (bool, error) {
	return currentConfigurationAvailable(ctx, db)
}

const currentConfigurationColumns = `c.offering_id::text,c.config_token::text,c.revision,c.specification,
	COALESCE(` + currentUnitSQL + `,''),` + currentRuleSQL + `,` + currentReferenceSQL + `,COALESCE(` + currentScopeSQL + `,''),
	COALESCE(c.endpoint_type,''),c.execution_constraints,c.public_parameters,COALESCE(c.public_price_rule,''),
	COALESCE(c.max_points::text,''),c.updated_at,c.updated_by::text`

// ReadCurrentConfiguration returns pgx.ErrNoRows for an offering without a
// current configuration. Editors must lock the offering before reading for update.
func ReadCurrentConfiguration(ctx context.Context, db quoteReader, offeringID string) (CurrentConfiguration, error) {
	if !validCatalogUUID(offeringID) {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	return scanCurrentConfiguration(db.QueryRow(ctx, `SELECT `+currentConfigurationColumns+`
		FROM public.model_current_configurations c `+currentConfigurationPriceJoin+` WHERE c.offering_id=$1`, offeringID))
}

func scanCurrentConfiguration(row pgx.Row) (CurrentConfiguration, error) {
	var c CurrentConfiguration
	err := row.Scan(&c.OfferingID, &c.Token, &c.Revision, &c.Specification, &c.BillingUnit, &c.PricingRule,
		&c.UpstreamReference, &c.VerifiedChannelScope, &c.EndpointType, &c.ExecutionConstraints, &c.PublicParameters,
		&c.PublicPriceRule, &c.MaxPoints, &c.SavedAt, &c.SavedBy)
	if err != nil {
		return CurrentConfiguration{}, err
	}
	return c, nil
}

// RETURNING can see the row's new pointer but a join in the same statement
// cannot see price rows its trigger just inserted. If the trigger discarded
// the duplicate terms, return the exact verified values supplied on input.
const savedConfigurationColumns = `c.offering_id::text,c.config_token::text,c.revision,c.specification,
	COALESCE(c.billing_unit,NULLIF($4,''),''),COALESCE(c.pricing_rule,$5::jsonb),COALESCE(c.upstream_reference,$6::jsonb),
	COALESCE(c.verified_channel_scope,NULLIF($7,''),''),
	COALESCE(c.endpoint_type,''),c.execution_constraints,c.public_parameters,COALESCE(c.public_price_rule,''),
	COALESCE(c.max_points::text,''),c.updated_at,c.updated_by::text`

const insertCurrentConfigurationSQL = `INSERT INTO public.model_current_configurations AS c
	(offering_id,updated_by,specification,billing_unit,pricing_rule,upstream_reference,verified_channel_scope,
	 endpoint_type,execution_constraints,public_parameters,public_price_rule,max_points)
	VALUES ($1,$2,$3::jsonb,NULLIF($4,''),$5::jsonb,$6::jsonb,NULLIF($7,''),
	 NULLIF($8,''),$9::jsonb,$10::jsonb,NULLIF($11,''),NULLIF($12,'')::numeric)
	ON CONFLICT (offering_id) DO NOTHING RETURNING ` + savedConfigurationColumns

const updateCurrentConfigurationSQL = `UPDATE public.model_current_configurations AS c SET
	updated_by=$2,specification=$3::jsonb,billing_unit=NULLIF($4,''),pricing_rule=$5::jsonb,
	upstream_reference=$6::jsonb,verified_channel_scope=NULLIF($7,''),endpoint_type=NULLIF($8,''),
	execution_constraints=$9::jsonb,public_parameters=$10::jsonb,public_price_rule=NULLIF($11,''),
	max_points=NULLIF($12,'')::numeric,revision=c.revision+1,config_token=gen_random_uuid(),updated_at=clock_timestamp()
	WHERE c.offering_id=$1 AND c.revision=$13 RETURNING ` + savedConfigurationColumns

// WriteCurrentConfiguration saves a prepared configuration. The caller must
// hold the offering's row lock and perform the read, derivation and write in the
// same transaction. An expected revision of zero is insert-only; a positive
// revision is update-only and cannot recreate a missing configuration. On the
// version-aware schema this write also selects/appends the immutable price.
func WriteCurrentConfiguration(ctx context.Context, db quoteReader, operatorID string, expectedRevision int64, next CurrentConfiguration) (CurrentConfiguration, error) {
	if !validCatalogUUID(operatorID) || !validCatalogUUID(next.OfferingID) || expectedRevision < 0 {
		return CurrentConfiguration{}, ErrCatalogInput
	}
	if len(next.Specification) > 0 {
		var err error
		next.Specification, err = BindCurrentConfigurationOffering(next.Specification, next.OfferingID)
		if err != nil {
			return CurrentConfiguration{}, err
		}
	}
	args := []any{next.OfferingID, operatorID, nullableConfigJSON(next.Specification), next.BillingUnit,
		nullableConfigJSON(next.PricingRule), nullableConfigJSON(next.UpstreamReference), next.VerifiedChannelScope,
		next.EndpointType, nullableConfigJSON(next.ExecutionConstraints), nullableConfigJSON(next.PublicParameters), next.PublicPriceRule, next.MaxPoints}
	query := insertCurrentConfigurationSQL
	if expectedRevision > 0 {
		query = updateCurrentConfigurationSQL
		args = append(args, expectedRevision)
	}
	stored, err := scanCurrentConfiguration(db.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return CurrentConfiguration{}, ErrCurrentConfigurationConflict
	}
	return stored, err
}

// advanceCurrentConfigurationRevision updates only editor CAS and audit fields.
// It must not invoke the price selector or derive a new execution contract.
func advanceCurrentConfigurationRevision(ctx context.Context, db quoteReader, operatorID string, current CurrentConfiguration) (CurrentConfiguration, error) {
	err := db.QueryRow(ctx, `UPDATE public.model_current_configurations SET updated_by=$2,
		revision=revision+1,config_token=gen_random_uuid(),updated_at=clock_timestamp()
		WHERE offering_id=$1 AND revision=$3 AND config_token=$4
		RETURNING revision,config_token::text,updated_at,updated_by::text`, current.OfferingID, operatorID, current.Revision, current.Token).
		Scan(&current.Revision, &current.Token, &current.SavedAt, &current.SavedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return CurrentConfiguration{}, ErrCurrentConfigurationConflict
	}
	return current, err
}

func nullableConfigJSON(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	// An explicitly typed RawMessage keeps the bytes JSON data rather than bytea.
	return json.RawMessage(raw)
}
