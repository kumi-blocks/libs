module github.com/kumi-blocks/libs/kumi-license/cmd/kumi-license

go 1.27.0

toolchain go1.27.5

require (
	github.com/kumi-blocks/libs/kumi-core/go v0.1.0
	github.com/kumi-blocks/libs/kumi-keys/go v0.1.0
	github.com/kumi-blocks/libs/kumi-keys/go/awskms v0.1.0
	github.com/kumi-blocks/libs/kumi-license/go v0.1.0
)

require (
	github.com/aws/aws-sdk-go-v2 v1.51.0 // indirect
	github.com/aws/aws-sdk-go-v2/config v1.34.1 // indirect
	github.com/aws/aws-sdk-go-v2/credentials v1.22.1 // indirect
	github.com/aws/aws-sdk-go-v2/feature/ec2/imds v1.20.15 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.18 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.18 // indirect
	github.com/aws/aws-sdk-go-v2/internal/v4a v1.5.18 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.13.30 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.14.18 // indirect
	github.com/aws/aws-sdk-go-v2/service/kms v1.65.1 // indirect
	github.com/aws/aws-sdk-go-v2/service/signin v1.16.1 // indirect
	github.com/aws/aws-sdk-go-v2/service/sso v1.41.1 // indirect
	github.com/aws/aws-sdk-go-v2/service/ssooidc v1.46.1 // indirect
	github.com/aws/aws-sdk-go-v2/service/sts v1.57.1 // indirect
	github.com/aws/smithy-go v1.31.1 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/log v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
)

replace github.com/kumi-blocks/libs/kumi-core/go => ../../../kumi-core/go

replace github.com/kumi-blocks/libs/kumi-keys/go => ../../../kumi-keys/go

replace github.com/kumi-blocks/libs/kumi-keys/go/awskms => ../../../kumi-keys/go/awskms

replace github.com/kumi-blocks/libs/kumi-license/go => ../../go
