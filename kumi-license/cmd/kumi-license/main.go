package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"

	"github.com/kumi-blocks/libs/kumi-license/go/license"
)

const usage = `kumi-license: internal tool to issue Kumi license files

  kumi-license issue -customer acme -deployment-id acme-prod -products ledger,nagare -expires-at 2027-12-31T00:00:00Z [-not-before RFC3339] [-warn-days 30] [-plugins a,b] [-out license.jwt]
  kumi-license public-key [-ensure-ring]
  kumi-license verify -file license.jwt [-trusted-keys keys.json]

The signing key comes from LICENSE_SIGNING_KEY (PEM, EC P-256) or from the kumi-keys port
(KEYS_PROVIDER and its variables, ring LICENSE_SIGNING_RING, default kumi-license).
`

var errUsage = errors.New(strings.TrimSpace(usage))

func main() {
	if err := run(context.Background(), os.Args[1:], os.LookupEnv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "kumi-license:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, lookup func(string) (string, bool), out io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "issue":
		return runIssue(ctx, args[1:], lookup, out)
	case "public-key":
		return runPublicKey(ctx, args[1:], lookup, out)
	case "verify":
		return runVerify(args[1:], out)
	default:
		return fmt.Errorf("unknown command %q: %w", args[0], errUsage)
	}
}

func runIssue(ctx context.Context, args []string, lookup func(string) (string, bool), out io.Writer) error {
	fs := flag.NewFlagSet("issue", flag.ContinueOnError)
	id := fs.String("license-id", "", "license id (default: a new UUIDv7)")
	customer := fs.String("customer", "", "customer name")
	deployment := fs.String("deployment-id", "", "deployment id")
	products := fs.String("products", "", "comma-separated products")
	plugins := fs.String("plugins", "", "comma-separated plugins")
	notBefore := fs.String("not-before", "", "RFC3339 start (default: now)")
	expiresAt := fs.String("expires-at", "", "RFC3339 expiry")
	warnDays := fs.Int("warn-days", license.DefaultWarnDays, "days of warning before expiry")
	output := fs.String("out", "", "output file (default: stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	l := license.License{
		ID:           *id,
		Customer:     *customer,
		DeploymentID: *deployment,
		Products:     splitList(*products),
		Plugins:      splitList(*plugins),
		WarnDays:     *warnDays,
	}
	if l.ID == "" {
		l.ID = ids.NewV7().String()
	}
	var err error
	if l.NotBefore, err = parseTime(*notBefore, time.Now().UTC()); err != nil {
		return fmt.Errorf("-not-before: %w", err)
	}
	if l.ExpiresAt, err = parseTime(*expiresAt, time.Time{}); err != nil {
		return fmt.Errorf("-expires-at: %w", err)
	}
	signer, err := openSigner(ctx, lookup, false)
	if err != nil {
		return err
	}
	raw, err := license.Issue(ctx, signer, l)
	if err != nil {
		return err
	}
	if *output == "" {
		_, err = out.Write(raw)
		return err
	}
	return os.WriteFile(*output, raw, 0o600)
}

func runPublicKey(ctx context.Context, args []string, lookup func(string) (string, bool), out io.Writer) error {
	fs := flag.NewFlagSet("public-key", flag.ContinueOnError)
	ensure := fs.Bool("ensure-ring", false, "create the kumi-keys ring if it does not exist")
	if err := fs.Parse(args); err != nil {
		return err
	}
	signer, err := openSigner(ctx, lookup, *ensure)
	if err != nil {
		return err
	}
	entry, err := license.BuildTrustedKey(signer.publicKey)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", entry)
	return err
}

func runVerify(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	file := fs.String("file", "", "license file")
	trusted := fs.String("trusted-keys", "", "trusted keys JSON (default: the keys embedded in kumi-license)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	keys, err := loadTrustedKeys(*trusted)
	if err != nil {
		return err
	}
	verifier, err := license.NewVerifier(keys)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	l, err := verifier.Verify(raw)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(l)
}

func loadTrustedKeys(path string) (license.TrustedKeys, error) {
	if path == "" {
		return license.LoadEmbeddedKeys()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return license.ParseTrustedKeys(raw)
}

func splitList(s string) []string {
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseTime(s string, fallback time.Time) (time.Time, error) {
	if s == "" {
		return fallback, nil
	}
	return time.Parse(time.RFC3339, s)
}
