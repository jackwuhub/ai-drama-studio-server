package models

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestXiaoxiaoDirectoryReferenceFields(t *testing.T) {
	raw := []byte(`{"data":[{"id":"sample","category":"video","description":"reference text","pricing_cny":"¥1/秒","secret":"ignored"}]}`)
	fields, err := xiaoxiaoDirectoryReferences(raw)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if json.Unmarshal(fields["sample"], &got) != nil || got["pricing_cny"] != "¥1/秒" || got["secret"] != "" {
		t.Fatal(got)
	}
}

// Run only against a separately restored, disposable local database.
func TestXiaoxiaoDirectoryObservationLocal(t *testing.T) {
	dsn := os.Getenv("PLATFORM_DIRECTORY_TEST_DSN")
	if dsn == "" {
		t.Skip("set a disposable local verification database DSN")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var host, db string
	if err := pool.QueryRow(ctx, `SELECT host(inet_server_addr()),current_database()`).Scan(&host, &db); err != nil || host != "127.0.0.1" || db != "studio_platform_verify" {
		t.Fatal("requires disposable local studio_platform_verify")
	}
	store := NewCatalogStore(pool)
	var before, after int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.price_versions`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Second)
	for i, price := range []string{"¥1/秒", "¥2/秒"} {
		raw := []byte(fmt.Sprintf(`{"currency":"CNY","count":1,"data":[{"id":"platform-sync-test","category":"video","endpoint":"/v1/videos","description":"test","pricing_cny":%q}]}`, price))
		snapshot, err := ImportXiaoxiaoSnapshot(raw, XiaoxiaoCatalogScope, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		id, err := store.SaveSnapshot(ctx, snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.ObserveXiaoxiaoDirectory(ctx, id, snapshot, raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM public.price_versions`).Scan(&after); err != nil || before != after {
		t.Fatalf("price versions changed: %d -> %d (%v)", before, after, err)
	}
	var fields []byte
	if err := pool.QueryRow(ctx, `SELECT fields FROM public.xiaoxiao_catalog_change_notices
		WHERE model_id='platform-sync-test' AND kind='changed' ORDER BY sequence_no DESC LIMIT 1`).Scan(&fields); err != nil {
		t.Fatal(err)
	}
	var changes []CatalogFieldChange
	if json.Unmarshal(fields, &changes) != nil || len(changes) != 1 || changes[0].Field != "pricing_cny" {
		t.Fatalf("unexpected changes %s", fields)
	}
}
