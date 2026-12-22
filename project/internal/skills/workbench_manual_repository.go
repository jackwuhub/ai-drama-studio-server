package skills

import (
	"context"
	"errors"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type WorkbenchManual struct {
	Name      string `json:"name"`
	Condition string `json:"condition"`
	Available bool   `json:"available"`
	Markdown  string `json:"markdown,omitempty"`
	ManualKey string `json:"manual_key,omitempty"`
	Version   string `json:"version,omitempty"`
	Editable  bool   `json:"editable,omitempty"`
	Shared    bool   `json:"shared,omitempty"`
}

type manualPreviewSpec struct {
	key, condition string
	optional       bool
}

func (s ManualStore) WorkbenchManuals(ctx context.Context, id string) ([]WorkbenchManual, error) {
	if uuid, ok := parseUploadedSkillID(id); ok {
		var markdown string
		var revision int64
		var kind string
		var bound []string
		err := s.DB.QueryRow(ctx, `SELECT markdown,markdown_revision,kind,stages FROM public.workbench_skill_uploads WHERE id=$1 AND deleted_at IS NULL`, uuid).Scan(&markdown, &revision, &kind, &bound)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrManualMissing
		}
		if err != nil {
			return nil, err
		}
		stages, err := uploadStages(kind, bound)
		if err != nil {
			return nil, err
		}
		return []WorkbenchManual{{Name: "上传的主手册.md", Condition: "选择该选项并执行适用的文本阶段时使用。", Available: true, Markdown: markdown, ManualKey: uploadedSkillKey(uuid), Version: manualVersion("uploaded", revision), Editable: true, Shared: len(stages) > 1}}, nil
	}
	specs := manualPreviewSpecs(id)
	if len(specs) == 0 {
		return nil, ErrManualMissing
	}
	keys := make([]string, 0, len(specs))
	for _, spec := range specs {
		keys = append(keys, spec.key)
	}
	manuals, err := s.Get(ctx, keys...)
	if err != nil {
		return nil, err
	}
	out := make([]WorkbenchManual, 0, len(specs))
	for _, spec := range specs {
		m, ok := manuals[spec.key]
		if spec.optional && !ok {
			continue
		}
		name := path.Base(spec.key)
		if !strings.HasSuffix(name, ".md") {
			name += ".md"
		}
		item := WorkbenchManual{Name: name, Condition: spec.condition, Available: ok, Markdown: m.Body}
		if ok {
			item.ManualKey, item.Version, item.Editable = spec.key, manualVersion(m.Source, m.Revision), true
			item.Shared = strings.HasPrefix(spec.key, "core/") || spec.key == "vprompt/performance" || strings.HasPrefix(id, "reference.")
		}
		out = append(out, item)
	}
	return out, nil
}

func manualPreviewSpecs(id string) []manualPreviewSpec {
	var specs []manualPreviewSpec
	for _, reference := range workbenchReferences {
		if id == reference.id {
			for _, key := range reference.keys {
				specs = append(specs, manualPreviewSpec{key, reference.suggestion, false})
			}
			return specs
		}
	}
	if option, ok := wailsOption(id); ok {
		specs = append(specs, manualPreviewSpec{option.key, "选择该选项并执行适用的文本阶段时使用。", false})
		switch option.Kind {
		case "art":
			stage, _ := wailsStage("asset_prompt")
			labels := []string{"角色", "场景", "道具", "衍生角色", "衍生场景", "衍生道具"}
			for i, kind := range stage.AssetKinds {
				specs = append(specs, manualPreviewSpec{strings.TrimSuffix(option.key, "/style") + "/art_prompt/art_" + kind, "生成" + labels[i] + "图提示词时，已导入则追加。", true})
			}
			fallthrough
		case "era":
			specs = append(specs, manualPreviewSpec{"core/50_asset_prompt_adapter", "资产图提示词所需的通用手册。", false})
		case "video_profile":
			specs = append(specs, manualPreviewSpec{"vprompt/performance", "选择视频协议后，与协议手册同时使用。", false})
		}
	} else {
		for _, rule := range workflowRules {
			if rule.id != id {
				continue
			}
			for _, key := range rule.keys {
				specs = append(specs, manualPreviewSpec{key, rule.suggestion, false})
			}
		}
	}
	return specs
}

func manualVersion(source string, revision int64) string {
	return source + ":" + strconv.FormatInt(revision, 10)
}

type WorkbenchManualEdit struct {
	ManualKey string `json:"manual_key"`
	Version   string `json:"version"`
	Markdown  string `json:"markdown"`
}

func (s ManualStore) SaveWorkbenchManual(ctx context.Context, actor, id string, edit WorkbenchManualEdit) error {
	if actor == "" || len(edit.Markdown) > MaxManualBytes || !utf8.ValidString(edit.Markdown) || strings.ContainsRune(edit.Markdown, 0) || strings.TrimSpace(edit.Markdown) == "" {
		return ErrInvalidManual
	}
	source, raw, ok := strings.Cut(edit.Version, ":")
	revision, err := strconv.ParseInt(raw, 10, 64)
	if !ok || err != nil || revision < 1 || edit.Version != manualVersion(source, revision) {
		return ErrInvalidManual
	}
	if uuid, ok := parseUploadedSkillID(id); ok {
		if edit.ManualKey != uploadedSkillKey(uuid) || source != "uploaded" {
			return ErrInvalidManual
		}
		tag, err := s.DB.Exec(ctx, `WITH saved AS (
			UPDATE public.workbench_skill_uploads SET markdown=$2, markdown_revision=markdown_revision+1
			WHERE id=$1 AND deleted_at IS NULL AND markdown_revision=$3 RETURNING id,markdown_revision
		) INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome,metadata)
		SELECT gen_random_uuid(),'operator',$4,'skill_upload.manual_updated','skill_upload',id,'succeeded',jsonb_build_object('revision',markdown_revision) FROM saved`, uuid, edit.Markdown, revision, actor)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrRevisionConflict
		}
		return nil
	}
	allowed := false
	for _, spec := range manualPreviewSpecs(id) {
		if spec.key == edit.ManualKey {
			allowed = true
			break
		}
	}
	if !allowed || (source != "builtin" && source != "override") {
		return ErrInvalidManual
	}
	key := CanonicalManualKey(edit.ManualKey)
	tag, err := s.DB.Exec(ctx, `WITH effective AS MATERIALIZED (
		SELECT path,source,revision FROM public.skill_manuals WHERE path=$1 AND btrim(body)<>'' ORDER BY source DESC LIMIT 1 FOR UPDATE
	), saved AS (
		INSERT INTO public.skill_manuals(path,source,body)
		SELECT path,'override',$2 FROM effective WHERE source=$3 AND revision=$4
		ON CONFLICT (path,source) DO UPDATE SET body=EXCLUDED.body,revision=skill_manuals.revision+1,updated_at=now()
		WHERE $3='override' AND skill_manuals.revision=$4
		RETURNING path,revision
	) INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,outcome,metadata)
	SELECT gen_random_uuid(),'operator',$5,'skill_manual.document_updated','skill_manual','succeeded',jsonb_build_object('path',path,'revision',revision,'option_id',$6::text) FROM saved`, key, edit.Markdown, source, revision, actor, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrRevisionConflict
	}
	return nil
}
