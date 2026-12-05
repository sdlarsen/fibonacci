package config_test

import (
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/sdlarsen/fibonacci/internal/config"
)

func envFromMap(m map[string]string) func(string) string {
	return func(k string) string {
		return m[k]
	}
}

func TestLoadFailClosedWithoutAuthConfig(t *testing.T) {
	_, err := config.Load(nil, nil)
	if err == nil {
		t.Fatal("expected error when neither --auth-disabled nor --trusted-proxy-cidrs is provided")
	}
}

func TestLoadIgnoresAuthDisabledEnvVar(t *testing.T) {
	env := envFromMap(map[string]string{
		"FIB_AUTH_DISABLED": "true",
	})

	if _, err := config.Load(nil, env); err == nil {
		t.Fatal("expected FIB_AUTH_DISABLED=true in env to be ignored and still fail closed")
	}

	cfg, err := config.Load([]string{"--trusted-proxy-cidrs=127.0.0.1/32"}, env)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.AuthDisabled {
		t.Fatal("expected AuthDisabled to remain false when only FIB_AUTH_DISABLED env var is set")
	}
}

func TestLoadAuthDisabledDefaults(t *testing.T) {
	cfg, err := config.Load([]string{"--auth-disabled"}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ListenAddr != ":8080" {
		t.Fatalf("ListenAddr = %q, want :8080", cfg.ListenAddr)
	}
	if cfg.MetricsAddr != ":9090" {
		t.Fatalf("MetricsAddr = %q, want :9090", cfg.MetricsAddr)
	}
	if cfg.DefaultMaxN != 30 {
		t.Fatalf("DefaultMaxN = %d, want 30", cfg.DefaultMaxN)
	}
	if cfg.AdminMaxN != 79 {
		t.Fatalf("AdminMaxN = %d, want 79", cfg.AdminMaxN)
	}
	if cfg.LogFormat != "json" {
		t.Fatalf("LogFormat = %q, want json", cfg.LogFormat)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("LogLevel = %v, want info", cfg.LogLevel)
	}
}

func TestLoadEnvAndFlagPrecedence(t *testing.T) {
	env := envFromMap(map[string]string{
		"FIB_LISTEN_ADDR":         ":8081",
		"FIB_METRICS_ADDR":        ":9091",
		"FIB_DEFAULT_MAX_N":       "25",
		"FIB_ADMIN_MAX_N":         "75",
		"FIB_TRUSTED_PROXY_CIDRS": "10.0.0.0/8, fd00::/8",
		"FIB_USER_HEADER":         "X-Auth-User",
		"FIB_GROUPS_HEADER":       "X-Auth-Groups",
		"FIB_ADMIN_ROLE":          "fib-admin",
		"FIB_LOG_LEVEL":           "debug",
		"FIB_LOG_FORMAT":          "text",
		"FIB_SHUTDOWN_TIMEOUT":    "12s",
	})

	cfg, err := config.Load([]string{"--listen-addr=:18080", "--default-max-n=20"}, env)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.ListenAddr != ":18080" {
		t.Fatalf("ListenAddr = %q, want :18080 (flag should override env)", cfg.ListenAddr)
	}
	if cfg.MetricsAddr != ":9091" {
		t.Fatalf("MetricsAddr = %q, want :9091", cfg.MetricsAddr)
	}
	if cfg.DefaultMaxN != 20 {
		t.Fatalf("DefaultMaxN = %d, want 20", cfg.DefaultMaxN)
	}
	if cfg.AdminMaxN != 75 {
		t.Fatalf("AdminMaxN = %d, want 75", cfg.AdminMaxN)
	}
	if len(cfg.TrustedProxyCIDRs) != 2 {
		t.Fatalf("len(TrustedProxyCIDRs) = %d, want 2", len(cfg.TrustedProxyCIDRs))
	}
	if cfg.TrustedProxyCIDRs[0] != netip.MustParsePrefix("10.0.0.0/8") {
		t.Fatalf("first CIDR = %v, want 10.0.0.0/8", cfg.TrustedProxyCIDRs[0])
	}
	if cfg.TrustedProxyCIDRs[1] != netip.MustParsePrefix("fd00::/8") {
		t.Fatalf("second CIDR = %v, want fd00::/8", cfg.TrustedProxyCIDRs[1])
	}
	if cfg.UserHeader != "X-Auth-User" || cfg.GroupsHeader != "X-Auth-Groups" || cfg.AdminRole != "fib-admin" {
		t.Fatalf("unexpected header/role config: %+v", cfg)
	}
	if cfg.LogLevel != slog.LevelDebug || cfg.LogFormat != "text" {
		t.Fatalf("unexpected log config: level=%v format=%q", cfg.LogLevel, cfg.LogFormat)
	}
	if cfg.ShutdownTimeout != 12*time.Second {
		t.Fatalf("ShutdownTimeout = %v, want 12s", cfg.ShutdownTimeout)
	}
}

func TestLoadValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{
			name: "invalid cidr",
			args: []string{"--trusted-proxy-cidrs=not-a-cidr"},
		},
		{
			name: "negative default max n",
			args: []string{"--auth-disabled", "--default-max-n=-1"},
		},
		{
			name: "admin max n below default max n",
			args: []string{"--auth-disabled", "--default-max-n=50", "--admin-max-n=40"},
		},
		{
			name: "identical non-ephemeral listen and metrics ports",
			args: []string{"--auth-disabled", "--listen-addr=:8080", "--metrics-addr=:8080"},
		},
		{
			name: "invalid log format",
			args: []string{"--auth-disabled", "--log-format=xml"},
		},
		{
			name: "invalid log level",
			args: []string{"--auth-disabled", "--log-level=trace"},
		},
		{
			name: "non-positive timeout",
			args: []string{"--auth-disabled", "--read-timeout=0s"},
		},
		{
			name: "empty user header when auth enabled",
			args: []string{"--trusted-proxy-cidrs=127.0.0.1/32", "--user-header="},
		},
		{
			name: "positional args rejected",
			args: []string{"--auth-disabled", "extra"},
		},
		{
			name: "bad env int",
			args: []string{"--auth-disabled"},
			env:  map[string]string{"FIB_DEFAULT_MAX_N": "abc"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := config.Load(tc.args, envFromMap(tc.env)); err == nil {
				t.Fatalf("expected error for case %q, got nil", tc.name)
			}
		})
	}
}

func TestLoadAllowsBothEphemeralPorts(t *testing.T) {
	cfg, err := config.Load([]string{"--auth-disabled", "--listen-addr=127.0.0.1:0", "--metrics-addr=127.0.0.1:0"}, nil)
	if err != nil {
		t.Fatalf("expected ephemeral addresses to be allowed, got: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:0" || cfg.MetricsAddr != "127.0.0.1:0" {
		t.Fatalf("unexpected addresses: %+v", cfg)
	}
}
