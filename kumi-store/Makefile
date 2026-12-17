.PHONY: test test-integration lint

test:
	cd go && go test -race -count=1 -cover ./...

test-integration: export DOCKER_HOST ?= $(shell docker context inspect --format '{{.Endpoints.docker.Host}}')
test-integration:
	cd go && go test -race -count=1 -tags=integration -coverpkg=./outbox,./postgres -coverprofile=coverage.out ./...
	cd go && go tool cover -func=coverage.out

lint:
	cd go && test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	cd go && go vet -tags=integration ./...
	cd go && golangci-lint run ./...
