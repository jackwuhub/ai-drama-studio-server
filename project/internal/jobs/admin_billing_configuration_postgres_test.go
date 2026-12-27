package jobs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestAdminBillingCurrentPricePostgres(t *testing.T) {
	dir := os.Getenv("ADMIN_BILLING_TEST_SOCKET_DIR")
	if dir == "" {
		t.Skip("requires isolated PostgreSQL instance")
	}
	info, err := os.Stat(dir)
	if err != nil || !filepath.IsAbs(dir) || info.Mode().Perm() != 0700 {
		t.Fatal("expected private absolute socket directory")
	}
	cfg, err := pgx.ParseConfig("postgres://postgres@localhost/postgres?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Host = dir
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(t.Context())
	var dataDir string
	if err := conn.QueryRow(t.Context(), "SHOW data_directory").Scan(&dataDir); err != nil || filepath.Clean(dataDir) != filepath.Join(dir, "data") {
		t.Fatal("not the isolated PostgreSQL instance")
	}
	tx, err := conn.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	_, err = tx.Exec(t.Context(), `
 CREATE TABLE public.model_current_configurations(offering_id uuid, price_version_id uuid, billing_unit text, pricing_rule jsonb, upstream_reference jsonb, verified_channel_scope text);
 CREATE TABLE public.price_versions(id uuid, offering_id uuid, billing_unit text, pricing_rule jsonb, upstream_reference jsonb, verified_channel_scope text, currency_or_unit text, effective_at timestamptz, retired_at timestamptz);
 INSERT INTO public.price_versions VALUES ('00000000-0000-0000-0000-000000000002','00000000-0000-0000-0000-000000000001','second','{}','{"billing_mode":"response_usage"}',NULL,'points',now(),NULL);
 INSERT INTO public.model_current_configurations VALUES ('00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000002','second','{}','{"billing_mode":"response_usage"}',NULL);
 `)
	if err != nil {
		t.Fatal(err)
	}
	query := `SELECT COALESCE((SELECT COALESCE(cp.billing_unit,cfg.billing_unit)` + adminCurrentPriceFrom + `),'') FROM (SELECT '00000000-0000-0000-0000-000000000001'::uuid AS offering_id) j`
	var unit string
	if err := tx.QueryRow(t.Context(), query).Scan(&unit); err != nil || unit != "second" {
		t.Fatalf("current unit %q: %v", unit, err)
	}
	if _, err := tx.Exec(t.Context(), "UPDATE public.model_current_configurations SET billing_unit='request'"); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(t.Context(), query).Scan(&unit); err != nil || unit != "" {
		t.Fatalf("mismatched price exposed %q: %v", unit, err)
	}
}
