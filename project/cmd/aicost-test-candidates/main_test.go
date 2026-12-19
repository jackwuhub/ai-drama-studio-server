package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestShortlistPricingAndVisibility(t *testing.T) {
	raw := []byte(`{"success":true,"data":{"catalog_version":"test","models":[
{"model_name":"a-override-zero","model_type":"image","quota_type":1,"model_price":12,"enable_groups":["private"],"group_ratios":{"private":0.5},"group_model_prices":{"private":0}},
{"model_name":"b-fixed","model_type":"video","quota_type":1,"model_price":0.1,"video_billing_unit":"second","enable_groups":["private"],"group_ratios":{"private":0.5}},
{"model_name":"c-token","model_type":"language","quota_type":0,"model_ratio":2,"completion_ratio":3,"enable_groups":["private"],"group_ratios":{"private":0.25}},
{"model_name":"d-tiered","model_type":"image","quota_type":1,"billing_mode":"tiered_expr","model_price":1,"enable_groups":["private"],"group_ratios":{"private":1}},
{"model_name":"e-unknown","model_type":"image","quota_type":1,"model_price":1,"enable_groups":["elsewhere"],"group_ratios":{"elsewhere":1}},
{"model_name":"f-hidden","model_type":"image","quota_type":1,"model_price":1,"enable_groups":["private"],"group_ratios":{"private":1}}
]}}`)
	selected, total, err := shortlist(raw, []string{"a-override-zero", "b-fixed", "c-token", "d-tiered", "e-unknown"}, "private")
	if err != nil || total != 6 {
		t.Fatalf("shortlist: total=%d err=%v", total, err)
	}
	if len(selected["image"]) != 1 || selected["image"][0].price != "分组独立目录单价=0 (不再乘倍率)" ||
		selected["image"][0].simulation != "假设1次计费=0.000000目录数值" ||
		len(selected["video"]) != 1 || selected["video"][0].unit != "second" ||
		selected["video"][0].simulation != "假设10秒计费=0.500000目录数值" ||
		selected["video"][0].price != "目录基础单价=0.1 × 分组倍率=0.5" ||
		len(selected["language"]) != 1 || !strings.Contains(selected["language"][0].price, "输出相对倍率=3") ||
		selected["language"][0].simulation != "假设输入1000、输出500 token：倍率加权量=1250.000000（无已核实费用换算）" {
		t.Fatalf("wrong shortlist: %+v", selected)
	}
	if other, _, err := shortlist(raw, []string{"a-override-zero"}, "unreturned"); err != nil || len(other["image"]) != 0 {
		t.Fatalf("unknown group accepted: %+v %v", other, err)
	}
}

func TestFailClosedMalformedOrDynamicPrice(t *testing.T) {
	base := `{"model_name":"safe","model_type":"video","quota_type":1,"model_price":1,"video_billing_unit":"second","enable_groups":["selected"],"group_ratios":{"selected":0.5}}`
	for _, change := range []string{
		`"billing_mode":"tiered_expr",`, `"billing_expr":"dynamic",`, `"billing_mode":"unknown",`,
		`"video_billing_unit":"mystery",`, `"model_price":"1",`, `"group_ratios":{"selected":-1},`,
	} {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(base), &obj); err != nil {
			t.Fatal(err)
		}
		var extra map[string]json.RawMessage
		if err := json.Unmarshal([]byte("{"+strings.TrimSuffix(change, ",")+"}"), &extra); err != nil {
			t.Fatal(err)
		}
		for k, v := range extra {
			obj[k] = v
		}
		payload, _ := json.Marshal(obj)
		var m catalogModel
		if err := json.Unmarshal(payload, &m); err != nil {
			t.Fatal(err)
		}
		if c, ok := selectCandidate(m, "selected"); ok {
			t.Fatalf("accepted %s: %+v", change, c)
		}
	}
}

func TestIndependentGroupPriceDoesNotRequireRatio(t *testing.T) {
	m := catalogModel{Name: "fixed-image", Type: "image", Quota: new(int), EnabledGroups: []string{"selected"}, GroupModelPrices: map[string]json.RawMessage{"selected": []byte("0.007")}}
	*m.Quota = 1
	c, ok := selectCandidate(m, "selected")
	if !ok || !strings.Contains(c.price, "0.007") || c.simulation != "假设1次计费=0.007000目录数值" {
		t.Fatalf("explicit group price incorrectly depends on ratio: %+v %t", c, ok)
	}
}

func TestSimulationUsesExactDecimalForHypotheticalUnits(t *testing.T) {
	if got := simulateFixed("0.000001", 10); got != "0.000010" {
		t.Fatalf("fixed simulation: %s", got)
	}
	if got := simulateToken("0.1", "0.5", "0.2"); got != "25.000000" {
		t.Fatalf("token simulation: %s", got)
	}
}
