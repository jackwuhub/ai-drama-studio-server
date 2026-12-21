package httpapi

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/jobs"
)

func TestOfferingHistoryProjectsNamesWithoutLeakingUUID(t *testing.T) {
	const old = "11111111-1111-4111-8111-111111111111"
	const current = "22222222-2222-4222-8222-222222222222"
	catalog := &walletOfferingCatalog{names: map[string]string{current: userTestCallName}}
	rows := []jobs.Generation{
		{OfferingID: old, Model: "Old " + userTestInternalModel},
		{OfferingID: current, Model: "Current model"},
		{OfferingID: old, Model: old},
	}
	if err := projectOfferingHistory(t.Context(), catalog, rows, generationModelFields); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(catalog.lookups, [][]string{{old, current}}) || rows[0].ModelID != "" || rows[0].Model != "model" ||
		rows[1].ModelID != userTestCallName || rows[2].Model != "model" {
		t.Fatalf("wrong historical projection: %v %+v", catalog.lookups, rows)
	}
	wire, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(wire), old) || strings.Contains(string(wire), current) || strings.Contains(string(wire), userTestInternalModel) {
		t.Fatalf("private offering identity in public tasks: %s (%v)", wire, err)
	}
	keys := []apikey.JobSummary{{OfferingID: current}}
	if err := projectOfferingHistory(t.Context(), catalog, keys, func(row *apikey.JobSummary) (string, *string, *string) {
		return row.OfferingID, &row.PublicModelID, nil
	}); err != nil {
		t.Fatal(err)
	}
	wire, err = json.Marshal(keys)
	if err != nil || strings.Contains(string(wire), current) || !strings.Contains(string(wire), userTestCallName) {
		t.Fatalf("key history shape changed: %s (%v)", wire, err)
	}
}

const (
	userTestInternalModel = "mdl-0123456789abcdef0123456789abcdef"
	userTestCallName      = "image-v2+preview"
)
