package tempassets

import (
	"encoding/base64"
	"strconv"
	"time"
)

// FromEnv leaves hosting disabled if no hosting variables are configured.
// A public HTTPS origin is deployment configuration, never taken from Host headers.
func FromEnv(getenv func(string) string) (*Store, error) {
	dir, origin, secret := getenv("APP_TEMP_ASSET_DIR"), getenv("APP_TEMP_ASSET_ORIGIN"), getenv("APP_TEMP_ASSET_SECRET")
	if dir == "" && origin == "" && secret == "" {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(secret)
	if err != nil || len(key) != 32 {
		return nil, ErrUnavailable
	}
	cfg := Config{Dir: dir, PublicOrigin: origin, Secret: key}
	for name, target := range map[string]*time.Duration{"APP_TEMP_ASSET_TTL_SECONDS": &cfg.TTL, "APP_TEMP_ASSET_GRACE_SECONDS": &cfg.Grace} {
		if value := getenv(name); value != "" {
			n, e := strconv.ParseInt(value, 10, 64)
			if e != nil || n < 1 || n > 7*24*3600 {
				return nil, ErrUnavailable
			}
			*target = time.Duration(n) * time.Second
		}
	}
	for name, target := range map[string]*int64{"APP_TEMP_ASSET_MAX_FILE_MIB": &cfg.MaxFileBytes, "APP_TEMP_ASSET_MAX_USER_MIB": &cfg.MaxUserBytes, "APP_TEMP_ASSET_MAX_TOTAL_MIB": &cfg.MaxTotalBytes} {
		if value := getenv(name); value != "" {
			n, e := strconv.ParseInt(value, 10, 64)
			if e != nil || n < 1 || n > 1048576 {
				return nil, ErrUnavailable
			}
			*target = n << 20
		}
	}
	return New(cfg)
}
