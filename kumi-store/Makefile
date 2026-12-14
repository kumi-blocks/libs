.PHONY: test test-integration lint java-test java-format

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

java-test: export JAVA_HOME := $(or $(shell /usr/libexec/java_home -v 25 2>/dev/null),$(JAVA_HOME))
java-test: export DOCKER_HOST ?= $(shell docker context inspect --format '{{.Endpoints.docker.Host}}')
java-test: export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE ?= /var/run/docker.sock
java-test:
	cd java && mvn -B install

java-format: export JAVA_HOME := $(or $(shell /usr/libexec/java_home -v 25 2>/dev/null),$(JAVA_HOME))
java-format:
	cd java && mvn -B -q spotless:apply
