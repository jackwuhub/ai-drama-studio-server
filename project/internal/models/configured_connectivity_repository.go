package models

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// ConfiguredConnectivityTarget identifies the actual execution of a saved
// model template. Mapping and Parameters hold only normalized execution
// options and source role/counts, never request content or billing data.
type ConfiguredConnectivityTarget struct {
	ModelID, Endpoint, Wire, Scope string
	TemplateVersion                int64
	CurrentConfigurationToken      string
	Mapping, Parameters            json.RawMessage
}

const configuredConnectivityAvailabilityQuery = `SELECT to_regclass('public.model_execution_probe_attempts') IS NOT NULL
	AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=39)`

func configuredConnectivityAvailable(ctx context.Context, db quoteReader) (bool, error) {
	var available bool
	err := db.QueryRow(ctx, configuredConnectivityAvailabilityQuery).Scan(&available)
	return available, err
}

const lockConfiguredConnectivityQuery = `SELECT public.lock_model_execution_configuration($1)`

func validConfiguredConnectivityTarget(target ConfiguredConnectivityTarget) bool {
	if !validIdentifier(target.ModelID, 200) || !validIdentifier(target.Scope, 120) || !validIdentifier(target.Endpoint, 80) ||
		!validIdentifier(target.Wire, 80) || target.TemplateVersion <= 0 ||
		(target.CurrentConfigurationToken != "" && !validCatalogUUID(target.CurrentConfigurationToken)) {
		return false
	}
	for _, raw := range []json.RawMessage{target.Mapping, target.Parameters} {
		var value map[string]json.RawMessage
		if len(raw) > 1024 || json.Unmarshal(raw, &value) != nil || value == nil {
			return false
		}
	}
	return true
}

// BeginConfiguredConnectivityAttempt reserves the newest pending receipt. The
// caller must commit before sending the upstream request and must not retry a
// dispatch whose result is unknown.
func BeginConfiguredConnectivityAttempt(ctx context.Context, tx pgx.Tx, target ConfiguredConnectivityTarget, operatorID, receiptID string) error {
	if !validConfiguredConnectivityTarget(target) || !validCatalogUUID(operatorID) || !validIdentifier(receiptID, 160) {
		return ErrCatalogInput
	}
	available, err := configuredConnectivityAvailable(ctx, tx)
	if err != nil {
		return err
	}
	if !available {
		return ErrActivationMigrationRequired
	}
	if _, err = tx.Exec(ctx, lockConfiguredConnectivityQuery, target.ModelID); err != nil {
		return err
	}
	if target.CurrentConfigurationToken != "" {
		return beginCurrentConfiguredConnectivityAttempt(ctx, tx, target, operatorID, receiptID)
	}
	var currentVersion int64
	var matchedMode, safe bool
	err = tx.QueryRow(ctx, `SELECT v.version, EXISTS (
			SELECT 1 FROM jsonb_array_elements(COALESCE(NULLIF(v.specification->'capabilities','null'),'[]')) c
			WHERE public.model_execution_probe_target($2,$3,c,$4)),
			public.model_execution_probe_safe($2,$3,$4,$5)
		FROM public.model_capability_template_versions v WHERE v.model_id=$1 ORDER BY v.version DESC LIMIT 1`,
		target.ModelID, target.Endpoint, target.Wire, target.Mapping, target.Parameters).Scan(&currentVersion, &matchedMode, &safe)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (currentVersion != target.TemplateVersion || !matchedMode)) {
		return ErrOfferingConnectivityRequired
	}
	if err != nil {
		return err
	}
	if !safe {
		return ErrCatalogInput
	}
	tag, err := tx.Exec(ctx, `INSERT INTO public.model_execution_probe_attempts
		(receipt_id,model_id,template_version,endpoint_type,wire_protocol,credential_scope,mapping_json,parameters_json,operator_id,status)
		SELECT $1,$2,$3,$4,$5,$6,$7,$8,o.id,'pending' FROM public.operators o WHERE o.id=$9 AND o.status='active' FOR SHARE OF o`,
		receiptID, target.ModelID, target.TemplateVersion, target.Endpoint, target.Wire, target.Scope, target.Mapping, target.Parameters, operatorID)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrCatalogForbidden
	}
	return err
}

func beginCurrentConfiguredConnectivityAttempt(ctx context.Context, tx pgx.Tx, target ConfiguredConnectivityTarget, operatorID, receiptID string) error {
	var ready, matches, safe bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.schema_migrations WHERE version=69)`).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return ErrActivationMigrationRequired
	}
	err := tx.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM jsonb_array_elements(COALESCE(NULLIF(c.specification->'capabilities','null'),'[]')) v
		WHERE public.model_execution_probe_target($2,$3,v,$4)), public.model_execution_probe_safe($2,$3,$4,$5)
		FROM public.model_current_configurations c JOIN public.model_offerings o ON o.id=c.offering_id
		WHERE o.public_model_id=$1 AND o.status<>'retired' AND c.config_token=$6 AND c.revision=$7 AND o.channel_scope=$8`,
		target.ModelID, target.Endpoint, target.Wire, target.Mapping, target.Parameters, target.CurrentConfigurationToken, target.TemplateVersion, target.Scope).Scan(&matches, &safe)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !matches {
		return ErrOfferingConnectivityRequired
	}
	if err != nil {
		return err
	}
	if !safe {
		return ErrCatalogInput
	}
	tag, err := tx.Exec(ctx, `INSERT INTO public.model_execution_probe_attempts
		(receipt_id,model_id,template_version,endpoint_type,wire_protocol,credential_scope,mapping_json,parameters_json,operator_id,status,current_config_token)
		SELECT $1,$2,$3,$4,$5,$6,$7,$8,o.id,'pending',$10 FROM public.operators o WHERE o.id=$9 AND o.status='active' FOR SHARE OF o`,
		receiptID, target.ModelID, target.TemplateVersion, target.Endpoint, target.Wire, target.Scope, target.Mapping, target.Parameters, operatorID, target.CurrentConfigurationToken)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrCatalogForbidden
	}
	return err
}

// FinishConfiguredConnectivityAttempt terminates exactly one already-pending
// receipt. A newer template or attempt does not prevent recording its outcome,
// but the superseded attempt cannot confirm the current configuration.
func FinishConfiguredConnectivityAttempt(ctx context.Context, db interface {
	Begin(context.Context) (pgx.Tx, error)
}, target ConfiguredConnectivityTarget, receiptID, status string) error {
	if !validConfiguredConnectivityTarget(target) || !validIdentifier(receiptID, 160) || (status != "passed" && status != "failed") {
		return ErrCatalogInput
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, lockConfiguredConnectivityQuery, target.ModelID); err != nil {
			return err
		}
		query := `UPDATE public.model_execution_probe_attempts SET status=$1
			WHERE receipt_id=$2 AND model_id=$3 AND template_version=$4 AND endpoint_type=$5 AND wire_protocol=$6
			AND credential_scope=$7 AND mapping_json=$8::jsonb AND parameters_json=$9::jsonb AND status='pending'`
		args := []any{status, receiptID, target.ModelID, target.TemplateVersion, target.Endpoint, target.Wire, target.Scope, target.Mapping, target.Parameters}
		if target.CurrentConfigurationToken == "" {
			query += ` AND to_jsonb(model_execution_probe_attempts)->>'current_config_token' IS NULL`
		} else {
			query += ` AND current_config_token=$10`
			args = append(args, target.CurrentConfigurationToken)
		}
		tag, err := tx.Exec(ctx, query, args...)
		if err == nil && tag.RowsAffected() != 1 {
			return ErrOfferingConnectivityRequired
		}
		return err
	})
}

const configuredConnectivityStatusQuery = `public.model_execution_connectivity_status`

type configuredConnectivityCheck struct {
	Model       string          `json:"model"`
	Endpoint    string          `json:"endpoint"`
	Scope       string          `json:"scope"`
	Constraints json.RawMessage `json:"constraints,omitempty"`
}

func checkConfiguredConnectivity(ctx context.Context, db quoteReader, a Activation) (string, error) {
	var status string
	err := db.QueryRow(ctx, `SELECT `+configuredConnectivityStatusQuery+`($1,$2,public.model_connectivity_wire($2,$4::jsonb),$3,$4,clock_timestamp())`,
		a.UpstreamModel, a.Endpoint, a.CredentialScope, a.Constraints).Scan(&status)
	return status, err
}
