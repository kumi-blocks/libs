.PHONY: test lint java-test java-format

export JAVA_HOME := $(or $(shell /usr/libexec/java_home -v 25 2>/dev/null),$(JAVA_HOME))

test lint:
	mvn -B -q validate

java-test:
	mvn -B -q install

java-format:
	mvn -B -q install
