// Command import-komga previews or applies an offline Komga metadata export.
package main

import (
	"encoding/json"
	"flag"
	"io"
	"log"
	"os"
	"strings"

	"mangagopher/internal/catalog"
)

func main() {
	dbPath := flag.String("database", "", "existing MangaGopher SQLite database (stop the service before applying)")
	source := flag.String("input", "", "JSON Lines from scripts/export_komga.py")
	dict := flag.String("dictionary", "", "install a compact v1 dictionary and translate matching tags across the catalog")
	apply := flag.Bool("apply", false, "commit changes (default: preview and roll back)")
	flag.Parse()
	if *dbPath == "" || (*source == "" && *dict == "") || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if _, err := os.Stat(*dbPath); err != nil {
		log.Fatal(err)
	}
	var input io.Reader = strings.NewReader("")
	if *source != "" {
		file, err := os.Open(*source)
		if err != nil {
			log.Fatal(err)
		}
		defer file.Close()
		input = file
	}
	var data []byte
	if *dict != "" {
		var err error
		data, err = os.ReadFile(*dict)
		if err != nil {
			log.Fatal(err)
		}
		if len(data) == 0 {
			log.Fatal("empty tag dictionary")
		}
	}
	db, err := catalog.OpenDatabase(*dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	report, err := catalog.ImportKomga(db, input, data, *apply)
	if err != nil {
		log.Fatal(err)
	}
	if err = json.NewEncoder(os.Stdout).Encode(struct {
		Applied bool
		catalog.KomgaReport
	}{*apply, report}); err != nil {
		log.Fatal(err)
	}
}
