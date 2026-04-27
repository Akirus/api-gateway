package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadUsesDefaultsFromYAMLAndCode(t *testing.T) {
	configPath := writeTestConfig(t, `
admin:
  secret: test-admin-secret
http: {}
redis:
  addr: redis:6379
rate_limit: {}
proxy:
  routes:
    - path_prefix: /api/v1
      upstreams:
        - http://users:8080
`)
	t.Setenv("CONFIG_PATH", configPath)
	t.Setenv("ADMIN_SECRET", "")
	t.Setenv("PORT", "")
	t.Setenv("REDIS_ADDR", "")
	t.Setenv("REDIS_USERNAME", "")
	t.Setenv("REDIS_PASSWORD", "")
	t.Setenv("REDIS_DB", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	if cfg.HTTP.Port != defaultPort {
		t.Fatalf("expected default port %q, got %q", defaultPort, cfg.HTTP.Port)
	}

	if cfg.Admin.Secret != "test-admin-secret" {
		t.Fatalf("expected admin secret test-admin-secret, got %q", cfg.Admin.Secret)
	}

	if cfg.RateLimit.Window != defaultRateLimitWindow {
		t.Fatalf("expected default rate-limit window %s, got %s", defaultRateLimitWindow, cfg.RateLimit.Window)
	}

	if cfg.Proxy.RequestTimeout != defaultProxyTimeout {
		t.Fatalf("expected timeout %s, got %s", defaultProxyTimeout, cfg.Proxy.RequestTimeout)
	}

	if cfg.Proxy.GetRetries != defaultGetRetries {
		t.Fatalf("expected get retries %d, got %d", defaultGetRetries, cfg.Proxy.GetRetries)
	}

	if cfg.Proxy.CBFailureThreshold != defaultCBFailureThreshold {
		t.Fatalf("expected breaker threshold %d, got %d", defaultCBFailureThreshold, cfg.Proxy.CBFailureThreshold)
	}

	if cfg.Proxy.CBOpenTimeout != defaultCBOpenTimeout {
		t.Fatalf("expected breaker open timeout %s, got %s", defaultCBOpenTimeout, cfg.Proxy.CBOpenTimeout)
	}

	if cfg.Proxy.CBHalfOpenMaxRequests != defaultCBHalfOpenRequests {
		t.Fatalf("expected breaker half-open requests %d, got %d", defaultCBHalfOpenRequests, cfg.Proxy.CBHalfOpenMaxRequests)
	}
}

func TestLoadUsesYAMLValuesAndEnvOverride(t *testing.T) {
	configPath := writeTestConfig(t, `
admin:
  secret: yaml-admin-secret
http:
  port: "7070"
redis:
  addr: redis:6379
  username: app
  password: secret
  db: 2
rate_limit:
  window: 2m
proxy:
  request_timeout: 7s
  get_retries: 4
  cb_failure_threshold: 5
  cb_open_timeout: 45s
  cb_half_open_max_requests: 2
  routes:
    - path_prefix: /api/v1/users
      upstreams:
        - http://users-1:8080
        - http://users-2:8080
`)
	t.Setenv("CONFIG_PATH", configPath)
	t.Setenv("ADMIN_SECRET", "override-admin-secret")
	t.Setenv("PORT", "9090")
	t.Setenv("REDIS_ADDR", "redis-override:6380")
	t.Setenv("REDIS_USERNAME", "override-user")
	t.Setenv("REDIS_PASSWORD", "override-secret")
	t.Setenv("REDIS_DB", "7")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}

	if cfg.HTTP.Port != "9090" {
		t.Fatalf("expected env port 9090, got %q", cfg.HTTP.Port)
	}

	if cfg.Admin.Secret != "override-admin-secret" {
		t.Fatalf("expected admin secret override-admin-secret, got %q", cfg.Admin.Secret)
	}

	if cfg.Redis.Addr != "redis-override:6380" {
		t.Fatalf("expected redis addr redis-override:6380, got %q", cfg.Redis.Addr)
	}

	if cfg.Redis.Username != "override-user" {
		t.Fatalf("expected redis username override-user, got %q", cfg.Redis.Username)
	}

	if cfg.Redis.Password != "override-secret" {
		t.Fatalf("expected redis password override-secret, got %q", cfg.Redis.Password)
	}

	if cfg.Redis.DB != 7 {
		t.Fatalf("expected redis db 7, got %d", cfg.Redis.DB)
	}

	if cfg.RateLimit.Window != 2*time.Minute {
		t.Fatalf("expected rate-limit window 2m, got %s", cfg.RateLimit.Window)
	}

	if cfg.Proxy.RequestTimeout != 7*time.Second {
		t.Fatalf("expected timeout 7s, got %s", cfg.Proxy.RequestTimeout)
	}

	if cfg.Proxy.GetRetries != 4 {
		t.Fatalf("expected get retries 4, got %d", cfg.Proxy.GetRetries)
	}

	if cfg.Proxy.CBFailureThreshold != 5 {
		t.Fatalf("expected breaker threshold 5, got %d", cfg.Proxy.CBFailureThreshold)
	}

	if cfg.Proxy.CBOpenTimeout != 45*time.Second {
		t.Fatalf("expected breaker open timeout 45s, got %s", cfg.Proxy.CBOpenTimeout)
	}

	if cfg.Proxy.CBHalfOpenMaxRequests != 2 {
		t.Fatalf("expected breaker half-open requests 2, got %d", cfg.Proxy.CBHalfOpenMaxRequests)
	}

	if len(cfg.Proxy.Routes) != 1 {
		t.Fatalf("expected one route, got %d", len(cfg.Proxy.Routes))
	}

	if got := cfg.Proxy.Routes[0].PathPrefix; got != "/api/v1/users" {
		t.Fatalf("expected path prefix /api/v1/users, got %q", got)
	}
}

func TestLoadRejectsMissingRoutes(t *testing.T) {
	configPath := writeTestConfig(t, `
admin:
  secret: test-admin-secret
http:
  port: "8080"
redis:
  addr: redis:6379
rate_limit:
  window: 1m
proxy: {}
`)
	t.Setenv("CONFIG_PATH", configPath)

	if _, err := Load(); err == nil {
		t.Fatal("expected config validation error")
	}
}

func TestLoadRejectsInvalidRoutePrefix(t *testing.T) {
	configPath := writeTestConfig(t, `
admin:
  secret: test-admin-secret
http:
  port: "8080"
redis:
  addr: redis:6379
rate_limit:
  window: 1m
proxy:
  routes:
    - path_prefix: api/v1/users
      upstreams:
        - http://users:8080
`)
	t.Setenv("CONFIG_PATH", configPath)

	if _, err := Load(); err == nil {
		t.Fatal("expected config validation error")
	}
}

func TestLoadRejectsMissingAdminSecret(t *testing.T) {
	configPath := writeTestConfig(t, `
admin: {}
http:
  port: "8080"
redis:
  addr: redis:6379
rate_limit:
  window: 1m
proxy:
  routes:
    - path_prefix: /api/v1/users
      upstreams:
        - http://users:8080
`)
	t.Setenv("CONFIG_PATH", configPath)
	t.Setenv("ADMIN_SECRET", "")

	if _, err := Load(); err == nil {
		t.Fatal("expected config validation error")
	}
}

func TestLoadRejectsInvalidRateLimitWindow(t *testing.T) {
	configPath := writeTestConfig(t, `
admin:
  secret: test-admin-secret
http:
  port: "8080"
redis:
  addr: redis:6379
rate_limit:
  window: -1s
proxy:
  routes:
    - path_prefix: /api/v1/users
      upstreams:
        - http://users:8080
`)
	t.Setenv("CONFIG_PATH", configPath)

	if _, err := Load(); err == nil {
		t.Fatal("expected config validation error")
	}
}

func writeTestConfig(t *testing.T, content string) string {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	return path
}
