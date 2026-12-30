package generation

import (
	"encoding/json"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestXiaoxiaoImageURLIsDeliveredWithoutHosting(t *testing.T) {
	const link = "https://xiaoxiao.lat/dl/sh2/v1/images/assets/example"
	img := upstreammedia.NewSynchronousImageResult("request", link, nil)
	s := Service{} // URL delivery does not require a result store.
	o := observedGeneration{}
	if !hasRemoteImageOutput(img) {
		t.Fatal("missing remote output")
	}
	if err := s.setXiaoxiaoImageURLs(t.Context(), "owner", "job", img, &o); err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().Add(time.Hour)
	o.Expires = &expiry
	raw, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	d := dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Capability: "image_generation", Downloadable: true, Observation: raw}
	result := d.result(false)
	if !result.DirectImageURLs || len(result.ImageURLs) != 1 || result.ImageURLs[0] != link || len(o.HostedImages) != 0 || o.ImageCachePending {
		t.Fatal("remote image should be returned directly")
	}
	d.Scope = models.AICostCatalogScope
	if len(xiaoxiaoImageURLs(d, o, time.Now())) != 0 {
		t.Fatal("unexpected channel")
	}
	d.Scope = models.XiaoxiaoCatalogScope
	if len(xiaoxiaoImageURLs(d, o, expiry.Add(time.Second))) != 0 {
		t.Fatal("expired URL")
	}
	bad := upstreammedia.NewSynchronousImageResult("request", "http://127.0.0.1/image", nil)
	if err := s.setXiaoxiaoImageURLs(t.Context(), "owner", "job", bad, &o); err == nil {
		t.Fatal("unsafe URL accepted")
	}
}
