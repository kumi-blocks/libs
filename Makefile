MODULES := $(wildcard kumi-*)

.PHONY: lint test test-integration

# Each target runs in every module that defines it.
lint test test-integration:
	@set -e; for m in $(MODULES); do if grep -q '^$@:' $$m/Makefile; then $(MAKE) -C $$m $@; fi; done

# pre-push is the gate of develop: what the CI runs, plus the suites that need Docker, which the CI does not run.
.PHONY: pre-push lint-version
pre-push: lint-version lint test test-integration

# Another version of the linter passes here and fails in the CI. Keep this one equal to go-ci.yml of the tools repository.
GOLANGCI_LINT_VERSION := 2.15.0
lint-version:
	@v="$$(golangci-lint version --short)"; test "$$v" = "$(GOLANGCI_LINT_VERSION)" || { echo "golangci-lint is $$v and the CI uses $(GOLANGCI_LINT_VERSION): go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$(GOLANGCI_LINT_VERSION)"; exit 1; }
