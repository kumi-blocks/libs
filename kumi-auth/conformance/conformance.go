package conformance

import _ "embed"

//go:embed tokens.yaml
var Tokens []byte

//go:embed external-tokens.yaml
var ExternalTokens []byte
