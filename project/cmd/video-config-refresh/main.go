// video-config-refresh reprojects explicitly selected published video models
// from their saved current templates. It is read-only unless --apply is used.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type options struct {
	modelIDs   []string
	apply      bool
	repair     bool
	operatorID string
}

type change struct {
	ModelID       string     `json:"public_model_id"`
	Before        projection `json:"before"`
	After         projection `json:"after"`
	ChangedFields []string   `json:"changed_projection_fields"`
	ApplyBlockers []string   `json:"apply_blockers,omitempty"`
}

type report struct {
	Mode    string   `json:"mode"`
	Changes []change `json:"changes"`
}

const (
	lockConfigurationSQL = `SELECT public.lock_model_execution_configuration($1)`
	lockOperatorSQL      = `SELECT id::text FROM public.operators WHERE id=$1 AND status='active' FOR SHARE`
	findOfferingSQL      = `SELECT o.id::text, o.upstream_model_id FROM public.model_offerings o
		JOIN public.model_current_configurations c ON c.offering_id=o.id
		WHERE o.id=public.offering_id_for_legacy_model_key($1) AND o.status='published' AND o.capability='video_generation'
		AND o.published_at<=statement_timestamp() AND c.updated_at<=statement_timestamp()`
	findOfferingUUIDSQL = `SELECT o.id::text, o.upstream_model_id FROM public.model_offerings o
		JOIN public.model_current_configurations c ON c.offering_id=o.id
		WHERE o.id=$1::uuid AND o.status='published' AND o.capability='video_generation'
		AND o.published_at<=statement_timestamp() AND c.updated_at<=statement_timestamp()`
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func parseOptions(args []string, diagnostics io.Writer) (options, error) {
	var opts options
	flags := flag.NewFlagSet("video-config-refresh", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	flags.Func("model-id", "exact offering UUID (legacy platform IDs also accepted)", func(id string) error {
		if id == "" || len(id) > 160 || !utf8.ValidString(id) || strings.TrimSpace(id) != id || strings.ContainsAny(id, "*?") || strings.ContainsFunc(id, func(r rune) bool { return r < 0x21 || r == 0x7f }) {
			return errors.New("expected an exact public model ID, not a pattern")
		}
		if slices.Contains(opts.modelIDs, id) {
			return errors.New("duplicate --model-id")
		}
		opts.modelIDs = append(opts.modelIDs, id)
		return nil
	})
	flags.BoolVar(&opts.apply, "apply", false, "commit all changes atomically (default: read-only preview)")
	flags.BoolVar(&opts.repair, "repair-legacy", false, "rebuild a legacy display-only projection from its saved template and unchanged price")
	flags.StringVar(&opts.operatorID, "operator-id", "", "active operator UUID (required with --apply)")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if flags.NArg() != 0 || len(opts.modelIDs) == 0 {
		return options{}, errors.New("provide one or more --model-id flags, with no positional arguments")
	}
	if opts.apply {
		var id pgtype.UUID
		if len(opts.operatorID) != 36 || id.Scan(opts.operatorID) != nil || !id.Valid || !strings.EqualFold(opts.operatorID, id.String()) {
			return options{}, errors.New("--apply requires --operator-id with an active operator's UUID")
		}
	} else if opts.operatorID != "" {
		return options{}, errors.New("--operator-id requires --apply")
	}
	return opts, nil
}

func run(ctx context.Context, args []string, getenv func(string) string, output, diagnostics io.Writer) error {
	opts, err := parseOptions(args, diagnostics)
	if err != nil {
		return err
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		return errors.New("invalid application configuration; use the project's DB_* settings or DATABASE_URL")
	}
	cfg.DatabaseMinConns, cfg.DatabaseMaxConns = 0, 1
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	connectCtx, cancelConnect := context.WithTimeout(ctx, cfg.DatabaseTimeout)
	pool, err := database.Open(connectCtx, cfg)
	cancelConnect()
	if err != nil {
		return errors.New("database connection failed (details hidden)")
	}
	defer pool.Close()
	result, err := refresh(ctx, pool, opts)
	if err != nil {
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) {
			return errors.New(strings.Replace(err.Error(), dbErr.Error(), "PostgreSQL SQLSTATE "+dbErr.Code, 1))
		}
		return err
	}
	enc := json.NewEncoder(output)
	enc.SetIndent("", "  ")
	if err := enc.Encode(result); err != nil {
		return fmt.Errorf("%s completed, but writing the report failed: %w", result.Mode, err)
	}
	return nil
}

func refresh(ctx context.Context, conn interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}, opts options) (report, error) {
	result := report{Mode: "preview", Changes: make([]change, 0, len(opts.modelIDs))}
	txOpts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	if opts.apply {
		result.Mode = "applied"
		txOpts = pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite}
	}
	modelIDs := slices.Clone(opts.modelIDs)
	slices.Sort(modelIDs) // pg advisory locks are transaction scoped; sort all batches alike.
	err := pgx.BeginTxFunc(ctx, conn, txOpts, func(tx pgx.Tx) error {
		if opts.apply {
			if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
				return fmt.Errorf("configure lock timeout: %w", err)
			}
		}
		available, err := models.CurrentConfigurationAvailable(ctx, tx)
		if err != nil {
			return fmt.Errorf("check current configuration storage: %w", err)
		}
		if !available {
			return errors.New("current configuration storage is not available")
		}
		var operator string
		if opts.apply {
			// Match the editor's advisory -> active operator -> offering lock order.
			lockIDs := slices.Clone(modelIDs)
			if opts.repair {
				for i, id := range modelIDs {
					if err := tx.QueryRow(ctx, `SELECT public.offering_legacy_model_key(id) FROM public.model_offerings WHERE id=$1::uuid`, id).Scan(&lockIDs[i]); err != nil {
						return fmt.Errorf("resolve configuration lock for %q: %w", id, err)
					}
				}
				slices.Sort(lockIDs)
			}
			for _, id := range lockIDs {
				if _, err := tx.Exec(ctx, lockConfigurationSQL, id); err != nil {
					return fmt.Errorf("lock configuration for %q: %w", id, err)
				}
			}
			if err := tx.QueryRow(ctx, lockOperatorSQL, opts.operatorID).Scan(&operator); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return errors.New("--operator-id does not identify an active operator")
				}
				return fmt.Errorf("check active operator: %w", err)
			}
		}
		type pending struct {
			expected int64
			next     models.CurrentConfiguration
		}
		var writes []pending
		var blocked []string
		for _, modelID := range modelIDs {
			entry, next, err := prepareRefresh(ctx, tx, modelID, opts.apply, opts.repair)
			if err != nil {
				return fmt.Errorf("refresh %q: %w", modelID, err)
			}
			if len(entry.ApplyBlockers) > 0 {
				blocked = append(blocked, fmt.Sprintf("%q (%s)", modelID, strings.Join(entry.ApplyBlockers, ", ")))
			}
			result.Changes = append(result.Changes, entry)
			writes = append(writes, pending{entry.Before.Revision, next})
		}
		if !opts.apply {
			return nil
		}
		if len(blocked) > 0 {
			return fmt.Errorf("apply blocked; no changes saved: %s (review a preview)", strings.Join(blocked, "; "))
		}
		for i, write := range writes {
			if len(write.next.Specification) > 0 {
				bound, err := models.BindCurrentConfigurationOffering(write.next.Specification, write.next.OfferingID)
				if err != nil {
					return fmt.Errorf("bind configuration %q: %w", modelIDs[i], err)
				}
				write.next.Specification = bound
			}
			saved, err := models.WriteCurrentConfiguration(ctx, tx, operator, write.expected, write.next)
			if err != nil {
				return fmt.Errorf("save %q: %w", modelIDs[i], err)
			}
			if saved.Revision != write.expected+1 || !sameConfigContents(saved, write.next) {
				return fmt.Errorf("save %q: stored configuration does not match the verified projection", modelIDs[i])
			}
		}
		return nil
	})
	if err != nil {
		return report{}, err
	}
	return result, nil
}

func prepareRefresh(ctx context.Context, tx pgx.Tx, modelID string, apply, repair bool) (change, models.CurrentConfiguration, error) {
	query := findOfferingSQL
	var id pgtype.UUID
	if len(modelID) == 36 && id.Scan(modelID) == nil && id.Valid {
		query = findOfferingUUIDSQL
	}
	if repair {
		if query != findOfferingUUIDSQL {
			return change{}, models.CurrentConfiguration{}, errors.New("legacy repair requires an exact offering UUID")
		}
		query = strings.Replace(query, "o.status='published'", "o.status IN ('published','unpublished')", 1)
		query = strings.Replace(query, "o.published_at<=statement_timestamp()", "(o.published_at IS NULL OR o.published_at<=statement_timestamp())", 1)
	}
	if apply {
		query += ` FOR UPDATE OF o`
	}
	var offeringID, upstreamModelID string
	if err := tx.QueryRow(ctx, query, modelID).Scan(&offeringID, &upstreamModelID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return change{}, models.CurrentConfiguration{}, errors.New("not a current published video offering")
		}
		return change{}, models.CurrentConfiguration{}, err
	}
	if models.VideoUpscaleResolution(modelID) != "" || models.VideoUpscaleResolution(upstreamModelID) != "" {
		return change{}, models.CurrentConfiguration{}, errors.New("video upscale is not supported")
	}
	current, err := models.ReadCurrentConfiguration(ctx, tx, offeringID)
	if err != nil {
		return change{}, models.CurrentConfiguration{}, fmt.Errorf("read current configuration: %w", err)
	}
	if repair {
		var contract videoContract
		if json.Unmarshal(current.ExecutionConstraints, &contract) != nil || !contract.PublicationOnly || len(current.Specification) == 0 {
			return change{}, models.CurrentConfiguration{}, errors.New("not a legacy display-only video configuration")
		}
		next, err := models.RebuildLegacyPublication(ctx, tx, current)
		if err != nil || !next.HasPublicationContract() {
			return change{}, models.CurrentConfiguration{}, fmt.Errorf("cannot rebuild the saved video route: %w", errors.Join(err, models.ErrActivationConfiguration))
		}
		if current.BillingUnit != next.BillingUnit || current.VerifiedChannelScope != next.VerifiedChannelScope ||
			!equalJSON(current.Specification, next.Specification) || !equalJSON(current.UpstreamReference, next.UpstreamReference) ||
			!equalJSON(current.PricingRule, next.PricingRule) {
			return change{}, models.CurrentConfiguration{}, errors.New("repair must preserve the saved template and price source")
		}
		before, _, _ := summarize(current)
		after, _, _ := summarize(next)
		after.Revision = current.Revision + 1
		return change{ModelID: modelID, Before: before, After: after, ChangedFields: []string{"execution_constraints", "public_parameters", "public_price_rule", "max_points"}}, next, nil
	}
	saved, err := eligible(current)
	if err != nil {
		return change{}, models.CurrentConfiguration{}, err
	}
	next, err := models.PrepareCurrentConfiguration(ctx, tx, current, current, true)
	if err != nil {
		return change{}, models.CurrentConfiguration{}, fmt.Errorf("prepare publication projection: %w", err)
	}
	entry := compareProjection(current, next, saved)
	entry.ModelID = modelID
	return entry, next, nil
}
