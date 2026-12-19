package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"regexp"
	"time"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/aicosttest"
	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

var draftAttemptKey = regexp.MustCompile(`^[A-Za-z0-9_-]{16,100}$`)

type DraftImageProbe struct {
	DB    *pgxpool.Pool
	Media interface {
		CreateImage(context.Context, json.RawMessage) (aicost.ImageResult, error)
	}
	Ledger interface {
		ReconcileUsage(context.Context, string, string) (aicosttest.UsageSummary, error)
	}
	Enabled bool
}

type draftProbeReceipt struct {
	Status    string `json:"status"`
	TestID    string `json:"test_id,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

type draftProbeExisting struct {
	Key            string            `json:"key"`
	PriceVersionID string            `json:"price_version_id"`
	Receipt        draftProbeReceipt `json:"receipt"`
}

func registerDraftImageProbe(group *gin.RouterGroup, store models.ReviewPreflightStore, probe *DraftImageProbe) {
	const path = "/offerings/:id/draft-probe"
	group.GET(path, func(c *gin.Context) {
		id := c.Param("id")
		if !requiredID(c, id) {
			return
		}
		if key := c.Query("attempt_key"); key != "" {
			if !draftAttemptKey.MatchString(key) {
				modelReviewError(c, models.ErrCatalogInput)
				return
			}
			if probe == nil || probe.DB == nil {
				modelReviewError(c, models.ErrCatalogNotFound)
				return
			}
			receipt, err := probe.lookup(c.Request.Context(), id, key)
			if err != nil {
				modelReviewError(c, err)
				return
			}
			c.JSON(http.StatusOK, receipt)
			return
		}
		plan, err := store.LoadDraftImagePilot(c.Request.Context(), OperatorID(c), id)
		if err != nil {
			modelReviewError(c, err)
			return
		}
		amount, err := plan.Pricing.CalculateUSD(pricing.Usage{Requests: 1})
		if err != nil {
			modelReviewError(c, models.ErrReviewConflict)
			return
		}
		existing, err := probe.existingAttempt(c.Request.Context(), id, plan.PriceVersionID)
		if err != nil {
			modelReviewError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"enabled": probe.enabled() && existing == nil, "existing_attempt": existing, "offering_id": plan.OfferingID, "model_id": plan.UpstreamModelID, "snapshot_id": plan.SourceSnapshotID, "price_version_id": plan.PriceVersionID, "group": plan.Group, "estimated_usd": amount.FloatString(6), "prompt": plan.Settings.Prompt})
	})
	group.POST(path, func(c *gin.Context) {
		id, key := c.Param("id"), c.GetHeader("Idempotency-Key")
		var in struct {
			Version string `json:"price_version_id"`
			Confirm bool   `json:"confirm"`
		}
		if !requiredID(c, id) || !decodeModelReview(c, &in) {
			return
		}
		if !in.Confirm || !draftAttemptKey.MatchString(key) {
			modelReviewError(c, models.ErrCatalogInput)
			return
		}
		if !requiredID(c, in.Version) {
			return
		}
		if !probe.enabled() {
			authError(c, http.StatusServiceUnavailable, "DRAFT_PROBE_DISABLED", "上架前付费实测尚未启用")
			return
		}
		ctx := c.Request.Context()
		prior, err := probe.lookup(ctx, id, key)
		if err == nil {
			c.JSON(http.StatusOK, prior)
			return
		}
		if !errors.Is(err, models.ErrCatalogNotFound) {
			modelReviewError(c, err)
			return
		}
		operator := OperatorID(c)
		plan, err := store.LoadDraftImagePilot(ctx, operator, id)
		if err != nil {
			modelReviewError(c, err)
			return
		}
		if plan.PriceVersionID != in.Version {
			modelReviewError(c, models.ErrReviewConflict)
			return
		}
		// Commit a durable reservation before calling upstream. Any ambiguous write
		// or pre-existing attempt aborts the POST. Never replay an upstream submission.
		reserved, err := probe.reserve(ctx, id, in.Version, operator, key)
		if err != nil {
			modelReviewError(c, models.ErrCatalogStorage)
			return
		}
		if !reserved {
			receipt, e := probe.lookup(ctx, id, key)
			if e == nil {
				c.JSON(http.StatusOK, receipt)
				return
			}
			modelReviewError(c, models.ErrReviewConflict)
			return
		}
		work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 80*time.Second)
		defer cancel()
		receipt := probe.run(work, store, operator, key, plan)
		if receipt.Status == "verified" {
			c.JSON(http.StatusOK, receipt)
			return
		}
		save, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		if err := probe.finish(save, id, key, receipt); err != nil {
			modelReviewError(c, models.ErrCatalogStorage)
			return
		}
		c.JSON(http.StatusOK, receipt)
	})
}

func (p *DraftImageProbe) enabled() bool {
	return p != nil && p.Enabled && p.DB != nil && p.Media != nil && p.Ledger != nil
}

func (p *DraftImageProbe) run(ctx context.Context, store models.ReviewPreflightStore, operator, key string, plan models.DraftImagePilotPlan) draftProbeReceipt {
	settings := plan.Settings
	body, _ := json.Marshal(map[string]any{"model": plan.UpstreamModelID, "prompt": settings.Prompt, "n": settings.N, "size": settings.Size, "quality": settings.Quality, "output_format": settings.OutputFormat, "moderation": settings.Moderation})
	// Recheck before the irreversible call. A concurrent later edit is also
	// rejected by the transactional evidence import rather than approving it.
	current, err := store.LoadDraftImagePilot(ctx, operator, plan.OfferingID)
	if err != nil || current.ConfigurationDigest() != plan.ConfigurationDigest() {
		return draftProbeReceipt{Status: "failed"}
	}
	result, err := p.Media.CreateImage(ctx, body)
	receipt := draftProbeReceipt{Status: "unknown", RequestID: result.RequestID}
	if result.RequestID != "" {
		// Preserve the upstream correlation ID before validating the result or
		// waiting for logs. A restart during either cannot hide a possible charge.
		record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		saved := p.noteRequest(record, plan.OfferingID, key, result.RequestID)
		cancel()
		if saved != nil {
			return receipt
		}
	}
	if err != nil || result.RequestID == "" {
		return receipt
	}
	receipt.Status = "needs_review"
	mime, err := media.ValidateImage(result.ImageBytes())
	if err != nil || (mime != "image/png" && mime != "image/jpeg") {
		return receipt
	}
	expected, err := plan.Pricing.CalculateUSD(pricing.Usage{Requests: 1})
	if err != nil {
		return receipt
	}
	var usage aicosttest.UsageSummary
	for attempt := 0; attempt < 3; attempt++ {
		usage, err = p.Ledger.ReconcileUsage(ctx, result.RequestID, plan.UpstreamModelID)
		if err == nil {
			break
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return receipt
			case <-time.After(time.Second):
			}
		}
	}
	if err != nil || !matchesDraftProbeUsage(usage, expected, plan.QuotaPerUSD) {
		return receipt
	}
	proof := models.DraftImagePilotProof{RequestID: result.RequestID, AttemptKey: key, TestedAt: time.Now().UTC(), LedgerVerified: true, ResultVerified: true}
	evidence, err := store.ImportDraftImagePilot(ctx, operator, plan, proof)
	if err != nil {
		return receipt
	}
	receipt.Status, receipt.TestID = "verified", evidence.TestID
	return receipt
}

func matchesDraftProbeUsage(usage aicosttest.UsageSummary, expected *big.Rat, quota uint64) bool {
	return expected != nil && usage.QuotaPerUSD != nil && quota > 0 && usage.QuotaPerUSD.Cmp(new(big.Int).SetUint64(quota)) == 0 &&
		usage.USD != nil && usage.ConsumeUSD != nil && usage.RefundUSD != nil && usage.RefundUSD.Sign() == 0 &&
		usage.USD.Cmp(expected) == 0 && usage.ConsumeUSD.Cmp(expected) == 0
}
