package activation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ai-drama-studio-server/internal/businesstime"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

const MaxCodeBatch = 1000

type PointCode struct {
	ID               string     `json:"id"`
	Code             string     `json:"code"`
	Points           string     `json:"points"`
	Duration         Duration   `json:"duration"`
	Status           string     `json:"status"`
	CreatedAt        time.Time  `json:"created_at"`
	ExpiresAt        time.Time  `json:"expires_at"`
	RedeemedUserID   *string    `json:"redeemed_user_id"`
	RedeemedUsername *string    `json:"redeemed_username"`
	RedeemedAt       *time.Time `json:"redeemed_at"`
}

func (s *Service) CreateBatch(ctx context.Context, operator string, duration Duration, count int, key string) ([]Code, error) {
	if !s.Available() || !validDuration(duration) || count < 1 || count > MaxCodeBatch || !validIdempotencyKey(key) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err = requireOperator(ctx, tx, operator); err != nil {
		return nil, err
	}
	operation := "activation.code.batch"
	if err = registerCreation(ctx, tx, operator, operation, key, requestFingerprint(fmt.Sprint(count), duration)); err != nil {
		return nil, err
	}
	codes := make([]Code, 0, count)
	for i := 0; i < count; i++ {
		code, e := s.insertCode(ctx, tx, operator, "", duration)
		if e != nil {
			return nil, e
		}
		codes = append(codes, code)
	}
	if err = finishCreation(ctx, tx, operator, operation, key, codes[0].ID); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCommitUnknown, err)
	}
	return codes, nil
}

func (s *Service) CreatePointCodes(ctx context.Context, operator, amount string, duration Duration, count int, key string) ([]PointCode, error) {
	points, err := wallet.ParseAmount(amount)
	if !s.Available() || s.keys == nil || err != nil || points.Sign() <= 0 || !validDuration(duration) || count < 1 || count > MaxCodeBatch || !validIdempotencyKey(key) {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err = requireOperator(ctx, tx, operator); err != nil {
		return nil, err
	}
	operation := "wallet.point_code.create"
	if err = registerCreation(ctx, tx, operator, operation, key, requestFingerprint(points.String()+":"+fmt.Sprint(count), duration)); err != nil {
		return nil, err
	}
	repo := writeRepository{tx: tx}
	now, err := repo.clock(ctx)
	if err != nil {
		return nil, err
	}
	expiry, err := End(now, duration)
	if err != nil {
		return nil, err
	}
	result := make([]PointCode, 0, count)
	for i := 0; i < count; i++ {
		id, e := newID()
		if e != nil {
			return nil, e
		}
		inserted := false
		for attempt := 0; attempt < 8; attempt++ {
			plain, e := generateShortCode()
			if e != nil {
				return nil, e
			}
			digest := keyedDigest(s.keys.lookup[:], "points:"+plain)
			sealed, e := s.keys.seal(id, plain)
			if e != nil {
				return nil, e
			}
			ok, e := repo.insertPointCode(ctx, id, digest[:], sealed, points.String(), duration, operator, now, expiry)
			if e != nil {
				return nil, e
			}
			if ok {
				result = append(result, PointCode{ID: id, Code: "P-" + plain, Points: points.String(), Duration: duration, Status: "unused", CreatedAt: now, ExpiresAt: expiry})
				inserted = true
				break
			}
		}
		if !inserted {
			return nil, errors.New("point code allocation exhausted retries")
		}
	}
	affected, err := repo.finishPointCreation(ctx, operator, operation, key, result[0].ID)
	if err != nil {
		return nil, err
	}
	if affected != 1 {
		return nil, ErrIdempotencyConflict
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCommitUnknown, err)
	}
	return result, nil
}

func (s *Service) RedeemPoints(ctx context.Context, user, plain string) (string, error) {
	if !s.Available() || s.keys == nil || !strings.HasPrefix(strings.ToUpper(plain), "P-") {
		return "", ErrUnavailable
	}
	canonical, ok := canonicalShortCode(plain[2:])
	if !ok || len(canonical) != shortCodeSize {
		return "", ErrUnavailable
	}
	hash := keyedDigest(s.keys.lookup[:], "points:"+canonical)
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err = lockUser(ctx, tx, user); err != nil {
		return "", err
	}
	var id, amount string
	var used *time.Time
	var expiry time.Time
	repo := writeRepository{tx: tx}
	id, amount, used, expiry, err = repo.lockPointCode(ctx, hash[:])
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrUnavailable
	}
	if err != nil {
		return "", err
	}
	now, err := repo.clock(ctx)
	if err != nil {
		return "", err
	}
	if used != nil || !now.Before(expiry) {
		return "", ErrUnavailable
	}
	available, reserved, err := repo.pointWallet(ctx, user)
	if err != nil {
		return "", err
	}
	before, err := wallet.ParseAmount(available)
	if err != nil {
		return "", err
	}
	points, err := wallet.ParseAmount(amount)
	if err != nil {
		return "", err
	}
	after, err := before.Add(points)
	if err != nil {
		return "", err
	}
	rechargeID, err := newID()
	if err != nil {
		return "", err
	}
	ledgerID, err := newID()
	if err != nil {
		return "", err
	}
	if err = repo.creditPointCode(ctx, rechargeID, ledgerID, id, user, points.String(), after.String(), reserved, now); err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("%w: %v", ErrCommitUnknown, err)
	}
	return points.String(), nil
}

func (s *Service) VisitPointCodes(ctx context.Context, operator, status string, limit int, created *time.Time, id string, emit func(PointCode) error) error {
	if !s.Available() || s.keys == nil || !canonicalUUID(operator) || (status != "all" && status != "unused" && status != "redeemed") || limit < 1 {
		return ErrInvalid
	}
	if err := s.activeOperator(ctx, operator); err != nil {
		return err
	}
	return (readRepository{q: s.db}).visitPointCodes(ctx, status, created, id, limit, func(row pointCodeRow) error {
		c := row.PointCode
		plain, e := s.keys.open(c.ID, row.sealed)
		if e != nil {
			return e
		}
		c.Code = "P-" + plain
		c.Status = "unused"
		if !time.Now().Before(c.ExpiresAt) {
			c.Status = "expired"
		}
		if c.RedeemedAt != nil {
			c.Status = "redeemed"
		}
		return emit(c)
	})
}

func (s *Service) PointCodesPage(ctx context.Context, operator, cursor string, limit int) (CursorPage[PointCode], error) {
	const kind = "operator_codes"
	if !validCursorRequest(s, []string{operator}, limit) {
		return CursorPage[PointCode]{}, ErrInvalid
	}
	c, err := decodeCursor(cursor, kind, operator, "points")
	if err != nil {
		return CursorPage[PointCode]{}, err
	}
	var created *time.Time
	if c.ID != "" {
		t, e := time.Parse(time.RFC3339Nano, c.Time)
		if e != nil {
			return CursorPage[PointCode]{}, ErrInvalid
		}
		created = &t
	}
	page := CursorPage[PointCode]{Items: []PointCode{}}
	err = s.VisitPointCodes(ctx, operator, "all", limit+1, created, c.ID, func(p PointCode) error { page.Items = append(page.Items, p); return nil })
	if err != nil {
		return page, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = encodeCursor(pageCursor{Version: 1, Kind: kind, Scope: cursorScope(kind, operator, "points"), Time: last.CreatedAt.UTC().Format(time.RFC3339Nano), ID: last.ID})
	}
	return page, nil
}

func (s *Service) ExportPointCodes(ctx context.Context, operator, status string) ([]byte, error) {
	return buildSheet("积分兑换码", []string{"兑换码", "积分", "有效期", "状态", "创建时间", "兑换人", "兑换时间", "到期时间"}, func(emit func([]string) error) error {
		return s.VisitPointCodes(ctx, operator, status, maxExcelDataRows+1, nil, "", func(c PointCode) error {
			user, used := "—", "—"
			if c.RedeemedUsername != nil {
				user = *c.RedeemedUsername
			}
			if c.RedeemedAt != nil {
				used = businesstime.Format(*c.RedeemedAt)
			}
			return emit([]string{c.Code, c.Points, durationText(c.Duration), map[string]string{"unused": "未兑换", "redeemed": "已兑换", "expired": "已过期"}[c.Status], businesstime.Format(c.CreatedAt), user, used, businesstime.Format(c.ExpiresAt)})
		})
	})
}

func durationText(d Duration) string {
	return map[Duration]string{OneDay: "1 天", SevenDays: "7 天", OneMonth: "1 个月", OneYear: "1 年"}[d]
}

func (s *Service) OperatorPointCode(ctx context.Context, operator, id string) (string, error) {
	if !s.Available() || s.keys == nil || !canonicalUUID(operator) || !canonicalUUID(id) {
		return "", ErrInvalid
	}
	if err := s.activeOperator(ctx, operator); err != nil {
		return "", err
	}
	sealed, err := (pointCodeLookup{q: s.db}).ciphertext(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrUnavailable
	}
	if err != nil {
		return "", err
	}
	plain, err := s.keys.open(id, sealed)
	if err != nil {
		return "", err
	}
	return "P-" + plain, nil
}
