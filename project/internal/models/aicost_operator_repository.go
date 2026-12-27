package models

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Match only the formal platform-owned AICost namespace. A legacy supplier
// receipt (including one using the same scope) isn't a stage-three model.
const operatorAICostReceipt = `o.channel_scope='` + AICostCatalogScope + `'
	AND r.source_scope=o.channel_scope AND r.catalog_version='platform-owned-v1' AND r.fetch_status='succeeded'`

func IsOperatorManagedAICostOffering(ctx context.Context, db quoteReader, offeringID string) (bool, error) {
	var owned bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.model_offerings o
		JOIN public.model_source_receipts r ON r.id=o.upstream_snapshot_id
		JOIN public.model_current_configurations cfg ON cfg.offering_id=o.id
		WHERE o.id=$1 AND cfg.specification->>'platform_owned'='true' AND `+operatorAICostReceipt+`)`, offeringID).Scan(&owned)
	return owned, err
}

func lockAICostOperatorOffering(ctx context.Context, tx pgx.Tx, offering string) error {
	var id string
	return tx.QueryRow(ctx, `SELECT o.id::text FROM public.model_offerings o
		JOIN public.model_source_receipts r ON r.id=o.upstream_snapshot_id
		WHERE o.id=$1 AND `+operatorAICostReceipt+` FOR UPDATE OF o`, offering).Scan(&id)
}

func (s CatalogStore) ListOperatorAICostOfferings(ctx context.Context, operator string, now time.Time) ([]OperatorOffering, error) {
	if now.IsZero() {
		return nil, ErrCatalogInput
	}
	r, err := s.operatorCatalogRepository(ctx, operator)
	if err != nil {
		return nil, err
	}
	rows, err := r.pool.Query(ctx, `SELECT o.id::text,o.upstream_snapshot_id::text,o.upstream_model_id,o.display_name,o.capability,o.status,
		COALESCE((SELECT n.call_name FROM public.model_public_call_names n WHERE n.offering_id=o.id AND n.is_primary),''),
		COALESCE(o.operator_public_description,''),o.published_at IS NOT NULL,
		c.revision,COALESCE(c.endpoint_type,''),c.execution_constraints,c.public_parameters,COALESCE(c.public_price_rule,''),
		COALESCE(`+currentUnitSQL+`,''),`+currentRuleSQL+`,`+currentReferenceSQL+`
		FROM public.model_offerings o JOIN public.model_source_receipts r ON r.id=o.upstream_snapshot_id
		JOIN public.model_current_configurations c ON c.offering_id=o.id `+currentConfigurationPriceJoin+`
		WHERE o.status<>'retired' AND c.specification->>'platform_owned'='true' AND `+operatorAICostReceipt+` ORDER BY o.id`)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (OperatorOffering, error) {
		var item OperatorOffering
		var cfg CurrentConfiguration
		err := row.Scan(&item.OfferingID, &item.SourceSnapshotID, &item.ModelID, &item.Name, &item.Capability, &item.Status, &item.CallName,
			&item.PublicDescription, &item.PreviouslyPublished, &cfg.Revision, &cfg.EndpointType, &cfg.ExecutionConstraints,
			&cfg.PublicParameters, &cfg.PublicPriceRule, &cfg.BillingUnit, &cfg.PricingRule, &cfg.UpstreamReference)
		if err != nil {
			return OperatorOffering{}, err
		}
		item.PublicID, item.CredentialScope = item.OfferingID, AICostCatalogScope
		item.CurrentConfigurationRevision, item.ConfigurationVersion, item.Version = cfg.Revision, cfg.Revision, int(cfg.Revision)
		item.Rule = cfg.PricingRule
		item.ReferencePriceRule = PlatformReferencePrice(cfg.UpstreamReference)
		item.MarkupPercent, _ = PlatformPriceMarkup(cfg.UpstreamReference)
		item.PriceReady = cfg.HasPublicationContract()
		item.CanPublish = item.PriceReady && (item.Status == "draft" || item.Status == "unpublished")
		item.ConnectivityStatus = "untested"
		if !item.PriceReady {
			item.PublicationIssue = "请先保存完整的模型配置和售价。"
		}
		return item, nil
	})
	if err != nil {
		return nil, ErrCatalogStorage
	}
	if items == nil {
		items = []OperatorOffering{}
	}
	// Use the same effective public projection as the user model directory.
	// A published operator record is not sufficient when runtime is disabled.
	if aicostRuntimeEnabled(ctx) {
		visible, err := NewPublicStore(r.pool).XiaoxiaoOnly().ListPublic(ctx, "", nil, now)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]*PublicModel, len(visible))
		for i := range visible {
			byID[visible[i].OfferingID] = &visible[i]
		}
		for i := range items {
			public := byID[items[i].OfferingID]
			if items[i].Status != "published" || public == nil {
				continue
			}
			items[i].Available = true
			items[i].API = public.API
			items[i].PublishedCapability = public
		}
	}
	return items, nil
}

func (s CatalogStore) SetOperatorAICostOfferingEnabled(ctx context.Context, operator, offering string, enabled bool) error {
	if !validCatalogUUID(offering) {
		return ErrCatalogInput
	}
	r, err := s.operatorCatalogRepository(ctx, operator)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockAICostOperatorOffering(ctx, tx, offering); err != nil {
			return err
		}
		owned, err := IsOperatorManagedAICostOffering(ctx, tx, offering)
		if err != nil {
			return err
		}
		if !owned {
			return ErrCatalogNotFound
		}
		return setOfferingEnabledTx(ctx, tx, operator, offering, enabled, nil)
	})
	return xiaoxiaoCatalogOperationError(err)
}

func (s CatalogStore) RemoveOperatorAICostDraft(ctx context.Context, operator, offering string) error {
	if !validCatalogUUID(offering) {
		return ErrCatalogInput
	}
	r, err := s.operatorCatalogRepository(ctx, operator)
	if err != nil {
		return err
	}
	return r.removeDraftForScope(ctx, operator, offering, AICostCatalogScope)
}
