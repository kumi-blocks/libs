module github.com/kumi-blocks/libs/kumi-events/cmd/kumi-events

go 1.27.0

toolchain go1.27.5

replace github.com/kumi-blocks/libs/kumi-core/go => ../../../kumi-core/go

replace github.com/kumi-blocks/libs/kumi-events/go => ../../go

replace github.com/kumi-blocks/libs/kumi-store/go => ../../../kumi-store/go

replace github.com/kumi-blocks/libs/kumi-tenancy/go => ../../../kumi-tenancy/go

replace github.com/kumi-blocks/libs/kumi-testkit/go => ../../../kumi-testkit/go

require (
	github.com/kumi-blocks/libs/kumi-core/go v0.1.0-snapshot.1.0.20261222135630-1d89ac5de2cb
	github.com/kumi-blocks/libs/kumi-events/go v0.1.0-snapshot.1
	github.com/kumi-blocks/libs/kumi-store/go v0.1.0-snapshot.1.0.20261222180031-e3a47d06cf8f
	github.com/kumi-blocks/libs/kumi-tenancy/go v0.1.0-snapshot.1.0.20261222135703-757718fa407c
	go.yaml.in/yaml/v3 v3.0.6
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/exaring/otelpgx v0.14.0 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/pgx/v5 v5.13.0 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/klauspost/compress v1.20.5 // indirect
	github.com/pierrec/lz4/v4 v4.1.34 // indirect
	github.com/twmb/franz-go v1.22.4 // indirect
	github.com/twmb/franz-go/pkg/kadm v1.20.1 // indirect
	github.com/twmb/franz-go/pkg/kmsg v1.15.2 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/log v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	golang.org/x/sync v0.24.0 // indirect
	golang.org/x/text v0.43.0 // indirect
)
