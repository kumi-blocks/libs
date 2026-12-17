.PHONY: test lint java-test java-format

test:
	cd go && go test -race -count=1 -cover ./...

lint:
	cd go && test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	cd go && go vet ./...
	cd go && golangci-lint run ./...

java-test: export JAVA_HOME := $(or $(shell /usr/libexec/java_home -v 25 2>/dev/null),$(JAVA_HOME))
java-test:
	cd java && mvn -B install

java-format: export JAVA_HOME := $(or $(shell /usr/libexec/java_home -v 25 2>/dev/null),$(JAVA_HOME))
java-format:
	cd java && mvn -B -q spotless:apply
