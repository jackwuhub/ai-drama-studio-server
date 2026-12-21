package httpapi

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/wallet"
)

type walletOfferingCatalog struct {
	names   map[string]string
	lookups [][]string
}

func (c *walletOfferingCatalog) Available() bool { return true }

func (c *walletOfferingCatalog) PublicCallNamesByOffering(_ context.Context, ids []string) (map[string]string, error) {
	c.lookups = append(c.lookups, ids)
	return c.names, nil
}

func TestProjectWalletConsumption(t *testing.T) {
	const known = "00000000-0000-4000-8000-000000000001"
	const retired = "00000000-0000-4000-8000-000000000002"
	const anotherUnknown = "00000000-0000-4000-8000-000000000003"
	catalog := &walletOfferingCatalog{names: map[string]string{known: userTestCallName, retired: retired}}
	page := wallet.ConsumptionPage{
		NextCursor: "unchanged-cursor",
		Items: []wallet.Consumption{
			{JobID: "one", OfferingID: known, Icon: "image", ChargedPoints: "1.000000"},
			{JobID: "two", OfferingID: retired},
		},
		UsageByModel: []wallet.ModelConsumption{
			{Type: "image", OfferingID: known, Points: "10.000000"},
			{Type: "image", OfferingID: retired, Points: "0.100000"},
			{Type: "image", OfferingID: anotherUnknown, Points: "0.200000"},
			{Type: "image", Points: "0.000001"},
			{Type: "text", OfferingID: retired, Points: "7.000000"},
		},
	}
	if err := projectWalletConsumption(context.Background(), catalog, &page); err != nil {
		t.Fatal(err)
	}
	wantUsage := []wallet.ModelConsumption{
		{Type: "image", OfferingID: known, Model: userTestCallName, Points: "10.000000"},
		{Type: "image", Points: "0.300001"},
		{Type: "text", Points: "7.000000"},
	}
	if !reflect.DeepEqual(catalog.lookups, [][]string{{known, retired, anotherUnknown}}) || !reflect.DeepEqual(page.UsageByModel, wantUsage) {
		t.Fatalf("lookups=%v usage=%+v", catalog.lookups, page.UsageByModel)
	}
	if page.Items[0] != (wallet.Consumption{JobID: "one", OfferingID: known, Model: userTestCallName, Icon: "image", ChargedPoints: "1.000000"}) || page.Items[1] != (wallet.Consumption{JobID: "two", OfferingID: retired}) || page.NextCursor != "unchanged-cursor" {
		t.Fatalf("wallet pagination or task projection changed: %+v", page)
	}
}

func TestProjectWalletModelFilterNames(t *testing.T) {
	const foreignID = "00000000-0000-4000-8000-000000000005"
	catalog := &walletOfferingCatalog{names: map[string]string{
		"one": userTestCallName, "three": userTestCallName, "five": "upstream-prices",
	}}
	page := wallet.ConsumptionPage{
		Items: []wallet.Consumption{{JobID: "job", OfferingID: "one"}},
		ModelFilters: []wallet.ConsumptionModelFilter{
			{OfferingID: "one", Model: "共享展示名"},
			{OfferingID: "two", Model: "共享展示名"},
			{OfferingID: "three", Model: "Private " + userTestInternalModel},
			{OfferingID: "four", Model: "Supplier billing"},
			{OfferingID: "five", Model: "Vendor " + foreignID},
		},
	}
	if err := projectWalletConsumption(t.Context(), catalog, &page); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(catalog.lookups, [][]string{{"one", "two", "three", "four", "five"}}) {
		t.Fatalf("expected one deduplicated catalog lookup: %v", catalog.lookups)
	}
	got, err := json.Marshal(page.ModelFilters)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"offering_id":"one","model":"共享展示名"},{"offering_id":"two","model":"共享展示名"},{"offering_id":"three","model":"image-v2+preview"},{"offering_id":"four","model":"平台模型"},{"offering_id":"five","model":"平台模型"}]`
	if string(got) != want {
		t.Fatalf("unsafe or missing model filters: %s", got)
	}
}

func TestProjectWalletModelFiltersWithoutCatalog(t *testing.T) {
	page := wallet.ConsumptionPage{ModelFilters: []wallet.ConsumptionModelFilter{
		{OfferingID: "one", Model: userTestInternalModel},
		{OfferingID: "two", Model: "Safe display name"},
		{OfferingID: "three"},
	}}
	if err := projectWalletConsumption(t.Context(), nil, &page); err != nil {
		t.Fatal(err)
	}
	response, err := json.Marshal(page.ModelFilters)
	if err != nil || strings.Contains(string(response), userTestInternalModel) || strings.Contains(string(response), "unknown-private-legacy-id") ||
		page.ModelFilters[0].Model != "平台模型" || page.ModelFilters[1].Model != "Safe display name" || page.ModelFilters[2].Model != "平台模型" {
		t.Fatalf("missing catalog leaked a lookup key or lost a safe display name: %s (%v)", response, err)
	}
}
