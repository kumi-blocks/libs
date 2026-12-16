.PHONY: test lint test-integration

VAULT_IMAGE ?= hashicorp/vault:1.21.4

test:
	cd go && go test -race -count=1 -cover ./...

lint:
	cd go && test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	cd go && go vet -tags integration ./...
	cd go && golangci-lint run --build-tags integration ./...

test-integration:
	@set -e; \
	cid=$$(docker run -d --rm --cap-add=IPC_LOCK -e VAULT_DEV_ROOT_TOKEN_ID=dev-only-root -p 127.0.0.1::8200 $(VAULT_IMAGE)); \
	trap 'docker stop '$$cid' >/dev/null' EXIT; \
	addr=http://$$(docker port $$cid 8200/tcp | head -1); \
	for i in $$(seq 1 30); do curl -sf $$addr/v1/sys/health >/dev/null && break; sleep 1; done; \
	curl -sf -H "X-Vault-Token: dev-only-root" -X POST -d '{"type":"transit"}' $$addr/v1/sys/mounts/transit >/dev/null; \
	cd go && KEYS_TEST_VAULT_ADDRESS=$$addr KEYS_TEST_VAULT_TOKEN=dev-only-root go test -race -count=1 -tags integration -cover ./...
