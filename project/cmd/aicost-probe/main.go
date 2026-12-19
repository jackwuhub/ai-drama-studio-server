// aicost-probe reads the AICost model catalog and can persist its price baseline with -save-catalog.
package main

import (
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	save := flag.Bool("save-catalog", false, "保存 AICost 官方价格基线")
	audit := flag.Bool("readiness-csv", false, "将当前令牌范围内的逐型号只读核对结果写到 stdout")
	rate := flag.String("points-per-usd", "1", "预演用积分 / AiCost 人民币计费单位（保留旧参数名）")
	quota := flag.Uint64("quota-per-usd", 500000, "预演用账单额度换算")
	flag.Parse()
	if *save && *audit {
		fmt.Fprintln(os.Stderr, "choose exactly one reporting mode")
		os.Exit(1)
	}
	client, err := aicost.NewFromEnv("AICOST_TOKEN")
	if err != nil {
		fmt.Fprintln(os.Stderr, "AICost credential unavailable")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	visible, err := client.FetchModelIDs(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "model visibility query failed")
		os.Exit(1)
	}
	fetchedAt := time.Now()
	raw, err := client.FetchCatalog(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "price catalog query failed")
		os.Exit(1)
	}
	scope := "read-only-probe"
	if *save {
		scope = models.AICostPrimaryScope
	}
	snapshot, err := models.ImportAICostSnapshot(raw, scope, fetchedAt)
	if err != nil {
		fmt.Fprintln(os.Stderr, "catalog response validation failed")
		os.Exit(1)
	}
	if *audit {
		rows, err := models.AuditCatalogReadiness(raw, visible, *rate, *quota)
		if err != nil {
			fmt.Fprintln(os.Stderr, "readiness audit failed")
			os.Exit(1)
		}
		w := csv.NewWriter(os.Stdout)
		_ = w.Write([]string{"模型 ID", "分类", "目录端点标签", "计费单位", "主令牌可见", "平台配置路径可构建", "可解析分组", "有声明但无可解析价格的分组", "缺项", "目录或文档能力", "平台可配置能力"})
		for _, row := range rows {
			_ = w.Write([]string{sheetText(row.ID), row.Category, sheetText(strings.Join(row.EndpointTags, "、")), string(row.Unit), strconv.FormatBool(row.Visible), strconv.FormatBool(row.ConfiguredPath), sheetText(strings.Join(row.Groups, "、")), sheetText(strings.Join(row.MissingGroups, "、")), strings.Join(row.Issues, "；"), strings.Join(row.AdvertisedModes, "、"), strings.Join(row.ConfiguredModes, "、")})
		}
		w.Flush()
		if w.Error() != nil {
			os.Exit(1)
		}
		return
	}
	visibleSet := make(map[string]bool, len(visible))
	for _, id := range visible {
		visibleSet[id] = true
	}
	intersection := 0
	for name := range snapshot.Models {
		if visibleSet[name] {
			intersection++
		}
	}
	if *save {
		if err := saveCatalog(ctx, snapshot); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	fmt.Printf("AICost discovery succeeded: visible=%d catalog=%d intersect=%d\n", len(visible), len(snapshot.Models), intersection)
}

func sheetText(value string) string {
	if strings.HasPrefix(strings.TrimSpace(value), "=") || strings.HasPrefix(strings.TrimSpace(value), "+") || strings.HasPrefix(strings.TrimSpace(value), "-") || strings.HasPrefix(strings.TrimSpace(value), "@") {
		return "'" + value
	}
	return value
}

func saveCatalog(ctx context.Context, snapshot models.Snapshot) error {
	if os.Getenv("DATABASE_URL") == "" {
		return errors.New("DATABASE_URL required")
	}
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return errors.New("database configuration unavailable")
	}
	defer pool.Close()

	id, err := models.NewCatalogStore(pool).SaveSnapshot(ctx, snapshot)
	if err != nil {
		return errors.New("official catalog save failed")
	}
	var verified bool
	err = pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.upstream_catalog_snapshots
		WHERE id=$1 AND source_scope=$2 AND fetch_status='succeeded' AND payload=$3::jsonb)`,
		id, snapshot.SourceScope, []byte(snapshot.Payload)).Scan(&verified)
	if err != nil || !verified {
		return fmt.Errorf("catalog saved as %s but readback verification failed", id)
	}
	fmt.Printf("official catalog saved and verified: snapshot=%s models=%d\n", id, len(snapshot.Models))
	return nil
}
