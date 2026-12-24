package generation

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/videoduration"
	"github.com/jackc/pgx/v5"
)

// The reference is a 512×512 PNG of a blue square on a plain background.
//
//go:embed validation_reference.png
var validationReference []byte

type ValidationRequest struct {
	UserID, ModelID, IdempotencyKey, SkillID string
}

// SubmitValidation prepares the fixed test in the same transaction that admits
// normal generation. Its idempotency key binds the user's explicit selection,
// so a retry can return the original job even if the model review later changes.
func (s *Service) SubmitValidation(ctx context.Context, in ValidationRequest, emit func([]byte) error) (SubmitResult, bool, error) {
	if s == nil || s.DB == nil || emit == nil {
		return SubmitResult{}, false, ErrServiceUnavailable
	}
	if !storeUUID.MatchString(in.UserID) || len(in.ModelID) == 0 || len(in.ModelID) > 160 ||
		len(in.IdempotencyKey) == 0 || len(in.IdempotencyKey) > 128 || strings.ContainsRune(in.IdempotencyKey, 0) ||
		(in.SkillID != "" && !storeUUID.MatchString(in.SkillID)) {
		return SubmitResult{}, false, ErrStoreInput
	}
	in.UserID, in.SkillID = strings.ToLower(in.UserID), strings.ToLower(in.SkillID)
	fingerprint := validationFingerprint(in.ModelID, in.SkillID)
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return SubmitResult{}, false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	r := repository{tx: tx}
	if err := r.lockUser(ctx, in.UserID); err != nil {
		return SubmitResult{}, false, err
	}
	old, err := r.findReplay(ctx, ReserveRequest{UserID: in.UserID, IdempotencyKey: in.IdempotencyKey, RequestParameters: json.RawMessage(`{}`)})
	if err == nil {
		if old.RequestFingerprint != fingerprint || old.KeyID != "" || old.CallID == "" || old.ReservationID != "" {
			return SubmitResult{}, false, ErrStoreConflict
		}
		job, err := r.readDispatch(ctx, in.UserID, "", old.JobID, false)
		if err != nil {
			return SubmitResult{}, false, err
		}
		return job.result(true), job.Capability == "text", nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return SubmitResult{}, false, err
	}
	now, err := r.admissionTime(ctx, in.UserID)
	if err != nil {
		return SubmitResult{}, false, err
	}
	offeringID, err := internalOfferingID(ctx, tx, in.ModelID)
	if err != nil {
		return SubmitResult{}, false, models.ErrCatalogStorage
	}
	if offeringID == "" {
		return SubmitResult{}, false, models.ErrReviewUnavailable
	}
	contract, err := models.ReadValidationContractByOffering(ctx, tx, offeringID, now)
	if err != nil {
		return SubmitResult{}, false, err
	}
	body, err := validationBody(contract)
	if err != nil {
		return SubmitResult{}, false, err
	}
	streaming := contract.Capability == "text"
	req := SubmitRequest{
		UserID: in.UserID, ModelID: in.ModelID, AcceptedModel: models.AcceptedModel{OfferingID: offeringID, LegacyID: in.ModelID}, Capability: contract.Capability, Body: body,
		IdempotencyKey: in.IdempotencyKey, ValidationSkillID: in.SkillID, autoQuote: !streaming, validationDigest: fingerprint,
	}
	if !streaming {
		emit = nil
	}
	result, err := s.submit(ctx, tx, req, emit)
	return result, streaming, err
}

func validationFingerprint(modelID, skillID string) string {
	selection, _ := json.Marshal([]string{"operator-model-validation", modelID, skillID})
	digest := sha256.Sum256(selection)
	return hex.EncodeToString(digest[:])
}

func validationBody(contract models.ValidationContract) (json.RawMessage, error) {
	if contract.Capability == "text" {
		if contract.MaxOutputTokens == 0 && !contract.UnlimitedTextOutput {
			return nil, models.ErrReviewUnavailable
		}
		limit := uint64(32)
		if contract.MaxOutputTokens != 0 {
			limit = min(limit, contract.MaxOutputTokens)
		}
		return json.Marshal(map[string]any{
			"stream": true, "max_tokens": limit,
			"messages": []map[string]string{{"role": "user", "content": "请用一句话描述一颗虚构的蓝色小行星。"}},
		})
	}
	body := make(map[string]any, len(contract.Parameters)+2)
	for name, spec := range contract.Parameters {
		switch name {
		case "model", "prompt", "image":
			return nil, models.ErrReviewUnavailable
		case "duration", "seconds":
			if contract.Capability == "video_generation" {
				return nil, models.ErrReviewUnavailable
			}
		}
		if contract.Capability == "video_generation" && name == "count" {
			seconds, ok := videoduration.TestSecondsForRange(spec.Minimum, spec.Maximum)
			if len(spec.Numbers) > 0 {
				seconds, ok = spec.Numbers[0], spec.AcceptsNumber(spec.Numbers[0])
			} else if spec.Step != 0 && (!ok || !spec.AcceptsNumber(seconds)) {
				seconds, ok = spec.Minimum, spec.AcceptsNumber(spec.Minimum)
			}
			if !ok {
				return nil, models.ErrReviewUnavailable
			}
			body[name] = seconds
		} else if spec.Maximum > 0 {
			body[name] = max(1, spec.Minimum)
		} else if len(spec.Values) > 0 {
			body[name] = spec.Values[0]
		} else {
			return nil, models.ErrReviewUnavailable
		}
	}
	switch contract.Capability {
	case "image_generation":
		body["prompt"] = "生成一张浅色背景中间有一个蓝色正方形的简洁图片。"
	case "image_edit":
		body["prompt"] = "保留浅色背景，把参考图中的蓝色正方形改成绿色。"
		body["image"] = base64.StdEncoding.EncodeToString(validationReference)
	case "video_generation":
		body["prompt"] = "浅色背景上的蓝色正方形缓慢旋转，保持固定镜头和简洁画面。"
		if _, ok := contract.Parameters["count"]; !ok {
			body["count"] = videoduration.TestSeconds
		}
		if contract.VideoReferenceImage {
			body["image"] = base64.StdEncoding.EncodeToString(validationReference)
		}
	default:
		return nil, models.ErrReviewUnavailable
	}
	return json.Marshal(body)
}
