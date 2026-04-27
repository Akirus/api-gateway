//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docker/go-connections/nat"
	tc "github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	adminSecret   = "integration-admin-secret"
	proxyRoute    = "/api/v1/echo"
	gatewayHealth = "/readyz"
)

type tokenResponse struct {
	APIKey        string    `json:"api_key"`
	RateLimit     int       `json:"rate_limit"`
	ExpiresAt     time.Time `json:"expires_at"`
	AllowedRoutes []string  `json:"allowed_routes"`
}

type integrationHarness struct {
	t *testing.T

	ctx        context.Context
	redis      tc.Container
	upstreams  map[string]tc.Container
	gatewayCmd *exec.Cmd
	baseURL    string
}

func TestGatewayIntegration_CreateTokenAndProxy(t *testing.T) {
	t.Parallel()

	h := newHarness(t, harnessConfig{rateLimitWindow: 5 * time.Second})
	defer h.close()

	token := h.createToken(t, createTokenRequest{
		RateLimit:     10,
		ExpiresAt:     time.Now().Add(time.Minute).UTC(),
		AllowedRoutes: []string{proxyRoute + "/*"},
	})

	response := h.proxyRequest(t, token.APIKey, http.MethodGet, proxyRoute+"/hello")
	body := expectResponseStatus(t, response, http.StatusOK)
	if body != "echo-one" && body != "echo-two" {
		t.Fatalf("expected response from one of the echo containers, got %q", body)
	}
}

func TestGatewayIntegration_TokenExpiry(t *testing.T) {
	t.Parallel()

	h := newHarness(t, harnessConfig{rateLimitWindow: 5 * time.Second})
	defer h.close()

	token := h.createToken(t, createTokenRequest{
		RateLimit:     10,
		ExpiresAt:     time.Now().Add(2 * time.Second).UTC(),
		AllowedRoutes: []string{proxyRoute + "/*"},
	})

	initial := h.proxyRequest(t, token.APIKey, http.MethodGet, proxyRoute+"/before-expiry")
	assertStatus(t, initial, http.StatusOK)
	initial.Body.Close()

	time.Sleep(3 * time.Second)

	expired := h.proxyRequest(t, token.APIKey, http.MethodGet, proxyRoute+"/after-expiry")
	assertStatus(t, expired, http.StatusUnauthorized)
	expired.Body.Close()
}

func TestGatewayIntegration_InvalidToken(t *testing.T) {
	t.Parallel()

	h := newHarness(t, harnessConfig{rateLimitWindow: 5 * time.Second})
	defer h.close()

	response := h.proxyRequest(t, "missing-token", http.MethodGet, proxyRoute+"/invalid-token")
	assertStatus(t, response, http.StatusUnauthorized)
	response.Body.Close()
}

func TestGatewayIntegration_ForbiddenRoute(t *testing.T) {
	t.Parallel()

	h := newHarness(t, harnessConfig{rateLimitWindow: 5 * time.Second})
	defer h.close()

	token := h.createToken(t, createTokenRequest{
		RateLimit:     10,
		ExpiresAt:     time.Now().Add(time.Minute).UTC(),
		AllowedRoutes: []string{"/api/v1/other/*"},
	})

	response := h.proxyRequest(t, token.APIKey, http.MethodGet, proxyRoute+"/forbidden")
	assertStatus(t, response, http.StatusForbidden)
	response.Body.Close()
}

func TestGatewayIntegration_RateLimit(t *testing.T) {
	t.Parallel()

	h := newHarness(t, harnessConfig{rateLimitWindow: 5 * time.Second})
	defer h.close()

	token := h.createToken(t, createTokenRequest{
		RateLimit:     2,
		ExpiresAt:     time.Now().Add(time.Minute).UTC(),
		AllowedRoutes: []string{proxyRoute + "/*"},
	})

	first := h.proxyRequest(t, token.APIKey, http.MethodGet, proxyRoute+"/one")
	assertStatus(t, first, http.StatusOK)
	first.Body.Close()

	second := h.proxyRequest(t, token.APIKey, http.MethodGet, proxyRoute+"/two")
	assertStatus(t, second, http.StatusOK)
	second.Body.Close()

	third := h.proxyRequest(t, token.APIKey, http.MethodGet, proxyRoute+"/three")
	assertStatus(t, third, http.StatusTooManyRequests)

	if got := third.Header.Get("Retry-After"); got == "" {
		t.Fatal("expected Retry-After header on rate-limited response")
	}
	third.Body.Close()
}

func TestGatewayIntegration_OneDestinationStopsAndGatewayStillWorks(t *testing.T) {
	t.Parallel()

	h := newHarness(t, harnessConfig{rateLimitWindow: 5 * time.Second})
	defer h.close()

	token := h.createToken(t, createTokenRequest{
		RateLimit:     20,
		ExpiresAt:     time.Now().Add(time.Minute).UTC(),
		AllowedRoutes: []string{proxyRoute + "/*"},
	})

	// Establish that both upstreams are reachable before the failure scenario.
	seen := map[string]bool{}
	for range 6 {
		response := h.proxyRequest(t, token.APIKey, http.MethodGet, proxyRoute+"/warmup")
		seen[expectResponseStatus(t, response, http.StatusOK)] = true
		if seen["echo-one"] && seen["echo-two"] {
			break
		}
	}
	if !seen["echo-one"] || !seen["echo-two"] {
		t.Fatalf("expected to see both upstreams before stopping one, saw %v", seen)
	}

	h.stopUpstream(t, "echo-two")

	// The first request after termination may hit the dead upstream and retry.
	// The gateway should still return success through the remaining upstream.
	for i := range 5 {
		response := h.proxyRequest(t, token.APIKey, http.MethodGet, fmt.Sprintf("%s/failover-%d", proxyRoute, i))
		if body := expectResponseStatus(t, response, http.StatusOK); body != "echo-one" {
			t.Fatalf("expected surviving upstream response echo-one, got %q", body)
		}
	}
}

type harnessConfig struct {
	rateLimitWindow time.Duration
}

type createTokenRequest struct {
	RateLimit     int       `json:"rate_limit"`
	ExpiresAt     time.Time `json:"expires_at"`
	AllowedRoutes []string  `json:"allowed_routes"`
}

func newHarness(t *testing.T, cfg harnessConfig) *integrationHarness {
	t.Helper()

	ctx := context.Background()

	redisContainer := startRedisContainer(t, ctx)
	upstreams := map[string]tc.Container{
		"echo-one": startEchoContainer(t, ctx, "echo-one"),
		"echo-two": startEchoContainer(t, ctx, "echo-two"),
	}

	redisAddr := containerAddress(t, ctx, redisContainer, "6379/tcp")
	upstreamURLs := make([]string, 0, len(upstreams))
	for _, name := range []string{"echo-one", "echo-two"} {
		upstreamURLs = append(upstreamURLs, "http://"+containerAddress(t, ctx, upstreams[name], "8080/tcp"))
	}

	baseURL, cmd, stderr := startGatewayProcess(t, ctx, integrationConfig{
		adminSecret:     adminSecret,
		redisAddr:       redisAddr,
		rateLimitWindow: cfg.rateLimitWindow,
		upstreams:       upstreamURLs,
	})

	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
		if stderr.Len() > 0 && t.Failed() {
			t.Logf("gateway stderr:\n%s", stderr.String())
		}
	})

	return &integrationHarness{
		t:          t,
		ctx:        ctx,
		redis:      redisContainer,
		upstreams:  upstreams,
		gatewayCmd: cmd,
		baseURL:    baseURL,
	}
}

func (h *integrationHarness) close() {
	shutdownCtx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()

	for _, container := range h.upstreams {
		if container == nil {
			continue
		}
		_ = container.Terminate(shutdownCtx)
	}

	for _, container := range []tc.Container{h.redis} {
		if container == nil {
			continue
		}
		_ = container.Terminate(shutdownCtx)
	}
}

func (h *integrationHarness) createToken(t *testing.T, req createTokenRequest) tokenResponse {
	t.Helper()

	payload, err := json.Marshal(map[string]any{
		"rate_limit":     req.RateLimit,
		"expires_at":     req.ExpiresAt.Format(time.RFC3339),
		"allowed_routes": req.AllowedRoutes,
	})
	if err != nil {
		t.Fatalf("marshal token request: %v", err)
	}

	httpReq, err := http.NewRequest(http.MethodPost, h.baseURL+"/admin/tokens", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("create admin request: %v", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-Admin-Secret", adminSecret)

	response, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("create token request: %v", err)
	}
	defer response.Body.Close()

	assertStatus(t, response, http.StatusCreated)

	var token tokenResponse
	if err := json.NewDecoder(response.Body).Decode(&token); err != nil {
		t.Fatalf("decode token response: %v", err)
	}

	return token
}

func (h *integrationHarness) proxyRequest(t *testing.T, apiKey, method, path string) *http.Response {
	t.Helper()

	httpReq, err := http.NewRequest(method, h.baseURL+path, nil)
	if err != nil {
		t.Fatalf("create proxy request: %v", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)

	response, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("execute proxy request: %v", err)
	}

	return response
}

func (h *integrationHarness) stopUpstream(t *testing.T, name string) {
	t.Helper()

	container, ok := h.upstreams[name]
	if !ok || container == nil {
		t.Fatalf("unknown upstream %q", name)
	}

	stopCtx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()
	if err := container.Terminate(stopCtx); err != nil {
		t.Fatalf("terminate upstream %q: %v", name, err)
	}

	h.upstreams[name] = nil
}

func startRedisContainer(t *testing.T, ctx context.Context) tc.Container {
	t.Helper()

	container, err := tc.GenericContainer(ctx, tc.GenericContainerRequest{
		ContainerRequest: tc.ContainerRequest{
			Image:        "redis:8.6-alpine",
			ExposedPorts: []string{"6379/tcp"},
			WaitingFor:   wait.ForListeningPort("6379/tcp"),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("start redis container: %v", err)
	}

	return container
}

func startEchoContainer(t *testing.T, ctx context.Context, text string) tc.Container {
	t.Helper()

	container, err := tc.GenericContainer(ctx, tc.GenericContainerRequest{
		ContainerRequest: tc.ContainerRequest{
			Image:        "hashicorp/http-echo:1.0.0",
			ExposedPorts: []string{"8080/tcp"},
			Cmd:          []string{"-listen=:8080", "-text=" + text},
			WaitingFor:   wait.ForHTTP("/").WithPort("8080/tcp"),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("start echo container %q: %v", text, err)
	}

	return container
}

func containerAddress(t *testing.T, ctx context.Context, container tc.Container, port string) string {
	t.Helper()

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("resolve container host: %v", err)
	}
	mappedPort, err := container.MappedPort(ctx, nat.Port(port))
	if err != nil {
		t.Fatalf("resolve mapped port %s: %v", port, err)
	}

	return net.JoinHostPort(host, mappedPort.Port())
}

type integrationConfig struct {
	adminSecret     string
	redisAddr       string
	gatewayPort     int
	rateLimitWindow time.Duration
	upstreams       []string
}

func startGatewayProcess(t *testing.T, ctx context.Context, cfg integrationConfig) (string, *exec.Cmd, *bytes.Buffer) {
	t.Helper()

	repoRoot := repositoryRoot(t)

	for attempt := 0; attempt < 5; attempt++ {
		port := freePort(t)
		configPath := writeConfig(t, integrationConfig{
			adminSecret:     cfg.adminSecret,
			redisAddr:       cfg.redisAddr,
			gatewayPort:     port,
			rateLimitWindow: cfg.rateLimitWindow,
			upstreams:       cfg.upstreams,
		})

		cmd := exec.CommandContext(ctx, "go", "run", "./cmd/gateway")
		cmd.Dir = repoRoot
		cmd.Env = append(os.Environ(), "CONFIG_PATH="+configPath)
		cmd.Stdout = io.Discard
		var stderr bytes.Buffer
		cmd.Stderr = &stderr

		if err := cmd.Start(); err != nil {
			t.Fatalf("start gateway: %v", err)
		}

		baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
		if waitForHTTP(baseURL+gatewayHealth, 5*time.Second) {
			return baseURL, cmd, &stderr
		}

		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}

	t.Fatal("timed out starting gateway after repeated port allocation attempts")
	return "", nil, nil
}

func writeConfig(t *testing.T, cfg integrationConfig) string {
	t.Helper()

	content := fmt.Sprintf(`admin:
  secret: %s

redis:
  addr: %s
  username: ""
  password: ""
  db: 0

http:
  port: "%d"

rate_limit:
  window: %s

proxy:
  request_timeout: 5s
  get_retries: 2
  cb_failure_threshold: 2
  cb_open_timeout: 2s
  cb_half_open_max_requests: 1
  routes:
    - path_prefix: %s
      upstreams:
        - %s
        - %s
`, cfg.adminSecret, cfg.redisAddr, cfg.gatewayPort, cfg.rateLimitWindow, proxyRoute, cfg.upstreams[0], cfg.upstreams[1])

	path := filepath.Join(t.TempDir(), "integration-config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write integration config: %v", err)
	}

	return path
}

func freePort(t *testing.T) int {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve free port: %v", err)
	}
	defer listener.Close()

	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("unexpected listener addr type %T", listener.Addr())
	}

	return addr.Port
}

func repositoryRoot(t *testing.T) string {
	t.Helper()

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}

	return filepath.Clean(filepath.Join(cwd, "..", ".."))
}

func waitForHTTP(url string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		response, err := http.Get(url)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return true
			}
		}

		time.Sleep(250 * time.Millisecond)
	}

	return false
}

func assertStatus(t *testing.T, response *http.Response, expected int) {
	t.Helper()

	if response.StatusCode != expected {
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		t.Fatalf("expected status %d, got %d with body %q", expected, response.StatusCode, strings.TrimSpace(string(body)))
	}
}

func expectResponseStatus(t *testing.T, response *http.Response, expected int) string {
	t.Helper()
	assertStatus(t, response, expected)
	return readBody(t, response)
}

func readBody(t *testing.T, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}

	return strings.TrimSpace(string(body))
}
