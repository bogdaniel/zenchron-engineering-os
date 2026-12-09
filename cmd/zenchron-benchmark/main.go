// Command zenchron-benchmark validates, records and compares engineering-leverage benchmark results
// (docs/features/leverage-benchmark.md).
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/bogdaniel/zenchron-engineering-os/internal/benchmark"
)

const usage = `usage:
  zenchron-benchmark validate FILE...
  zenchron-benchmark compare A.json B.json
  zenchron-benchmark from-report -corpus V -case ID -mode M -stage S -base SHA
                     -provider ID[:VERSION[:MODEL]] REPORT.json
  zenchron-benchmark direct -case CASE.json -fixture DIR -work EMPTY_DIR
  zenchron-benchmark governed -case CASE.json -api http://127.0.0.1:PORT -project ID
                     -producer AGENT -reviewer AGENT -checkout DIR [-timeout 1h]`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "validate":
		return validate(args[1:])
	case "compare":
		return compare(args[1:])
	case "from-report":
		return fromReport(args[1:])
	case "direct":
		return direct(args[1:])
	case "governed":
		return governed(args[1:])
	}
	return errors.New(usage)
}

func readJSON(path string, target any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func printJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

// validate accepts result files and corpus files (a corpus has cases).
func validate(paths []string) error {
	if len(paths) == 0 {
		return errors.New(usage)
	}
	var failures []string
	for _, path := range paths {
		var probe struct {
			Cases json.RawMessage `json:"cases"`
		}
		if err := readJSON(path, &probe); err != nil {
			return err
		}
		var problems []string
		if probe.Cases != nil {
			var corpus benchmark.Corpus
			if err := readJSON(path, &corpus); err != nil {
				return err
			}
			problems = corpus.Validate()
		} else {
			var result benchmark.Result
			if err := readJSON(path, &result); err != nil {
				return err
			}
			problems = result.Validate()
		}
		if len(problems) > 0 {
			failures = append(failures, path+": "+strings.Join(problems, "; "))
		}
	}
	if len(failures) > 0 {
		return errors.New(strings.Join(failures, "\n"))
	}
	fmt.Printf("%d file(s) valid\n", len(paths))
	return nil
}

func compare(paths []string) error {
	if len(paths) != 2 {
		return errors.New(usage)
	}
	var a, b benchmark.Result
	if err := readJSON(paths[0], &a); err != nil {
		return err
	}
	if err := readJSON(paths[1], &b); err != nil {
		return err
	}
	comparison, err := benchmark.Compare(a, b)
	if err != nil {
		return err
	}
	return printJSON(comparison)
}

func fromReport(args []string) error {
	flags := flag.NewFlagSet("from-report", flag.ContinueOnError)
	header := benchmark.Result{}
	var provider string
	flags.StringVar(&header.CorpusVersion, "corpus", "", "corpus version")
	flags.StringVar(&header.CaseID, "case", "", "case id")
	flags.StringVar(&header.Mode, "mode", "", "mode")
	flags.StringVar(&header.Stage, "stage", "", "stage")
	flags.StringVar(&header.BaseCommit, "base", "", "base commit")
	flags.StringVar(&provider, "provider", "", "provider id[:version[:model]]")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || provider == "" {
		return errors.New(usage)
	}
	parts := strings.SplitN(provider, ":", 3)
	parts = append(parts, "", "")
	header.Providers = []benchmark.Provider{{ID: parts[0], Version: parts[1], Model: parts[2]}}
	data, err := os.ReadFile(flags.Arg(0))
	if err != nil {
		return err
	}
	result, err := benchmark.FromDeliveryReport(data, header)
	if err != nil {
		return err
	}
	return printJSON(result)
}
