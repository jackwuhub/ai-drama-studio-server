package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	operator = "10000000-0000-4000-8000-000000000003"
	offering = "10000000-0000-4000-8000-000000000001"
	second   = "10000000-0000-4000-8000-000000000004"
	snapshot = "10000000-0000-4000-8000-000000000002"
	model    = "public-example"
	model2   = "public-second"
	upstream = "ordinary-test-video"
	scope    = "aicost:primary"
)

func TestOptions(t *testing.T) {
	for _, args := range [][]string{
		nil, {"--model-id", ""}, {"--model-id", "*"}, {"--model-id", model, "--model-id", model},
		{"--model-id", model, "--operator-id", operator}, {"--apply", "--model-id", model}, {"--apply", "--model-id", model, "--operator-id", "oops"},
		{"--model-id", model, model2},
	} {
		if _, err := parseOptions(args, io.Discard); err == nil {
			t.Errorf("accepted unsafe arguments %v", args)
		}
	}
	for _, extra := range [][]string{nil, {"--apply", "--operator-id", operator}} {
		opts, err := parseOptions(append([]string{"--model-id", model, "--model-id", model2}, extra...), io.Discard)
		if err != nil || !slices.Equal(opts.modelIDs, []string{model, model2}) || opts.apply != (len(extra) > 0) {
			t.Fatalf("unexpected options: %+v %v", opts, err)
		}
	}
}

func TestRefreshTransactions(t *testing.T) {
	for _, tt := range []struct {
		name      string
		apply     bool
		fail      string
		want      []string
		err       string
		block     string
		required  bool
		requested []string
	}{
		{name: "preview optional", requested: []string{model}, want: []string{"available", "find:" + model, "read:" + offering, "prepare:" + offering, "commit"}},
		{name: "preview by offering UUID", requested: []string{offering}, want: []string{"available", "find:" + offering, "read:" + offering, "prepare:" + offering, "commit"}},
		{name: "preview required", required: true, requested: []string{model}, want: []string{"available", "find:" + model, "read:" + offering, "prepare:" + offering, "commit"}},
		{name: "preview reports material drift", fail: "price", block: "public_price_rule", requested: []string{model},
			want: []string{"available", "find:" + model, "read:" + offering, "prepare:" + offering, "commit"}},
		{name: "apply", apply: true, requested: []string{model2, model}, want: []string{"timeout", "available", "advisory:" + model, "advisory:" + model2, "operator", "lock:" + model,
			"read:" + offering, "prepare:" + offering, "lock:" + model2, "read:" + second, "prepare:" + second, "write:" + offering, "write:" + second, "commit"}},
		{name: "missing target aborts entire apply before writes", apply: true, fail: "missing", requested: []string{model2, model}, err: "not a current published video offering",
			want: []string{"timeout", "available", "advisory:" + model, "advisory:" + model2, "operator", "lock:" + model, "read:" + offering, "prepare:" + offering, "lock:" + model2, "rollback"}},
		{name: "already configured target aborts", apply: true, fail: "refreshed", requested: []string{model}, err: "already contains platform_video_uploads",
			want: []string{"timeout", "available", "advisory:" + model, "operator", "lock:" + model, "read:" + offering, "rollback"}},
		{name: "inactive operator", apply: true, fail: "operator", requested: []string{model}, err: "does not identify an active operator",
			want: []string{"timeout", "available", "advisory:" + model, "operator", "rollback"}},
		{name: "price drift blocks apply", apply: true, fail: "price", requested: []string{model}, err: "public_price_rule",
			want: []string{"timeout", "available", "advisory:" + model, "operator", "lock:" + model, "read:" + offering, "prepare:" + offering, "rollback"}},
		{name: "failed second CAS rolls back first write", apply: true, fail: "write", requested: []string{model2, model}, err: "current model configuration changed",
			want: []string{"timeout", "available", "advisory:" + model, "advisory:" + model2, "operator", "lock:" + model, "read:" + offering, "prepare:" + offering,
				"lock:" + model2, "read:" + second, "prepare:" + second, "write:" + offering, "write:" + second, "rollback"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			conn := &testDB{t: t, fail: tt.fail, required: tt.required}
			opts := options{modelIDs: tt.requested, apply: tt.apply}
			if tt.apply {
				opts.operatorID = operator
			}
			got, err := refresh(t.Context(), conn, opts)
			mode, access, isolation := "preview", pgx.ReadOnly, pgx.RepeatableRead
			if tt.apply {
				mode, access, isolation = "applied", pgx.ReadWrite, pgx.ReadCommitted
			}
			if conn.opts.AccessMode != access || conn.opts.IsoLevel != isolation || !slices.Equal(conn.calls, tt.want) {
				t.Fatalf("tx options %+v and calls %v; want %v/%v %v (err %v)", conn.opts, conn.calls, access, isolation, tt.want, err)
			}
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) || len(got.Changes) != 0 {
					t.Fatalf("wanted %s, got %+v %v", tt.err, got, err)
				}
				return
			}
			if err != nil || got.Mode != mode || len(got.Changes) != len(tt.requested) {
				t.Fatalf("unexpected report: %+v %v", got, err)
			}
			for _, entry := range got.Changes {
				if entry.Before.Revision != 2 || entry.After.Revision != 3 || entry.After.Endpoint != "/v1/videos" ||
					!slices.Equal(entry.Before.Modes, []string{"text_to_video"}) || len(entry.Before.Inputs) != 0 ||
					!slices.Equal(entry.After.Inputs, []string{"images"}) || !slices.Contains(entry.After.Modes, "image_to_video") ||
					slices.Contains(entry.After.Modes, "text_to_video") == tt.required || entry.After.Uploads["images"].Required != tt.required || entry.After.Uploads["images"].MaxCount != 9 {
					t.Fatalf("unexpected contract report: %+v", entry)
				}
				var wantBlockers []string
				if tt.block != "" {
					wantBlockers = []string{tt.block}
				}
				if !slices.Equal(wantBlockers, entry.ApplyBlockers) {
					t.Fatalf("unexpected blockers: %v", entry.ApplyBlockers)
				}
			}
		})
	}
}

func TestCompareProjectionGuardsSourceBoundsAndUploadReflection(t *testing.T) {
	db := &testDB{t: t}
	current := db.fixture(offering)
	saved, err := eligible(current)
	if err != nil {
		t.Fatal(err)
	}
	next, err := models.PrepareCurrentConfiguration(t.Context(), db, current, current, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		want   string
		modify func(*models.CurrentConfiguration)
	}{
		{"upstream_reference", func(c *models.CurrentConfiguration) { c.UpstreamReference = []byte(`{}`) }},
		{"specification", func(c *models.CurrentConfiguration) { c.Specification = []byte(`{}`) }},
		{"pricing_rule", func(c *models.CurrentConfiguration) { c.PricingRule = []byte(`{}`) }},
		{"max_points", func(c *models.CurrentConfiguration) { c.MaxPoints = "3.500000" }},
		{"execution_constraints.video_duration_as", func(c *models.CurrentConfiguration) {
			c.ExecutionConstraints = []byte(strings.ReplaceAll(string(c.ExecutionConstraints), `"video_duration_as":"duration"`, `"video_duration_as":"seconds"`))
		}},
		{"execution_constraints.quote_contract.fixed_maximum", func(c *models.CurrentConfiguration) {
			c.ExecutionConstraints = []byte(strings.ReplaceAll(string(c.ExecutionConstraints), `"fixed_maximum":15`, `"fixed_maximum":10`))
		}},
		{"missing or inconsistent configured video image upload route", func(c *models.CurrentConfiguration) {
			c.ExecutionConstraints = []byte(strings.ReplaceAll(string(c.ExecutionConstraints), `"required":false`, `"required":true`))
		}},
	} {
		t.Run(tt.want, func(t *testing.T) {
			candidate := next
			tt.modify(&candidate)
			result := compareProjection(current, candidate, saved)
			if !slices.Contains(result.ApplyBlockers, tt.want) {
				t.Fatalf("wanted %s, got %+v", tt.want, result)
			}
		})
	}
	// The route may normalize the generic images field to reference_images.
	alias := saved[0]
	alias.Name = "reference_images"
	if !reflectsSavedUploads(saved, map[string]models.VideoUploadInput{alias.Name: alias}) {
		t.Fatal("expected recognized image route name normalization")
	}
}

func TestEligibilityRejectsNonmatchingCurrentTemplates(t *testing.T) {
	fixture := (&testDB{t: t}).fixture(offering)
	for _, tt := range []struct {
		want   string
		modify func(*models.CurrentConfiguration)
	}{
		{"no executable current video publication contract", func(c *models.CurrentConfiguration) { c.EndpointType = "image_generation" }},
		{"no executable current video publication contract", func(c *models.CurrentConfiguration) {
			c.ExecutionConstraints = []byte(`{"publication_only":true}`)
		}},
		{"video upscale is not supported", func(c *models.CurrentConfiguration) {
			c.ExecutionConstraints = []byte(`{"video_upscale":"720p"}`)
		}},
		{"no saved ordinary video template", func(c *models.CurrentConfiguration) { c.Specification = nil }},
		{"no saved image upload slot", func(c *models.CurrentConfiguration) {
			c.Specification = []byte(`{"schema_version":1,"capabilities":[{"id":"video_generation","adapter":"aicost_video","inputs":[{"name":"videos","max_count":1,"max_bytes":10,"mime_types":["video/mp4"]}]}]}`)
		}},
	} {
		candidate := fixture
		tt.modify(&candidate)
		if _, err := eligible(candidate); err == nil || err.Error() != tt.want {
			t.Errorf("wanted %s, got %v", tt.want, err)
		}
	}
}

type testDB struct {
	pgx.Tx
	t        *testing.T
	fail     string
	required bool
	opts     pgx.TxOptions
	calls    []string
	closed   bool
}

func (db *testDB) fixture(id string) models.CurrentConfiguration {
	required := "false"
	if db.required {
		required = "true"
	}
	c := models.CurrentConfiguration{OfferingID: id, Token: "previous", Revision: 2, BillingUnit: "second", VerifiedChannelScope: scope, EndpointType: "video_generation",
		Specification:        []byte(`{"schema_version":1,"capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text"},{"name":"duration_seconds","type":"integer","required":true}],"inputs":[{"name":"images","required":` + required + `,"max_count":9,"max_bytes":1048576,"mime_types":["image/png"]}]}]}`),
		PricingRule:          []byte(`{"unit":"second","per_second":"2.000000"}`),
		UpstreamReference:    []byte(`{"provider":"aicost","model_id":"` + upstream + `","snapshot_id":"` + snapshot + `","group":"g","price_multiplier":"1","upstream_spec":{"model_name":"` + upstream + `","model_type":"video","quota_type":1,"model_price":0.1,"enable_groups":["g"],"group_ratios":{"g":1},"video_billing_unit":"second","supported_endpoint_types":["openai"]},"aicost_billing":{"group":"g","quota_per_usd":500000,"points_per_usd":"1","markup_percent":"0"}}`),
		ExecutionConstraints: []byte(`{"aicost_billing":{"group":"g","quota_per_usd":500000},"result_hosts":["aicost.me"],"video_duration_as":"duration","quote_contract":{"fixed_maximum":15,"platform_maximum":15,"request_seconds":true,"parameters":{"count":{"minimum":5,"maximum":15}}}}`),
		PublicParameters:     []byte(`{"count":{"minimum":5,"maximum":15,"required":true}}`),
		PublicPriceRule:      "约 2.000000 积分 / 秒，按实际用量结算", MaxPoints: "30.000000", SavedBy: operator,
	}
	if db.fail == "price" {
		c.PublicPriceRule = "changed"
	}
	if db.fail == "refreshed" {
		c.ExecutionConstraints = []byte(`{"platform_video_uploads":null}`)
	}
	return c
}

func (db *testDB) BeginTx(_ context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	db.opts = opts
	return db, nil
}

func (db *testDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	switch sql {
	case `SET LOCAL lock_timeout = '5s'`:
		db.calls = append(db.calls, "timeout")
	case lockConfigurationSQL:
		db.calls = append(db.calls, "advisory:"+args[0].(string))
	default:
		db.t.Fatalf("unexpected exec: %s", sql)
	}
	return pgconn.CommandTag{}, nil
}

func (db *testDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	log := func(call string, values ...any) pgx.Row {
		db.calls = append(db.calls, call)
		return testRow{values: values}
	}
	switch {
	case strings.Contains(sql, "to_regclass"):
		return log("available", true)
	case sql == lockOperatorSQL:
		if len(args) != 1 || args[0] != operator {
			db.t.Fatalf("unexpected operator %v", args)
		}
		if db.fail == "operator" {
			db.calls = append(db.calls, "operator")
			return testRow{err: pgx.ErrNoRows}
		}
		return log("operator", operator)
	case sql == findOfferingSQL || sql == findOfferingSQL+` FOR UPDATE OF o`:
		id := args[0].(string)
		kind := "find:"
		if sql != findOfferingSQL {
			kind = "lock:"
		}
		if id == model2 {
			if db.fail == "missing" {
				db.calls = append(db.calls, kind+id)
				return testRow{err: pgx.ErrNoRows}
			}
			return log(kind+id, second, upstream)
		}
		if id != model {
			db.t.Fatalf("read an unrequested model: %v", args)
		}
		return log(kind+id, offering, upstream)
	case sql == findOfferingUUIDSQL:
		if args[0] != offering {
			db.t.Fatalf("unexpected UUID query arguments: %v", args)
		}
		return log("find:"+offering, offering, upstream)
	case strings.Contains(sql, "FROM public.model_current_configurations c") && strings.Contains(sql, "WHERE c.offering_id=$1"):
		id := args[0].(string)
		c := db.fixture(id)
		return log("read:"+id, c.OfferingID, c.Token, c.Revision, c.Specification, c.BillingUnit, c.PricingRule, c.UpstreamReference,
			c.VerifiedChannelScope, c.EndpointType, c.ExecutionConstraints, c.PublicParameters, c.PublicPriceRule, c.MaxPoints, time.Time{}, operator)
	case strings.Contains(sql, "FROM public.model_offerings o LEFT JOIN public.model_source_receipts"):
		id := args[0].(string)
		return log("prepare:"+id, id, "video_generation", snapshot, scope, upstream, "Example", "", "published", true)
	case strings.HasPrefix(sql, "UPDATE public.model_current_configurations"):
		if len(args) != 13 || args[1] != operator || args[12] != int64(2) {
			db.t.Fatalf("expected CAS against current revision by active operator, got %v", args)
		}
		id := args[0].(string)
		c := db.fixture(id)
		spec, err := models.BindCurrentConfigurationOffering(c.Specification, id)
		if err != nil || !equalJSON(args[2].(json.RawMessage), spec) || !equalJSON(args[4].(json.RawMessage), c.PricingRule) || !equalJSON(args[5].(json.RawMessage), c.UpstreamReference) {
			db.t.Fatal("a protected field changed on write")
		}
		if db.fail == "write" && id == second {
			db.calls = append(db.calls, "write:"+id)
			return testRow{err: pgx.ErrNoRows}
		}
		return log("write:"+id, id, "replaced", int64(3), []byte(args[2].(json.RawMessage)), args[3], []byte(args[4].(json.RawMessage)),
			[]byte(args[5].(json.RawMessage)), args[6], args[7], []byte(args[8].(json.RawMessage)), []byte(args[9].(json.RawMessage)), args[10], args[11], time.Time{}, operator)
	default:
		db.t.Fatalf("unexpected query: %s", sql)
		return nil
	}
}

func (db *testDB) Commit(context.Context) error {
	db.closed = true
	db.calls = append(db.calls, "commit")
	return nil
}

func (db *testDB) Rollback(context.Context) error {
	if db.closed {
		return pgx.ErrTxClosed
	}
	db.closed = true
	db.calls = append(db.calls, "rollback")
	return nil
}

type testRow struct {
	values []any
	err    error
}

func (row testRow) Scan(dest ...any) error {
	if row.err != nil {
		return row.err
	}
	if len(dest) != len(row.values) {
		return errors.New("unexpected result width")
	}
	for i, value := range row.values {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(value))
	}
	return nil
}
