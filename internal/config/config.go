// Package config loads and validates service configuration from environment variables and CLI flags.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

const (
	defaultListenAddr        = ":8080"
	defaultMetricsAddr       = ":9090"
	defaultMaxN              = 30
	defaultAdminMaxN         = 79
	defaultUserHeader        = "X-Forwarded-User"
	defaultGroupsHeader      = "X-Forwarded-Groups"
	defaultAdminRole         = "admin"
	defaultLogLevel          = slog.LevelInfo
	defaultLogFormat         = "json"
	defaultShutdownTimeout   = 10 * time.Second
	defaultReadHeaderTimeout = 5 * time.Second
	defaultReadTimeout       = 10 * time.Second
	defaultWriteTimeout      = 15 * time.Second
	defaultIdleTimeout       = 60 * time.Second
)

// Config holds all runtime settings for the Fibonacci service.
type Config struct {
	ListenAddr        string
	MetricsAddr       string
	DefaultMaxN       int
	AdminMaxN         int
	AuthDisabled      bool
	TrustedProxyCIDRs []netip.Prefix
	UserHeader        string
	GroupsHeader      string
	AdminRole         string
	LogLevel          slog.Level
	LogFormat         string
	ShutdownTimeout   time.Duration
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
}

// Defaults returns a Config populated with production-safe defaults.
func Defaults() Config {
	return Config{
		ListenAddr:        defaultListenAddr,
		MetricsAddr:       defaultMetricsAddr,
		DefaultMaxN:       defaultMaxN,
		AdminMaxN:         defaultAdminMaxN,
		AuthDisabled:      false,
		UserHeader:        defaultUserHeader,
		GroupsHeader:      defaultGroupsHeader,
		AdminRole:         defaultAdminRole,
		LogLevel:          defaultLogLevel,
		LogFormat:         defaultLogFormat,
		ShutdownTimeout:   defaultShutdownTimeout,
		ReadHeaderTimeout: defaultReadHeaderTimeout,
		ReadTimeout:       defaultReadTimeout,
		WriteTimeout:      defaultWriteTimeout,
		IdleTimeout:       defaultIdleTimeout,
	}
}

// Load parses configuration from environment variables (FIB_*) and CLI flags,
// with CLI flags taking precedence over environment variables.
func Load(args []string, getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}

	cfg := Defaults()
	if err := applyEnv(&cfg, getenv); err != nil {
		return Config{}, err
	}

	fs := flag.NewFlagSet("fibonacci", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	cidrsStr := formatPrefixes(cfg.TrustedProxyCIDRs)
	logLevelStr := strings.ToLower(cfg.LogLevel.String())

	fs.StringVar(&cfg.ListenAddr, "listen-addr", cfg.ListenAddr, "HTTP API listen address")
	fs.StringVar(&cfg.MetricsAddr, "metrics-addr", cfg.MetricsAddr, "Admin/metrics HTTP listen address")
	fs.IntVar(&cfg.DefaultMaxN, "default-max-n", cfg.DefaultMaxN, "Maximum n allowed for standard callers")
	fs.IntVar(&cfg.AdminMaxN, "admin-max-n", cfg.AdminMaxN, "Maximum n allowed for admin callers")
	// AuthDisabled is intentionally CLI-flag-only (not bound to an env var)
	// so it cannot be accidentally enabled in production via ConfigMaps or .env files.
	fs.BoolVar(&cfg.AuthDisabled, "auth-disabled", cfg.AuthDisabled, "Disable trusted-proxy auth (local dev only)")
	fs.StringVar(&cidrsStr, "trusted-proxy-cidrs", cidrsStr, "Comma-separated CIDRs of trusted reverse proxies")
	fs.StringVar(&cfg.UserHeader, "user-header", cfg.UserHeader, "HTTP header carrying authenticated user identity")
	fs.StringVar(&cfg.GroupsHeader, "groups-header", cfg.GroupsHeader, "HTTP header carrying comma-separated user roles/groups")
	fs.StringVar(&cfg.AdminRole, "admin-role", cfg.AdminRole, "Role/group name granting admin-max-n")
	fs.StringVar(&logLevelStr, "log-level", logLevelStr, "Log level (debug, info, warn, error)")
	fs.StringVar(&cfg.LogFormat, "log-format", cfg.LogFormat, "Log format (json, text)")
	fs.DurationVar(&cfg.ShutdownTimeout, "shutdown-timeout", cfg.ShutdownTimeout, "Graceful shutdown drain timeout")
	fs.DurationVar(&cfg.ReadHeaderTimeout, "read-header-timeout", cfg.ReadHeaderTimeout, "HTTP server ReadHeaderTimeout")
	fs.DurationVar(&cfg.ReadTimeout, "read-timeout", cfg.ReadTimeout, "HTTP server ReadTimeout")
	fs.DurationVar(&cfg.WriteTimeout, "write-timeout", cfg.WriteTimeout, "HTTP server WriteTimeout")
	fs.DurationVar(&cfg.IdleTimeout, "idle-timeout", cfg.IdleTimeout, "HTTP server IdleTimeout")

	if err := fs.Parse(args); err != nil {
		return Config{}, fmt.Errorf("parse flags: %w", err)
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected positional arguments: %v", fs.Args())
	}

	prefixes, err := parseCIDRList(cidrsStr)
	if err != nil {
		return Config{}, fmt.Errorf("invalid trusted-proxy-cidrs: %w", err)
	}
	cfg.TrustedProxyCIDRs = prefixes

	level, err := parseLogLevel(logLevelStr)
	if err != nil {
		return Config{}, fmt.Errorf("invalid log-level: %w", err)
	}
	cfg.LogLevel = level
	cfg.LogFormat = strings.ToLower(strings.TrimSpace(cfg.LogFormat))

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// Validate enforces invariants and fail-closed security constraints.
func (c Config) Validate() error {
	var errs []error

	if strings.TrimSpace(c.ListenAddr) == "" {
		errs = append(errs, errors.New("listen-addr must not be empty"))
	}
	if strings.TrimSpace(c.MetricsAddr) == "" {
		errs = append(errs, errors.New("metrics-addr must not be empty"))
	}
	if c.ListenAddr != "" && c.ListenAddr == c.MetricsAddr && !isEphemeralAddr(c.ListenAddr) {
		errs = append(errs, fmt.Errorf("listen-addr and metrics-addr must differ (got %q)", c.ListenAddr))
	}
	if c.DefaultMaxN < 0 {
		errs = append(errs, fmt.Errorf("default-max-n must be >= 0 (got %d)", c.DefaultMaxN))
	}
	if c.AdminMaxN < c.DefaultMaxN {
		errs = append(errs, fmt.Errorf("admin-max-n (%d) must be >= default-max-n (%d)", c.AdminMaxN, c.DefaultMaxN))
	}
	if c.LogFormat != "json" && c.LogFormat != "text" {
		errs = append(errs, fmt.Errorf("log-format must be json or text (got %q)", c.LogFormat))
	}
	if c.ShutdownTimeout <= 0 {
		errs = append(errs, errors.New("shutdown-timeout must be > 0"))
	}
	if c.ReadHeaderTimeout <= 0 {
		errs = append(errs, errors.New("read-header-timeout must be > 0"))
	}
	if c.ReadTimeout <= 0 {
		errs = append(errs, errors.New("read-timeout must be > 0"))
	}
	if c.WriteTimeout <= 0 {
		errs = append(errs, errors.New("write-timeout must be > 0"))
	}
	if c.IdleTimeout <= 0 {
		errs = append(errs, errors.New("idle-timeout must be > 0"))
	}

	if !c.AuthDisabled {
		if len(c.TrustedProxyCIDRs) == 0 {
			errs = append(errs, errors.New("trusted-proxy-cidrs is required unless --auth-disabled is set"))
		}
		if strings.TrimSpace(c.UserHeader) == "" {
			errs = append(errs, errors.New("user-header must not be empty when auth is enabled"))
		}
		if strings.TrimSpace(c.GroupsHeader) == "" {
			errs = append(errs, errors.New("groups-header must not be empty when auth is enabled"))
		}
		if strings.TrimSpace(c.AdminRole) == "" {
			errs = append(errs, errors.New("admin-role must not be empty when auth is enabled"))
		}
	}

	return errors.Join(errs...)
}

func applyEnv(cfg *Config, getenv func(string) string) error {
	if v := strings.TrimSpace(getenv("FIB_LISTEN_ADDR")); v != "" {
		cfg.ListenAddr = v
	}
	if v := strings.TrimSpace(getenv("FIB_METRICS_ADDR")); v != "" {
		cfg.MetricsAddr = v
	}
	if v := strings.TrimSpace(getenv("FIB_USER_HEADER")); v != "" {
		cfg.UserHeader = v
	}
	if v := strings.TrimSpace(getenv("FIB_GROUPS_HEADER")); v != "" {
		cfg.GroupsHeader = v
	}
	if v := strings.TrimSpace(getenv("FIB_ADMIN_ROLE")); v != "" {
		cfg.AdminRole = v
	}
	if v := strings.TrimSpace(getenv("FIB_LOG_FORMAT")); v != "" {
		cfg.LogFormat = v
	}
	if v := strings.TrimSpace(getenv("FIB_LOG_LEVEL")); v != "" {
		lvl, err := parseLogLevel(v)
		if err != nil {
			return fmt.Errorf("FIB_LOG_LEVEL: %w", err)
		}
		cfg.LogLevel = lvl
	}
	if v := strings.TrimSpace(getenv("FIB_TRUSTED_PROXY_CIDRS")); v != "" {
		prefixes, err := parseCIDRList(v)
		if err != nil {
			return fmt.Errorf("FIB_TRUSTED_PROXY_CIDRS: %w", err)
		}
		cfg.TrustedProxyCIDRs = prefixes
	}

	intTargets := []struct {
		key string
		dst *int
	}{
		{"FIB_DEFAULT_MAX_N", &cfg.DefaultMaxN},
		{"FIB_ADMIN_MAX_N", &cfg.AdminMaxN},
	}
	for _, target := range intTargets {
		if v := strings.TrimSpace(getenv(target.key)); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("%s: %w", target.key, err)
			}
			*target.dst = n
		}
	}

	durTargets := []struct {
		key string
		dst *time.Duration
	}{
		{"FIB_SHUTDOWN_TIMEOUT", &cfg.ShutdownTimeout},
		{"FIB_READ_HEADER_TIMEOUT", &cfg.ReadHeaderTimeout},
		{"FIB_READ_TIMEOUT", &cfg.ReadTimeout},
		{"FIB_WRITE_TIMEOUT", &cfg.WriteTimeout},
		{"FIB_IDLE_TIMEOUT", &cfg.IdleTimeout},
	}
	for _, target := range durTargets {
		if v := strings.TrimSpace(getenv(target.key)); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("%s: %w", target.key, err)
			}
			*target.dst = d
		}
	}

	return nil
}

func parseCIDRList(raw string) ([]netip.Prefix, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	prefixes := make([]netip.Prefix, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(trimmed)
		if err != nil {
			return nil, fmt.Errorf("parse %q: %w", trimmed, err)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}

func formatPrefixes(prefixes []netip.Prefix) string {
	if len(prefixes) == 0 {
		return ""
	}
	parts := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		parts = append(parts, p.String())
	}
	return strings.Join(parts, ",")
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("unsupported level %q", raw)
	}
}

func isEphemeralAddr(addr string) bool {
	_, port, err := net.SplitHostPort(addr)
	return err == nil && port == "0"
}
