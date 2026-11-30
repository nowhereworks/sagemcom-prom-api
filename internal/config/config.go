package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	Username, Password, RouterURL, ListenAddress, LogLevel string
	PollInterval, PollTimeout                              time.Duration
}

func Load() (Config, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("load .env: %w", err)
	}
	get := func(key, fallback string) string {
		if value := os.Getenv(key); value != "" {
			return value
		}
		return fallback
	}
	c := Config{Username: os.Getenv("USERNAME"), Password: os.Getenv("PASSWORD"),
		RouterURL:     get("ROUTER_URL", "http://192.168.254.1"),
		ListenAddress: get("LISTEN_ADDRESS", "127.0.0.1:9780"), LogLevel: get("LOG_LEVEL", "info")}
	if c.Username == "" || c.Password == "" {
		return c, errors.New("USERNAME and PASSWORD are required")
	}
	u, err := url.Parse(c.RouterURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return c, errors.New("ROUTER_URL must be an HTTP(S) origin without credentials, path, query, or fragment")
	}
	c.RouterURL = strings.TrimRight(c.RouterURL, "/")
	if c.PollInterval, err = time.ParseDuration(get("POLL_INTERVAL", "60s")); err != nil || c.PollInterval <= 0 {
		return c, errors.New("invalid POLL_INTERVAL")
	}
	if c.PollTimeout, err = time.ParseDuration(get("POLL_TIMEOUT", "15s")); err != nil || c.PollTimeout <= 0 {
		return c, errors.New("invalid POLL_TIMEOUT")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return c, errors.New("invalid LOG_LEVEL")
	}
	return c, nil
}
