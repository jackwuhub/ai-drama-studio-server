package config

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

type Config struct {
	HTTPAddr string
}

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
	return Config{HTTPAddr: addr}, nil
}
