package models

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"ai-drama-studio-server/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestConfiguredConnectivityPostgres(t *testing.T) {
	dsn := os.Getenv("CONFIGURED_CONNECTIVITY_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set CONFIGURED_CONNECTIVITY_POSTGRES_DSN to a disposable local PostgreSQL database migrated through version 39")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(testdb.Validate(dsn))
	pool, err := pgxpool.New(ctx, dsn)
	must(err)
	defer pool.Close()
	must(testdb.VerifyConnected(ctx, pool))
	tx, err := pool.Begin(ctx)
	must(err)
	defer tx.Rollback(context.Background())
	operator, err := catalogUUID()
	must(err)
	model, err := catalogUUID()
	must(err)
	_, err = tx.Exec(ctx, `INSERT INTO public.operators(id,account,account_normalized,password_hash)
		VALUES($1,$2,$2,'disposable-test')`, operator, "probe_"+operator[:8])
	must(err)
	save := func(version int64, spec string) {
		t.Helper()
		_, err := tx.Exec(ctx, `INSERT INTO public.model_capability_template_versions(model_id,version,specification,created_by) VALUES($1,$2,$3,$4)`, model, version, spec, operator)
		must(err)
	}
	save(1, `{"capabilities":[{"id":"image_edit","adapter":"openai_image","label":"A"}]}`)
	target := ConfiguredConnectivityTarget{ModelID: model, Endpoint: "image_edit", Wire: "openai_images", Scope: AICostPrimaryScope,
		TemplateVersion: 1, Mapping: json.RawMessage(`{"mode":"image_edit","media_input_transport":"multipart"}`),
		Parameters: json.RawMessage(`{"n":1,"size":"1024x1024"}`)}
	var production = json.RawMessage(`{"quote_contract":{"parameters":{"n":{"minimum":1,"maximum":1},"size":{"values":["1024x1024"]}}}}`)
	a := Activation{UpstreamModel: model, Endpoint: "image_edit", CredentialScope: AICostPrimaryScope, Constraints: production}
	status := func(a Activation, want string) {
		t.Helper()
		got, err := checkConfiguredConnectivity(ctx, tx, a)
		must(err)
		if got != want {
			t.Fatalf("connectivity status %q, want %q", got, want)
		}
	}
	receipt := func() string {
		t.Helper()
		id, err := catalogUUID()
		must(err)
		return id
	}
	status(a, "untested")
	unsafe := target
	unsafe.Parameters = json.RawMessage(`{"prompt":"must not persist"}`)
	if err := BeginConfiguredConnectivityAttempt(ctx, tx, unsafe, operator, receipt()); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("unsafe evidence was not rejected: %v", err)
	}
	first := receipt()
	must(BeginConfiguredConnectivityAttempt(ctx, tx, target, operator, first))
	status(a, "pending")
	must(FinishConfiguredConnectivityAttempt(ctx, tx, target, first, "passed"))
	status(a, "passed")
	changed := a
	changed.Constraints = json.RawMessage(`{"aicost_billing":{"group":"different-rate"},"quote_contract":{"parameters":{"n":{"minimum":1,"maximum":1},"size":{"values":["1024x1024"]}}}}`)
	status(changed, "passed")
	changed.Constraints = json.RawMessage(`{"quote_contract":{"parameters":{"size":{"values":["3072x1728"]}}}}`)
	status(changed, "stale")
	changed = a
	changed.CredentialScope = "different-scope"
	status(changed, "stale")
	changed = a
	changed.Constraints = json.RawMessage(`{"image_wire_protocol":"gemini_generate_content"}`)
	status(changed, "untested")
	save(2, `{"capabilities":[{"id":"image_edit","adapter":"openai_image","label":"renamed"},{"id":"image_generation","adapter":"openai_image"}]}`)
	status(a, "passed")
	if err := BeginConfiguredConnectivityAttempt(ctx, tx, target, operator, receipt()); !errors.Is(err, ErrOfferingConnectivityRequired) {
		t.Fatalf("superseded template may not start a new probe: %v", err)
	}
	save(3, `{"capabilities":[{"id":"image_edit","adapter":"openai_image","parameters":[{"name":"size","options":["3072x1728"]}]}]}`)
	status(a, "stale")
	save(4, `{"capabilities":[{"id":"image_edit","adapter":"openai_image","label":"A"}]}`)
	status(a, "stale") // Restoring the old config does not resurrect a superseded pass.
	target.TemplateVersion = 4
	second := receipt()
	must(BeginConfiguredConnectivityAttempt(ctx, tx, target, operator, second))
	status(a, "pending")
	must(FinishConfiguredConnectivityAttempt(ctx, tx, target, second, "failed"))
	status(a, "failed")
	t.Run("unified media", func(t *testing.T) {
		checkUnifiedMediaConnectivity(t, ctx, tx, operator, model)
	})
	// A different connection cannot bypass the same lock used by template.Save
	// and publication to acquire a template snapshot before making a decision.
	blocked, err := pool.Begin(ctx)
	must(err)
	defer blocked.Rollback(context.Background())
	_, err = blocked.Exec(ctx, `SET LOCAL lock_timeout='100ms'`)
	must(err)
	_, err = blocked.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('model-capability-template:'||$1,0))`, model)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("probe and template.Save do not share their publication lock: %v", err)
	}
	must(blocked.Rollback(ctx))
	// A higher isolation write could retain a stale snapshot after waiting.
	rr, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	must(err)
	defer rr.Rollback(context.Background())
	_, err = rr.Exec(ctx, lockConfiguredConnectivityQuery, model)
	if !errors.As(err, &pgErr) || pgErr.Code != "P0001" {
		t.Fatalf("stale-snapshot write isolation did not fail closed: %v", err)
	}
}

func checkUnifiedMediaConnectivity(t *testing.T, ctx context.Context, tx pgx.Tx, operator, model string) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var version int64
	must(tx.QueryRow(ctx, `SELECT max(version) FROM public.model_capability_template_versions WHERE model_id=$1`, model).Scan(&version))
	save := func(spec string) {
		t.Helper()
		version++
		_, err := tx.Exec(ctx, `INSERT INTO public.model_capability_template_versions(model_id,version,specification,created_by) VALUES($1,$2,$3,$4)`, model, version, spec, operator)
		must(err)
	}
	status := func(endpoint, production, want string) {
		t.Helper()
		got, err := checkConfiguredConnectivity(ctx, tx, Activation{UpstreamModel: model, Endpoint: endpoint,
			CredentialScope: AICostPrimaryScope, Constraints: json.RawMessage(production)})
		must(err)
		if got != want {
			t.Fatalf("%s with %s: connectivity status %q, want %q", endpoint, production, got, want)
		}
	}
	target := func(endpoint, wire, mapping, parameters string) ConfiguredConnectivityTarget {
		return ConfiguredConnectivityTarget{ModelID: model, Endpoint: endpoint, Wire: wire,
			Scope: AICostPrimaryScope, TemplateVersion: version, Mapping: json.RawMessage(mapping), Parameters: json.RawMessage(parameters)}
	}
	pass := func(target ConfiguredConnectivityTarget) {
		t.Helper()
		receipt, err := catalogUUID()
		must(err)
		must(BeginConfiguredConnectivityAttempt(ctx, tx, target, operator, receipt))
		must(FinishConfiguredConnectivityAttempt(ctx, tx, target, receipt, "passed"))
	}
	reject := func(target ConfiguredConnectivityTarget) {
		t.Helper()
		receipt, err := catalogUUID()
		must(err)
		if err := BeginConfiguredConnectivityAttempt(ctx, tx, target, operator, receipt); !errors.Is(err, ErrOfferingConnectivityRequired) {
			t.Fatalf("invalid saved template target was not rejected: %v", err)
		}
		savepoint, err := tx.Begin(ctx)
		must(err)
		_, err = savepoint.Exec(ctx, `INSERT INTO public.model_execution_probe_attempts
			(receipt_id,model_id,template_version,endpoint_type,wire_protocol,credential_scope,mapping_json,parameters_json,operator_id,status)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,'pending')`, receipt, model, target.TemplateVersion, target.Endpoint,
			target.Wire, target.Scope, target.Mapping, target.Parameters, operator)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "P0001" {
			t.Fatalf("direct insert bypassed saved template guard: %v", err)
		}
		must(savepoint.Rollback(ctx))
	}

	const imageProduction = `{"quote_contract":{"parameters":{"n":{"minimum":1,"maximum":1}}}}`
	const imageEditMapping = `{"mode":"image_generation","media_input_transport":"multipart"}`
	const imageGenerateMapping = `{"mode":"image_generation"}`
	save(`{"capabilities":[{"id":"image_generation","adapter":"openai_image","inputs":[]}]}`)
	reject(target("image_edit", "openai_images", imageEditMapping, `{"n":1}`))
	pass(target("image_generation", "openai_images", imageGenerateMapping, `{"n":1}`))
	status("image_generation", imageProduction, "passed")
	save(`{"capabilities":[{"id":"image_generation","adapter":"openai_image","inputs":[{"name":"images","required":false,"max_count":2}]}]}`)
	pass(target("image_generation", "openai_images", imageGenerateMapping, `{"n":1}`))
	pass(target("image_edit", "openai_images", imageEditMapping, `{"n":1}`))
	status("image_generation", imageProduction, "passed")
	status("image_edit", imageProduction, "passed")
	status("image_edit", `{"media_input_transport":"url"}`, "stale")
	save(`{"capabilities":[{"id":"image_generation","adapter":"openai_image","inputs":[{"name":"images","required":true,"max_count":2}]}]}`)
	reject(target("image_generation", "openai_images", imageGenerateMapping, `{"n":1}`))
	pass(target("image_edit", "openai_images", imageEditMapping, `{"n":1}`))
	status("image_edit", imageProduction, "passed")
	status("image_generation", imageProduction, "stale")
	save(`{"capabilities":[{"id":"image_generation","adapter":"gemini_image","inputs":[{"name":"images","required":false,"max_count":1}]}]}`)
	pass(target("image_edit", "gemini_generate_content", imageEditMapping, `{"n":1}`))
	status("image_edit", `{"image_wire_protocol":"gemini_generate_content","quote_contract":{"parameters":{"n":{"minimum":1,"maximum":1}}}}`, "passed")

	const videoPromptMapping = `{"mode":"video_generation","video_duration_as":"duration"}`
	const videoImageMapping = `{"mode":"video_generation","video_duration_as":"duration","media_input_transport":"multipart","video_inputs":{"images":"reference_images"},"video_input_counts":{"images":2}}`
	const videoSourceMapping = `{"mode":"video_generation","video_duration_as":"duration","media_input_transport":"multipart","video_inputs":{"videos":"videos"},"video_input_counts":{"videos":1}}`
	const videoBothMapping = `{"mode":"video_generation","video_duration_as":"duration","media_input_transport":"multipart","video_inputs":{"images":"reference_images","videos":"videos"},"video_input_counts":{"images":2,"videos":1}}`
	const videoPromptProduction = `{"video_duration_as":"duration"}`
	const videoImageProduction = `{"video_duration_as":"duration","raw_video_sources":{"reference_images":2}}`
	const videoBothProduction = `{"video_duration_as":"duration","raw_video_sources":{"reference_images":2,"videos":1}}`
	save(`{"capabilities":[{"id":"video_generation","adapter":"aicost_video","inputs":[{"name":"images","required":false,"max_count":2},{"name":"videos","required":false,"max_count":1}]}]}`)
	pass(target("video_generation", "openai_videos", videoPromptMapping, `{"count":5}`))
	status("video_generation", videoPromptProduction, "passed")
	pass(target("video_generation", "openai_videos", videoImageMapping, `{"count":5}`))
	status("video_generation", videoPromptProduction, "stale")
	status("video_generation", videoImageProduction, "passed")
	status("video_generation", `{"video_duration_as":"duration","raw_video_sources":{"images":2}}`, "stale")
	status("video_generation", `{"video_duration_as":"duration","raw_video_sources":{"reference_images":1}}`, "stale")
	status("video_generation", `{"video_duration_as":"duration","media_input_transport":"url","raw_video_sources":{"reference_images":2}}`, "stale")
	pass(target("video_generation", "openai_videos", videoSourceMapping, `{"count":5}`))
	status("video_generation", `{"video_duration_as":"duration","raw_video_sources":{"videos":1}}`, "passed")
	pass(target("video_generation", "openai_videos", videoBothMapping, `{"count":5}`))
	status("video_generation", videoImageProduction, "stale")
	status("video_generation", videoBothProduction, "passed")
	save(`{"capabilities":[{"id":"video_generation","adapter":"aicost_video","inputs":[{"name":"videos","required":false,"max_count":1},{"name":"images","required":false,"max_count":2}],"field_order":["videos","images"]}]}`)
	status("video_generation", videoBothProduction, "passed") // Reordering is presentation only.
	save(`{"capabilities":[{"id":"video_generation","adapter":"aicost_video","inputs":[{"name":"images","required":true,"max_count":2},{"name":"videos","required":false,"max_count":1}]}]}`)
	status("video_generation", videoBothProduction, "stale")
	pass(target("video_generation", "openai_videos", videoPromptMapping, `{"count":5}`))
	status("video_generation", videoBothProduction, "stale")
	pass(target("video_generation", "openai_videos", videoImageMapping, `{"count":5}`))
	status("video_generation", videoImageProduction, "passed")
	save(`{"capabilities":[{"id":"video_image_to_video","adapter":"aicost_video","inputs":[{"name":"images","required":true,"max_count":2}]}]}`)
	pass(target("video_generation", "openai_videos", `{"mode":"video_image_to_video","video_duration_as":"duration"}`, `{"count":5}`))
	status("video_generation", videoImageProduction, "stale")
	pass(target("video_generation", "openai_videos", `{"mode":"video_image_to_video","video_duration_as":"duration","media_input_transport":"multipart","video_inputs":{"images":"reference_images"},"video_input_counts":{"images":2}}`, `{"count":5}`))
	status("video_generation", videoImageProduction, "passed")
}
