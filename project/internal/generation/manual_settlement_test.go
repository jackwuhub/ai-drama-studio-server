package generation

import (
	"errors"
	"testing"

	"ai-drama-studio-server/internal/auth"
)

func TestManualSettlementUnknownSubmissionDoesNotInventContentOrUsage(t *testing.T) {
	for _, raw := range []string{"", `{"operator_confirmed":true}`} {
		o, err := manualSettlementObservation(dispatchRecord{Status: string(SubmitUnknown), LedgerPriced: true, Observation: []byte(raw)})
		if o != nil || err != nil {
			t.Fatalf("billing-only evidence must not manufacture a result: %+v, %v", o, err)
		}
	}
	if _, err := manualSettlementObservation(dispatchRecord{Status: string(SubmitUnknown)}); !errors.Is(err, ErrEvidence) {
		t.Fatalf("legacy price cannot infer use from amount: %v", err)
	}
}

func TestManualSettlementRejectsInvalidInputBeforeDatabase(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000010"
	operator := auth.Principal{ID: id, Domain: auth.Operator}
	svc := &Service{}
	if _, err := svc.ManuallySettle(t.Context(), auth.Principal{ID: id, Domain: auth.User}, id, "provider-1", "1", "0", "核对"); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("non-operator: %v", err)
	}
	for _, args := range [][4]string{{"", "1", "0", "核对"}, {"provider-1", "0.01", "0.02", "核对"}, {"provider-1", "1e-2", "0", "核对"}, {"provider-1", "0.01", "0", " "}} {
		if _, err := svc.ManuallySettle(t.Context(), operator, id, args[0], args[1], args[2], args[3]); !errors.Is(err, ErrStoreInput) {
			t.Fatalf("invalid input %q: %v", args, err)
		}
	}
	if _, err := svc.ManuallySettle(t.Context(), operator, id, "provider-1", "0.001", "0", "核对"); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("valid input must reach database availability check: %v", err)
	}
}
