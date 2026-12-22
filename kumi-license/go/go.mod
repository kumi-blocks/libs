module github.com/kumi-blocks/libs/kumi-license/go

go 1.27.0

toolchain go1.27.5

require (
	github.com/kumi-blocks/libs/kumi-core/go v0.1.0-snapshot.1
	github.com/kumi-blocks/libs/kumi-keys/go v0.1.0-snapshot.1
	go.opentelemetry.io/otel v1.48.0
	go.opentelemetry.io/otel/metric v1.48.0
	go.opentelemetry.io/otel/sdk/metric v1.48.0
	go.opentelemetry.io/otel/trace v1.48.0
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/otel/log v1.48.0 // indirect
	go.opentelemetry.io/otel/sdk v1.48.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

replace github.com/kumi-blocks/libs/kumi-core/go => ../../kumi-core/go

replace github.com/kumi-blocks/libs/kumi-keys/go => ../../kumi-keys/go
