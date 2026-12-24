package models

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestXiaoxiaoKeepsOnlyExplicitTextEndpoints(t *testing.T) {
	for _, endpoint := range []string{"/v1/chat/completions", "/v1/messages", "/v1/responses"} {
		raw, _ := json.Marshal(endpoint)
		evidence := parseXiaoxiaoParameterEvidence("chat", raw, "Claude example", nil)
		if len(evidence.Endpoints) != 1 || evidence.Endpoints[0].Path != endpoint || evidence.Endpoints[0].Method != "POST" {
			t.Fatalf("%s must remain the sole declared endpoint, got %+v", endpoint, evidence.Endpoints)
		}
	}
}

func TestXiaoxiaoCatalogSnapshotRoundTrip(t *testing.T) {
	raw := []byte(`{"currency":"CNY","base_url":"https://xiaoxiao.lat","count":4,"data":[
		{"id":"glm-5.3-flash","category":"chat","endpoint":"/v1/chat/completions","pricing_cny":"输入¥0.0884/M · 输出¥0.3094/M","parameters":{"max_tokens":"整数"}},
		{"id":"gpt-image-2.6","category":"image","endpoint":"/v1/images/generations · /v1/images/edits","pricing_cny":"¥0.00439/次"},
		{"id":"h3-video","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","pricing_cny":"480p: ¥0.0185/秒"},
		{"id":"Muse Video 2.0","category":"video","endpoint":"/v1/videos"}]}`)
	now := time.Now()
	snapshot, err := ImportXiaoxiaoSnapshot(raw, XiaoxiaoCatalogScope, now)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.SourceScope != XiaoxiaoCatalogScope || len(snapshot.Models) != 4 || snapshot.Models["Muse Video 2.0"] == nil || bytes.Contains(snapshot.Payload, []byte("pricing_cny")) {
		t.Fatalf("scope=%q, models=%d, payload=%s", snapshot.SourceScope, len(snapshot.Models), snapshot.Payload)
	}
	if _, err := ImportAICostSnapshot(snapshot.Payload, AICostPrimaryScope, now); err == nil {
		t.Fatal("discovery-only names must not loosen AICost identity rules")
	}
	verified, err := ImportAICostSnapshot(snapshot.Payload, snapshot.SourceScope, now)
	if err != nil || verified.SHA256 != snapshot.SHA256 || verified.CatalogVersion != snapshot.CatalogVersion {
		t.Fatalf("canonical revalidation: snapshot=%+v, err=%v", verified, err)
	}
}

func TestXiaoxiaoCatalogParameterEvidenceAllCapturedModels(t *testing.T) {
	raw, err := os.ReadFile("../../../xiaoxiao-model-catalog.json")
	if os.IsNotExist(err) {
		t.Skip("optional local catalog capture not present; synthetic persistence and ambiguity cases are tested separately")
	}
	if err != nil {
		t.Fatal(err)
	}
	var archive struct {
		API json.RawMessage `json:"catalog_api"`
	}
	if err := json.Unmarshal(raw, &archive); err != nil {
		t.Fatal(err)
	}
	var api struct {
		Data []map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(archive.API, &api); err != nil {
		t.Fatal(err)
	}
	snapshot, err := ImportXiaoxiaoSnapshot(archive.API, XiaoxiaoCatalogScope, time.Now())
	if err != nil || len(snapshot.Models) != 88 {
		t.Fatalf("full captured directory models=%d error=%v", len(snapshot.Models), err)
	}
	var structured, citations, withDescription, stream, tools int
	categories := map[string]int{}
	for _, source := range api.Data {
		id := xiaoxiaoEvidenceString(source["id"])
		category := xiaoxiaoEvidenceString(source["category"])
		categories[category]++
		evidence, ok := ReadXiaoxiaoParameterEvidence(snapshot.Models[id])
		if !ok || evidence.Version != 2 || len(evidence.Endpoints) == 0 || len(evidence.Modes) == 0 || len(evidence.Parameters) == 0 {
			t.Errorf("%s lacks normalized parameter evidence: %+v", id, evidence)
		}
		if len(evidence.DescriptionEvidence) > 0 {
			withDescription++
		}
		if xiaoxiaoTestField(evidence, "stream").Type == "boolean" {
			stream++
		}
		if xiaoxiaoTestField(evidence, "tools").Type == "unspecified" {
			tools++
		}
		for _, excerpt := range evidence.DescriptionEvidence {
			citations++
			if !strings.HasPrefix(excerpt.Source, "description.") || !strings.Contains(xiaoxiaoEvidenceString(source["description"]), excerpt.Text) {
				t.Errorf("%s contains non-verbatim evidence: %+v", id, excerpt)
			}
		}
		var canonical map[string]json.RawMessage
		if err := json.Unmarshal(snapshot.Models[id], &canonical); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"description", "endpoint", "parameters"} {
			if !equalCatalogJSON(source[key], canonical[key]) {
				t.Errorf("%s lost source %s", id, key)
			}
		}
		if _, ok := source["parameters"]; ok {
			structured++
		}
		if category == "video" && id != "Gemini Omni 1.2 Flash" && id != "h3-video-frames" {
			if duration := xiaoxiaoTestField(evidence, "duration_seconds"); duration.Minimum == nil || duration.Maximum == nil {
				t.Errorf("%s lacks documented duration: %+v, hints=%v", id, duration, evidence.Hints)
			}
		}
	}
	if structured != 66 || withDescription != 88 || categories["chat"] != 43 || categories["image"] != 20 || categories["video"] != 25 {
		t.Fatalf("structured=%d description=%d categories=%v; want 66, 88, and 43 chat/20 image/25 video", structured, withDescription, categories)
	}
	t.Logf("captured directory: %d models (%v), %d structured maps, %d description/endpoint-only rows, %d excerpts across %d models, %d stream fields, %d named tools fields", len(snapshot.Models), categories, structured, len(snapshot.Models)-structured, citations, withDescription, stream, tools)
	if bytes.Contains(snapshot.Payload, []byte(`"pricing_cny":`)) {
		t.Fatal("supplier prices entered the parameter snapshot")
	}
	text, _ := ReadXiaoxiaoParameterEvidence(snapshot.Models["claude-opus-4-8"])
	if text.Limits.ContextTokens != 200000 || xiaoxiaoTestField(text, "stream").Type != "boolean" || xiaoxiaoTestField(text, "temperature").Type != "" {
		t.Fatalf("description-only chat evidence: %+v", text)
	}
	sol, _ := ReadXiaoxiaoParameterEvidence(snapshot.Models["gpt-6.2-sol"])
	if sol.Limits.ContextTokens != 0 || sol.Limits.MaxOutputTokens != 0 || xiaoxiaoTestField(sol, "max_tokens").Maximum != nil ||
		!slices.Contains(xiaoxiaoTestField(sol, "stream").Sources, "description.核心能力") ||
		xiaoxiaoTestField(sol, "tools").Type != "unspecified" || !xiaoxiaoTestExcerpt(sol, "description.核心能力", "支持图文多模态、流式输出、工具调用") {
		t.Fatalf("chat capability evidence must not promote the advertised billing cutoff to a request limit: %+v", sol)
	}
	image, _ := ReadXiaoxiaoParameterEvidence(snapshot.Models["gpt-image-2.6-flare"])
	if size := xiaoxiaoTestField(image, "size"); !slices.Contains(size.Options, "4K") || !slices.Contains(size.Examples, "2048x2048") || len(image.DraftExcludedFields) != 0 || string(xiaoxiaoTestField(image, "response_format").Default) != `"b64_json"` {
		t.Fatalf("image defaults and examples: %+v", image)
	}
	midjourney, _ := ReadXiaoxiaoParameterEvidence(snapshot.Models["castor-midjourney-v7"])
	if !xiaoxiaoTestExcerpt(midjourney, "description.规格参数", "固定 1K 规格") || !xiaoxiaoTestExcerpt(midjourney, "description.核心能力", "固定返回 4 张候选图") ||
		!slices.Equal(xiaoxiaoTestField(midjourney, "size").Options, []string{"1024x1024", "1536x1024", "2048x2048", "2K"}) || len(midjourney.Hints) != 0 ||
		len(midjourney.DraftExcludedFields) != 0 || xiaoxiaoParamFloat(xiaoxiaoTestField(midjourney, "n").Minimum) != 1 {
		t.Fatalf("image output claims must not become request validators: %+v", midjourney)
	}
	video, _ := ReadXiaoxiaoParameterEvidence(snapshot.Models["Muse Video 2.0"])
	if d := xiaoxiaoTestField(video, "duration_seconds"); string(d.Default) != "5" || video.Limits.PromptMaxChars != 10000 || video.Limits.MaxTotalMedia != 30 || len(video.Media) != 3 || video.Media[0].MaxMB != 20 || video.Media[0].MaxTotalMB != 200 || xiaoxiaoParamFloat(video.Media[1].MinSeconds) != 4 || xiaoxiaoParamFloat(video.Media[2].TotalSeconds) != 30 {
		t.Fatalf("description-only video defaults and media: %+v", video)
	}
	conditional, _ := ReadXiaoxiaoParameterEvidence(snapshot.Models["Gemini Omni 1.2 Flash"])
	if xiaoxiaoTestField(conditional, "duration_seconds").Type != "integer" || string(xiaoxiaoTestField(conditional, "resolution").Default) != `"720P"` || conditional.Limits.PromptMaxChars != 25000 || len(conditional.Media) != 1 || conditional.Media[0].MaxCount != 9 {
		t.Fatalf("conditional restrictions not flattened: %+v", conditional)
	}
	if !xiaoxiaoTestExcerpt(conditional, "description.清晰度与时长", "360P / 720P 支持 3–15 整数秒，1080P 支持 3–11") ||
		!xiaoxiaoTestExcerpt(conditional, "description.支持模式", "全清晰度上限 10 秒") ||
		!xiaoxiaoTestExcerpt(conditional, "description.支持模式", "不支持参考视频与参考音频") {
		t.Fatalf("conditional restrictions must remain readable: %+v", conditional)
	}
	frames, _ := ReadXiaoxiaoParameterEvidence(snapshot.Models["h3-video-frames"])
	duration := xiaoxiaoTestField(frames, "duration_seconds")
	if duration.Minimum == nil || *duration.Minimum != 4 || duration.Maximum == nil || *duration.Maximum != 15 ||
		slices.ContainsFunc(frames.Hints, func(hint string) bool { return strings.Contains(hint, "互相冲突") }) {
		t.Fatalf("H3 frames must retain the explicit 4–15 second interval: %+v", frames)
	}
}

func TestXiaoxiaoParameterEvidenceV1ReceiptStaysFrozen(t *testing.T) {
	const receipt = `{"success":true,"data":{"catalog_version":"xiaoxiao-public-v1","models":[{"model_name":"text-v1","model_type":"language","catalog_provider":"xiaoxiao","catalog_category":"chat","endpoint":"/v1/chat/completions","description":"• 核心能力：支持流式输出、工具调用。","parameter_evidence":{"version":1,"parameters":[{"name":"messages","type":"array","required":true}],"limits":{}}}]}}`
	snapshot, err := ImportAICostSnapshot([]byte(receipt), XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw := snapshot.Models["text-v1"]
	evidence, ok := ReadXiaoxiaoParameterEvidence(raw)
	if !ok || evidence.Version != 1 || len(evidence.DescriptionEvidence) != 0 || len(evidence.Parameters) != 1 || !bytes.Equal(raw, projectXiaoxiaoParameterEvidence(raw)) {
		t.Fatalf("v1 receipt has been modified or reinterpreted: %+v", evidence)
	}
	unknownVersion := bytes.Replace(raw, []byte(`"version":1`), []byte(`"version":99`), 1)
	if _, ok := ReadXiaoxiaoParameterEvidence(unknownVersion); ok || !bytes.Equal(unknownVersion, projectXiaoxiaoParameterEvidence(unknownVersion)) {
		t.Fatal("an unknown stored version must remain opaque")
	}
}

func TestXiaoxiaoParameterDescriptionsDoNotCreateUnqualifiedRules(t *testing.T) {
	chat := parseXiaoxiaoParameterEvidence("chat", json.RawMessage(`"/v1/responses"`), "• 核心能力：仅支持流式输出；不支持工具调用。", json.RawMessage(`{"stream":"true / false"}`))
	if xiaoxiaoTestField(chat, "messages").Type != "" || xiaoxiaoTestField(chat, "stream").Type != "" || xiaoxiaoTestField(chat, "tools").Type != "" ||
		!xiaoxiaoTestExcerpt(chat, "description.核心能力", "不支持工具调用") {
		t.Fatalf("literal restrictions or endpoint did not delimit chat candidates: %+v", chat)
	}
	image := parseXiaoxiaoParameterEvidence("image", json.RawMessage(`"/v1/images/generations"`), "• 规格参数：支持 size（1K / 2K；4K 仅异步）、n（1–3）、response_format（默认 b64_json）。", json.RawMessage(`{"n":"1-4"}`))
	if xiaoxiaoTestField(image, "size").Type != "" || xiaoxiaoParamFloat(xiaoxiaoTestField(image, "n").Minimum) != 1 ||
		xiaoxiaoParamFloat(xiaoxiaoTestField(image, "n").Maximum) != 4 || xiaoxiaoTestField(image, "response_format").Type != "" ||
		!xiaoxiaoTestExcerpt(image, "description.规格参数", "2K；4K 仅异步") {
		t.Fatalf("image count should use the union and conditional fields remain scoped: %+v", image)
	}
	video := parseXiaoxiaoParameterEvidence("video", json.RawMessage(`"/v1/videos"`), "• 清晰度与时长：360P / 720P 支持 3–15 整数秒，1080P 支持 3–11 整数秒（默认 720P、5 秒）。", json.RawMessage(`{"seconds":"3–15秒"}`))
	if xiaoxiaoParamFloat(xiaoxiaoTestField(video, "duration_seconds").Maximum) != 15 || !xiaoxiaoTestExcerpt(video, "description.清晰度与时长", "1080P 支持 3–11") {
		t.Fatalf("draft should retain the union while preserving resolution conditions: %+v", video)
	}
}

func TestXiaoxiaoCatalogSnapshotVersionsParameterChangesIndependently(t *testing.T) {
	const initial = `{"currency":"CNY","count":1,"data":[{"id":"spec","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","pricing_cny":"¥0.1/秒","parameters":{"seconds":"4–15 整数秒（默认 5s）"}}]}`
	imports := func(payload string) Snapshot {
		t.Helper()
		snapshot, err := ImportXiaoxiaoSnapshot([]byte(payload), XiaoxiaoCatalogScope, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	before := imports(initial)
	priceOnly := imports(strings.Replace(initial, "¥0.1/秒", "¥0.2/秒", 1))
	if priceOnly.SHA256 != before.SHA256 || len(Diff(before, priceOnly)) != 0 {
		t.Fatal("a price-only change bumped the parameter snapshot")
	}
	parameters := imports(strings.Replace(initial, "默认 5s", "默认 6s", 1))
	if parameters.SHA256 == before.SHA256 || !slices.Equal(Diff(before, parameters), []Change{{"spec", "changed"}}) {
		t.Fatal("a parameter change did not create a distinct evidence version")
	}
	for i, s := range []Snapshot{before, parameters} {
		reloaded, err := ImportAICostSnapshot(s.Payload, s.SourceScope, s.FetchedAt)
		if err != nil || reloaded.SHA256 != s.SHA256 {
			t.Fatalf("reloading immutable canonical receipt: %v", err)
		}
		evidence, ok := ReadXiaoxiaoParameterEvidence(reloaded.Models["spec"])
		if field := xiaoxiaoTestField(evidence, "duration_seconds"); !ok || string(field.Default) != []string{"5", "6"}[i] ||
			!slices.Equal(field.Sources, []string{"parameters.seconds"}) {
			t.Fatalf("changed or missing frozen default: %+v", evidence)
		}
	}
	changedEndpoint := imports(strings.Replace(initial, "POST /v1/videos · GET /v1/videos/{id}", "/v1/videos", 1))
	if changedEndpoint.SHA256 == before.SHA256 {
		t.Fatal("endpoint change did not create a new immutable evidence version")
	}
}

func TestXiaoxiaoCatalogParameterEvidenceSyntheticDescription(t *testing.T) {
	const envelope = `{"currency":"CNY","count":3,"data":[
		{"id":"t","category":"chat","endpoint":"/v1/chat/completions","description":"• 规格参数：128K 上下文窗口，最大输出 65,536 tokens；支持流式输出。"},
		{"id":"i","category":"image","endpoint":"/v1/images/generations · /v1/images/edits","description":"• 规格参数：提示词 ≤2,000 字。\n• 核心能力：支持文生图与最多 3 张参考图编辑。\n• 参数：response_format（默认 b64_json）。","parameters":{"size":"1024x1024 / 2K 等","quality":"standard / high","response_format":"url / b64_json","n":"1-4"}},
		{"id":"v","category":"video","endpoint":"POST /v1/videos · GET /v1/videos/{id}","description":"• 清晰度与时长：固定 720P 输出；支持 4–30 连续整数秒（默认 5 秒）；画幅支持 auto / 16:9。\n• 全模态参考：最多 20 张参考图（单张 ≤20MB、总计 ≤200MB）、5 段参考视频（单段 4–30 秒、总时长 ≤30 秒）与 5 段参考音频（单段 3–10 秒、总时长 ≤30 秒），合计最多 30 份。"}]}`
	snap, err := ImportXiaoxiaoSnapshot([]byte(envelope), XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	text, _ := ReadXiaoxiaoParameterEvidence(snap.Models["t"])
	if text.Limits.ContextTokens != 128000 || text.Limits.MaxOutputTokens != 65536 || xiaoxiaoTestField(text, "stream").Type != "boolean" || xiaoxiaoTestField(text, "temperature").Type != "" {
		t.Fatalf("unexpected chat parameter evidence: %+v", text)
	}
	image, _ := ReadXiaoxiaoParameterEvidence(snap.Models["i"])
	if size := xiaoxiaoTestField(image, "size"); !slices.Equal(size.Options, []string{"1024x1024", "2K"}) ||
		image.Limits.PromptMaxChars != 2000 || string(xiaoxiaoTestField(image, "response_format").Default) != `"b64_json"` ||
		len(image.Media) != 1 || image.Media[0].MaxCount != 3 {
		t.Fatalf("unexpected image parameter evidence: %+v", image)
	}
	video, _ := ReadXiaoxiaoParameterEvidence(snap.Models["v"])
	if field := xiaoxiaoTestField(video, "duration_seconds"); string(field.Default) != "5" || xiaoxiaoParamFloat(field.Minimum) != 4 ||
		xiaoxiaoParamFloat(field.Maximum) != 30 || len(video.Media) != 3 || video.Media[0].MaxMB != 20 || video.Limits.MaxTotalMedia != 30 {
		t.Fatalf("unexpected video parameter evidence: %+v", video)
	}
}

func TestXiaoxiaoCatalogEvidenceDoesNotGuessUnverifiedRules(t *testing.T) {
	const payload = `{"currency":"CNY","count":2,"data":[
		{"id":"conflict","category":"video","endpoint":"/v1/videos","description":"• 规格参数：720p / 1080p；时长 4–30 整数秒；画幅 16:9 / 9:16。","parameters":{"seconds":"4–15 整数秒","ratio":"16:9 / 9:16 / 自适应","resolution":"480p / 720p"}},
		{"id":"raw","category":"chat","endpoint":{"path":"/unknown"},"description":null,"parameters":"请参考官网；默认 9 秒，仅此一档"}]}`
	snapshot, err := ImportXiaoxiaoSnapshot([]byte(payload), XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	conflict, _ := ReadXiaoxiaoParameterEvidence(snapshot.Models["conflict"])
	if !slices.Equal(xiaoxiaoTestField(conflict, "resolution").Options, []string{"480p", "720p", "1080p"}) ||
		xiaoxiaoParamFloat(xiaoxiaoTestField(conflict, "duration_seconds").Maximum) != 30 {
		t.Fatalf("video draft should keep the union of supported candidates: %+v", conflict)
	}
	unknown, ok := ReadXiaoxiaoParameterEvidence(snapshot.Models["raw"])
	if !ok || len(unknown.Parameters) != 0 || len(unknown.Endpoints) != 0 || len(unknown.Hints) != 1 || !bytes.Contains(snapshot.Models["raw"], []byte(`"description":null`)) || !bytes.Contains(snapshot.Models["raw"], []byte(`"endpoint":{"path":"/unknown"}`)) || !bytes.Contains(snapshot.Models["raw"], []byte(`"parameters":"请参考官网；默认 9 秒，仅此一档"`)) {
		t.Fatalf("unknown shapes should only be preserved: %+v raw=%s", unknown, snapshot.Models["raw"])
	}
	legacy, ok := ReadXiaoxiaoParameterEvidence(json.RawMessage(`{"catalog_provider":"xiaoxiao","model_type":"language","parameters":{"temperature":"0-2"}}`))
	if !ok || xiaoxiaoParamFloat(xiaoxiaoTestField(legacy, "temperature").Maximum) != 2 || len(legacy.Modes) != 0 {
		t.Fatalf("legacy snapshot synthesized a missing endpoint or lost parameters: %+v", legacy)
	}
	legacyRaw := json.RawMessage(`{"catalog_provider":"xiaoxiao","model_name":"legacy","model_type":"language","parameters":{"temperature":"0-2"}}`)
	groups := groupAICostModels("", aicostCatalogData{Models: []json.RawMessage{legacyRaw}})
	if len(groups.Text) != 1 || !bytes.Contains(groups.Text[0].Upstream, []byte(`"parameter_evidence"`)) || bytes.Contains(legacyRaw, []byte(`"parameter_evidence"`)) {
		t.Fatal("legacy directory responses must project evidence without modifying the immutable snapshot")
	}
}

func TestXiaoxiaoMediaDraftCombinesParametersBeforeDescription(t *testing.T) {
	params := json.RawMessage(`{"size":"1024x1024 / 1536x1024 等","quality":"standard / high","n":"1-4"}`)
	endpoint := json.RawMessage(`"/v1/images/generations"`)
	evidence := parseXiaoxiaoParameterEvidence("image", endpoint,
		"• 规格参数：size（2048x2048 / 1024x1024）、quality（medium / high）、n（2-6）。", params)
	if size := xiaoxiaoTestField(evidence, "size"); !slices.Equal(size.Options, []string{"1024x1024", "1536x1024", "2048x2048"}) {
		t.Fatalf("size union: %+v", size)
	}
	if quality := xiaoxiaoTestField(evidence, "quality"); !slices.Equal(quality.Options, []string{"standard", "high", "medium"}) {
		t.Fatalf("quality union: %+v", quality)
	}
	if n := xiaoxiaoTestField(evidence, "n"); xiaoxiaoParamFloat(n.Minimum) != 1 || xiaoxiaoParamFloat(n.Maximum) != 6 {
		t.Fatalf("count union: %+v", n)
	}
	a := XiaoxiaoParameterField{Name: "duration_seconds", Type: "integer", Minimum: parameterPointer(2.0), Maximum: parameterPointer(4.0), Default: json.RawMessage("3")}
	b := XiaoxiaoParameterField{Name: "duration_seconds", Type: "integer", Minimum: parameterPointer(8.0), Maximum: parameterPointer(12.0), Default: json.RawMessage("10")}
	merged, ok := mergeXiaoxiaoParameter(a, b)
	if !ok || xiaoxiaoParamFloat(merged.Minimum) != 2 || xiaoxiaoParamFloat(merged.Maximum) != 12 || string(merged.Default) != "3" {
		t.Fatalf("duration union and parameter default: %+v", merged)
	}
}

func TestXiaoxiaoTextDraftCombinesDescriptionAndParameterRanges(t *testing.T) {
	evidence := parseXiaoxiaoParameterEvidence("chat", json.RawMessage(`"/v1/chat/completions"`),
		"• 规格参数：支持 temperature（0.2–2）、max_tokens（1–4096）。", json.RawMessage(`{"temperature":"0-1","max_tokens":"整数"}`))
	temperature, tokens := xiaoxiaoTestField(evidence, "temperature"), xiaoxiaoTestField(evidence, "max_tokens")
	if temperature.Minimum == nil || *temperature.Minimum != 0 || temperature.Maximum == nil || *temperature.Maximum != 2 || len(temperature.Sources) != 2 ||
		tokens.Maximum == nil || *tokens.Maximum != 4096 {
		t.Fatalf("expected merged text draft suggestions: %+v", evidence.Parameters)
	}
}

func xiaoxiaoTestField(spec XiaoxiaoParameterEvidence, name string) XiaoxiaoParameterField {
	for _, field := range spec.Parameters {
		if field.Name == name {
			return field
		}
	}
	return XiaoxiaoParameterField{}
}

func xiaoxiaoTestExcerpt(spec XiaoxiaoParameterEvidence, source, text string) bool {
	return slices.ContainsFunc(spec.DescriptionEvidence, func(e XiaoxiaoDescriptionEvidence) bool {
		return e.Source == source && strings.Contains(e.Text, text)
	})
}

func xiaoxiaoParamFloat(value *float64) float64 {
	if value == nil {
		return -1
	}
	return *value
}

func TestXiaoxiaoVideoDurationFieldAliases(t *testing.T) {
	for _, key := range []string{"seconds", "duration", "duration_seconds"} {
		got := parseXiaoxiaoParameterEvidence("video", json.RawMessage(`"/v1/videos"`), "", json.RawMessage(`{"`+key+`":"4–45 秒"}`))
		field := xiaoxiaoTestField(got, "duration_seconds")
		if field.Type != "integer" || xiaoxiaoParamFloat(field.Minimum) != 4 || xiaoxiaoParamFloat(field.Maximum) != 45 {
			t.Errorf("%s: unexpected duration evidence %+v", key, field)
		}
	}
}
