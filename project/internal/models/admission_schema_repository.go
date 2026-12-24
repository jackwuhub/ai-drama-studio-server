package models

import (
	"context"
	"time"
)

// AdmissionSchema captures the installed capabilities for one admission.
// Read them together to avoid repeated database round trips while holding
// the user lock. Do not cache negative results across migrations.
type AdmissionSchema struct {
	Quotes, Activation, Current bool
}

const admissionSchemaQuery = `SELECT
    to_regclass('public.quote_usage_evidence') IS NOT NULL
      AND to_regclass('public.model_publication_reviews') IS NOT NULL
      AND (SELECT count(*) FROM public.schema_migrations WHERE version IN (3,4))=2,
    to_regclass('public.model_activation_contracts') IS NOT NULL
      AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=18),
    to_regclass('public.model_current_configurations') IS NOT NULL
      AND (SELECT count(*) FROM public.schema_migrations WHERE version IN (66,67,68))=3`

func ReadAdmissionSchema(ctx context.Context, db quoteReader) (AdmissionSchema, error) {
	var schema AdmissionSchema
	if err := db.QueryRow(ctx, admissionSchemaQuery).Scan(&schema.Quotes, &schema.Activation, &schema.Current); err != nil {
		return AdmissionSchema{}, ErrCatalogStorage
	}
	if !schema.Quotes {
		return schema, ErrReviewUnavailable
	}
	return schema, nil
}

// ReadActivationForAdmission uses the capabilities read in the same transaction.
func ReadActivationForAdmission(ctx context.Context, db quoteReader, offeringID string, now time.Time, schema AdmissionSchema) (Activation, error) {
	return readActivationWithSchema(ctx, db, offeringID, now, true, &schema)
}
