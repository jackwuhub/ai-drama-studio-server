package config

import (
	"fmt"
	"math/big"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	HTTPAddr              string
	DatabaseURL           string
	DatabaseMaxConns      int32
	DatabaseMinConns      int32
	DatabaseTimeout       time.Duration
	DatabaseTLSMode       string
	AICostPriceMultiplier string
	AICostPointsPerUSD    string
	AICostCNYPerUSD       string
	AICostQuotaPerUSD     uint64
}

var aicostMultiplierFormat = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// Load validates process configuration without logging environment values.
func Load(getenv func(string) string) (Config, error) {
	addr := strings.TrimSpace(getenv("HTTP_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return Config{}, fmt.Errorf("HTTP_ADDR: expected host:port: %w", err)
	}
	parsedPort, err := strconv.Atoi(port)
	if err != nil || parsedPort < 1 || parsedPort > 65535 {
		return Config{}, fmt.Errorf("HTTP_ADDR: port must be between 1 and 65535")
	}
	maxConns, err := int32Setting(getenv, "DB_MAX_CONNS", 20, 1, 200)
	if err != nil {
		return Config{}, err
	}
	minConns, err := int32Setting(getenv, "DB_MIN_CONNS", 2, 0, 100)
	if err != nil {
		return Config{}, err
	}
	if minConns > maxConns {
		return Config{}, fmt.Errorf("DB_MIN_CONNS cannot exceed DB_MAX_CONNS")
	}
	timeoutSeconds, err := intSetting(getenv, "DB_CONNECT_TIMEOUT_SECONDS", 5, 1, 60)
	if err != nil {
		return Config{}, err
	}
	tlsMode := strings.TrimSpace(getenv("DB_TLS_MODE"))
	if tlsMode == "" {
		tlsMode = "verify-full"
	}
	switch tlsMode {
	case "disable", "require", "verify-ca", "verify-full":
	default:
		return Config{}, fmt.Errorf("DB_TLS_MODE must be disable, require, verify-ca, or verify-full")
	}
	if tlsMode == "require" && strings.EqualFold(getenv("APP_ENV"), "production") {
		return Config{}, fmt.Errorf("DB_TLS_MODE=require is unsupported in production")
	}
	databaseURL, err := databaseConnectionURL(getenv, tlsMode)
	if err != nil {
		return Config{}, err
	}

	multiplier := strings.TrimSpace(getenv("AICOST_PRICE_MULTIPLIER"))
	if multiplier == "" {
		multiplier = "1"
	}
	if len(multiplier) > 32 || !aicostMultiplierFormat.MatchString(multiplier) {
		return Config{}, fmt.Errorf("AICOST_PRICE_MULTIPLIER must be a decimal at least 1")
	}
	rate, _ := new(big.Rat).SetString(multiplier)
	if rate.Cmp(big.NewRat(1, 1)) < 0 {
		return Config{}, fmt.Errorf("AICOST_PRICE_MULTIPLIER must be a decimal at least 1")
	}

	// AiCost's displayed USD is a legacy label for RMB amounts. Do not let
	// old FX environment settings inflate a newly published price version.
	const pointsPerUSD, cnyPerUSD = "1", "1"
	quotaPerUSD, err := intSetting(getenv, "AICOST_QUOTA_PER_USD", 500000, 1, 1_000_000_000)
	if err != nil {
		return Config{}, err
	}

	return Config{
		HTTPAddr: addr, DatabaseURL: databaseURL, DatabaseMaxConns: maxConns,
		DatabaseMinConns: minConns, DatabaseTimeout: time.Duration(timeoutSeconds) * time.Second,
		DatabaseTLSMode: tlsMode, AICostPriceMultiplier: multiplier, AICostPointsPerUSD: pointsPerUSD,
		AICostCNYPerUSD: cnyPerUSD, AICostQuotaPerUSD: uint64(quotaPerUSD),
	}, nil
}

// databaseConnectionURL builds the DSN without relying on shell interpolation.
// DATABASE_URL remains available for existing installations and CLI overrides.
func databaseConnectionURL(getenv func(string) string, tlsMode string) (string, error) {
	if legacy := strings.TrimSpace(getenv("DATABASE_URL")); legacy != "" {
		u, err := url.Parse(legacy)
		if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" || u.User == nil || u.User.Username() == "" {
			return "", fmt.Errorf("DATABASE_URL must be a valid postgres URL with host and username")
		}
		if u.Path == "" || u.Path == "/" {
			return "", fmt.Errorf("DATABASE_URL must include a database name")
		}
		if pass, ok := u.User.Password(); !ok || pass == "" {
			return "", fmt.Errorf("DATABASE_URL must include a database password")
		}
		return legacy, nil
	}
	host := strings.TrimSpace(getenv("DB_HOST"))
	if host == "" || !databaseHostFormat.MatchString(host) && net.ParseIP(host) == nil {
		return "", fmt.Errorf("DB_HOST is required and must be a hostname or IP address (or supply legacy DATABASE_URL)")
	}
	port, err := intSetting(getenv, "DB_PORT", 5432, 1, 65535)
	if err != nil {
		return "", err
	}
	name, user, password := getenv("DB_NAME"), getenv("DB_USER"), getenv("DB_PASSWORD")
	for _, field := range []struct{ key, value string }{{"DB_NAME", name}, {"DB_USER", user}, {"DB_PASSWORD", password}} {
		if field.value == "" || strings.ContainsAny(field.value, "\x00\r\n") {
			return "", fmt.Errorf("%s is required and must be a single-line value", field.key)
		}
	}
	u := url.URL{Scheme: "postgres", User: url.UserPassword(user, password), Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: "/" + name, RawPath: "/" + url.PathEscape(name)}
	u.RawQuery = url.Values{"sslmode": {tlsMode}}.Encode()
	return u.String(), nil
}

var databaseHostFormat = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9.-]*[a-zA-Z0-9.])?$`)

func int32Setting(getenv func(string) string, name string, fallback, min, max int32) (int32, error) {
	value, err := intSetting(getenv, name, int(fallback), int(min), int(max))
	return int32(value), err
}

func intSetting(getenv func(string) string, name string, fallback, min, max int) (int, error) {
	value := strings.TrimSpace(getenv(name))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < min || parsed > max {
		return 0, fmt.Errorf("%s must be between %d and %d", name, min, max)
	}
	return parsed, nil
}
