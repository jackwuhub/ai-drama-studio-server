package modeltemplate

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func templateWith(c Capability) Template {
	return Template{SchemaVersion: SchemaVersion, ModelID: "gpt-image-2", Capabilities: []Capability{c}}
}
func TestCapabilityRouteChangesWithImageMode(t *testing.T) {
	presets := Presets()
	for i, path := range []string{"/v1/images/generations", "/v1/images/edits", "/v1/videos", "/v1/videos"} {
		c := presets[i]
		if err := Validate(templateWith(c)); err != nil {
			t.Fatal(err)
		}
		route, err := ResolveRoute(c, "gpt-image-2")
		if err != nil || route.Path != path {
			t.Fatalf("route %+v %v", route, err)
		}
	}
	c := presets[0]
	c.Adapter = "https://external.invalid"
	if Validate(templateWith(c)) == nil {
		t.Fatal("arbitrary adapter accepted")
	}
	if _, err := ResolveRoute(presets[0], "../model"); err == nil {
		t.Fatal("unsafe model path")
	}
	c = presets[0]
	c.Adapter = "gemini_image"
	if r, err := ResolveRoute(c, "gemini-3-pro-image-preview"); err != nil || r.Path != "/v1beta/models/gemini-3-pro-image-preview:generateContent" {
		t.Fatalf("%+v %v", r, err)
	}
}
func TestParameterDefaultsRangeAndUnknownOptions(t *testing.T) {
	min, max, step := 5.0, 15.0, 5.0
	c := Presets()[2]
	c.Parameters[1].Minimum = &min
	c.Parameters[1].Maximum = &max
	c.Parameters[1].Step = &step
	c.Parameters[1].Default = json.RawMessage("10")
	tmpl := templateWith(c)
	values := Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"hello"`)}}
	result, err := Check(tmpl, values)
	if err != nil || string(result.Parameters["duration_seconds"]) != "10" {
		t.Fatalf("%+v %v", result, err)
	}
	for _, n := range []string{"4", "6", "16", "5.5", "null"} {
		values.Parameters["duration_seconds"] = json.RawMessage(n)
		if _, err := Check(tmpl, values); !errors.Is(err, ErrInvalid) {
			t.Fatalf("accepted %s", n)
		}
	}
	values.Parameters["duration_seconds"] = json.RawMessage("5")
	values.Parameters["secret_url"] = json.RawMessage(`"https://external.invalid"`)
	if _, err := Check(tmpl, values); err == nil {
		t.Fatal("unlisted parameter accepted")
	}
	c.Parameters[1].Default = json.RawMessage("6")
	if Validate(templateWith(c)) == nil {
		t.Fatal("invalid default accepted")
	}
}
func TestFilesUseTheSameTemplateLimitsAsPublicForm(t *testing.T) {
	c := Presets()[1]
	tmpl := templateWith(c)
	values := Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`)}}
	if _, err := Check(tmpl, values); err == nil {
		t.Fatal("edit without image accepted")
	}
	valid := File{Field: "images", MIME: "image/png", Bytes: 32}
	values.Files = []File{valid}
	if _, err := Check(tmpl, values); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []File{{Field: "images", MIME: "image/svg+xml", Bytes: 32}, {Field: "images", MIME: "image/png", Bytes: 9 << 20}, {Field: "audios", MIME: "audio/mpeg", Bytes: 30}} {
		values.Files = []File{bad}
		if _, err := Check(tmpl, values); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	values.Files = []File{valid, valid}
	if _, err := Check(tmpl, values); err == nil {
		t.Fatal("count limit ignored")
	}
	raw, _ := json.Marshal(tmpl.Public())
	if strings.Contains(string(raw), "adapter") || strings.Contains(string(raw), "/v1/") {
		t.Fatal("public schema leaked upstream wiring")
	}
}
func TestMediaCombinationRules(t *testing.T) {
	c := Presets()[2]
	c.Inputs = append(c.Inputs,
		MediaInput{Name: "start_frame", Label: "首帧", MaxCount: 1, MaxBytes: 100, MIMETypes: []string{"image/png"}},
		MediaInput{Name: "end_frame", Label: "尾帧", MaxCount: 1, MaxBytes: 100, MIMETypes: []string{"image/png"}})
	c.Rules = []Rule{{Type: "requires", Fields: []string{"end_frame", "start_frame"}}, {Type: "exclusive", Fields: []string{"images", "start_frame"}}}
	tmpl := templateWith(c)
	values := Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`)}, Files: []File{{Field: "end_frame", MIME: "image/png", Bytes: 10}}}
	if _, err := Check(tmpl, values); err == nil {
		t.Fatal("tail without first accepted")
	}
	values.Files = append(values.Files, File{Field: "start_frame", MIME: "image/png", Bytes: 10})
	if _, err := Check(tmpl, values); err != nil {
		t.Fatal(err)
	}
	values.Files = append(values.Files, File{Field: "images", MIME: "image/png", Bytes: 10})
	if _, err := Check(tmpl, values); err == nil {
		t.Fatal("conflicting references accepted")
	}
}
func TestInvalidEditableTemplateIsRejected(t *testing.T) {
	for _, mutate := range []func(*Capability){
		func(c *Capability) { c.Parameters = append(c.Parameters, c.Parameters[0]) },
		func(c *Capability) { c.Parameters[1].Options = []string{"x", "x"} },
		func(c *Capability) { c.Inputs[0].MaxCount = 0 },
		func(c *Capability) { c.Rules = []Rule{{Type: "requires", Fields: []string{"images", "absent"}}} },
		func(c *Capability) { c.Inputs[0].MIMETypes = []string{"video/mp4"} },
	} {
		c := Presets()[1]
		mutate(&c)
		if Validate(templateWith(c)) == nil {
			t.Fatalf("invalid edit accepted: %+v", c)
		}
	}
	if Validate(Template{SchemaVersion: SchemaVersion, ModelID: "../bad", Capabilities: []Capability{}}) == nil {
		t.Fatal("invalid empty template ID")
	}
}

func TestNumericChoicesAndLinkedSizeRatio(t *testing.T) {
	c := Presets()[2]
	c.Parameters[1].AllowedValues = []float64{5, 10, 15}
	tmpl := templateWith(c)
	v := Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`), "duration_seconds": json.RawMessage("6")}}
	if _, err := Check(tmpl, v); err == nil {
		t.Fatal("discrete duration not enforced")
	}
	v.Parameters["duration_seconds"] = json.RawMessage("10")
	if _, err := Check(tmpl, v); err != nil {
		t.Fatal(err)
	}
	c = Presets()[0]
	c.Parameters[1].Options = []string{"1024x1024", "1536x864"}
	c.Parameters = append(c.Parameters, Field{Name: "aspect_ratio", Label: "比例", Type: "enum", Required: true, Options: []string{"1:1", "16:9"}})
	c.Rules = []Rule{{Type: "allowed_pairs", Fields: []string{"size", "aspect_ratio"}, Pairs: [][]string{{"1024x1024", "1:1"}, {"1536x864", "16:9"}}}}
	tmpl = templateWith(c)
	v = Values{Capability: c.ID, Parameters: map[string]json.RawMessage{"prompt": json.RawMessage(`"scene"`), "size": json.RawMessage(`"1024x1024"`), "aspect_ratio": json.RawMessage(`"16:9"`)}}
	if _, err := Check(tmpl, v); err == nil {
		t.Fatal("incompatible size and ratio accepted")
	}
	v.Parameters["size"] = json.RawMessage(`"1536x864"`)
	if _, err := Check(tmpl, v); err != nil {
		t.Fatal(err)
	}
}
