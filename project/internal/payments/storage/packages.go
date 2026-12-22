package storage

import (
	"context"
	"strings"
	"unicode/utf8"
)

const packageCols = `id::text,name,points,base_price_fen,markup_bps,enabled,sort`

func scanPackage(row interface{ Scan(...any) error }) (Package, error) {
	var p Package
	err := row.Scan(&p.ID, &p.Name, &p.Points, &p.BasePriceFen, &p.MarkupBps, &p.Enabled, &p.Sort)
	if err != nil {
		return Package{}, dbError(err)
	}
	p.PriceFen = priceFen(p.BasePriceFen, p.MarkupBps)
	return p, nil
}

func (r *Repository) ListPackages(ctx context.Context, enabledOnly bool) ([]Package, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+packageCols+` FROM public.payment_packages WHERE deleted_at IS NULL AND (NOT $1 OR enabled) ORDER BY sort,id`, enabledOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Package, 0)
	for rows.Next() {
		p, err := scanPackage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *Repository) GetPackage(ctx context.Context, id string) (Package, error) {
	if !uuid(id) {
		return Package{}, ErrInvalid
	}
	return scanPackage(r.pool.QueryRow(ctx, `SELECT `+packageCols+` FROM public.payment_packages WHERE id=$1 AND deleted_at IS NULL`, id))
}

func (r *Repository) SavePackage(ctx context.Context, id string, in PackageInput) (Package, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || !utf8.ValidString(in.Name) || strings.ContainsRune(in.Name, 0) || utf8.RuneCountInString(in.Name) > 120 ||
		in.Points <= 0 || in.Points > maxPoints || in.BasePriceFen <= 0 || in.BasePriceFen > maxFen ||
		in.MarkupBps < 0 || in.MarkupBps > maxFen || priceFen(in.BasePriceFen, in.MarkupBps) > maxFen || in.Sort < 0 || in.Sort > maxFen ||
		(id != "" && !uuid(id)) {
		return Package{}, ErrInvalid
	}
	args := []any{in.Name, in.Points, in.BasePriceFen, in.MarkupBps, in.Enabled, in.Sort}
	if id == "" {
		return scanPackage(r.pool.QueryRow(ctx, `INSERT INTO public.payment_packages(name,points,base_price_fen,markup_bps,enabled,sort)
		VALUES($1,$2,$3,$4,$5,$6) RETURNING `+packageCols, args...))
	}
	return scanPackage(r.pool.QueryRow(ctx, `UPDATE public.payment_packages SET name=$1,points=$2,base_price_fen=$3,markup_bps=$4,enabled=$5,sort=$6
	WHERE id=$7 AND deleted_at IS NULL RETURNING `+packageCols, append(args, id)...))
}

// DeletePackage hides the package from both catalogs without breaking existing orders.
func (r *Repository) DeletePackage(ctx context.Context, id string) error {
	if !uuid(id) {
		return ErrInvalid
	}
	tag, err := r.pool.Exec(ctx, `UPDATE public.payment_packages SET enabled=false,deleted_at=COALESCE(deleted_at,clock_timestamp()) WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
