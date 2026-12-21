package generation

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
)

func TestAcceptedModelWritesUUIDFingerprintButRecognizesOldIntent(t *testing.T) {
	req := SubmitRequest{UserID: testUser, KeyID: testKey, ModelID: "mdl-0123456789abcdef0123456789abcdef", Capability: "text",
		TextProtocol: TextOpenAI, IdempotencyKey: "already-paid", Body: []byte(`{"messages":[{"role":"user","content":"hello"}],"stream":false}`)}
	_, legacy, err := prepareGeneration(req)
	if err != nil {
		t.Fatal(err)
	}
	req.AcceptedModel = models.AcceptedModel{OfferingID: testOffering, LegacyID: req.ModelID, CallName: "published-model"}
	_, accepted, err := prepareGeneration(req)
	if err != nil || accepted.RequestFingerprint == legacy.RequestFingerprint || accepted.legacyRequestFingerprint != legacy.RequestFingerprint || accepted.AcceptedModel != req.AcceptedModel {
		t.Fatalf("new intent must use UUID and retain only a replay candidate for the original digest: %v %+v", err, accepted)
	}
	req.ModelID = "other-compatibility-id"
	req.AcceptedModel.LegacyID = req.ModelID
	_, same, err := prepareGeneration(req)
	if err != nil || same.RequestFingerprint != accepted.RequestFingerprint || same.legacyRequestFingerprint == accepted.legacyRequestFingerprint {
		t.Fatalf("the new digest must not depend on the legacy ID: %v %+v", err, same)
	}
}

func TestAcceptedModelReplayDoesNotFollowTransferredName(t *testing.T) {
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "mdl-0123456789abcdef0123456789abcdef", Capability: "text", Endpoint: "chat"}
	req.QuoteID, req.KeyID = "", testKey
	req.AcceptedModel = models.AcceptedModel{OfferingID: testOffering, LegacyID: req.ModelID, CallName: "published-model"}
	req.legacyRequestFingerprint = strings.Repeat("b", 64)
	for _, tc := range []struct {
		name, key                   string
		offeringMatches, stillBound bool
		wantReplay                  bool
		legacy                      bool
	}{
		{"same offering replays", testKey, true, true, true, false},
		{"legacy same offering replays", testKey, true, true, true, true},
		{"name points at different offering", testKey, false, true, false, true},
		{"binding changed since gateway resolution", testKey, true, false, false, false},
		{"different API key", testUser, true, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			digest := req.RequestFingerprint
			if tc.legacy {
				digest = req.legacyRequestFingerprint
			}
			steps := []storeStep{rowStep("FROM public.users", true), {
				sql: "j.offering_id=($4::text)::uuid", row: storeRow{values: []any{testJob, "", testCall, digest, "", tc.key, true, tc.offeringMatches}},
				queryArgs: func(args []any) {
					if !reflect.DeepEqual(args, []any{testUser, req.IdempotencyKey, req.RequestParameters, testOffering}) {
						t.Fatalf("incorrect replay ownership or UUID: %v", args)
					}
				},
			}}
			if tc.offeringMatches && tc.key == testKey {
				binding := storeRow{values: []any{1}}
				if !tc.stillBound {
					binding = storeRow{err: pgx.ErrNoRows}
				}
				steps = append(steps, storeStep{sql: "WHERE call_name=$1 AND offering_id=($2::text)::uuid FOR SHARE", row: binding})
			}
			tx := &storeTx{t: t, steps: steps}
			got, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req)
			if tc.wantReplay && (err != nil || !got.Replayed || got.JobID != testJob) ||
				!tc.wantReplay && !errors.Is(err, ErrStoreConflict) || len(tx.steps) != 0 {
				t.Fatalf("replay = %+v, %v; unconsumed queries: %d", got, err, len(tx.steps))
			}
		})
	}
}

func TestAcceptedModelLocksBindingBeforeReadingUUIDPrice(t *testing.T) {
	req := PostpayRequest{ReserveRequest: storeRequest(), ModelID: "mdl-0123456789abcdef0123456789abcdef", Capability: "text", Endpoint: "chat"}
	req.QuoteID, req.KeyID = "", testKey
	req.AcceptedModel = models.AcceptedModel{OfferingID: testOffering, LegacyID: req.ModelID, CallName: "published-model"}
	now := time.Now()
	steps := append(initialStoreSteps(), rowStep("public.schema_migrations", true), storeStep{
		sql: "WHERE id=($1::text)::uuid AND capability=$2 AND status='published' FOR SHARE", row: storeRow{values: []any{1}},
		queryArgs: func(args []any) {
			if !reflect.DeepEqual(args, []any{testOffering, "text"}) {
				t.Fatalf("offering must be selected by UUID, got %v", args)
			}
		},
	}, rowStep("WHERE call_name=$1 AND offering_id=($2::text)::uuid FOR SHARE", 1), admissionTimeStep(testKey, now),
		activationSchemaStep(false), storeStep{
			sql: "AND o.id=($2::text)::uuid", row: storeRow{err: pgx.ErrNoRows},
			queryArgs: func(args []any) {
				if !reflect.DeepEqual(args, []any{now, testOffering}) {
					t.Fatalf("price must be selected by UUID, got %v", args)
				}
			},
		})
	tx := &storeTx{t: t, steps: steps}
	if _, err := (Store{}).AdmitPostpayTx(t.Context(), tx, req); !errors.Is(err, models.ErrReviewUnavailable) || len(tx.steps) != 0 {
		t.Fatalf("expected missing verified price, got %v with %d remaining queries", err, len(tx.steps))
	}
}
