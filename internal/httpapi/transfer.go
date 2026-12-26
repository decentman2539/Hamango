package httpapi

import (
	"cmp"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

// An explicit preference overrides a wildcard, including q=0.
func encodingWeight(header, name string) float64 {
	wildcard := -1.0
	for _, entry := range strings.Split(header, ",") {
		coding, params, hasParams := strings.Cut(strings.TrimSpace(entry), ";")
		coding = strings.TrimSpace(coding)
		if coding != "*" && !strings.EqualFold(coding, name) {
			continue
		}
		q := 1.0
		if hasParams {
			key, value, _ := strings.Cut(params, "=")
			weight, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err != nil || !strings.EqualFold(strings.TrimSpace(key), "q") || !(weight >= 0 && weight <= 1) {
				weight = 0
			}
			q = weight
		}
		if coding != "*" {
			return q
		}
		wildcard = q
	}
	if wildcard >= 0 {
		return wildcard
	}
	if name == "identity" {
		return 1
	}
	return 0
}

// Only Vite's content-addressed scripts and styles can outlive a deployment.
var hashedAsset = regexp.MustCompile(`^/assets/[\w.-]+-[\w-]{8,}\.(js|css)$`)

func staticFiles(root http.FileSystem) http.Handler {
	plain := http.FileServer(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path
		if !hashedAsset.MatchString(name) {
			plain.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Accept-Encoding")
		accept := strings.Join(r.Header.Values("Accept-Encoding"), ",")
		plainWeight := encodingWeight(accept, "identity")
		type assetVariant struct {
			encoding, suffix string
			weight           float64
		}
		variants := [...]assetVariant{
			{"br", ".br", encodingWeight(accept, "br")},
			{"gzip", ".gz", encodingWeight(accept, "gzip")},
			{"", "", plainWeight},
		}
		slices.SortStableFunc(variants[:], func(a, b assetVariant) int { return cmp.Compare(b.weight, a.weight) })
		for _, variant := range variants {
			if variant.weight == 0 {
				continue
			}
			file, err := root.Open(name + variant.suffix)
			if err != nil {
				continue
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			if variant.encoding != "" {
				w.Header().Set("Content-Encoding", variant.encoding)
			}
			http.ServeContent(w, r, name, info.ModTime(), file)
			return
		}
		if plainWeight == 0 {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		http.NotFound(w, r)
	})
}

var jsonEncoders = sync.Pool{New: func() any {
	z, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return z
}}

func requestedSizePages(values []string, total int) ([]int, bool) {
	if values == nil {
		return nil, true
	}
	if len(values) != 1 || strings.Count(values[0], ",") >= 64 {
		return nil, false
	}
	fields := strings.Split(values[0], ",")
	pages := make([]int, len(fields))
	for i, field := range fields {
		n, ok := parsePage(field, total)
		if !ok || i > 0 && n <= pages[i-1] {
			return nil, false
		}
		pages[i] = n
	}
	return pages, true
}

func writePageSizes(w http.ResponseWriter, r *http.Request, pages []archive.PageSize) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, pages, len(pages) >= 40)
}

func encodeJSON(w http.ResponseWriter, data any) {
	if err := json.NewEncoder(w).Encode(data); err != nil {
		obs.Failed(w, err, "json.encode")
	}
}

func negotiateJSON(w http.ResponseWriter, r *http.Request, compress bool) (useGzip, ok bool) {
	w.Header().Add("Vary", "Accept-Encoding")
	accept := strings.Join(r.Header.Values("Accept-Encoding"), ",")
	plain, gz := encodingWeight(accept, "identity"), encodingWeight(accept, "gzip")
	if plain == 0 && gz == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotAcceptable)
		return false, false
	}
	return gz > plain || gz == plain && compress, true
}

// Delay representation headers until the operation succeeds. A mutation
// may fail after negotiation and still need a plain text error response.
func jsonHeaders(w http.ResponseWriter, useGzip bool) {
	w.Header().Set("Content-Type", "application/json")
	if useGzip {
		w.Header().Set("Content-Encoding", "gzip")
	}
}

func writeJSON(w http.ResponseWriter, r *http.Request, data any, compress bool) {
	if useGzip, ok := negotiateJSON(w, r, compress); ok {
		writeNegotiatedJSON(w, r, data, useGzip)
	}
}

func writeNegotiatedJSON(w http.ResponseWriter, r *http.Request, data any, useGzip bool) {
	started := time.Now()
	defer func() { obs.Note(r.Context(), obs.Elapsed("json_ms", started)) }()
	jsonHeaders(w, useGzip)
	if !useGzip {
		encodeJSON(w, data)
		return
	}
	z := jsonEncoders.Get().(*gzip.Writer)
	z.Reset(w)
	err := json.NewEncoder(z).Encode(data)
	closeErr := z.Close()
	if err != nil {
		obs.Failed(w, err, "json.encode")
	} else if closeErr != nil {
		obs.Failed(w, closeErr, "gzip.close")
	}
	z.Reset(io.Discard)
	jsonEncoders.Put(z)
}
