package generation

import (
	"context"
	"errors"
	"slices"
	"strings"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	"ai-drama-studio-server/internal/upstream"
)

var (
	ErrOperatorProbeChannel               = errors.New("unconfigured operator probe candidate channel")
	ErrOperatorProbeModelInvisible        = errors.New("operator probe candidate model is not visible on the selected channel")
	ErrOperatorProbeVisibilityUnavailable = errors.New("operator probe candidate visibility unavailable")
)

func (s *Service) planCandidateProbe(ctx context.Context, model, mode string, input ConfiguredProbeInput) (OperatorProbePlan, error) {
	var empty OperatorProbePlan
	if s == nil {
		return empty, ErrServiceUnavailable
	}
	var scope string
	if input.CandidateChannel == "aicost" {
		scope = models.AICostPrimaryScope
	} else if upstream.IsCustomConnectionID(input.CandidateChannel) {
		scope = (upstream.Connection{ID: input.CandidateChannel}).Scope()
	} else {
		return empty, ErrOperatorProbeChannel
	}
	// This registry is configured at startup; never accept a raw scope,
	// credential, or URL, or fall back to another channel's visibility.
	clients, ok := s.Exits[scope]
	if !ok || clients.Visibility == nil {
		return empty, ErrOperatorProbeChannel
	}
	if model == "" || len(model) > 200 || strings.TrimSpace(model) != model || strings.ContainsFunc(model, func(r rune) bool { return r < 0x21 || r == 0x7f }) {
		return empty, ErrOperatorProbeInput
	}
	modelType := candidateProbeModelType(mode)
	if modelType == "" || scope != models.AICostPrimaryScope && models.VideoUpscaleResolution(model) != "" {
		return empty, ErrOperatorProbeMode
	}
	// First-save templates are normally validated with a platform model ID.
	// Use the same safe alias here without creating it: a fixed-body route can
	// send exact vendor IDs such as "vendor/model" without treating them as paths.
	t := *input.Template
	t.ModelID = models.ChannelModelID(scope, model)
	if err := modeltemplate.ValidateEditable(t); err != nil {
		return empty, err
	}
	if err := modeltemplate.ValidateModelType(*input.Template, modelType); err != nil {
		return empty, err
	}
	plan, err := s.planDraftProbe(ctx, t, mode, dispatchRecord{Scope: scope, Model: model}, input)
	if err != nil {
		return empty, err
	}
	ids, err := clients.Visibility.FetchModelIDs(ctx)
	if err != nil {
		return empty, ErrOperatorProbeVisibilityUnavailable
	}
	if !slices.Contains(ids, model) {
		return empty, ErrOperatorProbeModelInvisible
	}
	return plan, nil
}

func candidateProbeModelType(mode string) string {
	if IsConfiguredTextProbeMode(mode) {
		return "text"
	}
	switch mode {
	case "image_generation", "image_edit":
		return "image"
	case "video_generation", "video_upscale":
		return "video"
	default:
		return ""
	}
}
