package models

import (
	"context"
	"errors"
	"math/big"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type Markup struct {
	Percent    string `json:"markup_percent"`
	Multiplier string `json:"price_multiplier"`
}

type markupRepository interface {
	readMarkup(context.Context) (string, error)
	saveMarkup(context.Context, string, string) error
}

func (s CatalogStore) OperatorMarkup(ctx context.Context, operatorID string) (Markup, error) {
	if err := s.authorizeOperator(ctx, operatorID); err != nil {
		return Markup{}, err
	}
	return s.currentMarkup(ctx)
}

func (s CatalogStore) currentMarkup(ctx context.Context) (Markup, error) {
	if repo, ok := s.repository.(markupRepository); ok {
		percent, err := repo.readMarkup(ctx)
		if err == nil {
			factor := aicostMarkupFactor(percent)
			if factor == nil {
				return Markup{}, ErrCatalogStorage
			}
			return Markup{percent, aicostUSDDecimal(factor)}, nil
		}
		var pgErr *pgconn.PgError
		if !errors.Is(err, pgx.ErrNoRows) && !(errors.As(err, &pgErr) && pgErr.Code == "42P01") {
			return Markup{}, ErrCatalogStorage
		}
	}
	factor := aicostCatalogDecimal(s.priceMultiplier)
	if factor == nil {
		return Markup{"0", "1"}, nil
	}
	percent := new(big.Rat).Sub(factor, big.NewRat(1, 1))
	percent.Mul(percent, big.NewRat(100, 1))
	return Markup{aicostUSDDecimal(percent), s.priceMultiplier}, nil
}

func (s CatalogStore) SaveOperatorMarkup(ctx context.Context, operatorID, percent string) (Markup, error) {
	factor := aicostMarkupFactor(percent)
	if factor == nil {
		return Markup{}, ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operatorID); err != nil {
		return Markup{}, err
	}
	repo, ok := s.repository.(markupRepository)
	if !ok {
		return Markup{}, ErrCatalogStorage
	}
	percent = aicostUSDDecimal(aicostCatalogDecimal(percent))
	if err := repo.saveMarkup(ctx, operatorID, percent); err != nil {
		return Markup{}, ErrCatalogStorage
	}
	return Markup{percent, aicostUSDDecimal(factor)}, nil
}

func (r pgCatalogRepository) readMarkup(ctx context.Context) (string, error) {
	var percent string
	err := r.pool.QueryRow(ctx, `SELECT markup_percent::text FROM public.aicost_markup WHERE singleton`).Scan(&percent)
	return percent, err
}

func (r pgCatalogRepository) saveMarkup(ctx context.Context, operatorID, percent string) error {
	_, err := r.pool.Exec(ctx, `INSERT INTO public.aicost_markup(markup_percent,updated_by) VALUES ($1::text::numeric,$2)
		ON CONFLICT (singleton) DO UPDATE SET markup_percent=excluded.markup_percent,updated_by=excluded.updated_by,updated_at=clock_timestamp()`, percent, operatorID)
	return err
}
