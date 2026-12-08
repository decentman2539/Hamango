package main

import (
	"flag"
	"log"
	"mangagopher/internal/catalog"
	"mangagopher/internal/httpapi"
	"net/http"
)

func main() {
	dir := flag.String("library", ".local/library", "local CBZ directory")
	addr := flag.String("listen", "127.0.0.1:18082", "HTTP listen address")
	flag.Parse()
	lib, err := catalog.Load(*dir)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("%d books, http://%s", len(lib.Books), *addr)
	log.Fatal(http.ListenAndServe(*addr, httpapi.Handler(lib)))
}
