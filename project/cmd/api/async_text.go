package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5/pgxpool"
)

func loadAsyncText(ctx context.Context, pool *pgxpool.Pool, catalog models.PublicStore, getenv func(string) string) (*generation.AsyncTextOptions, bool, error) {
	accept := getenv("APP_ASYNC_TEXT_ACCEPT") == "1"
	dispatch := getenv("APP_ASYNC_TEXT_DISPATCH") == "1"
	read := getenv("APP_ASYNC_TEXT_READ") == "1"
	quotaConfig := getenv("APP_TEXT_SHARED_QUOTAS")
	if !accept && !dispatch && !read && quotaConfig == "" {
		return nil, false, nil
	}
	if accept && !dispatch {
		return nil, false, errors.New("async text intake requires active dispatch")
	}
	if (accept || dispatch) && (quotaConfig == "" || getenv("APP_TEXT_SHARED_QUOTA_READY") != "1") {
		return nil, false, errors.New("async text requires verified rollout of shared quotas")
	}
	interval, workers, err := asyncDispatchTuning(getenv)
	if err != nil {
		return nil, false, err
	}
	var ready bool
	if pool == nil {
		return nil, false, errors.New("async text storage unavailable")
	}
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT FROM public.schema_migrations WHERE version=102) AND to_regclass('public.async_text_queue') IS NOT NULL AND to_regclass('public.async_text_results') IS NOT NULL AND to_regclass('public.text_dispatch_quota') IS NOT NULL`).Scan(&ready); err != nil || !ready {
		return nil, false, errors.New("async text storage unavailable")
	}
	opts := &generation.AsyncTextOptions{Accepting: accept, Dispatching: dispatch, Resolve: catalog.ResolveAcceptedModel, Capacity: generation.AsyncQueueCapacity{Global: 10000, PerUser: 512}, DispatchInterval: interval, DispatchWorkers: workers}
	if accept || read || dispatch {
		secret, err := base64.StdEncoding.DecodeString(getenv("APP_ASYNC_TEXT_KEY"))
		if err != nil {
			return nil, false, errors.New("invalid async text storage key")
		}
		opts.Envelope, err = generation.NewAsyncTextEnvelope(secret)
		clear(secret)
		if err != nil {
			return nil, false, errors.New("invalid async text storage key")
		}
	}
	if quotaConfig != "" {
		quota, err := parseSharedTextQuota(quotaConfig)
		if err != nil {
			return nil, false, err
		}
		opts.Quota = quota
	}
	return opts, read, nil
}

func asyncDispatchTuning(getenv func(string) string) (time.Duration, int, error) {
	interval, workers := 100*time.Millisecond, 8
	invalid := errors.New("invalid async text dispatch tuning")
	if raw := getenv("APP_ASYNC_TEXT_DISPATCH_INTERVAL"); raw != "" {
		value, err := time.ParseDuration(raw)
		if err != nil {
			return 0, 0, invalid
		}
		interval = value
	}
	if raw := getenv("APP_ASYNC_TEXT_DISPATCH_WORKERS"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			return 0, 0, invalid
		}
		workers = value
	}
	if !generation.ValidAsyncDispatchTuning(interval, workers) {
		return 0, 0, invalid
	}
	return interval, workers, nil
}

// A rule covers the entire upstream credential scope, not one model name.
// Scope keys sharing the same real provider limit must name the same bucket.
const maxSharedTextRequestsPerMinute = 12_000 // 200 requests/second, paced at 5 ms.

func parseSharedTextQuota(raw string) (func(string, string) (string, time.Duration), error) {
	type bucket struct {
		Scope     string `json:"scope"`
		PerMinute int    `json:"per_minute"`
	}
	byCredential := map[string]bucket{}
	invalid := errors.New("invalid shared text quota configuration")
	if len(raw) > 16<<10 {
		return nil, invalid
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, invalid
	}
	for dec.More() {
		token, err := dec.Token()
		credential, ok := token.(string)
		_, duplicate := byCredential[credential]
		if err != nil || !ok || duplicate || credential == "" || credential != strings.TrimSpace(credential) || strings.ContainsAny(credential, "\r\n\x00") {
			return nil, invalid
		}
		var rawBucket json.RawMessage
		if dec.Decode(&rawBucket) != nil {
			return nil, invalid
		}
		fields, err := generation.DecodeRawMediaObject(rawBucket)
		var b bucket
		if err != nil || len(fields) != 2 || json.Unmarshal(fields["scope"], &b.Scope) != nil || json.Unmarshal(fields["per_minute"], &b.PerMinute) != nil {
			return nil, invalid
		}
		byCredential[credential] = b
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') || dec.Decode(new(any)) != io.EOF || len(byCredential) == 0 {
		return nil, invalid
	}
	limits := map[string]int{}
	for credential, b := range byCredential {
		if credential == "" || b.Scope == "" || len(b.Scope) > 128 || b.PerMinute < 1 || b.PerMinute > maxSharedTextRequestsPerMinute {
			return nil, invalid
		}
		for _, r := range b.Scope {
			if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._:-", r) {
				return nil, invalid
			}
		}
		if old := limits[b.Scope]; old != 0 && old != b.PerMinute {
			return nil, invalid
		}
		limits[b.Scope] = b.PerMinute
	}
	return func(credential, _ string) (string, time.Duration) {
		b := byCredential[credential]
		if b.PerMinute == 0 {
			return "", 0
		}
		n := int64(b.PerMinute)
		return b.Scope, time.Duration((int64(time.Minute) + n - 1) / n)
	}, nil
}
