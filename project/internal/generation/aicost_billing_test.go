package generation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstream"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type aicostBillingRoundTrip func(*http.Request) (*http.Response, error)

func (f aicostBillingRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAICostFinalRefreshOnlyReadsOriginalWithFrozenToken(t *testing.T) {
	terms, cfg := aicostTestTerms(t, pricing.Rule{Unit: pricing.Request, PerRequest: "2"})
	frozen, err := json.Marshal(map[string]any{"ref": terms.CredentialRef, "source": json.RawMessage(cfg.UpstreamReference)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, configuredRef string
		want                error
	}{
		{"same token reaches exact GET", terms.CredentialRef, upstream.ErrUnreconciled},
		{"rotation cannot read the order", AICostCredentialReference("different-stub"), ErrServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &storeTx{t: t, steps: []storeStep{
				rowStep("SELECT c.id::text", testCall, "text", "test-model", "running", "original_request", "separate_task", models.AICostCatalogScope,
					json.RawMessage(`{}`), json.RawMessage(`{}`), json.RawMessage(`{}`), json.RawMessage(nil), []byte(nil), "0", "0",
					false, false, false, false, (*xiaoxiaoStatementTerms)(nil), false, json.RawMessage(frozen), cfg.PricingRule),
			}}
			if tc.want == upstream.ErrUnreconciled {
				tx.steps = append(tx.steps, storeStep{sql: "SET aicost_billing_checked_at", exec: func(args []any) (pgconn.CommandTag, error) {
					if !reflect.DeepEqual(args, []any{testJob, testUser, testCall, "original_request", "test-model", terms.CredentialRef}) {
						t.Fatalf("claim was not pinned to exact recorded request: %v", args)
					}
					return pgconn.NewCommandTag("UPDATE 1"), nil
				}})
			}
			calls := 0
			ledger, err := aicosttest.NewClient("stub-token", func(http.RoundTripper) http.RoundTripper {
				return aicostBillingRoundTrip(func(req *http.Request) (*http.Response, error) {
					calls++
					if req.Method != "GET" || req.URL.Path != "/api/usage/token/logs" || req.URL.RawQuery != "request_id=original_request" ||
						req.Header.Get("Authorization") != "Bearer stub-token" {
						t.Fatal("unexpected original token ledger request")
					}
					body := `{"success":true,"data":{"items":[],"currency":"CNY","quota_per_unit":100,"has_more":false}}`
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			s := &Service{AICostEnabled: true, XiaoxiaoOnly: true, DB: rawMediaMockDB{tx: directDeliveryTestTx{tx}},
				Exits: map[string]UpstreamClients{models.AICostCatalogScope: {AICostCredentialRef: tc.configuredRef, AICostBillingLedger: ledger}}}
			if err := s.refreshAICostBilling(t.Context(), pendingDispatch{JobID: testJob, UserID: testUser}, true); !errors.Is(err, tc.want) ||
				len(tx.steps) != 0 || (calls == 1) != (tc.want == upstream.ErrUnreconciled) {
				t.Fatalf("unexpected refresh result: %v, HTTP calls=%d, remaining fixture steps=%d", err, calls, len(tx.steps))
			}
		})
	}
}

func aicostTestTerms(t *testing.T, rule pricing.Rule) (aicostBillingTerms, models.CurrentConfiguration) {
	t.Helper()
	cfg, err := models.PlatformReferencePriceTerms(models.CurrentConfiguration{}, rule, "25", testOffering, "test-model", models.AICostCatalogScope)
	if err != nil {
		t.Fatal(err)
	}
	terms := decodeAICostTerms(AICostCredentialReference("stub-token"), "test-model", cfg.UpstreamReference, cfg.PricingRule)
	if terms == nil {
		t.Fatal("configured price terms were not accepted")
	}
	return *terms, cfg
}

func TestAICostBillingUsesFrozenReferenceAndExactOriginalNet(t *testing.T) {
	terms, cfg := aicostTestTerms(t, pricing.Rule{Unit: pricing.Request, PerRequest: "2"})
	if terms.Rule.PerRequest != "2.5" || AICostCredentialReference("rotated") == terms.CredentialRef ||
		decodeAICostTerms(terms.CredentialRef, "other-model", cfg.UpstreamReference, cfg.PricingRule) != nil {
		t.Fatal("operator price, model or credential reference not pinned")
	}
	var source models.PriceSource
	if err := json.Unmarshal(cfg.UpstreamReference, &source); err != nil {
		t.Fatal(err)
	}
	source.Group = "must-not-change-price"
	if _, ok := aicostTerms(terms.CredentialRef, "test-model", source, terms.Rule); ok {
		t.Fatal("accepted a group-priced tariff")
	}
	evidence := upstream.UsageSummary{USD: big.NewRat(1, 3), ConsumeUSD: big.NewRat(2, 3), RefundUSD: big.NewRat(1, 3), QuotaPerUSD: big.NewInt(3), LogCount: 2}
	bill, err := aicostOriginalBill(terms, evidence)
	if err != nil || bill.points.String() != "0.416666" || bill.consume != "2" || bill.refund != "1" || bill.quota != "3" {
		t.Fatalf("expected exact net with a single posting truncation: %+v, %v", bill, err)
	}
	evidence.USD = big.NewRat(2, 3)
	if _, err = aicostOriginalBill(terms, evidence); !errors.Is(err, ErrEvidence) {
		t.Fatalf("accepted contradictory evidence: %v", err)
	}
	if _, err = aicostOriginalBill(terms, upstream.UsageSummary{}); !errors.Is(err, ErrEvidence) {
		t.Fatalf("accepted missing bill: %v", err)
	}
}

func TestAICostFreezeAllowsProtocolDefaultsWithoutSavedMapping(t *testing.T) {
	terms, cfg := aicostTestTerms(t, pricing.Rule{Unit: pricing.Request, PerRequest: "2"})
	var source models.PriceSource
	if err := json.Unmarshal(cfg.UpstreamReference, &source); err != nil {
		t.Fatal(err)
	}
	j := PostpayJob{CredentialScope: models.AICostCatalogScope, UpstreamModel: "test-model",
		Price: pricing.Version{Rule: terms.Rule}, priceSource: source, currentConfig: true,
		constraints: json.RawMessage(`{"platform_owned":true}`)}
	if err := j.freezeAICostBilling(terms.CredentialRef); err != nil || j.aicostTerms == nil {
		t.Fatalf("built-in protocol mapping should be usable: %v", err)
	}
	j.constraints = json.RawMessage(`{"platform_owned":true,"channel_mapping":{"version":0}}`)
	if err := j.freezeAICostBilling(terms.CredentialRef); !errors.Is(err, ErrAdmission) {
		t.Fatalf("invalid explicit mapping must fail: %v", err)
	}
}

func TestAICostResponseBillingRequiresBaseEvidenceAndSkipsUnmatchedAdditions(t *testing.T) {
	terms, _ := aicostTestTerms(t, pricing.Rule{Unit: pricing.Second, PerSecond: "2", AdditivePrices: &pricing.AdditivePrices{Dimensions: []pricing.AdditiveDimension{{Field: "resolution", Unit: pricing.Second, Rates: map[string]string{"720p": "4"}}}}})
	d := dispatchRecord{Capability: "video_generation", Scope: models.AICostCatalogScope, TaskID: "original-task", RequestParameters: []byte(`{"resolution":"720p","count":9}`)}
	o := observedGeneration{Reference: aicostDirectReference(d), DirectURLs: []string{"https://cdn.example.org/video.mp4"}, Usage: pricing.Usage{Seconds: 2}, ResultResolution: "1080p"}
	if charge, ok := aicostProvisionalPoints(d, terms, o); !ok || charge.String() != "5.000000" {
		t.Fatalf("unmatched addition or requested duration must not charge: %v, %v", charge, ok)
	}
	o.Usage = pricing.Usage{}
	if _, ok := aicostProvisionalPoints(d, terms, o); ok {
		t.Fatal("missing base evidence must await the original bill")
	}
}

func TestAICostOriginalPostsOnlyDeltaAndDoesNotChangeDelivery(t *testing.T) {
	terms, cfg := aicostTestTerms(t, pricing.Rule{Unit: pricing.Request, PerRequest: "2"})
	d := dispatchRecord{JobID: testJob, CallID: testCall, Model: "test-model", Capability: "text", Scope: models.AICostCatalogScope, RequestID: "original-bill", AICostTerms: &terms}
	previous := "2.500000"
	for _, tc := range []struct {
		name, prior, final, delta, gross, refund string
	}{
		{"final before receipt", "", "3.750000", "0.000000", "3.750000", "0.000000"},
		{"final debits difference", previous, "3.750000", "1.250000", "3.750000", "0.000000"},
		{"final returns difference", previous, "1.250000", "-1.250000", "2.500000", "1.250000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var prior *string
			held := "0"
			if tc.prior != "" {
				prior = &tc.prior
			} else {
				held = "5"
			}
			lock := rowStep("FOR UPDATE OF j,c", "", held, (*string)(nil), prior, d.RequestID, d.Model, "", d.Capability,
				json.RawMessage(nil), json.RawMessage(`{}`), terms.CredentialRef, cfg.UpstreamReference, cfg.PricingRule)
			reply := rowStep("INSERT INTO public.aicost_original_bills", testReservation)
			reply.queryArgs = func(args []any) {
				if args[9] != tc.final || args[10] != tc.delta {
					t.Fatalf("incorrect bill amount or delta: %v", args)
				}
			}
			okExec := func([]any) (pgconn.CommandTag, error) { return pgconn.NewCommandTag("UPDATE 1"), nil }
			post := func(entry string) storeStep {
				return storeStep{sql: "INSERT INTO public.wallet_ledger", exec: func(args []any) (pgconn.CommandTag, error) {
					if args[2] != entry {
						t.Fatalf("unexpected posting %v", args)
					}
					return okExec(args)
				}}
			}
			tx := &storeTx{t: t, steps: []storeStep{rowStep("SELECT id::text FROM public.users", testUser), lock}}
			if prior == nil {
				tx.steps = append(tx.steps, storeStep{sql: "INSERT INTO public.wallets", exec: okExec})
			} else {
				tx.steps = append(tx.steps, reply)
			}
			tx.steps = append(tx.steps, rowStep("FOR UPDATE", "10", held), storeStep{sql: "UPDATE public.wallets", exec: okExec})
			if prior == nil {
				tx.steps = append(tx.steps, post("generation_charge"), reply)
			} else {
				tx.steps = append(tx.steps, post("generation_aicost_adjustment"))
			}
			tx.steps = append(tx.steps, storeStep{sql: "INSERT INTO public.usage_records", exec: okExec},
				storeStep{sql: "UPDATE public.upstream_calls SET consume_raw=", exec: okExec},
				storeStep{sql: "UPDATE public.generation_jobs SET reserved_points=", exec: func(args []any) (pgconn.CommandTag, error) {
					if !reflect.DeepEqual(args, []any{testJob, tc.final, tc.gross, tc.refund}) {
						t.Fatalf("incorrect job accounting: %v", args)
					}
					return okExec(args)
				}}, rowStep("SELECT id::text FROM public.users", testUser), storeStep{sql: "FOR UPDATE OF j,c", row: storeRow{err: pgx.ErrNoRows}})
			consume := big.NewRat(3, 1)
			if tc.delta == "-1.250000" {
				consume = big.NewRat(1, 1)
			}
			bill, err := aicostOriginalBill(terms, upstream.UsageSummary{USD: consume, ConsumeUSD: consume, RefundUSD: new(big.Rat), QuotaPerUSD: big.NewInt(1), LogCount: 1})
			if err != nil {
				t.Fatal(err)
			}
			r := repository{tx: tx}
			if err := r.postAICostOriginal(context.Background(), testUser, d, bill); err != nil {
				t.Fatal(err)
			}
			if err := r.postAICostResponse(context.Background(), testUser, d); err != nil || len(tx.steps) != 0 {
				t.Fatalf("final should suppress response path: %v", err)
			}
		})
	}
}
