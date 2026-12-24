package generation

import (
	"context"
	"errors"
	"slices"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/modeltemplate"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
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
	if input.CandidateChannel != "xiaoxiao" {
		return empty, ErrOperatorProbeChannel
	}
	scope := models.XiaoxiaoCatalogScope
	// This registry is configured at startup; never accept a raw scope,
	// credential, or URL, or fall back to another channel's visibility.
	clients, ok := s.Exits[scope]
	if !ok || clients.Visibility == nil {
		return empty, ErrOperatorProbeChannel
	}
	if !xiao.ValidModelID(model) {
		return empty, ErrOperatorProbeInput
	}
	modelType := candidateProbeModelType(mode)
	if modelType == "" || models.VideoUpscaleResolution(model) != "" {
		return empty, ErrOperatorProbeMode
	}
	// First-save templates are normally validated with a platform model ID.
	// Use the same safe alias here without creating it: a fixed-body route can
	// send exact vendor IDs such as "vendor/model" without treating them as paths.
	t := *input.Template
	t.ModelID = models.ChannelModelID(scope, model)
	if err := modeltemplate.ValidateOperatorFields(t); err != nil {
		return empty, err
	}
	if err := modeltemplate.ValidateModelType(*input.Template, modelType); err != nil {
		return empty, err
	}
	target := dispatchRecord{Scope: scope, Model: model}
	imageEvidence := mode == "image_generation" && hasConfiguredProbeImageQuality(t)
	if scope == models.XiaoxiaoCatalogScope && (imageEvidence || mode == "video_generation") {
		if s.DB == nil {
			return empty, ErrServiceUnavailable
		}
		tx, err := s.DB.Begin(ctx)
		if err != nil {
			return empty, models.ErrCatalogStorage
		}
		if imageEvidence {
			target.xiaoxiaoProbeCatalog, err = models.ReadXiaoxiaoImageProbeCatalog(ctx, tx, model, "")
		} else {
			target.xiaoxiaoProbeCatalog, err = models.ReadXiaoxiaoVideoProbeCatalog(ctx, tx, model, "")
		}
		_ = tx.Rollback(context.WithoutCancel(ctx))
		if err != nil {
			return empty, err
		}
	}
	plan, err := s.planDraftProbe(ctx, t, mode, target, input)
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
