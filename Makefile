MODULES := $(wildcard kumi-*)

.PHONY: lint test test-integration

# Each target runs in every module that defines it.
lint test test-integration:
	@set -e; for m in $(MODULES); do if grep -q '^$@:' $$m/Makefile; then $(MAKE) -C $$m $@; fi; done

# pre-push is the gate of develop: what the CI runs, plus the suites that need Docker, which the CI does not run.
.PHONY: pre-push lint-version
pre-push: lint-version lint vuln secrets test test-integration

# Another version of the linter passes here and fails in the CI. Keep this one equal to go-ci.yml of the tools repository.
GOLANGCI_LINT_VERSION := 2.15.0
lint-version:
	@v="$$(golangci-lint version --short)"; test "$$v" = "$(GOLANGCI_LINT_VERSION)" || { echo "golangci-lint is $$v and the CI uses $(GOLANGCI_LINT_VERSION): go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$(GOLANGCI_LINT_VERSION)"; exit 1; }

# vuln fails when the code of a module reaches a published vulnerability, and not when go.mod only names it. Where
# vuln.go.dev is blocked, VULN_DB is the address of a copy (file://...).
GOVULNCHECK_VERSION := v1.11.0
VULN_DB ?= https://vuln.go.dev
GO_MODULES := $(patsubst %/go.mod,%,$(shell git ls-files '*go.mod'))
.PHONY: vuln
vuln:
	@set -e; for m in $(GO_MODULES); do echo "$$m"; (cd $$m && GOWORK=off go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) -db $(VULN_DB) -tags integration,cloud ./...); done

# secrets looks for a secret in the commits that are not in develop yet: after the push it is public.
GITLEAKS_VERSION := v8.30.1
.PHONY: secrets
secrets:
	GOWORK=off go run github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION) git --no-banner --redact --log-opts origin/develop..HEAD .
