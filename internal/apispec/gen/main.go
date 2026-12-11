// Command gen writes internal/apispec/index.json.gz from downloaded OpenAPI
// specs: go run ./gen [-date YYYY-MM-DD] -o index.json.gz SPEC.json...
// Each spec is named after its file (platform.json is "platform").
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/paulochang/jira-cli/internal/apispec"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run() error {
	out := flag.String("o", "index.json.gz", "output file")
	date := flag.String("date", "", "download date (default: the date already in the output, else today)")
	flag.Parse()
	if flag.NArg() == 0 {
		return fmt.Errorf("usage: gen [-date D] -o FILE SPEC...")
	}
	if *date == "" {
		*date = time.Now().UTC().Format("2006-01-02")
		if b, err := os.ReadFile(*out); err == nil {
			if old, err := apispec.Decode(b); err == nil && len(old.Specs) > 0 {
				*date = old.Specs[0].Date
			}
		}
	}
	var raws []apispec.Raw
	for _, f := range flag.Args() {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		raws = append(raws, apispec.Raw{Name: strings.TrimSuffix(filepath.Base(f), filepath.Ext(f)), Data: b})
	}
	ix, err := apispec.Build(raws, *date)
	if err != nil {
		return err
	}
	data, err := apispec.Encode(ix)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		return err
	}
	fmt.Printf("%s: %d operations, %d bytes compressed\n", *out, len(ix.Ops), len(data))
	return nil
}
