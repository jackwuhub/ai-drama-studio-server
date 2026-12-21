package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	testOperator = "10000000-0000-4000-8000-000000000003"
	testOffering = "10000000-0000-4000-8000-000000000001"
	testSnapshot = "10000000-0000-4000-8000-000000000002"
	testModel    = "public-example"
)

func TestParseOptions(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want options
		err  string
	}{
		{name: "default preview"},
		{name: "explicit apply", args: []string{"--apply", "--operator-id", testOperator}, want: options{true, testOperator}},
		{name: "missing operator", args: []string{"--apply"}, err: "requires --operator-id"},
		{name: "bad operator", args: []string{"--apply", "--operator-id", strings.Repeat("a", 36)}, err: "operator's UUID"},
		{name: "operator alone", args: []string{"--operator-id", testOperator}, err: "requires --apply"},
		{name: "positional", args: []string{"not-a-model"}, err: "unexpected positional"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseOptions(tt.args, io.Discard)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("wanted %q, got %v", tt.err, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestRepriceTransaction(t *testing.T) {
	for _, tt := range []struct {
		name string
		opts options
		mode pgx.TxAccessMode
		iso  pgx.TxIsoLevel
		fail string
		want []string
	}{
		{"preview", options{}, pgx.ReadOnly, pgx.RepeatableRead, "", []string{"available", "candidates", "current", "prepare", "commit", "rollback"}},
		{"apply", options{true, testOperator}, pgx.ReadWrite, pgx.ReadCommitted, "", []string{"timeout", "available", "candidates", "advisory", "operator", "offering", "current", "prepare", "write", "commit", "rollback"}},
		{"preview with contract drift", options{}, pgx.ReadOnly, pgx.RepeatableRead, "drift", []string{"available", "candidates", "current", "prepare", "commit", "rollback"}},
		{"apply blocks contract drift", options{true, testOperator}, pgx.ReadWrite, pgx.ReadCommitted, "drift", []string{"timeout", "available", "candidates", "advisory", "operator", "offering", "current", "prepare", "rollback", "rollback"}},
		{"inactive operator", options{true, testOperator}, pgx.ReadWrite, pgx.ReadCommitted, "operator", []string{"timeout", "available", "candidates", "advisory", "operator", "rollback", "rollback"}},
		{"write failure", options{true, testOperator}, pgx.ReadWrite, pgx.ReadCommitted, "write", []string{"timeout", "available", "candidates", "advisory", "operator", "offering", "current", "prepare", "write", "rollback", "rollback"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			conn := &testConnection{t: t, fail: tt.fail}
			result, err := reprice(t.Context(), conn, tt.opts)
			if got := conn.opts; got.AccessMode != tt.mode || got.IsoLevel != tt.iso {
				t.Fatalf("unexpected transaction options: %+v", got)
			}
			if !reflect.DeepEqual(conn.calls, tt.want) {
				t.Fatalf("calls = %v, want %v", conn.calls, tt.want)
			}
			if tt.fail != "" && (tt.fail != "drift" || tt.opts.apply) {
				if err == nil || len(result.Changes) != 0 {
					t.Fatalf("failure returned success: %+v %v", result, err)
				}
				return
			}
			wantMode := "preview"
			if tt.opts.apply {
				wantMode = "applied"
			}
			if err != nil || result.Mode != wantMode || len(result.Changes) != 1 {
				t.Fatalf("unexpected result: %+v %v", result, err)
			}
			entry := result.Changes[0]
			if entry.Before.Revision != 2 || entry.After.Revision != 3 || entry.Before.PointsPerYuan != "7.2" || entry.After.PointsPerYuan != "1" ||
				entry.After.PublicPriceRule == "" || !strings.Contains(string(entry.After.PricingRule), `"0.000880"`) ||
				entry.Before.EndpointType != "chat" || entry.After.EndpointType != "chat" || !equalJSON(entry.After.PublicParams, []byte(`{"stream":true}`)) {
				t.Fatalf("report did not show normalized price and projection: %+v; %s", entry, entry.After.PricingRule)
			}
			if (tt.fail == "drift") != (len(entry.ContractDrift) > 0) {
				t.Fatalf("unexpected drift report: %v", entry.ContractDrift)
			}
		})
	}
}

func TestContractDriftIgnoresOnlyTheRevisionBump(t *testing.T) {
	before := models.CurrentConfiguration{Revision: 2, EndpointType: "video_generation", PublicParameters: []byte(`{"prompt":"text","count":3}`),
		ExecutionConstraints: []byte(`{"platform_media_config_version":9,"parameter":["a"]}`)}
	after := before
	after.ExecutionConstraints = []byte(`{"parameter":["a"],"platform_media_config_version":3}`)
	after.PublicParameters = []byte(`{"count":3, "prompt":"text"}`)
	if got := contractDrift(before, after); len(got) != 0 {
		t.Fatalf("same contract with new revision: %v", got)
	}
	after.ExecutionConstraints = []byte(`{"parameter":["a","b"],"platform_media_config_version":3}`)
	after.PublicParameters = []byte(`{"count":4, "prompt":"text"}`)
	if got, want := contractDrift(before, after), []string{"public_parameters", "execution_constraints.parameter"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

type testConnection struct {
	pgx.Tx
	t     *testing.T
	fail  string
	opts  pgx.TxOptions
	calls []string
}

func (c *testConnection) BeginTx(_ context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	c.opts = opts
	return c, nil
}

func (c *testConnection) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.calls = append(c.calls, "candidates")
	if sql != candidateSQL || !reflect.DeepEqual(args, []any{"1"}) {
		c.t.Fatalf("unexpected discovery: %s %v", sql, args)
	}
	return &testRows{}, nil
}

func (c *testConnection) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if sql == `SET LOCAL lock_timeout = '5s'` && len(args) == 0 {
		c.calls = append(c.calls, "timeout")
		return pgconn.CommandTag{}, nil
	}
	c.calls = append(c.calls, "advisory")
	if sql != lockConfigurationSQL || !reflect.DeepEqual(args, []any{testModel}) {
		c.t.Fatalf("unexpected exec: %s %v", sql, args)
	}
	return pgconn.CommandTag{}, nil
}

func (c *testConnection) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	row := func(call string, values ...any) pgx.Row {
		c.calls = append(c.calls, call)
		if c.fail == call {
			if call == "operator" {
				return testRow{err: pgx.ErrNoRows}
			}
			return testRow{err: errors.New("write failed")}
		}
		return testRow{values: values}
	}
	const scope = "aicost:primary"
	const specification = `{"schema_version":1,"model_id":"public-example","capabilities":[{"id":"text_chat","adapter":"openai_chat"}]}`
	switch {
	case strings.Contains(sql, "to_regclass"):
		return row("available", true)
	case sql == lockOperatorSQL:
		return row("operator", testOperator)
	case sql == lockOfferingSQL:
		return row("offering", "published")
	case strings.Contains(sql, "FROM public.model_current_configurations c") && strings.Contains(sql, "WHERE c.offering_id=$1"):
		parameters := []byte(`{"stream":true}`)
		if c.fail == "drift" {
			parameters = []byte(`{"stream":false}`)
		}
		return row("current", testOffering, "token-old", int64(2), []byte(specification), "token",
			[]byte(`{"unit":"token","per_1000_uncached_input":"0.006336","per_1000_output":"0.012672"}`),
			[]byte(`{"provider":"aicost","model_id":"text","snapshot_id":"`+testSnapshot+`","group":"g","price_multiplier":"1","upstream_spec":{"model_name":"text","model_type":"language","quota_type":0,"model_ratio":0.5,"completion_ratio":2,"enable_groups":["g"],"group_ratios":{"g":0.8},"supported_endpoint_types":["openai"]},"aicost_billing":{"group":"g","quota_per_usd":500000,"points_per_usd":"7.2","markup_percent":"10"}}`),
			scope, "chat", []byte(`{"aicost_billing":{"group":"g","quota_per_usd":500000},"activation_max_output_tokens":4096,"platform_text_config_version":2,"text_wire_protocols":["openai_chat"]}`),
			parameters, "before", "", time.Time{}, testOperator)
	case strings.Contains(sql, "FROM public.model_offerings o LEFT JOIN public.model_source_receipts"):
		return row("prepare", testOffering, "text", testSnapshot, scope, "text", "Example", "", "published", true)
	case strings.HasPrefix(sql, "UPDATE public.model_current_configurations"):
		if len(args) != 13 || args[0] != testOffering || args[1] != testOperator || args[12] != int64(2) {
			c.t.Fatalf("expected compare-and-swap of current row 2 by operator, got %v", args)
		}
		return row("write", testOffering, "token-new", int64(3), []byte(args[2].(json.RawMessage)), args[3],
			[]byte(args[4].(json.RawMessage)), []byte(args[5].(json.RawMessage)), args[6], args[7], []byte(args[8].(json.RawMessage)),
			[]byte(args[9].(json.RawMessage)), args[10], args[11], time.Time{}, testOperator)
	default:
		c.t.Fatalf("unexpected query row: %s", sql)
		return nil
	}
}

func (c *testConnection) Commit(context.Context) error {
	c.calls = append(c.calls, "commit")
	return nil
}

func (c *testConnection) Rollback(context.Context) error {
	c.calls = append(c.calls, "rollback")
	return nil
}

type testRows struct {
	pgx.Rows
	read bool
}

func (r *testRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (*testRows) Close()     {}
func (*testRows) Err() error { return nil }

func (*testRows) Scan(dest ...any) error {
	return testRow{values: []any{testOffering, testModel, "published"}}.Scan(dest...)
}

type testRow struct {
	values []any
	err    error
}

func (r testRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return errors.New("unexpected row width")
	}
	for i, v := range r.values {
		reflect.ValueOf(dest[i]).Elem().Set(reflect.ValueOf(v))
	}
	return nil
}
