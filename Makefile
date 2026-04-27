APP := gateway

.PHONY: build run test test-integration swagger-generate helm-template fmt

build:
	go build ./...

run:
	go run ./cmd/gateway

test:
	go test ./...

test-integration:
	go test -tags=integration ./test/integration/...

swagger-generate:
	swag init -g cmd/gateway/main.go -o docs/swagger

helm-template:
	helm template api-gateway ./deploy/helm/api-gateway

fmt:
	go fmt ./...
