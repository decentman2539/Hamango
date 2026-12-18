package observability

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func records(t *testing.T, buf *bytes.Buffer, event string) []map[string]any {
	t.Helper()
	var result []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("not JSON %q: %v", line, err)
		}
		if m["msg"] == event {
			result = append(result, m)
		}
	}
	return result
}

func TestArchiveDiagnosisDoesNotLeakFileName(t *testing.T) {
	for _, message := range []string{"压缩包仅含视频，没有漫画页", "ZIP 目录与文件头不一致，请检查归档"} {
		if got := failure(errors.New(message), "")[0].Value.String(); got != message {
			t.Errorf("missing archive cause: %s", got)
		}
		if got := failure(errors.New("private.cbz: "+message), "")[0].Value.String(); got != "internal" {
			t.Error("unexpected disclosure", got)
		}
	}
}

func TestCorruptDeflateCause(t *testing.T) {
	var out bytes.Buffer
	stop := Start(&out, "debug")
	Measure(context.Background(), "image.codec", time.Now(), flate.CorruptInputError(42))
	stop()
	if logs := records(t, &out, "image.codec"); len(logs) != 1 || logs[0]["error"] != "corrupt_deflate" {
		t.Fatal(out.String())
	}
}

func TestHTTPTrace(t *testing.T) {
	var out bytes.Buffer
	stop := Start(&out, "debug")
	mux := NewMux()
	mux.HandleFunc("GET /opds/{token}", func(w http.ResponseWriter, r *http.Request) {
		Event(r.Context(), "catalog.load", time.Now(), nil)
		Fail(w, &os.PathError{Op: "open", Path: "secret.cbz", Err: os.ErrPermission}, "读取失败", 500)
	})
	r := httptest.NewRequest("GET", "/opds/secret-key?q=secret-title", nil)
	r.Header.Set("Authorization", "secret")
	r.Header.Set("X-Request-ID", "secret")
	w := httptest.NewRecorder()
	HTTP(mux).ServeHTTP(w, r)
	stop()
	id := w.Header().Get("X-Request-ID")
	if id == "" || w.Code != 500 || strings.Contains(out.String(), "secret") {
		t.Fatal(w.Code, id, out.String())
	}
	lines := records(t, &out, "http.request")
	if len(lines) != 1 {
		t.Fatal(out.String())
	}
	m := lines[0]
	if m["route"] != "GET /opds/{token}" || m["request_id"] != id || m["status"] != float64(500) || m["error"] != "permission_denied" || m["operation"] != "读取失败" || !strings.Contains(m["stack"].(string), "log_test.go:") || records(t, &out, "catalog.load")[0]["request_id"] != id {
		t.Fatal(out.String())
	}
}

func TestHTTPRepeatedStageTiming(t *testing.T) {
	var out bytes.Buffer
	stop := Start(&out, "debug")
	h := HTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		AddElapsed(r.Context(), "read_ms", time.Now().Add(-2*time.Second))
		Note(r.Context(), slog.String("cache", "miss"))
		AddElapsed(r.Context(), "read_ms", time.Now().Add(-3*time.Second))
		Note(r.Context(), slog.String("cache", "hit"))
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	stop()
	lines := records(t, &out, "http.request")
	if len(lines) != 1 || lines[0]["cache"] != "hit" || strings.Count(out.String(), `"read_ms"`) != 1 {
		t.Fatal(out.String())
	}
	if total, ok := lines[0]["read_ms"].(float64); !ok || total < 5000 {
		t.Fatalf("missing cumulative stage time: %s", out.String())
	}
}

func TestHTTPStreaming(t *testing.T) {
	var out bytes.Buffer
	stop := Start(&out, "debug")
	h := HTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/panic" {
			panic("secret")
		}
		if r.URL.Path == "/cancel" {
			return
		}
		if r.URL.Path == "/broken" {
			w.Write([]byte("abc"))
			panic("secret")
		}
		w.Header().Set("ETag", "\"x\"")
		http.ServeContent(w, r, "x.jpg", time.Time{}, strings.NewReader("123456"))
	}))
	get := func(r *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Range", "bytes=2-4")
	if w := get(r); w.Code != 206 || w.Body.String() != "345" {
		t.Fatal(w)
	}
	r.Header.Set("If-None-Match", "\"x\"")
	if w := get(r); w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal(w)
	}
	if w := get(httptest.NewRequest("GET", "/panic", nil)); w.Code != 500 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	get(httptest.NewRequest("GET", "/cancel", nil).WithContext(ctx))
	func() {
		defer func() {
			if recover() != http.ErrAbortHandler {
				t.Fatal("must abort partial response")
			}
		}()
		get(httptest.NewRequest("GET", "/broken", nil))
	}()
	stop()
	l := records(t, &out, "http.request")
	if len(l) != 5 || l[0]["bytes"] != float64(3) || l[1]["bytes"] != float64(0) || l[2]["result"] != "panic" || l[3]["result"] != "canceled" || l[3]["stack"] != nil || l[4]["status"] != float64(200) || l[4]["result"] != "panic" || strings.Contains(out.String(), "secret") {
		t.Fatal(out.String())
	}
}

func TestBoundedVolume(t *testing.T) {
	var out bytes.Buffer
	stop := Start(&out, "info")
	h := HTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ab")) }))
	r := httptest.NewRequest("GET", "/private", nil)
	for i := 0; i < 1000; i++ {
		h.ServeHTTP(httptest.NewRecorder(), r)
		Event(context.Background(), "scan.file", time.Now(), errors.New("secret"))
	}
	stop()
	s := records(t, &out, "http.summary")
	if len(records(t, &out, "http.request")) != 0 || len(s) != 1 || s[0]["count"] != float64(1000) || s[0]["bytes"] != float64(2000) || strings.Contains(out.String(), "secret") {
		t.Fatal(out.String())
	}
	n := len(records(t, &out, "scan.file"))
	if n == 0 || n > 20 || records(t, &out, "log.suppressed")[0]["count"] != float64(1000-n) {
		t.Fatal(out.String())
	}
}

func TestStageSummary(t *testing.T) {
	var out bytes.Buffer
	stop := Start(&out, "info")
	for range 1000 {
		Measure(context.Background(), "image.codec", time.Now(), nil,
			slog.String("format", "jpeg"), slog.Int64("decode_us", 321), slog.Int64("encode_us", 15))
	}
	Measure(context.Background(), "image.codec", time.Now().Add(-time.Second), os.ErrPermission, slog.String("format", "png"))
	Measure(context.Background(), "image.codec", time.Now(), context.Canceled, slog.String("format", "png"))
	stop()
	lines := records(t, &out, "stage.summary")
	if len(lines) != 2 || len(records(t, &out, "image.codec")) != 1 {
		t.Fatal(out.String())
	}
	for _, s := range lines {
		switch s["format"] {
		case "jpeg":
			if s["count"] != float64(1000) || s["decode_us"] != float64(321000) || s["encode_us"] != float64(15000) {
				t.Fatal(s)
			}
		case "png":
			if s["count"] != float64(2) || s["failed"] != float64(1) || s["slow"] != float64(1) || s["canceled"] != float64(1) {
				t.Fatal(s)
			}
		default:
			t.Fatal(s)
		}
	}
}

type blocked struct {
	release chan struct{}
	bytes.Buffer
}

type failFirstWrite struct {
	failed bool
	bytes.Buffer
}

func (w *failFirstWrite) Write(p []byte) (int, error) {
	if !w.failed {
		w.failed = true
		return 0, io.ErrClosedPipe
	}
	return w.Buffer.Write(p)
}

func TestSummaryWriteFailure(t *testing.T) {
	var out failFirstWrite
	stop := Start(&out, "info")
	Measure(context.Background(), "scan.archive", time.Now(), nil)
	stop()
	if out.Len() == 0 || len(records(t, &out.Buffer, "log.dropped")) != 1 {
		t.Fatal("lost summary was not reported")
	}
}

func (b *blocked) Write(p []byte) (int, error) { <-b.release; return b.Buffer.Write(p) }
func TestWriterCannotBlockRequests(t *testing.T) {
	b := &blocked{release: make(chan struct{})}
	stop := Start(b, "debug")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2000; i++ {
			Event(context.Background(), "sample", time.Now(), nil, slog.Int("i", i))
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		close(b.release)
		t.Fatal("producer blocked")
	}
	close(b.release)
	stop()
	if len(records(t, &b.Buffer, "log.dropped")) == 0 {
		t.Fatal("missing overflow report")
	}
}
func TestConcurrentSummary(t *testing.T) {
	var out bytes.Buffer
	stop := Start(&out, "info")
	mux := NewMux()
	mux.HandleFunc("GET /api/pages/{page}", func(w http.ResponseWriter, r *http.Request) {
		Note(r.Context(), slog.String("cache", "hit"))
		w.Write([]byte("abc"))
	})
	h := HTTP(mux)
	var workers sync.WaitGroup
	for range 32 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for range 64 {
				h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/pages/5", nil))
			}
		}()
	}
	workers.Wait()
	stop()
	s := records(t, &out, "http.summary")
	if len(s) != 1 || s[0]["count"] != float64(2048) || s[0]["bytes"] != float64(6144) || s[0]["cache_hits"] != float64(2048) {
		t.Fatal(out.String())
	}
}

func BenchmarkHTTP(b *testing.B) {
	for _, level := range []string{"bare", "info", "debug"} {
		b.Run(level, func(b *testing.B) {
			var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
			if level != "bare" {
				stop := Start(io.Discard, level)
				defer stop()
				h = HTTP(h)
			}
			r := httptest.NewRequest("GET", "/api/books", nil)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				h.ServeHTTP(httptest.NewRecorder(), r)
			}
		})
	}
}
