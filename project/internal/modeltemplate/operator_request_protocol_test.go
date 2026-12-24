package modeltemplate

import (
	"errors"
	"slices"
	"testing"
)

func TestOperatorProtocolSetAndReadd(t *testing.T) {
	chat := Capability{ID: "text_chat", Label: "Chat", Adapter: "openai_chat"}
	responses := Capability{ID: "text_responses", Label: "Responses", Adapter: "openai_responses", Parameters: []Field{{Name: "prompt", Label: "提示词", Type: "text"}}}
	video := Capability{ID: "video_generation", Label: "视频", Adapter: "aicost_video"}
	image := Capability{ID: "image_generation", Label: "图片", Adapter: "openai_image"}
	edit := image
	edit.Inputs = []MediaInput{{Name: "images", Required: true}}
	optional := edit
	optional.Inputs = []MediaInput{{Name: "images"}}
	old := Template{Capabilities: []Capability{chat, responses}}
	if err := protectOperatorRequestProtocols(old, Template{Capabilities: []Capability{responses, chat}}); err != nil {
		t.Fatalf("order must not change the interface set: %v", err)
	}
	gemini := image
	gemini.Adapter = "gemini_image"
	for _, pair := range [][2]Template{{old, {Capabilities: []Capability{chat}}},
		{{Capabilities: []Capability{image}}, {Capabilities: []Capability{gemini}}}} {
		if err := protectOperatorRequestProtocols(pair[0], pair[1]); !errors.Is(err, ErrInvalid) {
			t.Fatalf("ordinary save bypassed interface guard: %v", err)
		}
	}
	for _, pair := range [][2]Capability{{image, edit}, {image, optional}, {edit, optional}, {optional, image}} {
		if err := protectOperatorRequestProtocols(Template{Capabilities: []Capability{pair[0]}}, Template{Capabilities: []Capability{pair[1]}}); err != nil {
			t.Fatalf("reference-image change was treated as a protocol switch: %v", err)
		}
	}
	for _, protocol := range []string{"openai_images", "openai_image_edit"} {
		if err := validateSelectedRequestProtocol(Template{Capabilities: []Capability{optional}}, protocol); err != nil {
			t.Fatalf("optional reference image is valid on a dual-mode offering: %v", err)
		}
	}
	kept, err := prepareReaddTemplate(old, Template{Capabilities: []Capability{chat}}, "openai_chat", nil)
	if err != nil || len(kept.Capabilities) != 2 || !slices.EqualFunc(kept.Capabilities[1].Parameters, responses.Parameters, func(a, b Field) bool { return a.Name == b.Name }) {
		t.Fatalf("compatible omitted protocol or parameters lost: %+v, %v", kept, err)
	}
	removed, err := prepareReaddTemplate(old, Template{Capabilities: []Capability{chat}}, "openai_chat", []string{"openai_responses"})
	if err != nil || len(removed.Capabilities) != 1 {
		t.Fatalf("explicit removal did not apply: %+v, %v", removed, err)
	}
	newVideo := Template{Capabilities: []Capability{video}}
	if _, err := prepareReaddTemplate(old, newVideo, "openai_videos", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("silent incompatible removal accepted: %v", err)
	}
	if _, err := prepareReaddTemplate(old, newVideo, "openai_videos", []string{"openai_chat", "openai_responses"}); err != nil {
		t.Fatalf("explicit cross-category correction rejected: %v", err)
	}
	if err := validateSelectedRequestProtocol(Template{Capabilities: []Capability{image}}, "openai_image_edit"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("generation cannot masquerade as editing: %v", err)
	}
	if err := validateSelectedRequestProtocol(newVideo, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty interface must not be inferred: %v", err)
	}
}
