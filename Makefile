GO ?= go
LOCAL_PACKAGES = ./cmd/gateway $(shell $(GO) list ./internal/... | sed '/\/ccxtadapter$$/d')

.PHONY: build test check test-local check-local probe

build:
	CGO_ENABLED=0 $(GO) build -trimpath -o trading-gateway ./cmd/gateway

test:
	$(GO) test ./...

check:
	$(GO) vet ./...
	$(GO) test -race ./...
	$(GO) test -coverprofile=coverage.out ./...

test-local:
	$(GO) test $(LOCAL_PACKAGES)

check-local:
	$(GO) vet $(LOCAL_PACKAGES)
	$(GO) test -race $(LOCAL_PACKAGES)
	$(GO) test -coverprofile=coverage.out $(LOCAL_PACKAGES)

probe:
	$(GO) run ./cmd/market-probe
