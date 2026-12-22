// Command access-compare prints how who may call an API changes between two versions of its OpenAPI document, one change
// a line: "+" for an access that widens and "-" for one that narrows (ADR 42 section 6).
package main

import (
	"fmt"
	"os"

	"github.com/kumi-blocks/libs/kumi-auth/go/accessmatrix"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: access-compare <previous openapi> <openapi>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(before, after string) error {
	previous, err := os.ReadFile(before)
	if err != nil {
		return err
	}
	next, err := os.ReadFile(after)
	if err != nil {
		return err
	}
	change, err := accessmatrix.CompareContracts(previous, next)
	if err != nil {
		return err
	}
	for _, line := range change.Widened {
		fmt.Println("+ " + line)
	}
	for _, line := range change.Narrowed {
		fmt.Println("- " + line)
	}
	return nil
}
