package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/kumi-blocks/libs/kumi-core/go/ids"
	"github.com/kumi-blocks/libs/kumi-store/go/postgres"
	"github.com/kumi-blocks/libs/kumi-tenancy/go/tenancy"
	"go.yaml.in/yaml/v3"

	"github.com/kumi-blocks/libs/kumi-events/go/asyncapi"
	"github.com/kumi-blocks/libs/kumi-events/go/dlq"
	"github.com/kumi-blocks/libs/kumi-events/go/relay"
)

const usage = `kumi-events: operate Kumi events

  kumi-events asyncapi lint <file>
  kumi-events asyncapi diff <base> <head>
  kumi-events asyncapi topics [-format yaml|json] <file>...
  kumi-events asyncapi catalog <file>...
  kumi-events dlq list -group <group> [-limit 100]
  kumi-events dlq replay -group <group> [-event-id id1,id2]
  kumi-events dlq purge -group <group>
  kumi-events outbox requeue -tenant <id> -schema <schema> [-id id1,id2] [-max-attempts 20]

Brokers come from KAFKA_BROKERS (comma-separated) and the database from DATABASE_URL.
`

var errUsage = errors.New(strings.TrimSpace(usage))

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.LookupEnv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "kumi-events:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, lookup func(string) (string, bool), out io.Writer) error {
	if len(args) < 2 {
		return errUsage
	}
	switch args[0] + " " + args[1] {
	case "asyncapi lint":
		return runLint(args[2:], out)
	case "asyncapi diff":
		return runDiff(args[2:], out)
	case "asyncapi topics":
		return runTopics(args[2:], out)
	case "asyncapi catalog":
		return runCatalog(args[2:], out)
	case "dlq list", "dlq replay", "dlq purge":
		return runDeadLetter(ctx, args[1], args[2:], lookup, out)
	case "outbox requeue":
		return runRequeue(ctx, args[2:], lookup, out)
	default:
		return fmt.Errorf("unknown command %q: %w", args[0]+" "+args[1], errUsage)
	}
}

func readFiles(paths []string) ([][]byte, error) {
	if len(paths) == 0 {
		return nil, errUsage
	}
	raws := make([][]byte, 0, len(paths))
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		raws = append(raws, raw)
	}
	return raws, nil
}

func runLint(args []string, out io.Writer) error {
	if len(args) != 1 {
		return errUsage
	}
	raws, err := readFiles(args)
	if err != nil {
		return err
	}
	if lintErr := asyncapi.Lint(raws[0]); lintErr != nil {
		return lintErr
	}
	_, err = fmt.Fprintln(out, "ok")
	return err
}

func runDiff(args []string, out io.Writer) error {
	if len(args) != 2 {
		return errUsage
	}
	raws, err := readFiles(args)
	if err != nil {
		return err
	}
	changes, err := asyncapi.Diff(raws[0], raws[1], time.Now())
	if err != nil {
		return err
	}
	if len(changes) > 0 {
		return fmt.Errorf("breaking changes without a new major version:\n%s", asyncapi.FormatChanges(changes))
	}
	_, err = fmt.Fprintln(out, "no breaking changes")
	return err
}

func runTopics(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("topics", flag.ContinueOnError)
	format := fs.String("format", "yaml", "yaml or json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	raws, err := readFiles(fs.Args())
	if err != nil {
		return err
	}
	topics, err := asyncapi.ListTopics(raws...)
	if err != nil {
		return err
	}
	return writeValue(out, *format, map[string]any{"topics": topics})
}

func runCatalog(args []string, out io.Writer) error {
	raws, err := readFiles(args)
	if err != nil {
		return err
	}
	types, err := asyncapi.ListPublicTypes(raws...)
	if err != nil {
		return err
	}
	return writeValue(out, "json", map[string]any{"types": types})
}

func writeValue(out io.Writer, format string, value any) error {
	switch format {
	case "json":
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(value)
	case "yaml":
		encoder := yaml.NewEncoder(out)
		encoder.SetIndent(2)
		if err := encoder.Encode(value); err != nil {
			return err
		}
		return encoder.Close()
	default:
		return fmt.Errorf("unknown format %q", format)
	}
}

func readBrokers(lookup func(string) (string, bool)) ([]string, error) {
	raw, _ := lookup("KAFKA_BROKERS")
	brokers := splitList(raw)
	if len(brokers) == 0 {
		return nil, errors.New("KAFKA_BROKERS is required")
	}
	return brokers, nil
}

func runDeadLetter(ctx context.Context, action string, args []string, lookup func(string) (string, bool), out io.Writer) error {
	fs := flag.NewFlagSet("dlq "+action, flag.ContinueOnError)
	group := fs.String("group", "", "consumer group")
	limit := fs.Int("limit", 100, "entries to list, 0 for all")
	eventIDs := fs.String("event-id", "", "comma-separated event ids to replay (default: all)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *group == "" {
		return errUsage
	}
	brokers, err := readBrokers(lookup)
	if err != nil {
		return err
	}
	tool, err := dlq.New(brokers)
	if err != nil {
		return err
	}
	defer tool.Close()
	switch action {
	case "list":
		entries, err := tool.List(ctx, *group, *limit)
		if err != nil {
			return err
		}
		return writeEntries(out, entries)
	case "replay":
		replayed, err := tool.Replay(ctx, *group, splitList(*eventIDs)...)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "replayed %d events to %s.retry\n", replayed, *group)
		return err
	default:
		purged, err := tool.Purge(ctx, *group)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "purged %d events from %s.dlq\n", purged, *group)
		return err
	}
}

func writeEntries(out io.Writer, entries []dlq.Entry) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PARTITION\tOFFSET\tEVENT ID\tTYPE\tORIGIN\tATTEMPTS\tREPLAYS\tFAILED AT\tREASON")
	for _, e := range entries {
		if e.MessageOmitted {
			e.Reason += " (message too large to keep here, it is only in the origin topic)"
		}
		fmt.Fprintf(w, "%d\t%d\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", e.Partition, e.Offset, e.EventID, e.EventType, e.OriginTopic, e.Attempts, e.ReplayCount, e.FailedAt, e.Reason)
	}
	return w.Flush()
}

func runRequeue(ctx context.Context, args []string, lookup func(string) (string, bool), out io.Writer) error {
	fs := flag.NewFlagSet("outbox requeue", flag.ContinueOnError)
	tenantFlag := fs.String("tenant", "", "tenant id")
	schema := fs.String("schema", "", "schema of the product outbox")
	messageIDs := fs.String("id", "", "comma-separated message ids (default: every quarantined message)")
	maxAttempts := fs.Int("max-attempts", relay.DefaultMaxAttempts, "attempts that put a message in quarantine")
	if err := fs.Parse(args); err != nil {
		return err
	}
	tenantID, err := ids.Parse(*tenantFlag)
	if err != nil || *schema == "" {
		return errUsage
	}
	requested := make([]ids.UUID, 0)
	for _, raw := range splitList(*messageIDs) {
		id, parseErr := ids.Parse(raw)
		if parseErr != nil {
			return fmt.Errorf("-id %q: %w", raw, parseErr)
		}
		requested = append(requested, id)
	}
	url, _ := lookup("DATABASE_URL")
	pool, err := postgres.NewPool(ctx, postgres.Config{URL: url})
	if err != nil {
		return err
	}
	defer pool.Close()
	tenant := tenancy.Tenant{ID: tenantID}
	requeued, err := relay.Requeue(ctx, postgres.NewDB(pool, postgres.WithSchema(*schema)), tenant, *maxAttempts, requested...)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "requeued %d messages\n", requeued)
	return err
}

func splitList(raw string) []string {
	var values []string
	for _, v := range strings.Split(raw, ",") {
		if v = strings.TrimSpace(v); v != "" {
			values = append(values, v)
		}
	}
	return values
}
