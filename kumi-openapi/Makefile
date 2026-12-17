.PHONY: test lint update-swagger-ui

test:
	cd go && go test -race -count=1 -cover ./...

lint:
	cd go && test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	cd go && go vet ./...
	cd go && golangci-lint run ./...

update-swagger-ui:
	./scripts/update-swagger-ui.sh
