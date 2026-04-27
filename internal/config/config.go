package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	defaultPort               = "8080"
	defaultConfigPath         = "config.yaml"
	defaultRateLimitWindow    = time.Minute
	defaultProxyTimeout       = 5 * time.Second
	defaultGetRetries         = 2
	defaultCBFailureThreshold = 3
	defaultCBOpenTimeout      = 30 * time.Second
	defaultCBHalfOpenRequests = 1
)

type Config struct {
	Admin     AdminConfig     `yaml:"admin"`
	Redis     RedisConfig     `yaml:"redis"`
	HTTP      HTTPConfig      `yaml:"http"`
	RateLimit RateLimitConfig `yaml:"rate_limit"`
	Proxy     ProxyConfig     `yaml:"proxy"`
}

type AdminConfig struct {
	Secret string `yaml:"secret"`
}

type RedisConfig struct {
	Addr     string `yaml:"addr"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
}

type HTTPConfig struct {
	Port string `yaml:"port"`
}

type RateLimitConfig struct {
	Window time.Duration `yaml:"window"`
}

type ProxyConfig struct {
	RequestTimeout        time.Duration `yaml:"request_timeout"`
	GetRetries            int           `yaml:"get_retries"`
	CBFailureThreshold    int           `yaml:"cb_failure_threshold"`
	CBOpenTimeout         time.Duration `yaml:"cb_open_timeout"`
	CBHalfOpenMaxRequests int           `yaml:"cb_half_open_max_requests"`
	Routes                []RouteConfig `yaml:"routes"`
}

type RouteConfig struct {
	PathPrefix string   `yaml:"path_prefix"`
	Upstreams  []string `yaml:"upstreams"`
}

func Load() (Config, error) {
	cfg, err := loadFromFile(configPath())
	if err != nil {
		return Config{}, err
	}

	applyEnvOverrides(&cfg)
	applyDefaults(&cfg)

	return cfg, validate(cfg)
}

func (c Config) HTTPAddress() string {
	return fmt.Sprintf(":%s", c.HTTP.Port)
}

func loadFromFile(path string) (Config, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config file %q: %w", path, err)
	}

	var cfg Config
	if err := yaml.Unmarshal(content, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode config file %q: %w", path, err)
	}

	return cfg, nil
}

func configPath() string {
	return envOrDefault("CONFIG_PATH", defaultConfigPath)
}

func applyEnvOverrides(cfg *Config) {
	cfg.Admin.Secret = envOrDefault("ADMIN_SECRET", cfg.Admin.Secret)
	cfg.HTTP.Port = envOrDefault("PORT", cfg.HTTP.Port)
	cfg.Redis.Addr = envOrDefault("REDIS_ADDR", cfg.Redis.Addr)
	cfg.Redis.Username = envOrDefault("REDIS_USERNAME", cfg.Redis.Username)
	cfg.Redis.Password = envOrDefault("REDIS_PASSWORD", cfg.Redis.Password)
	cfg.Redis.DB = envIntOrDefault("REDIS_DB", cfg.Redis.DB)
}

func applyDefaults(cfg *Config) {
	if cfg.HTTP.Port == "" {
		cfg.HTTP.Port = defaultPort
	}

	if cfg.RateLimit.Window == 0 {
		cfg.RateLimit.Window = defaultRateLimitWindow
	}

	if cfg.Proxy.RequestTimeout == 0 {
		cfg.Proxy.RequestTimeout = defaultProxyTimeout
	}

	if cfg.Proxy.GetRetries == 0 {
		cfg.Proxy.GetRetries = defaultGetRetries
	}

	if cfg.Proxy.CBFailureThreshold == 0 {
		cfg.Proxy.CBFailureThreshold = defaultCBFailureThreshold
	}

	if cfg.Proxy.CBOpenTimeout == 0 {
		cfg.Proxy.CBOpenTimeout = defaultCBOpenTimeout
	}

	if cfg.Proxy.CBHalfOpenMaxRequests == 0 {
		cfg.Proxy.CBHalfOpenMaxRequests = defaultCBHalfOpenRequests
	}
}

func validate(cfg Config) error {
	if strings.TrimSpace(cfg.Admin.Secret) == "" {
		return fmt.Errorf("admin.secret must not be empty")
	}

	if strings.TrimSpace(cfg.Redis.Addr) == "" {
		return fmt.Errorf("redis.addr must not be empty")
	}

	if cfg.RateLimit.Window <= 0 {
		return fmt.Errorf("rate_limit.window must be greater than zero")
	}

	if len(cfg.Proxy.Routes) == 0 {
		return fmt.Errorf("proxy.routes must contain at least one route")
	}

	for i, route := range cfg.Proxy.Routes {
		if strings.TrimSpace(route.PathPrefix) == "" {
			return fmt.Errorf("proxy.routes[%d].path_prefix must not be empty", i)
		}

		if !strings.HasPrefix(route.PathPrefix, "/") {
			return fmt.Errorf("proxy.routes[%d].path_prefix must start with '/'", i)
		}

		if len(route.Upstreams) == 0 {
			return fmt.Errorf("proxy.routes[%d].upstreams must contain at least one upstream", i)
		}
	}

	return nil
}

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}

	return fallback
}

func envIntOrDefault(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}

	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}

	return parsed
}
