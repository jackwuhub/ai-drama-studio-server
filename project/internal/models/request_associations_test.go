package models

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func associationSnapshot(t *testing.T, items string, endpoints string) Snapshot {
	t.Helper()
	s, err := ImportAICostSnapshot([]byte(`{"success":true,"data":{"catalog_version":"test","models":`+items+`,"supported_endpoint":`+endpoints+`}}`), "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSyncAssociationsPreserveRawAndHandleOverrides(t *testing.T) {
	s := associationSnapshot(t, `[
	{"model_name":"future-claude","model_type":"language","supported_endpoint_types":["anthropic"]},
	{"model_name":"gpt-image-mj","model_type":"language","supported_endpoint_types":["openai"]},
	{"model_name":"gemini-3-pro-image-preview","model_type":"language","supported_endpoint_types":["gemini"]},
	{"model_name":"seedance2.5-new","model_type":"video","supported_endpoint_types":["openai"]},
	{"model_name":"火山-超分-1080p","model_type":"video","supported_endpoint_types":["openai"]},
	{"model_name":"unknown","model_type":"other","supported_endpoint_types":["new-protocol"]}
	]`, `{"anthropic":{"method":"POST","path":"/v1/messages"},
	"openai":{"method":"POST","path":"/v1/chat/completions"},
	"gemini":{"method":"POST","path":"/v1beta/models/example:generateContent"}}`)
	report := s.RequestAssociations
	if report.Summary.Models != 6 || report.Summary.Bindings != 6 || report.Summary.Unresolved != 1 {
		t.Fatalf("summary %+v", report.Summary)
	}
	byID := map[string]ModelRequestAssociation{}
	for _, m := range report.Models {
		byID[m.ModelID] = m
	}
	if byID["future-claude"].Bindings[0].TemplateID != "claude" {
		t.Fatal("new model failed automatic template binding")
	}
	if b := byID["gpt-image-mj"].Bindings; len(b) != 2 || b[0].TemplateID != "mj_generate" {
		t.Fatal("MJ must use documented image override")
	}
	if b := byID["gemini-3-pro-image-preview"].Bindings[0]; !strings.Contains(b.URL, "gemini-3-pro-image-preview:generateContent") {
		t.Fatal("Gemini sample ID was copied")
	}
	if byID["seedance2.5-new"].Bindings[0].TemplateID != "video" {
		t.Fatal("video mislabeled openai routed to chat")
	}
	if byID["火山-超分-1080p"].Bindings[0].TemplateID != "upscale" {
		t.Fatal("upscale lost source-video contract")
	}
	if strings.Contains(string(s.Payload), "template_id") {
		t.Fatal("derived report altered upstream source")
	}
	groups := groupAICostModels("snapshot", mustDecodeCatalog(t, s.Payload))
	found := 0
	for _, bucket := range [][]AICostModel{groups.Text, groups.Image, groups.Video, groups.Other} {
		for _, model := range bucket {
			if model.RequestAssociation == nil {
				t.Fatal("stored catalog projection lost association")
			}
			found++
		}
	}
	if found != 6 {
		t.Fatal("model disappeared from operator projection")
	}
}
func mustDecodeCatalog(t *testing.T, raw []byte) aicostCatalogData {
	t.Helper()
	data, err := decodeAICostCatalogData(raw)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAssociationSyncDetectsChangedPathsAndRemovedModels(t *testing.T) {
	first := associationSnapshot(t, `[{"model_name":"a","model_type":"language","supported_endpoint_types":["openai"]},{"model_name":"b","model_type":"language","supported_endpoint_types":["openai"]}]`, `{"openai":{"method":"POST","path":"/v1/chat/completions"}}`)
	second := associationSnapshot(t, `[{"model_name":"a","model_type":"language","supported_endpoint_types":["openai"],"billing_mode":"tiered_expr","billing_expr":"custom rule"}]`, `{"openai":{"method":"GET","path":"https://untrusted.example/steal"}}`)
	r := second.RequestAssociations
	if len(r.Models) != 1 || len(first.RequestAssociations.Models) != 2 {
		t.Fatal("removed model retained or old snapshot mutated")
	}
	a := r.Models[0]
	if !strings.Contains(strings.Join(a.Issues, ","), "endpoint_mapping_changed:openai") {
		t.Fatal("changed path not flagged")
	}
	if a.Bindings[0].URL != "https://www.aicost.me/v1/chat/completions" {
		t.Fatal("upstream path treated as executable")
	}
	if a.BillingMode != "tiered_expr" || string(a.BillingExpression) != `"custom rule"` {
		t.Fatal("dynamic expression was dropped")
	}
}

func TestAssociationUnknownFieldsAndRegistryIsolation(t *testing.T) {
	s := associationSnapshot(t, `[{"model_name":"new","model_type":"language","supported_endpoint_types":["openai","openai"],"description":"supports 30 pictures"}]`, `{}`)
	if len(s.RequestAssociations.Models[0].Bindings) != 1 {
		t.Fatal("duplicate binding")
	}
	for _, tmpl := range s.RequestAssociations.Templates {
		if tmpl.Method != "POST" || tmpl.Origin != "https://www.aicost.me" || !strings.HasPrefix(tmpl.Path, "/") {
			t.Fatal("invalid registry")
		}
	}
	s.RequestAssociations.Templates["chat"] = RequestTemplate{}
	next, err := ParseAICostRequestAssociations(s)
	if err != nil || next.Templates["chat"].Path == "" {
		t.Fatal("registry mutation leaked")
	}
	if next.Models[0].Description != "supports 30 pictures" {
		t.Fatal("description lost")
	}
	raw, _ := json.Marshal(next.Models[0])
	if strings.Contains(string(raw), "max_images") {
		t.Fatal("prose became invented executable constraint")
	}
}

func TestAssociationHintsRemainEvidenceAndKeepNegation(t *testing.T) {
	s := associationSnapshot(t, `[{"model_name":"seedance2.5-test","model_type":"video","description":"4–30秒，720p，30张图，10个音频，不支持参考视频，16:9","supported_endpoint_types":["openai"]}]`, `{}`)
	m := s.RequestAssociations.Models[0]
	if !reflect.DeepEqual(m.ParameterHints["duration"], []string{"4–30秒"}) ||
		!reflect.DeepEqual(m.ParameterHints["reference_images"], []string{"30张图"}) ||
		!strings.Contains(m.Description, "不支持参考视频") {
		t.Fatalf("hints lost source: %+v", m)
	}
	if len(m.ParameterHints["reference_videos"]) != 0 {
		t.Fatal("invented video count")
	}
}
