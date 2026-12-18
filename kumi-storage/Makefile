.PHONY: test lint test-integration test-cloud

MODULES = go go/s3 go/azblob go/gcs

test:
	@set -e; for m in $(MODULES); do (cd $$m && go test -race -count=1 -cover ./...); done

lint:
	@set -e; for m in $(MODULES); do \
		(cd $$m && test -z "$$(gofumpt -l .)" || (gofumpt -l . && exit 1)); \
		(cd $$m && go vet -tags integration,cloud ./... && golangci-lint run --build-tags integration,cloud ./...); \
	done

# test-integration runs the conformance suite on each backend's emulator through Testcontainers.
test-integration: export DOCKER_HOST ?= $(shell docker context inspect --format '{{.Endpoints.docker.Host}}')
test-integration:
	@set -e; for m in $(filter-out go,$(MODULES)); do (cd $$m && go test -race -count=1 -tags integration -timeout 10m -cover ./...); done

# test-cloud runs the conformance suite on real accounts, for the backends whose STORAGE_TEST_* are set.
test-cloud:
	@set -e; for m in $(filter-out go,$(MODULES)); do (cd $$m && go test -count=1 -tags cloud -timeout 20m -v -run Conformance ./...); done
