package generation

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
)

func TestXiaoxiaoResponsePriceAdmissionFreezesOnlyProvenTerms(t *testing.T) {
	now := time.Now().UTC()
	constraints := []byte(`{"platform_owned":true,"platform_text_unlimited_output":true,"response_billing_unit":"request","text_wire_protocol":"openai_chat"}`)
	for _, tc := range []struct {
		name, source, price string
		quota               uint64
		want                error
	}{
		{"saved reference and markup", `{"provider":"platform","billing_mode":"response_usage","platform_reference_rule":{"unit":"request","per_request":"2"},"platform_markup_percent":"20"}`, testPrice, 500000, nil},
		{"unpriced fixed response", `{"provider":"platform","billing_mode":"response_usage"}`, testPrice, 500000, ErrXiaoxiaoBillingTermsUnavailable},
		{"snapshot without exact price version", `{"provider":"platform","billing_mode":"response_usage","platform_reference_rule":{"unit":"request","per_request":"2"},"platform_markup_percent":"20"}`, testActivation, 500000, ErrXiaoxiaoBillingTermsUnavailable},
		{"no trusted conversion", `{"provider":"platform","billing_mode":"response_usage","platform_reference_rule":{"unit":"request","per_request":"2"},"platform_markup_percent":"20"}`, testPrice, 0, ErrServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "current-text", Capability: "text", Endpoint: "chat", xiaoxiaoQuotaPerCNY: tc.quota}
			req.QuoteID, req.KeyID = "", testKey
			steps := append(initialStoreSteps(), admissionSchemaStep(true, true, true), rowStep("public.model_offerings", testOffering),
				admissionTimeStep(req.KeyID, now),
				rowStep("FOR SHARE OF c", testActivation, "text", "chat", models.XiaoxiaoCatalogScope, "upstream", "",
					constraints, []byte(`{"model_name":"upstream"}`), []byte(`{"unit":"request","per_request":"2.4"}`),
					testOffering, 1, now.Add(-time.Minute), []byte(tc.source), "request", true, tc.price, (*time.Time)(nil)))
			if tc.want == nil {
				intent := rowStep("xiaoxiao_statement_quota_per_cny", testJob, testCall)
				intent.queryArgs = func(args []any) {
					if args[11] != testPrice || args[17] != int64(tc.quota) || string(args[15].(json.RawMessage)) != string(constraints) {
						t.Fatalf("insert did not keep immutable price and dispatch constraints, or omitted the conversion: %v", args)
					}
				}
				steps = append(steps, lockKeyForAdmissionStep(), rowStep("model_billing_snapshot", true), walletFundingStep(t, "1", "1"), intent)
				steps = append(steps, textWalletHoldSteps(t)...)
			}
			tx := &storeTx{t: t, steps: steps}
			job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
			if !errors.Is(err, tc.want) || len(tx.steps) != 0 {
				t.Fatalf("admission = %+v, err = %v, want %v, remaining %d", job, err, tc.want, len(tx.steps))
			}
			if tc.want == nil && (job.JobID != testJob || job.CallID != testCall || job.xiaoxiaoTerms == nil ||
				job.xiaoxiaoTerms.Markup != "20" || !job.xiaoxiaoTerms.ConfiguredProvisional || job.Price.Rule.PerRequest != "2.4" ||
				job.priceSource.BillingMode != models.BillingXiaoxiaoStatement) {
				t.Fatalf("new job terms not frozen: %+v", job)
			}
		})
	}
}

func TestXiaoxiaoReplayDoesNotReadOrReplaceBillingTerms(t *testing.T) {
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "current-text", Capability: "text", Endpoint: "chat", CredentialScope: models.XiaoxiaoCatalogScope}
	req.QuoteID, req.KeyID = "", testKey
	tx := &storeTx{t: t, steps: []storeStep{
		rowStep("FOR NO KEY UPDATE", true),
		rowStep("LEFT JOIN public.upstream_calls", testJob, "", testCall, req.RequestFingerprint, "", testKey, true),
	}}
	job, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
	if err != nil || !job.Replayed || job.JobID != testJob || job.CallID != testCall || job.xiaoxiaoTerms != nil || len(tx.steps) != 0 {
		t.Fatalf("legacy replay = %+v, err = %v, remaining = %d", job, err, len(tx.steps))
	}
}
