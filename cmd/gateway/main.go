package main

import (
	"log"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"

	"api-gateway-task/internal/auth"
	"api-gateway-task/internal/config"
	"api-gateway-task/internal/health"
	"api-gateway-task/internal/metrics"
	"api-gateway-task/internal/middleware"
	"api-gateway-task/internal/proxy"
	"api-gateway-task/internal/ratelimit"
	"api-gateway-task/internal/storage"
)

// @title API Gateway Task API
// @version 1.0
// @description API gateway with Redis-backed token auth, distributed rate limiting, and proxy routing.
// @BasePath /
func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}

	redisClient := storage.NewRedisClient(cfg.Redis)
	tokenStore := storage.NewTokenStore(redisClient)
	authService := auth.NewService(tokenStore)
	adminHandler := auth.NewAdminHandler(tokenStore)
	rateLimitService := ratelimit.NewService(redisClient, cfg.RateLimit)
	httpMetrics := metrics.NewHTTPMetrics(prometheus.DefaultRegisterer, prometheus.DefaultGatherer)

	router, err := newRouter(cfg, authService, rateLimitService, adminHandler, httpMetrics)
	if err != nil {
		log.Fatal(err)
	}

	log.Printf("gateway listening on %s", cfg.HTTPAddress())
	if err := http.ListenAndServe(cfg.HTTPAddress(), router); err != nil {
		log.Fatal(err)
	}
}

func newRouter(cfg config.Config, authorizer middleware.Authorizer, limiter middleware.RateLimiter, adminHandler *auth.AdminHandler, httpMetrics *metrics.HTTPMetrics) (http.Handler, error) {
	router := chi.NewRouter()
	router.Use(httpMetrics.Middleware)
	router.Get("/healthz", health.LivenessHandler())
	router.Get("/readyz", health.ReadinessHandler())
	router.Handle("/metrics", httpMetrics.Handler())
	router.With(middleware.RequireAdminSecret(cfg.Admin.Secret)).Post("/admin/tokens", adminHandler.CreateToken)
	proxyHandler, err := proxy.New(cfg.Proxy, httpMetrics)
	if err != nil {
		return nil, err
	}
	router.With(
		middleware.RequireAuth(authorizer, httpMetrics),
		middleware.RequireRateLimit(limiter, httpMetrics),
	).Handle("/api/v1/*", proxyHandler)

	return router, nil
}
