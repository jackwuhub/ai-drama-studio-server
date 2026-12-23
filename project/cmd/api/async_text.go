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
const (
	maxSharedTextRequestsPerMinute = 12_000
	maxSharedTextRequestsPerSecond = 1_000 // The quota store supports spacing down to 1 ms.
)

func parseSharedTextQuota(raw string) (func(string, string) (string, time.Duration), error) {
	byCredential := map[string]string{}
	limits := map[string]int{}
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
		var scope string
		if err != nil || len(fields) != 2 || json.Unmarshal(fields["scope"], &scope) != nil || scope == "" || len(scope) > 128 {
			return nil, invalid
		}
		for _, r := range scope {
			if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._:-", r) {
				return nil, invalid
			}
		}
		// With exactly two fields, the non-scope field must be one rate key.
		var rate int
		field, maxRate, multiplier := fields["per_minute"], maxSharedTextRequestsPerMinute, 1
		if seconds := fields["per_second"]; seconds != nil {
			field, maxRate, multiplier = seconds, maxSharedTextRequestsPerSecond, 60
		}
		if json.Unmarshal(field, &rate) != nil || rate < 1 || rate > maxRate {
			return nil, invalid
		}
		perMinute := rate * multiplier
		if old := limits[scope]; old != 0 && old != perMinute {
			return nil, invalid
		}
		limits[scope] = perMinute
		byCredential[credential] = scope
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') || dec.Decode(new(any)) != io.EOF || len(byCredential) == 0 {
		return nil, invalid
	}
	return func(credential, _ string) (string, time.Duration) {
		scope := byCredential[credential]
		if scope == "" {
			return "", 0
		}
		n := int64(limits[scope])
		return scope, time.Duration((int64(time.Minute) + n - 1) / n)
	}, nil
}
