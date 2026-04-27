FROM golang:1.26.2-alpine AS builder

WORKDIR /app

COPY go.mod ./
COPY . .

RUN go build -o /gateway ./cmd/gateway

FROM alpine:3.20

WORKDIR /app

COPY --from=builder /gateway /usr/local/bin/gateway
COPY config.yaml /app/config.yaml

EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/gateway"]
