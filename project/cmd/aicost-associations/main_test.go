package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
)

const testCatalog = `{"success":true,"data":{"catalog_version":"test","supported_endpoint":{
	"openai":{"method":"POST","path":"/v1/chat/completions"}},"models":[
	{"model_name":"zz-video","model_type":"video","supported_endpoint_types":["new-video"]},
	{"model_name":"aa-text","model_type":"language","supported_endpoint_types":["openai"]}]}}`

func TestRunBaselinesExportsAllModelsInOrder(t *testing.T) {
	var output bytes.Buffer
	if err := run([]string{"-baselines", "-snapshot-id", "snapshot-example"}, strings.NewReader(testCatalog), &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	var report baselineReport
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.SnapshotID != "snapshot-example" || report.CatalogVersion != "test" || report.ParserVersion == "" || len(report.Models) != 2 {
		t.Fatalf("unexpected metadata: %+v", report)
	}
	if report.Models[0].ModelID != "aa-text" || report.Models[1].ModelID != "zz-video" {
		t.Fatalf("wrong model order: %+v", report.Models)
	}
	text, video := report.Models[0].Suggestion, report.Models[1].Suggestion
	if text.SnapshotID != report.SnapshotID || len(text.Capabilities) != 1 || text.Capabilities[0].ID != "text_chat" || len(text.Bindings) != 1 || text.Bindings[0].Path != "/v1/chat/completions" ||
		video.SnapshotID != report.SnapshotID || len(video.Capabilities) != 0 || len(video.Issues) == 0 {
		t.Fatalf("full suggestion missing: %+v", report.Models)
	}
}

func TestRunDefaultOutputMatchesAssociationReport(t *testing.T) {
	var output bytes.Buffer
	if err := run(nil, strings.NewReader(testCatalog), &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	snapshot, err := models.ImportAICostSnapshot([]byte(testCatalog), "association-export", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var expected bytes.Buffer
	encoder := json.NewEncoder(&expected)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(snapshot.RequestAssociations); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(output.Bytes(), expected.Bytes()) {
		t.Fatal("default output differs from request associations")
	}
}

func TestRunRejectsMissingSnapshotIDWithoutOutput(t *testing.T) {
	var output bytes.Buffer
	err := run([]string{"-baselines"}, strings.NewReader(testCatalog), &output, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "-snapshot-id is required") || output.Len() != 0 {
		t.Fatalf("expected an explicit snapshot ID error and no output, got %v, %q", err, output.String())
	}
}
