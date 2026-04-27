package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"api-gateway-task/internal/config"
	"api-gateway-task/internal/metrics"
)

type statusResponse struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

type handler struct {
	client     *http.Client
	routes     []*route
	getRetries int
	metrics    *metrics.HTTPMetrics
	now        func() time.Time
}

type route struct {
	pathPrefix string
	upstreams  []*upstream
	nextSeq    uint64
}

type upstream struct {
	target  *url.URL
	breaker *circuitBreaker
}

type forwardResult struct {
	response *http.Response
	err      error
	target   *upstream
}

func New(cfg config.ProxyConfig, httpMetrics *metrics.HTTPMetrics) (http.Handler, error) {
	if len(cfg.Routes) == 0 {
		return unavailableHandler(), nil
	}

	routes := make([]*route, 0, len(cfg.Routes))
	for _, routeCfg := range cfg.Routes {
		upstreams, err := buildUpstreams(routeCfg.Upstreams, cfg, httpMetrics)
		if err != nil {
			return nil, fmt.Errorf("build route %q: %w", routeCfg.PathPrefix, err)
		}

		routes = append(routes, &route{
			pathPrefix: routeCfg.PathPrefix,
			upstreams:  upstreams,
		})
	}

	return &handler{
		client: &http.Client{
			Timeout: cfg.RequestTimeout,
		},
		routes:     routes,
		getRetries: cfg.GetRetries,
		metrics:    httpMetrics,
		now:        time.Now,
	}, nil
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	matchedRoute := h.matchRoute(r.URL.Path)
	if matchedRoute == nil {
		writeJSON(w, http.StatusNotFound, statusResponse{
			Status:  "error",
			Message: "proxy route is not configured",
		})
		return
	}

	body, err := readRequestBody(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{
			Status:  "error",
			Message: "invalid request body",
		})
		return
	}

	result := h.execute(r, matchedRoute, body)
	if result.err != nil {
		writeProxyError(w, result.err)
		return
	}

	defer result.response.Body.Close()
	copyResponse(w, result.response)
}

func buildUpstreams(destinations []string, cfg config.ProxyConfig, httpMetrics *metrics.HTTPMetrics) ([]*upstream, error) {
	upstreams := make([]*upstream, 0, len(destinations))
	for _, destination := range destinations {
		target, err := url.Parse(destination)
		if err != nil {
			return nil, err
		}

		upstreams = append(upstreams, &upstream{
			target:  target,
			breaker: newCircuitBreaker(cfg, target.Host, httpMetrics),
		})
	}

	return upstreams, nil
}

func (h *handler) matchRoute(path string) *route {
	var matched *route
	for _, candidate := range h.routes {
		if !strings.HasPrefix(path, candidate.pathPrefix) {
			continue
		}

		if matched == nil || len(candidate.pathPrefix) > len(matched.pathPrefix) {
			matched = candidate
		}
	}

	return matched
}

func (h *handler) forward(incoming *http.Request, target *url.URL, body []byte) (*http.Response, error) {
	outboundURL := joinTargetURL(target, incoming.URL)
	outboundRequest, err := http.NewRequestWithContext(
		incoming.Context(),
		incoming.Method,
		outboundURL.String(),
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, err
	}

	copyHeaders(outboundRequest.Header, incoming.Header)
	removeHopByHopHeaders(outboundRequest.Header)
	setForwardedHeaders(outboundRequest, incoming)
	outboundRequest.Host = target.Host

	return h.client.Do(outboundRequest)
}

func (h *handler) execute(incoming *http.Request, matchedRoute *route, body []byte) forwardResult {
	maxAttempts := h.maxAttempts(incoming.Method, matchedRoute)
	var lastErr error
	hadRetry := false

	for attempt := 0; attempt < maxAttempts; attempt++ {
		result := h.executeAttempt(incoming, matchedRoute, body)
		if result.err != nil && result.target == nil {
			return result
		}

		h.recordOutcome(result)
		if !shouldRetry(incoming.Method, result.response, result.err, attempt, maxAttempts) {
			if hadRetry && result.err == nil && result.response != nil && result.response.StatusCode < http.StatusInternalServerError {
				h.metrics.RecordFailover(matchedRoute.pathPrefix)
			}
			return result
		}

		hadRetry = true
		h.metrics.RecordRetry(matchedRoute.pathPrefix, retryReason(result))
		lastErr = retryError(result)
		closeRetryResponse(result.response)
	}

	return forwardResult{err: lastErr}
}

func (h *handler) executeAttempt(incoming *http.Request, matchedRoute *route, body []byte) forwardResult {
	target := h.nextAvailableUpstream(matchedRoute)
	if target == nil {
		return forwardResult{
			err: errors.New("no healthy upstreams available"),
		}
	}

	start := time.Now()
	response, err := h.forward(incoming, target.target, body)
	h.metrics.ObserveUpstream(matchedRoute.pathPrefix, target.target.Host, responseStatusCode(response), time.Since(start), err)

	return forwardResult{
		response: response,
		err:      err,
		target:   target,
	}
}

func (h *handler) maxAttempts(method string, matchedRoute *route) int {
	if strings.EqualFold(method, http.MethodGet) {
		attempts := h.getRetries + 1
		if attempts > len(matchedRoute.upstreams) {
			return len(matchedRoute.upstreams)
		}

		return attempts
	}

	return 1
}

func (h *handler) nextAvailableUpstream(matchedRoute *route) *upstream {
	now := h.now()

	// Each request walks the matched route ring once. Open breakers are skipped so retries prefer healthy hosts.
	for checked := 0; checked < len(matchedRoute.upstreams); checked++ {
		index := nextTargetIndex(&matchedRoute.nextSeq, len(matchedRoute.upstreams))
		candidate := matchedRoute.upstreams[index]
		if candidate.breaker.Allow(now) {
			return candidate
		}
	}

	return nil
}

func nextTargetIndex(counter *uint64, size int) int {
	// atomic.AddUint64 returns the next 1-based sequence number shared by all requests.
	sequence := atomic.AddUint64(counter, 1)

	// Convert the sequence into a zero-based index within the configured target list.
	index := (sequence - 1) % uint64(size)

	return int(index)
}

func shouldRetry(method string, response *http.Response, err error, attempt int, maxAttempts int) bool {
	if !strings.EqualFold(method, http.MethodGet) {
		return false
	}

	if attempt >= maxAttempts-1 {
		return false
	}

	if err != nil {
		return true
	}

	return response.StatusCode >= http.StatusInternalServerError
}

func readRequestBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}

	defer r.Body.Close()
	return io.ReadAll(r.Body)
}

func joinTargetURL(target *url.URL, requestURL *url.URL) *url.URL {
	outbound := *target
	outbound.Path = singleJoiningSlash(target.Path, requestURL.Path)
	outbound.RawPath = singleJoiningSlash(target.EscapedPath(), requestURL.EscapedPath())
	outbound.RawQuery = requestURL.RawQuery

	return &outbound
}

func singleJoiningSlash(basePath, requestPath string) string {
	switch {
	case basePath == "":
		return requestPath
	case requestPath == "":
		return basePath
	case strings.HasSuffix(basePath, "/") && strings.HasPrefix(requestPath, "/"):
		return basePath + requestPath[1:]
	case !strings.HasSuffix(basePath, "/") && !strings.HasPrefix(requestPath, "/"):
		return basePath + "/" + requestPath
	default:
		return basePath + requestPath
	}
}

func copyHeaders(dst, src http.Header) {
	for key, values := range src {
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func setForwardedHeaders(outbound, incoming *http.Request) {
	outbound.Header.Set("X-Forwarded-Host", incoming.Host)
	outbound.Header.Set("X-Forwarded-Proto", requestScheme(incoming))

	clientAddress := clientIP(incoming.RemoteAddr)
	if existing := outbound.Header.Get("X-Forwarded-For"); existing != "" {
		outbound.Header.Set("X-Forwarded-For", existing+", "+clientAddress)
		return
	}

	outbound.Header.Set("X-Forwarded-For", clientAddress)
}

func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}

	return "http"
}

func clientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}

	return host
}

func copyResponse(w http.ResponseWriter, response *http.Response) {
	copyHeaders(w.Header(), response.Header)
	removeHopByHopHeaders(w.Header())
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func removeHopByHopHeaders(headers http.Header) {
	connectionFields := headerValues(headers, "Connection")

	for _, header := range hopByHopHeaders {
		headers.Del(header)
	}

	for _, field := range connectionFields {
		headers.Del(field)
	}
}

func headerValues(headers http.Header, key string) []string {
	rawValues := headers.Values(key)
	values := make([]string, 0, len(rawValues))
	for _, rawValue := range rawValues {
		for _, part := range strings.Split(rawValue, ",") {
			value := strings.TrimSpace(part)
			if value == "" {
				continue
			}

			values = append(values, value)
		}
	}

	return values
}

func (h *handler) recordOutcome(result forwardResult) {
	if result.target == nil {
		return
	}

	if isBreakerFailure(result.response, result.err) {
		result.target.breaker.RecordFailure(h.now())
		return
	}

	result.target.breaker.RecordSuccess()
}

func isBreakerFailure(response *http.Response, err error) bool {
	if err != nil {
		return true
	}

	return response.StatusCode >= http.StatusInternalServerError
}

func retryError(result forwardResult) error {
	if result.err != nil {
		return result.err
	}

	return fmt.Errorf("upstream returned retryable status %d", result.response.StatusCode)
}

func retryReason(result forwardResult) string {
	if result.err != nil {
		return "transport_error"
	}

	return "5xx"
}

func responseStatusCode(response *http.Response) int {
	if response == nil {
		return 0
	}

	return response.StatusCode
}

func closeRetryResponse(response *http.Response) {
	if response == nil {
		return
	}

	// Retryable upstream responses are drained before closing so the transport can reuse the connection.
	// Not doing it can force a new TCP connection for the next request instead of reusing the existing keep-alive connection
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
}

func writeProxyError(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusBadGateway, statusResponse{
		Status:  "error",
		Message: proxyErrorMessage(err),
	})
}

func proxyErrorMessage(err error) string {
	if err == nil {
		return "proxy upstream unavailable"
	}

	return err.Error()
}

func unavailableHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{
			Status:  "error",
			Message: "proxy destination is not configured",
		})
	})
}

func writeJSON(w http.ResponseWriter, status int, payload statusResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(payload); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
	}
}

var hopByHopHeaders = []string{
	"Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailer",
	"Transfer-Encoding",
	"Upgrade",
}
