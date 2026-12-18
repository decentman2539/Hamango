package observability

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Go 1.22 has no Request.Pattern. Capture only registered patterns, including
// nested routers after authentication. Never derive a route from the URL.
type Mux struct{ *http.ServeMux }

func NewMux() *Mux { return &Mux{http.NewServeMux()} }
func (m *Mux) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	m.Handle(pattern, http.HandlerFunc(h))
}
func (m *Mux) Handle(pattern string, h http.Handler) {
	m.ServeMux.Handle(pattern, &registeredRoute{pattern, h})
}

type registeredRoute struct {
	pattern string
	http.Handler
}

func (h *registeredRoute) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if t := traceOf(r.Context()); t != nil {
		t.route = h.pattern
	}
	h.Handler.ServeHTTP(w, r)
}

// TraceRejectedRoute matches a request stopped before dispatch. Use only our
// registrations: ServeMux.Handler can also return a redirect with a URL path.
func TraceRejectedRoute(r *http.Request, handlers ...http.Handler) {
	t := traceOf(r.Context())
	if t == nil {
		return
	}
	for _, handler := range handlers {
		mux, ok := handler.(*Mux)
		if !ok {
			continue
		}
		h, _ := mux.Handler(r)
		if route, ok := h.(*registeredRoute); ok && strings.Contains(route.pattern, " ") && route.pattern != "GET /" {
			t.route = route.pattern
			return
		}
	}
}

type traceKey struct{}
type trace struct {
	key              *keyCalls
	id, route, cache string
	fields           []slog.Attr
}

func traceOf(ctx context.Context) *trace { t, _ := ctx.Value(traceKey{}).(*trace); return t }

// Note annotates the final request record in the handler goroutine.
func Note(ctx context.Context, fields ...slog.Attr) {
	if t := traceOf(ctx); t != nil {
		for _, a := range fields {
			if a.Key == "cache" {
				t.cache = a.Value.String()
				continue
			}
			replaced := false
			for i := range t.fields {
				if t.fields[i].Key == a.Key {
					t.fields[i] = a
					replaced = true
					break
				}
			}
			if !replaced {
				t.fields = append(t.fields, a)
			}
		}
	}
}

var sequence atomic.Uint64
var prefix = func() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(b[:])
}()

type response struct {
	http.ResponseWriter
	start     time.Time
	timing    bool
	first     time.Duration
	status    int
	bytes     int64
	err       error
	operation string
	frames    []uintptr
}

func (w *response) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *response) mark(code int) {
	if w.status == 0 && (code >= 200 || code == 101) {
		w.status = code
		w.first = time.Since(w.start)
		if w.timing {
			w.Header().Set("Server-Timing", "hamango;dur="+strconv.FormatFloat(ms(w.first), 'f', 3, 64)+";desc=\""+w.Header().Get("X-Request-ID")+"\"")
		}
		if code >= 500 && w.frames == nil {
			w.frames = callers()
		}
	}
}
func (w *response) WriteHeader(code int) { w.mark(code); w.ResponseWriter.WriteHeader(code) }
func (w *response) Write(p []byte) (int, error) {
	w.mark(200)
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	if err != nil {
		Failed(w, err, "write")
	}
	return n, err
}

// Keep net/http's sendfile fast path. Avoid double counting on fallback.
func (w *response) ReadFrom(r io.Reader) (int64, error) {
	if dst, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		w.mark(200)
		n, err := dst.ReadFrom(r)
		w.bytes += n
		if err != nil {
			Failed(w, err, "stream")
		}
		return n, err
	}
	return io.Copy(struct{ io.Writer }{w}, r)
}
func (w *response) FlushError() error {
	w.mark(200)
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if err != nil {
		Failed(w, err, "flush")
	}
	return err
}
func (w *response) Flush() { _ = w.FlushError() }

// Failed records the first failure even when headers have already been sent.
func Failed(w http.ResponseWriter, err error, operation string) {
	if rw, ok := w.(*response); ok && rw.err == nil {
		rw.err, rw.operation, rw.frames = err, operation, callers()
	}
}
func Fail(w http.ResponseWriter, err error, operation string, code int) {
	Failed(w, err, operation)
	http.Error(w, operation, code)
}

func HTTP(app http.Handler) http.Handler {
	return http.HandlerFunc(func(dst http.ResponseWriter, r *http.Request) {
		l := current.Load()
		if l == nil {
			app.ServeHTTP(dst, r)
			return
		}
		w := &response{ResponseWriter: dst, start: time.Now(), timing: r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/")}
		t := &trace{id: prefix + "-" + strconv.FormatUint(sequence.Add(1), 36), route: "unmatched"}
		dst.Header().Set("X-Request-ID", t.id)
		defer func() {
			p := recover()
			aborted := p == http.ErrAbortHandler
			if aborted && w.frames == nil {
				w.frames = callers()
				w.operation = "abort"
			}
			if p != nil && !aborted {
				Failed(w, errors.New("panic"), "panic")
				if w.status == 0 {
					w.Header().Del("Content-Encoding")
					w.Header().Del("Content-Length")
					http.Error(w, "Internal Server Error", 500)
				} else {
					aborted = true
				}
			}
			l.finish(w, r, t, p)
			if aborted {
				panic(http.ErrAbortHandler)
			}
		}()
		app.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), traceKey{}, t)))
	})
}
func (l *logger) finish(w *response, r *http.Request, t *trace, p any) {
	now := time.Now()
	d := now.Sub(w.start)
	level, result := slog.LevelDebug, "ok"
	switch {
	case p != nil && p != http.ErrAbortHandler:
		level, result = slog.LevelError, "panic"
	case errors.Is(r.Context().Err(), context.Canceled) || errors.Is(w.err, context.Canceled):
		result = "canceled"
	case p == http.ErrAbortHandler:
		level, result = slog.LevelError, "aborted"
	case w.err != nil || w.status >= 500:
		level, result = slog.LevelError, "failed"
	case w.status >= 400:
		level, result = slog.LevelWarn, "rejected"
	case d >= slow:
		level, result = slog.LevelWarn, "slow"
	case w.status == 202:
		level, result = slog.LevelInfo, "accepted"
	}
	if w.status == 0 && result != "canceled" && result != "aborted" {
		w.status = 200
	}
	// net/http accepts HEAD writes to calculate headers but drops the body.
	if r.Method == http.MethodHead {
		w.bytes = 0
	}
	l.mu.Lock()
	l.advance(now)
	if t.key != nil && strings.Contains(t.route, " ") && t.route != "GET /" {
		route := t.route
		if r.Method == http.MethodHead {
			route = "HEAD " + strings.TrimPrefix(route, "GET ")
		}
		t.key.add(KeyCall{At: now.UnixMilli(), Route: route, Status: w.status, Result: result})
	}
	s := l.totals[t.route]
	if s == nil {
		s = &summary{}
		l.totals[t.route] = s
	}
	s.add(d, result)
	switch t.cache {
	case "hit", "memory", "disk":
		s.hits++
	case "miss":
		s.misses++
	case "shared":
		s.shared++
	case "validated":
		s.validated++
	}
	s.bytes += w.bytes
	if result == "rejected" {
		s.rejected++
	}
	l.mu.Unlock()
	if level == slog.LevelDebug && !l.debug {
		return
	}
	if level != slog.LevelDebug && !l.allow(bucket{"http.request", t.route, result}) {
		return
	}
	if t.cache != "" {
		t.fields = append(t.fields, slog.String("cache", t.cache))
	}
	method := r.Method
	switch method {
	case "GET", "HEAD", "PUT", "PATCH", "POST", "DELETE", "OPTIONS":
	default:
		method = "other"
	}
	fields := append(t.fields, slog.String("method", method), slog.Int64("content_length", r.ContentLength), slog.String("request_id", t.id), slog.String("route", t.route), slog.String("result", result), slog.Int("status", w.status), slog.Int64("bytes", w.bytes), slog.Float64("duration_ms", ms(d)), slog.Float64("first_write_ms", ms(w.first)))
	if enc := w.Header().Get("Content-Encoding"); enc == "gzip" || enc == "br" {
		fields = append(fields, slog.String("encoding", enc))
	}
	if level == slog.LevelError {
		fields = append(fields, slog.String("operation", w.operation))
		fields = append(fields, failure(w.err, stack(w.frames))...)
	}
	l.log.LogAttrs(r.Context(), level, "http.request", fields...)
}

// net/http diagnostic lines can contain arbitrary request data.
type serverWriter struct{}

func (serverWriter) Write(p []byte) (int, error) {
	reason := "protocol"
	switch {
	case bytes.Contains(p, []byte("TLS handshake")):
		reason = "tls_handshake"
	case bytes.Contains(p, []byte("superfluous response.WriteHeader")):
		reason = "duplicate_header"
	case bytes.Contains(p, []byte("Accept error")):
		reason = "accept"
	}
	Warn(context.Background(), "http.server", reason)
	return len(p), nil
}
func ServerLog() *log.Logger { return log.New(serverWriter{}, "", 0) }
