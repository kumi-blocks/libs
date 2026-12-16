.PHONY: test lint test-integration test-integration-vault test-integration-aws

VAULT_IMAGE ?= hashicorp/vault:1.21.4
LOCAL_KMS_IMAGE ?= nsmithuk/local-kms:3
MODULES = go go/awskms

test:
	@set -e; for m in $(MODULES); do (cd $$m && go test -race -count=1 -cover ./...); done

lint:
	@set -e; for m in $(MODULES); do \
		(cd $$m && test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)); \
		(cd $$m && go vet -tags integration ./... && golangci-lint run --build-tags integration ./...); \
	done

test-integration: test-integration-vault test-integration-aws

test-integration-vault:
	@set -e; \
	cid=$$(docker run -d --rm --cap-add=IPC_LOCK -e VAULT_DEV_ROOT_TOKEN_ID=dev-only-root -p 127.0.0.1::8200 $(VAULT_IMAGE)); \
	trap 'docker stop '$$cid' >/dev/null' EXIT; \
	addr=http://$$(docker port $$cid 8200/tcp | head -1); \
	for i in $$(seq 1 30); do curl -sf $$addr/v1/sys/health >/dev/null && break; sleep 1; done; \
	curl -sf -H "X-Vault-Token: dev-only-root" -X POST -d '{"type":"transit"}' $$addr/v1/sys/mounts/transit >/dev/null; \
	cd go && KEYS_TEST_VAULT_ADDRESS=$$addr KEYS_TEST_VAULT_TOKEN=dev-only-root go test -race -count=1 -tags integration -cover ./...

test-integration-aws:
	@set -e; \
	cid=$$(docker run -d --rm -p 127.0.0.1::8080 $(LOCAL_KMS_IMAGE)); \
	trap 'docker stop '$$cid' >/dev/null' EXIT; \
	addr=http://$$(docker port $$cid 8080/tcp | head -1); \
	for i in $$(seq 1 30); do curl -s -o /dev/null $$addr && break; sleep 1; done; \
	cd go/awskms && KEYS_TEST_AWS_ENDPOINT=$$addr go test -race -count=1 -tags integration -cover ./...
