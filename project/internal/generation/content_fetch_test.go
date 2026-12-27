package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
)

type observedImageProvider struct {
	MediaUpstream // Calling GetImageResult would fail this test.
	data          []byte
}

func (p observedImageProvider) DownloadImageResult(_ context.Context, _, reference string, _ []string) ([]byte, string, error) {
	if reference != "https://api.xiaoxiao.lat/image.png" {
		return nil, "", errors.New("unexpected reference")
	}
	return p.data, "image/png", nil
}

func TestContentUsesRecordedImageURLEvenWithTaskID(t *testing.T) {
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	observation, _ := json.Marshal(observedGeneration{Reference: "https://api.xiaoxiao.lat/image.png", Expires: &expires})
	catalog := json.RawMessage(`{"model_name":"gpt-image-2.6","catalog_provider":"xiaoxiao","catalog_category":"image","endpoint":"/v1/images/generations · /v1/images/edits","xiaoxiao_execution_basis":"image_sync_single:per_request"}`)
	constraints := json.RawMessage(`{"billing_mode":"response_usage","platform_image_modes":["image_generation"],"result_hosts":["api.xiaoxiao.lat"]}`)
	lookup := rowStep("j.api_key_id=NULLIF", testCall, "image_generation", "gpt-image-2.6", "succeeded", "request", "task", models.XiaoxiaoCatalogScope,
		catalog, constraints, json.RawMessage(`{}`), json.RawMessage(observation), []byte(nil), "0", "0", true, false, true, false, (*xiaoxiaoStatementTerms)(nil), false, json.RawMessage(nil), json.RawMessage(nil))
	tx := &storeTx{t: t, steps: []storeStep{rowStep("WHERE child_job_id=$1", false), lookup}}
	s := Service{DB: rawMediaMockDB{tx: rawMediaLookupTx{tx}}, Exits: map[string]UpstreamClients{
		models.XiaoxiaoCatalogScope: {Media: observedImageProvider{data: imageData.Bytes()}},
	}}
	data, mime, err := s.Content(t.Context(), testUser, testKey, testJob)
	if err != nil || mime != "image/png" || !bytes.Equal(data, imageData.Bytes()) || len(tx.steps) != 0 {
		t.Fatalf("unexpected content result: mime=%s err=%v", mime, err)
	}
}
