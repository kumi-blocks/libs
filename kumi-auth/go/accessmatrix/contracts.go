package accessmatrix

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/kumi-blocks/libs/kumi-auth/go/auth"
)

const unknownBefore = "the previous version does not say who calls each scope: review the whole matrix"

// CompareContracts is Compare from two versions of an OpenAPI document. A previous one that says nothing about who
// calls counts as wider, since nobody reviewed it.
func CompareContracts(before, after []byte) (Change, error) {
	next, err := encodeContract(after)
	if err != nil {
		return Change{}, err
	}
	if old, err := encodeContract(before); err == nil {
		return Compare(old, next)
	}
	return Change{Widened: []string{unknownBefore}}, nil
}

func encodeContract(spec []byte) ([]byte, error) {
	var doc struct {
		Components struct {
			SecuritySchemes map[string]struct {
				Type string `yaml:"type"`
			} `yaml:"securitySchemes"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(spec, &doc); err != nil {
		return nil, fmt.Errorf("accessmatrix: read OpenAPI contract: %w", err)
	}
	var schemes []string
	for _, name := range slices.Sorted(maps.Keys(doc.Components.SecuritySchemes)) {
		if doc.Components.SecuritySchemes[name].Type == "http" {
			schemes = append(schemes, name)
		}
	}
	if len(schemes) == 0 {
		return nil, errors.New("accessmatrix: the contract has no http security scheme")
	}
	policy, err := auth.NewInstallationPolicyFromOpenAPI(spec, auth.InstallationSaaS, schemes[0], schemes[1:]...)
	if err != nil {
		return nil, err
	}
	return Encode(policy)
}
