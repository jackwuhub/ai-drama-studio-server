package aicostcatalog

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func distributor(rows string) []byte {
	return []byte(`{"success":true,"data":{"models":[` + rows + `]}}`)
}

func TestBuildJoinsOnlyExactVisibleIDs(t *testing.T) {
	visible := []string{"wan3.0-720p-3", "GPT-IMAGE-2", "seedance2.0-480p-100%", "火山-超分-720p"}
	raw := distributor(`
{"model_name":"gpt-image-2","model_type":"image","supported_endpoint_types":["image-generation"]},
{"model_name":"wan3.0-720p-3","model_type":"video","supported_endpoint_types":["openai-video"],"video_billing_unit":"second"},
{"model_name":"火山-超分-720p","model_type":"video"},
{"model_name":"seedance2.0-480p-100%","model_type":"language","supported_endpoint_types":["openai"]},
{"model_name":"distributor-only","model_type":"video","supported_endpoint_types":["openai-video"]}`)
	got, err := Build(visible, raw)
	if err != nil || len(got) != 4 {
		t.Fatalf("Build: %+v, %v", got, err)
	}
	if visible[0] != "wan3.0-720p-3" || got[0].ModelID != "GPT-IMAGE-2" || got[0].Kind != KindUnknown ||
		!slices.Equal(got[0].Evidence, []Evidence{EvidenceVisible}) || !slices.Equal(got[0].Reasons, []Reason{ReasonMissingDistributor}) {
		t.Fatalf("exact unmatched ID not isolated: %+v", got[0])
	}
	for i, id := range []string{"seedance2.0-480p-100%", "wan3.0-720p-3", "火山-超分-720p"} {
		if got[i+1].ModelID != id || got[i+1].Kind != KindVideo {
			t.Fatalf("candidate %d: %+v", i+1, got[i+1])
		}
	}
	if got[2].VideoUnit != "second" {
		t.Fatalf("original video unit missing: %+v", got[2])
	}
	got, err = Build([]string{"gpt-6"}, distributor(""))
	if err != nil || len(got) != 1 || got[0].Kind != KindUnknown || !slices.Contains(got[0].Reasons, ReasonMissingDistributor) {
		t.Fatalf("empty catalog: %+v, %v", got, err)
	}
	got, err = Build(nil, raw)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty visibility: %+v, %v", got, err)
	}
}

func TestClassification(t *testing.T) {
	for _, tc := range []struct {
		id, typ, unit string
		labels        []string
		kind          Kind
		reason        Reason
		evidence      Evidence
	}{
		{"fixture-edit", "language", "", []string{"image-edit", "openai"}, KindImage, ReasonLanguageOverride, EvidenceImageEdit},
		{"fixture-image", "image", "", []string{"image-generation", "image-edit"}, KindImage, ReasonMediaEndpoint, EvidenceImageGeneration},
		{"fixture-video", "", "", []string{"openai-video"}, KindVideo, ReasonMediaEndpoint, EvidenceVideoEndpoint},
		{"fixture-second", "video", "second", []string{"openai"}, KindVideo, ReasonVideoUnit, EvidenceVideoUnit},
		{"fixture-request", "", "request", nil, KindVideo, ReasonVideoUnit, EvidenceVideoUnit},
		{"gpt-image-2.6-flare", "language", "", []string{"openai"}, KindImage, ReasonMediaName, EvidenceDocumentedExact},
		{"gpt-image-2.5-flare", "language", "", []string{"openai"}, KindImage, ReasonMediaName, EvidenceDocumentedFamily},
		{"gpt-image-2-unknown", "language", "", []string{"openai"}, KindUnknown, ReasonInsufficient, EvidenceTextTransport},
		{"fixture-gpt-image-2", "image", "", nil, KindUnknown, ReasonInsufficient, EvidenceDeclaredType},
		{"gemini-3-pro-image-preview", "language", "", []string{"gemini"}, KindImage, ReasonMediaName, EvidenceDocumentedExact},
		{"gemini-nano-banana-3-8K", "language", "", []string{"gemini"}, KindImage, ReasonMediaName, EvidenceDocumentedExact},
		{"gemini-9-flash-image", "language", "", []string{"gemini"}, KindImage, ReasonMediaName, EvidenceDocumentedFamily},
		{"gemini-9-flash-image-experiment", "language", "", []string{"gemini"}, KindUnknown, ReasonInsufficient, EvidenceTextTransport},
		{"seedance-2.0-lec-720p", "language", "", []string{"openai"}, KindVideo, ReasonLanguageOverride, EvidenceDocumentedFamily},
		{"seedance2.5-720p-future", "video", "", []string{"openai"}, KindUnknown, ReasonInsufficient, EvidenceTextTransport},
		{"kling-4.5-480p", "video", "", []string{"openai"}, KindVideo, ReasonMediaName, EvidenceDocumentedFamily},
		{"minimax-h3-768p-930-8-22", "language", "", []string{"openai"}, KindVideo, ReasonMediaName, EvidenceDocumentedFamily},
		{"wan3.0-720p-3", "language", "", []string{"openai"}, KindVideo, ReasonMediaName, EvidenceDocumentedFamily},
		{"gemini-4-argon", "Language", "", []string{"Gemini"}, KindText, ReasonCorroboratedText, EvidenceKnownTextFamily},
		{"gemini-helium", "language", "", []string{"gemini"}, KindUnknown, ReasonInsufficient, EvidenceTextTransport},
		{"gpt-6-fixture", "language", "", nil, KindUnknown, ReasonInsufficient, EvidenceKnownTextFamily},
		{"gpt-6-fixture", "", "", []string{"openai"}, KindUnknown, ReasonInsufficient, EvidenceKnownTextFamily},
		{"fixture-unknown", "language", "", []string{"openai"}, KindUnknown, ReasonInsufficient, EvidenceTextTransport},
		{"gpt-6-fixture", "language", "", []string{"openai", "embedding"}, KindUnknown, ReasonUnsupported, EvidenceKnownTextFamily},
		{"gpt-6-fixture", "language", "future", []string{"openai"}, KindUnknown, ReasonUnsupported, EvidenceKnownTextFamily},
		{"gpt-6-fixture", "language", "", []string{"openai", "image-edit"}, KindUnknown, ReasonConflictingEvidence, EvidenceImageEdit},
		{"fixture-dual", "image", "", []string{"image-edit", "openai-video"}, KindUnknown, ReasonConflictingEvidence, EvidenceVideoEndpoint},
		{"fixture-unit-conflict", "image", "second", []string{"image-generation"}, KindUnknown, ReasonConflictingEvidence, EvidenceVideoUnit},
		{"gpt-image-2", "language", "", []string{"openai-video"}, KindUnknown, ReasonConflictingEvidence, EvidenceDocumentedFamily},
	} {
		t.Run(tc.id+"/"+string(tc.reason), func(t *testing.T) {
			row, err := json.Marshal(map[string]any{"model_name": tc.id, "model_type": tc.typ, "video_billing_unit": tc.unit, "supported_endpoint_types": tc.labels})
			if err != nil {
				t.Fatal(err)
			}
			got, err := Build([]string{tc.id}, distributor(string(row)))
			if err != nil || len(got) != 1 {
				t.Fatalf("Build: %+v, %v", got, err)
			}
			c := got[0]
			if c.Kind != tc.kind || c.OriginalType != tc.typ || c.VideoUnit != tc.unit ||
				!slices.Contains(c.Reasons, tc.reason) || !slices.Contains(c.Evidence, tc.evidence) {
				t.Fatalf("candidate: %+v, want kind=%s reason=%s evidence=%s", c, tc.kind, tc.reason, tc.evidence)
			}
		})
	}
}

func TestParseProjectsOnlyAllowedFields(t *testing.T) {
	raw := distributor(`{"model_name":"fixture-video","model_type":"Video","video_billing_unit":"second",
"supported_endpoint_types":["openai-video","openai","openai-video"],
"description":"unsafe-fixture-prose","billing_expr":"private-fixture-expression","parameters":{"url":"https://example.invalid"},
"quota_type":1,"model_price":1234,"enable_groups":["private-fixture-group"],"group_ratios":{"private-fixture-group":5678}}`)
	metadata := Metadata{"Video", []string{"openai", "openai-video"}, "second"}
	parsed, err := Parse(raw)
	if err != nil || !reflect.DeepEqual(parsed.Models, map[string]Metadata{"fixture-video": metadata}) {
		t.Fatalf("Parse: %+v, %v", parsed, err)
	}
	got, err := Build([]string{"fixture-video"}, raw)
	if err != nil || len(got) != 1 {
		t.Fatalf("Build: %+v, %v", got, err)
	}
	for _, value := range []any{parsed, got} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"description", "unsafe-fixture", "private-fixture", "billing_expr", "example.invalid", "parameters", "model_price", "group_ratios", "quota_type", "1234", "5678"} {
			if strings.Contains(string(encoded), forbidden) {
				t.Fatalf("retained prohibited field/contents %q in %s", forbidden, encoded)
			}
		}
	}
}

func TestMalformedOrAmbiguousInputFailsClosed(t *testing.T) {
	for name, raw := range map[string][]byte{
		"empty":               nil,
		"utf8":                {0xff},
		"oversized":           make([]byte, maxPayloadBytes+1),
		"trailing JSON":       []byte(`{"success":true,"data":{"models":[]}} {}`),
		"false success":       []byte(`{"success":false,"data":{"models":[]}}`),
		"missing models":      []byte(`{"success":true,"data":{}}`),
		"null models":         []byte(`{"success":true,"data":{"models":null}}`),
		"duplicate root key":  []byte(`{"success":false,"success":true,"data":{"models":[]}}`),
		"duplicate data key":  []byte(`{"success":true,"data":{"models":[],"models":[]}}`),
		"duplicate row key":   distributor(`{"model_name":"fixture-1","model_name":"fixture-2"}`),
		"duplicate model IDs": distributor(`{"model_name":"fixture-1"},{"model_name":"fixture-1","model_type":"video"}`),
		"invalid source ID":   distributor(`{"model_name":"fixture-1 "}`),
		"unpaired surrogate":  distributor(`{"model_name":"\ud800"}`),
		"invalid row":         distributor(`{"model_name":"fixture-1"},null`),
		"invalid label type":  distributor(`{"model_name":"fixture-1","supported_endpoint_types":[null]}`),
		"invalid field type":  distributor(`{"model_name":"fixture-1","video_billing_unit":true}`),
		"invalid enum prose":  distributor(`{"model_name":"fixture-1","model_type":"not a label"}`),
	} {
		t.Run(name, func(t *testing.T) {
			parsed, err := Parse(raw)
			if !errors.Is(err, ErrCatalog) || parsed.Models != nil {
				t.Fatalf("Parse: %+v, %v", parsed, err)
			}
			got, err := Build([]string{"fixture-1"}, raw)
			if !errors.Is(err, ErrCatalog) || got != nil {
				t.Fatalf("Build: %+v, %v", got, err)
			}
		})
	}
	for _, ids := range [][]string{{"fixture-1", "fixture-1"}, {""}, {"fixture\n1"}, {"fixture\u200b1"}, {string([]byte{0xff})}} {
		got, err := Build(ids, distributor(`{"model_name":"fixture-1"}`))
		if !errors.Is(err, ErrVisibility) || got != nil {
			t.Fatalf("Build visibility %q: %+v, %v", ids, got, err)
		}
	}
}
