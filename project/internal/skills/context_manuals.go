package skills

import (
	"context"
	"strings"
)

// ContextManuals resolves explicit selections through the published manual
// catalog. It never reads a client-supplied filesystem path.
func (s ManualStore) ContextManuals(ctx context.Context, stage string, paths []string, trace *SkillTrace) (string, error) {
	if len(paths) == 0 {
		return "", nil
	}
	if !manualStages[stage] || len(paths) > 64 || trace == nil {
		return "", ErrInvalidManual
	}
	seen := make(map[string]bool)
	for _, ref := range trace.Manuals {
		seen[CanonicalManualKey(ref.Path)] = true
	}
	var out strings.Builder
	if trace.selectedArt == nil {
		trace.selectedArt = make(map[string]string)
	}
	if stage == "entities" || stage == "asset_prompt" {
		for _, option := range wailsOptions() {
			if option.Kind == "art" {
				trace.selectedArt[CanonicalManualKey(option.key)] = option.ID
			}
		}
	}
	for _, path := range paths {
		if !ValidManualPath(path) {
			return "", ErrInvalidManual
		}
		doc, err := s.Document(ctx, path)
		if err != nil {
			return "", err
		}
		if len(doc.Stages) != 0 && !containsString(doc.Stages, stage) {
			return "", ErrWailsOptionUnavailable
		}
		key := CanonicalManualKey(doc.Path)
		if seen[key] {
			trace.recordAlias(path, key)
			continue
		}
		if strings.TrimSpace(doc.Body) == "" {
			return "", ErrWailsOptionUnavailable
		}
		out.WriteString("\n\n【专业手册】")
		out.WriteString(path)
		out.WriteString("\n")
		out.WriteString(strings.TrimSpace(doc.Body))
		if out.Len() > maxAssembledBytes {
			return "", ErrInvalidManual
		}
		manual := Manual{Path: doc.Path, Body: doc.Body, Source: doc.Source, Revision: doc.Revision,
			primaryMedia: primaryMediaIdentity(doc.Body), surfaceLanguage: declaredSurfaceLanguage(doc.Body)}
		trace.add(manual)
		if id := trace.selectedArt[key]; id != "" && manual.primaryMedia != "" {
			out.WriteString("\n\n本次所选画风的权威一级媒介身份原文（" + id + "）：\n" + manual.primaryMedia +
				"\n保持完整媒介身份。若输出契约要求 media_render，须逐字照录此原文。")
		}
		if out.Len() > maxAssembledBytes {
			return "", ErrInvalidManual
		}
		trace.recordAlias(path, key)
		seen[key] = true
	}
	return out.String(), nil
}

// EnableContextManifest includes the manuals actually assembled in the receipt.
func (trace *SkillTrace) EnableContextManifest() {
	if trace != nil && trace.contextManuals == nil {
		trace.contextManuals = make(map[string]string)
	}
}

func (trace *SkillTrace) manualManifest() *map[string]string {
	if trace == nil || trace.contextManuals == nil {
		return nil
	}
	return &trace.contextManuals
}

func (trace *SkillTrace) recordAlias(path, canonical string) {
	if trace != nil && trace.contextManuals != nil {
		if hash := trace.contextManuals[canonical]; hash != "" {
			trace.contextManuals[path] = hash
		}
	}
}
