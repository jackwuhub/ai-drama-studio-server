// aicost-reprice previews or normalizes the stored base factor for current
// AICost configurations. It never edits legacy prices or job snapshots.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/database"
	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type options struct {
	apply      bool
	operatorID string
}

type candidate struct {
	OfferingID string `json:"offering_id"`
	ModelID    string `json:"public_model_id"`
	Status     string `json:"status"`
}

type price struct {
	Revision        int64           `json:"revision"`
	PointsPerYuan   string          `json:"points_per_yuan"`
	PricingRule     json.RawMessage `json:"pricing_rule"`
	PublicPriceRule string          `json:"public_price_rule,omitempty"`
	MaxPoints       string          `json:"max_points,omitempty"`
	EndpointType    string          `json:"endpoint_type,omitempty"`
	PublicParams    json.RawMessage `json:"public_parameters,omitempty"`
}

type change struct {
	candidate
	Before        price    `json:"before"`
	After         price    `json:"after"`
	ContractDrift []string `json:"contract_drift,omitempty"`
}

type report struct {
	Mode    string   `json:"mode"`
	Changes []change `json:"changes"`
}

const candidateSQL = `SELECT o.id::text,public.offering_legacy_model_key(o.id),o.status
	FROM public.model_offerings o JOIN public.model_current_configurations c ON c.offering_id=o.id
	LEFT JOIN public.price_versions p ON p.id=c.price_version_id AND p.offering_id=c.offering_id
	WHERE o.status<>'retired' AND COALESCE(p.upstream_reference,c.upstream_reference)->>'provider'='aicost'
	  AND COALESCE(p.upstream_reference,c.upstream_reference) #>> '{aicost_billing,points_per_usd}' <> $1
	ORDER BY public.offering_legacy_model_key(o.id),o.id`

const (
	lockConfigurationSQL = `SELECT public.lock_model_execution_configuration($1)`
	lockOperatorSQL      = `SELECT id::text FROM public.operators WHERE id=$1 AND status='active' FOR SHARE`
	lockOfferingSQL      = `SELECT status FROM public.model_offerings
		WHERE id=$1 AND public.offering_legacy_model_key(id)=$2 AND status<>'retired' FOR UPDATE`
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func parseOptions(args []string, diagnostics io.Writer) (options, error) {
	var opts options
	flags := flag.NewFlagSet("aicost-reprice", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	flags.BoolVar(&opts.apply, "apply", false, "commit all changes atomically (default: read-only preview)")
	flags.StringVar(&opts.operatorID, "operator-id", "", "active operator UUID to attribute an apply to (required with --apply)")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if flags.NArg() != 0 {
		return options{}, errors.New("unexpected positional arguments")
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
	result, err := reprice(ctx, pool, opts)
	if err != nil {
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) {
			// SQL error details can include entire rows with upstream data.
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

func reprice(ctx context.Context, conn interface {
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}, opts options) (report, error) {
	result := report{Mode: "preview", Changes: make([]change, 0)}
	// A repeatable, read-only snapshot supplies a consistent preview without
	// taking any configuration or offering locks. Apply re-reads under lock.
	txOpts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	if opts.apply {
		result.Mode = "applied"
		txOpts = pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite}
	}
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
		candidates, err := readCandidates(ctx, tx)
		if err != nil {
			return fmt.Errorf("list reprice candidates: %w", err)
		}
		var operator string
		if opts.apply {
			// Match the normal editor's advisory -> operator -> offering lock
			// order; acquire advisory locks in the same order for every batch.
			for _, item := range candidates {
				if _, err := tx.Exec(ctx, lockConfigurationSQL, item.ModelID); err != nil {
					return fmt.Errorf("lock configuration for %q: %w", item.ModelID, err)
				}
			}
			if err := tx.QueryRow(ctx, lockOperatorSQL, opts.operatorID).Scan(&operator); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return errors.New("--operator-id does not identify an active operator")
				}
				return fmt.Errorf("check active operator: %w", err)
			}
		}
		for _, item := range candidates {
			entry, err := repriceCandidate(ctx, tx, item, operator)
			if err != nil {
				return fmt.Errorf("reprice %q: %w", item.ModelID, err)
			}
			if entry != nil {
				result.Changes = append(result.Changes, *entry)
			}
		}
		return nil
	})
	if err != nil {
		return report{}, err
	}
	return result, nil
}

func readCandidates(ctx context.Context, tx pgx.Tx) ([]candidate, error) {
	rows, err := tx.Query(ctx, candidateSQL, models.AICostPointsPerYuan)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (candidate, error) {
		var item candidate
		err := row.Scan(&item.OfferingID, &item.ModelID, &item.Status)
		return item, err
	})
}

func repriceCandidate(ctx context.Context, tx pgx.Tx, item candidate, operator string) (*change, error) {
	if operator != "" {
		if err := tx.QueryRow(ctx, lockOfferingSQL, item.OfferingID, item.ModelID).Scan(&item.Status); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, nil // The offering was removed or retired during discovery.
			}
			return nil, fmt.Errorf("lock offering: %w", err)
		}
	}
	current, err := models.ReadCurrentConfiguration(ctx, tx, item.OfferingID)
	if err != nil {
		if operator != "" && errors.Is(err, pgx.ErrNoRows) {
			return nil, nil // Never recreate a missing current configuration.
		}
		return nil, fmt.Errorf("read current configuration: %w", err)
	}
	next, changed, err := models.NormalizeCurrentAICostPrice(current)
	if err != nil {
		return nil, fmt.Errorf("normalize stored factor: %w", err)
	}
	if !changed {
		return nil, nil
	}
	next, err = models.PrepareCurrentConfiguration(ctx, tx, current, next, item.Status == "published")
	if err != nil {
		return nil, fmt.Errorf("prepare publication projection: %w", err)
	}
	drift := contractDrift(current, next)
	if operator != "" {
		if len(drift) != 0 {
			return nil, fmt.Errorf("repricing would also change the serving contract (%s); review a preview before proceeding", strings.Join(drift, ", "))
		}
		next, err = models.WriteCurrentConfiguration(ctx, tx, operator, current.Revision, next)
		if err != nil {
			return nil, fmt.Errorf("save current configuration: %w", err)
		}
	} else {
		next.Revision = current.Revision + 1
	}
	return &change{candidate: item, Before: summarize(current), After: summarize(next), ContractDrift: drift}, nil
}

func summarize(cfg models.CurrentConfiguration) price {
	var ref struct {
		Billing struct {
			PointsPerYuan string `json:"points_per_usd"`
		} `json:"aicost_billing"`
	}
	// The normalizer has already validated both versions of the source.
	_ = json.Unmarshal(cfg.UpstreamReference, &ref)
	return price{
		Revision: cfg.Revision, PointsPerYuan: ref.Billing.PointsPerYuan, PricingRule: cfg.PricingRule,
		PublicPriceRule: cfg.PublicPriceRule, MaxPoints: cfg.MaxPoints, EndpointType: cfg.EndpointType, PublicParams: cfg.PublicParameters,
	}
}

// Price changes must not deploy unrelated adapter, usage-bound, or parameter
// changes. The current-configuration pipeline intentionally rederives all of
// these fields, so compare them without normalizing away any other drift.
func contractDrift(before, after models.CurrentConfiguration) []string {
	var out []string
	if before.BillingUnit != after.BillingUnit {
		out = append(out, "billing_unit")
	}
	if before.VerifiedChannelScope != after.VerifiedChannelScope {
		out = append(out, "verified_channel_scope")
	}
	if before.EndpointType != after.EndpointType {
		out = append(out, "endpoint_type")
	}
	if !equalJSON(before.PublicParameters, after.PublicParameters) {
		out = append(out, "public_parameters")
	}
	oldConstraints, newConstraints := decodeJSON(before.ExecutionConstraints), decodeJSON(after.ExecutionConstraints)
	oldFields, oldOK := oldConstraints.(map[string]any)
	newFields, newOK := newConstraints.(map[string]any)
	if !oldOK || !newOK {
		if !reflect.DeepEqual(oldConstraints, newConstraints) {
			out = append(out, "execution_constraints")
		}
		return out
	}
	keys := make(map[string]bool)
	for key := range oldFields {
		keys[key] = true
	}
	for key := range newFields {
		keys[key] = true
	}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		old, oldExists := oldFields[key]
		next, nextExists := newFields[key]
		if key == "platform_text_config_version" || key == "platform_media_config_version" {
			_, oldNumber := old.(json.Number)
			newNumber, isNumber := next.(json.Number)
			newRevision, err := newNumber.Int64()
			if oldNumber && isNumber && err == nil && newRevision == before.Revision+1 {
				continue
			}
		}
		if oldExists != nextExists || !reflect.DeepEqual(old, next) {
			out = append(out, "execution_constraints."+key)
		}
	}
	return out
}

func equalJSON(a, b []byte) bool {
	return reflect.DeepEqual(decodeJSON(a), decodeJSON(b))
}

func decodeJSON(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var result any
	if !json.Valid(raw) || dec.Decode(&result) != nil {
		return json.RawMessage(raw)
	}
	return result
}
