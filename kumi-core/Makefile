.PHONY: test lint generate java-test java-format

test:
	cd go && go test -race -count=1 -cover ./...

lint: api-lint
	cd go && test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	cd go && go vet ./...
	cd go && golangci-lint run ./...

generate: api-generate

APITOOLS_VERSION := 0.1.0
APITOOLS_REPO ?= https://github.com/kumi-labs/kumi-tools.git
APITOOLS_CACHE := $(HOME)/.cache/kumi/tools/apitools-$(APITOOLS_VERSION)
APITOOLS_DIR ?= $(or $(wildcard ../../tools/kumi-apitools),$(APITOOLS_CACHE)/kumi-apitools)
API_DIR := .
API_ERRORS := errors.yaml
API_ERRGEN_OUT := -core-out go/errs -conformance-out conformance/base_codes.yaml
API_GENERATED := errors.yaml go/errs/base.go conformance/base_codes.yaml

include $(APITOOLS_DIR)/mk/api.mk

$(APITOOLS_DIR)/mk/api.mk:
	git clone --quiet --depth 1 --branch kumi-apitools/v$(APITOOLS_VERSION) $(APITOOLS_REPO) $(APITOOLS_CACHE)

java-test: export JAVA_HOME := $(or $(shell /usr/libexec/java_home -v 25 2>/dev/null),$(JAVA_HOME))
java-test:
	cd java && mvn -B install -Dkumi.apitools.dir=$(abspath $(APITOOLS_DIR))

java-format: export JAVA_HOME := $(or $(shell /usr/libexec/java_home -v 25 2>/dev/null),$(JAVA_HOME))
java-format:
	cd java && mvn -B -q spotless:apply
