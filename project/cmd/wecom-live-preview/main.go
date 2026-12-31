// One-time production read-only preview. Use scripts/wecom-live-preview.py.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"ai-drama-studio-server/internal/config"
	"ai-drama-studio-server/internal/opsstats"
	"ai-drama-studio-server/internal/wecomnotify"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type hostSample struct {
	Node   string  `json:"node"`
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memory"`
	Disk   float64 `json:"disk"`
}

func main() {
	if len(os.Args) != 2 || os.Args[1] != "--send" {
		fmt.Fprintln(os.Stderr, "explicit --send required")
		os.Exit(2)
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("invalid database configuration")
	}
	pc, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("invalid database configuration")
	}
	pc.MinConns = 0
	pc.MaxConns = 2
	pc.ConnConfig.ConnectTimeout = 5 * time.Second
	pc.ConnConfig.RuntimeParams["default_transaction_read_only"] = "on"
	pc.ConnConfig.RuntimeParams["statement_timeout"] = "8000"
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return fmt.Errorf("read-only connection unavailable")
	}
	defer pool.Close()
	stats := opsstats.New(pool)
	report, err := stats.ReadHistory(ctx, 7)
	if err != nil || report.GeneratedAt == nil {
		return fmt.Errorf("overview projection unavailable: %s", diagnostic(err))
	}
	today := time.Now().In(time.FixedZone("UTC+8", 8*3600)).Format("2006-01-02")
	if report.GeneratedAt.In(time.FixedZone("UTC+8", 8*3600)).Format("2006-01-02") != today {
		return fmt.Errorf("overview projection is stale")
	}
	one, err := stats.ReadHistory(ctx, 1)
	if err != nil || one.GeneratedAt == nil || !one.GeneratedAt.Equal(*report.GeneratedAt) {
		return fmt.Errorf("overview changed; preview not sent")
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return fmt.Errorf("read-only transaction unavailable")
	}
	defer tx.Rollback(ctx)
	var newUsers int64
	err = tx.QueryRow(ctx, `SELECT count(*) FROM public.users
	 WHERE created_at >= (($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date)::timestamp AT TIME ZONE 'Asia/Shanghai'
	 AND created_at < $1`, *report.GeneratedAt).Scan(&newUsers)
	if err != nil {
		return fmt.Errorf("registration count unavailable")
	}
	rows, err := tx.Query(ctx, `WITH changes AS (
	  SELECT 'AICost' AS channel,c.model_id,c.kind,s.fetched_at AS at
	  FROM public.aicost_catalog_changes c JOIN public.upstream_catalog_snapshots s ON s.id=c.snapshot_id
	  WHERE s.source_scope='primary-token' AND s.fetched_at >= (($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date)::timestamp AT TIME ZONE 'Asia/Shanghai'
	    AND s.fetched_at < $1 AND (c.kind='added' OR (c.kind='changed' AND EXISTS (
	      SELECT 1 FROM jsonb_array_elements(c.fields) f WHERE f->>'field' IN
	      ('model_price','model_ratio','completion_ratio','cache_ratio','create_cache_ratio','group_ratios','group_model_prices'))))
	  UNION ALL
	  SELECT '笑笑',model_id,kind,observed_at FROM public.xiaoxiao_upstream_change_notices
	  WHERE observed_at >= (($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date)::timestamp AT TIME ZONE 'Asia/Shanghai'
	    AND observed_at < $1 AND (kind IN ('added','removed') OR
	     (kind='changed' AND fields @> '[{"field":"pricing_cny"}]'::jsonb))
	 ) SELECT DISTINCT ON (channel,model_id) channel,model_id,kind,at FROM changes
	 ORDER BY channel,model_id,at DESC LIMIT 20`, *report.GeneratedAt)
	if err != nil {
		return fmt.Errorf("catalog changes unavailable")
	}
	var changes []string
	for rows.Next() {
		var channel, id, kind string
		var at time.Time
		if rows.Scan(&channel, &id, &kind, &at) != nil {
			rows.Close()
			return fmt.Errorf("catalog change read failed")
		}
		label := map[string]string{"added": "新增", "changed": "价格变化", "removed": "移除"}[kind]
		if label != "" {
			changes = append(changes, channel+"　"+id+"　"+label)
		}
	}
	rows.Close()
	if rows.Err() != nil {
		return fmt.Errorf("catalog change read failed")
	}
	if tx.Commit(ctx) != nil {
		return fmt.Errorf("read-only transaction failed")
	}

	var days []opsstats.NotificationDay
	for _, d := range report.Trend {
		day := opsstats.NotificationDay{Date: d.Date, ActiveUsers: d.ActiveUsers, Calls: d.Calls, Failed: d.Failed,
			Cost: d.MatchedUpstreamUSD, Profit: d.VerifiedDifferenceUSD, Coverage: d.CoverageRatio}
		if d.Date == today {
			day.NewUsers = &newUsers
		}
		for _, m := range one.ModelRankings.Failed {
			if d.Date == today && m.Failed > 0 {
				day.TopFailedModel = m.ModelName
				day.TopFailedCount = m.Failed
				break
			}
		}
		days = append(days, day)
	}
	snapshot := opsstats.NotificationSnapshot{GeneratedAt: *report.GeneratedAt, Days: days}
	var host hostSample
	if json.Unmarshal([]byte(os.Getenv("WECOM_PREVIEW_HOST_JSON")), &host) != nil || strings.TrimSpace(host.Node) == "" {
		return fmt.Errorf("production node sample unavailable")
	}
	service, err := wecomnotify.New(os.Getenv("APP_WECOM_WEBHOOK_URL"), true, slog.New(slog.NewTextHandler(os.Stderr, nil)), nil)
	if err != nil {
		return fmt.Errorf("webhook configuration unavailable")
	}
	return service.SendActualPreview(ctx, snapshot, changes, host.Node, host.CPU, host.Memory, host.Disk)
}

func diagnostic(err error) string {
	if err == nil {
		return "missing timestamp"
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return "postgres SQLSTATE " + pg.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline exceeded"
	}
	for _, stage := range []string{"begin read statistics", "read statistics cutoff", "read statistics trend", "read statistics model ranking", "read statistics finance"} {
		if strings.Contains(err.Error(), stage) {
			return stage + " (" + fmt.Sprintf("%T", errors.Unwrap(err)) + ")"
		}
	}
	return fmt.Sprintf("%T", err)
}
