package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"ai-drama-studio-server/internal/payments"
	"ai-drama-studio-server/internal/payments/storage"
	"ai-drama-studio-server/internal/payments/wechat"
	"github.com/jackc/pgx/v5/pgxpool"
)

func loadPayments(ctx context.Context, pool *pgxpool.Pool, env func(string) string) (*payments.Service, error) {
	switch env("APP_WECHAT_PAY_ENABLED") {
	case "", "0":
		return nil, nil
	case "1":
	default:
		return nil, errors.New("APP_WECHAT_PAY_ENABLED must be 0 or 1")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var ready bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.schema_migrations WHERE version=92)`).Scan(&ready); err != nil || !ready {
		return nil, errors.New("payment migration 92 is required")
	}
	merchantKey, err := os.ReadFile(env("WECHAT_PAY_MERCHANT_PRIVATE_KEY_FILE"))
	if err != nil {
		return nil, errors.New("cannot read WECHAT_PAY_MERCHANT_PRIVATE_KEY_FILE")
	}
	platformKeys := map[string]string{}
	for _, entry := range strings.Split(env("WECHAT_PAY_PLATFORM_KEYS"), ",") {
		serial, path, ok := strings.Cut(strings.TrimSpace(entry), "=")
		if !ok || serial == "" || path == "" || platformKeys[serial] != "" {
			return nil, errors.New("WECHAT_PAY_PLATFORM_KEYS must list unique key-id=PEM-file pairs")
		}
		pem, err := os.ReadFile(path)
		if err != nil {
			return nil, errors.New("cannot read a WECHAT_PAY_PLATFORM_KEYS PEM file")
		}
		platformKeys[serial] = string(pem)
	}
	cfg := wechat.Config{
		AppID: env("WECHAT_PAY_APP_ID"), MerchantID: env("WECHAT_PAY_MERCHANT_ID"), MerchantSerial: env("WECHAT_PAY_MERCHANT_SERIAL"),
		MerchantPrivateKeyPEM: string(merchantKey), APIv3Key: env("WECHAT_PAY_API_V3_KEY"), PlatformKeys: platformKeys,
		PlatformSerial: env("WECHAT_PAY_PLATFORM_SERIAL"), PayNotifyURL: env("WECHAT_PAY_NOTIFY_URL"), RefundNotifyURL: env("WECHAT_PAY_NOTIFY_URL"),
	}
	client, err := wechat.New(cfg)
	if err != nil {
		return nil, err
	}
	return payments.New(storage.New(pool), client, cfg.AppID, cfg.MerchantID), nil
}
