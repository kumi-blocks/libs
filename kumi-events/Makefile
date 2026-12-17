.PHONY: test lint test-integration

test:
	cd go && go test -race -count=1 -cover ./...

lint:
	cd go && test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	cd go && go vet -tags integration ./...
	cd go && golangci-lint run --build-tags integration ./...

test-integration: export DOCKER_HOST ?= $(shell docker context inspect --format '{{.Endpoints.docker.Host}}')
test-integration: export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE ?= /var/run/docker.sock
test-integration:
	cd go && go test -race -count=1 -tags integration -cover -coverpkg=./cloudevent,./consumer,./relay ./...
