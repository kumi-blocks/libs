module github.com/kumi-blocks/libs/kumi-openapi/go

go 1.27.0

toolchain go1.27.5

require (
	github.com/danielgtaylor/huma/v2 v2.41.0
	github.com/kumi-blocks/libs/kumi-core/go v0.1.0
	go.yaml.in/yaml/v3 v3.0.6
)

replace github.com/kumi-blocks/libs/kumi-core/go => ../../kumi-core/go
