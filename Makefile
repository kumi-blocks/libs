MODULES := $(wildcard kumi-*)

.PHONY: lint test test-integration

# Each target runs in every module that defines it.
lint test test-integration:
	@set -e; for m in $(MODULES); do if grep -q '^$@:' $$m/Makefile; then $(MAKE) -C $$m $@; fi; done

# pre-push is the gate of develop: what the CI runs, plus the suites that need Docker, which the CI does not run.
.PHONY: pre-push
pre-push: lint test test-integration
