MODULES := $(wildcard kumi-*)

.PHONY: lint test test-integration

# Each target runs in every module that defines it.
lint test test-integration:
	@set -e; for m in $(MODULES); do if grep -q '^$@:' $$m/Makefile; then $(MAKE) -C $$m $@; fi; done
