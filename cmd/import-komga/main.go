// Command import-komga previews or applies an offline Komga metadata export.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"mangagopher/internal/catalog"
	obs "mangagopher/internal/observability"
)

func main() {
	stop := obs.Start(os.Stderr, os.Getenv("MG_LOG_LEVEL"))
	code := run()
	stop()
	if code != 0 {
		os.Exit(code)
	}
}
func run() int {
	start := time.Now()
	failed := func(stage string, err error) int {
		obs.Event(context.Background(), "komga.import", start, err, slog.String("stage", stage))
		return 1
	}
	dbPath := flag.String("database", "", "existing MangaGopher SQLite database (stop the service before applying)")
	source := flag.String("input", "", "JSON Lines from scripts/export_komga.py")
	dict := flag.String("dictionary", "", "install a compact v1 dictionary and translate matching tags across the catalog")
	apply := flag.Bool("apply", false, "commit changes (default: preview and roll back)")
	flag.Parse()
	if *dbPath == "" || (*source == "" && *dict == "") || flag.NArg() != 0 {
		flag.Usage()
		return 2
	}
	if _, err := os.Stat(*dbPath); err != nil {
		return failed("database_stat", err)
	}
	var input io.Reader = strings.NewReader("")
	if *source != "" {
		file, err := os.Open(*source)
		if err != nil {
			return failed("input", err)
		}
		defer file.Close()
		input = file
	}
	var data []byte
	if *dict != "" {
		var err error
		data, err = os.ReadFile(*dict)
		if err != nil {
			return failed("dictionary", err)
		}
		if len(data) == 0 {
			return failed("empty_dictionary", errors.New("empty tag dictionary"))
		}
	}
	db, err := catalog.OpenDatabase(*dbPath)
	if err != nil {
		return failed("database_open", err)
	}
	defer db.Close()
	report, err := catalog.ImportKomga(db, input, data, *apply)
	if err != nil {
		return failed("import", err)
	}
	if err = json.NewEncoder(os.Stdout).Encode(struct {
		Applied bool
		catalog.KomgaReport
	}{*apply, report}); err != nil {
		return failed("output", err)
	}
	obs.Event(context.Background(), "komga.import", start, nil, slog.Bool("apply", *apply), slog.Int("matched", report.Matched), slog.Int("records", report.Records))
	return 0
}
