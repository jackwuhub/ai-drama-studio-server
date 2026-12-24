package generation

import (
	"os"
	"testing"

	"ai-drama-studio-server/internal/aicost"
	"github.com/jackc/pgx/v5"
)

// This opt-in smoke test submits four real provider calls. It uses the same
// catalog plan and generation runner as the operator UI, without opening a DB
// connection or creating an offering, user job, or wallet transaction.
func TestAICostLiveImageConnectivity(t *testing.T) {
	if os.Getenv("AICOST_PAID_IMAGE_CONNECTIVITY") != "1" {
		t.Skip("live AICost image connectivity test is opt-in")
	}
	client, err := aicost.NewClient(os.Getenv("AICOST_TOKEN"))
	if err != nil {
		t.Fatal("AICost token not configured")
	}
	for _, fixture := range []struct{ id, spec string }{
		{"gemini-3.1-flash-image-preview", `{"model_name":"gemini-3.1-flash-image-preview","model_type":"language","supported_endpoint_types":["gemini"]}`},
		{"gpt-image-2", `{"model_name":"gpt-image-2","model_type":"image","supported_endpoint_types":["image-generation","image-edit"]}`},
	} {
		for _, mode := range []string{ProbeTextToImage, ProbeImageToImage} {
			t.Run(fixture.id+"/"+mode, func(t *testing.T) {
				tx := &validationTx{storeTx: catalogProbeTestTx(t, fixture.spec, pgx.ErrNoRows)}
				service := &Service{DB: validationDB{tx}, Media: client, CredentialScope: PrimaryCredentialScope}
				plan, err := service.PlanOperatorProbe(t.Context(), fixture.id, mode)
				if err != nil {
					t.Fatal(err)
				}
				var final OperatorProbeUpdate
				service.RunOperatorProbe(t.Context(), plan, func(u OperatorProbeUpdate) { final = u })
				t.Logf("status=%s provider_status=%s mime=%s bytes=%d request_id=%s detail=%s",
					final.Stage, final.UpstreamStatus, final.MIME, len(final.Media), final.UpstreamRequestID, final.Message)
				if final.Stage != "succeeded" || final.MIME == "" || len(final.Media) == 0 || final.UpstreamRequestID == "" {
					t.Fatal("AICost did not return a verified image")
				}
			})
		}
	}
}
