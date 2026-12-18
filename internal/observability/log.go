// Package observability owns the service's bounded, structured diagnostic stream.
// Event names, routes and attribute values must come from trusted code. Never pass
// a URL, query, user text, filesystem path or raw error as a log attribute.
package observability

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"log/slog"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mattn/go-sqlite3"
)

const slow = 500 * time.Millisecond
const burst = 10

var current atomic.Pointer[logger]

type logger struct {
	debug    bool
	log      *slog.Logger
	queue    chan []byte
	lost     atomic.Uint64
	mu       sync.Mutex
	limits   map[bucket]int
	started  time.Time
	minute   int
	totals   routeTotals
	pending  routeTotals
	activity *activity
	stages   map[stageKey]*stageSummary
}

type bucket struct{ event, route, result string }
type stageKey struct{ event, format string }
type stageSummary struct {
	timing
	decodeUS, encodeUS int64
}
type summary struct {
	timing
	latency                                   latencyHistogram
	hits, misses, shared, validated, rejected int
	bytes                                     int64
}
type timing struct {
	count, failed, canceled, slow int
	total, longest                time.Duration
}

// Only the consumer writes to the sink, including periodic summaries.
type sink struct {
	out  io.Writer
	lost *atomic.Uint64
}

func (s sink) Write(p []byte) (int, error) {
	n, err := s.out.Write(p)
	if err != nil || n != len(p) {
		s.lost.Add(1)
	}
	return n, err
}

func (s *timing) add(d time.Duration, result string) {
	s.count++
	s.total += d
	s.longest = max(d, s.longest)
	if d >= slow {
		s.slow++
	}
	switch result {
	case "canceled":
		s.canceled++
	case "failed", "aborted", "panic":
		s.failed++
	}
}

// Start installs one process-wide logger. Stop after the HTTP server and workers.
func Start(out io.Writer, level string) func() {
	l := &logger{
		started: time.Now(), debug: strings.EqualFold(level, "debug"), queue: make(chan []byte, 256),
		limits: make(map[bucket]int), totals: make(routeTotals), stages: make(map[stageKey]*stageSummary),
	}
	l.log = jsonLogger(l)
	current.Store(l)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		dest := sink{out, &l.lost}
		direct := jsonLogger(dest)
		for {
			select {
			case p := <-l.queue:
				dest.Write(p)
			case <-tick.C:
				l.flush(direct, time.Now(), false)
			case <-stop:
				for len(l.queue) > 0 {
					dest.Write(<-l.queue)
				}
				l.flush(direct, time.Now(), true)
				return
			}
		}
	}()
	return func() {
		current.CompareAndSwap(l, nil)
		close(stop)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
}

func Debug() bool { l := current.Load(); return l != nil && l.debug }

func jsonLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// Clone the encoded line, never retain a caller's mutable slices or error.
func (l *logger) Write(p []byte) (int, error) {
	if len(p) > 8192 || len(l.queue) == cap(l.queue) {
		l.lost.Add(1)
		return len(p), nil
	}
	select {
	case l.queue <- bytes.Clone(p):
	default:
		l.lost.Add(1)
	}
	return len(p), nil
}

func (l *logger) flush(out *slog.Logger, now time.Time, final bool) {
	l.mu.Lock()
	l.advance(now)
	if final {
		l.archive()
	}
	totals, stages, limits := l.pending, l.stages, l.limits
	l.pending, l.stages, l.limits = nil, make(map[stageKey]*stageSummary), make(map[bucket]int)
	l.mu.Unlock()
	for key, s := range totals {
		event := "http.summary"
		log := out
		if key.variant != "" {
			event = "page.summary"
			log = out.With("variant", key.variant)
		}
		r := s.traffic(key.route)
		log.Info(event, "route", r.Route, "count", r.Count, "failed", r.Failed, "rejected", r.Rejected,
			"canceled", r.Canceled, "slow", r.Slow, "bytes", r.Bytes, "cache_hits", s.hits, "cache_misses", s.misses,
			"shared", s.shared, "validated", s.validated, "avg_ms", r.AvgMS, "max_ms", r.MaxMS,
			"slow_canceled", r.SlowCanceled, "latency_samples", r.LatencySamples, "p95_ms", r.P95MS, "p99_ms", r.P99MS)
	}
	for k, s := range stages {
		out.Info("stage.summary", "event", k.event, "format", k.format, "count", s.count, "failed", s.failed,
			"canceled", s.canceled, "slow", s.slow, "avg_ms", ms(s.total/time.Duration(s.count)), "max_ms", ms(s.longest),
			"decode_us", s.decodeUS, "encode_us", s.encodeUS)
	}
	for k, n := range limits {
		if n > burst {
			out.Warn("log.suppressed", "event", k.event, "route", k.route, "result", k.result, "count", n-burst)
		}
	}
	if n := l.lost.Swap(0); n > 0 {
		out.Warn("log.dropped", "count", n)
	}
}

// Aggregate every attempt before sampling details. Only code-defined events
// and registered image formats are dimensions, never file or request IDs.
func (l *logger) measure(event, result string, d time.Duration, fields []slog.Attr) {
	key := stageKey{event: event}
	var decode, encode int64
	for _, a := range fields {
		switch a.Key {
		case "format":
			key.format = a.Value.String()
		case "decode_us":
			decode = a.Value.Int64()
		case "encode_us":
			encode = a.Value.Int64()
		}
	}
	l.mu.Lock()
	s := l.stages[key]
	if s == nil {
		s = &stageSummary{}
		l.stages[key] = s
	}
	s.add(d, result)
	s.decodeUS += decode
	s.encodeUS += encode
	l.mu.Unlock()
}

func (l *logger) allow(key bucket) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.limits[key]++
	return l.limits[key] <= burst
}

func Elapsed(key string, start time.Time) slog.Attr { return slog.Float64(key, ms(time.Since(start))) }
func ms(d time.Duration) float64                    { return float64(d.Microseconds()) / 1000 }

// Event is for job boundaries. Measure retains individual hot-path events only
// for failures, slow operations and debug sessions.
func Event(ctx context.Context, name string, start time.Time, err error, fields ...slog.Attr) {
	record(ctx, name, start, err, false, "", fields)
}

func Measure(ctx context.Context, name string, start time.Time, err error, fields ...slog.Attr) {
	record(ctx, name, start, err, true, "", fields)
}

// Warn reports recoverable outcomes without attributing a server stack to them.
func Warn(ctx context.Context, name, result string, fields ...slog.Attr) {
	record(ctx, name, time.Now(), nil, false, result, fields)
}
func record(ctx context.Context, name string, start time.Time, err error, hot bool, warning string, fields []slog.Attr) {
	l := current.Load()
	if l == nil {
		return
	}
	d := time.Since(start)
	level, result := slog.LevelInfo, "ok"
	switch {
	case warning != "":
		level, result = slog.LevelWarn, warning
	case errors.Is(err, context.Canceled):
		level, result = slog.LevelDebug, "canceled"
	case err != nil:
		level, result = slog.LevelError, "failed"
	case hot && d >= slow:
		level, result = slog.LevelWarn, "slow"
	case hot:
		level = slog.LevelDebug
	}
	if hot {
		l.measure(name, result, d, fields)
	}
	if level == slog.LevelDebug && !l.debug {
		return
	}
	if (level >= slog.LevelWarn || level == slog.LevelInfo && !l.debug) && !l.allow(bucket{name, "", result}) {
		return
	}
	fields = append(fields, slog.String("result", result), slog.Float64("duration_ms", ms(d)))
	if t := traceOf(ctx); t != nil {
		fields = append(fields, slog.String("request_id", t.id))
	}
	if level == slog.LevelError {
		fields = append(fields, failure(err, stack(callers()))...)
	}
	l.log.LogAttrs(ctx, level, name, fields...)
}

// Use known causes and numeric codes. Raw errors can embed credentials, SQL,
// book titles, absolute paths, process output and even whole request URLs.
func failure(err error, frames string) []slog.Attr {
	cause := "internal"
	var errno syscall.Errno
	var corrupt flate.CorruptInputError
	var db sqlite3.Error
	var exit *exec.ExitError
	switch {
	case errors.Is(err, fs.ErrPermission):
		cause = "permission_denied"
	case errors.Is(err, fs.ErrNotExist):
		cause = "not_found"
	case errors.Is(err, context.DeadlineExceeded):
		cause = "deadline_exceeded"
	case errors.Is(err, io.ErrUnexpectedEOF):
		cause = "unexpected_eof"
	case errors.Is(err, io.EOF):
		cause = "eof"
	case errors.Is(err, io.ErrShortWrite):
		cause = "short_write"
	case errors.Is(err, sql.ErrNoRows):
		cause = "no_rows"
	case errors.Is(err, zip.ErrFormat):
		cause = "invalid_archive"
	case errors.Is(err, zip.ErrChecksum):
		cause = "archive_checksum"
	case errors.As(err, &corrupt):
		cause = "corrupt_deflate"
	case errors.Is(err, image.ErrFormat):
		cause = "invalid_image"
	case errors.Is(err, exec.ErrNotFound):
		cause = "missing_executable"
	case errors.As(err, &exit):
		cause = "exit_" + strconv.Itoa(exit.ExitCode())
	case errors.As(err, &errno):
		cause = errno.Error()
	case errors.As(err, &db):
		cause = fmt.Sprintf("sqlite_%d: %s", db.ExtendedCode, db.Code.Error())
	case err != nil:
		// Only fixed diagnostics, never a partial match on external messages.
		switch msg := err.Error(); msg {
		case "invalid JPEG input", "invalid progressive JPEG band", "cannot encode JPEG", "cannot transcode JPEG", "cannot decode jpeg thumbnail", "cannot decode png thumbnail", "invalid thumbnail dimensions", "image too large for full-frame decoding", "unsupported thumbnail format", "cannot convert page image to PNG", "incomplete image", "封面页不存在",
			"invalid WebP input", "cannot encode WebP page", "invalid WebP size", "invalid WebP animation", "cannot decode WebP frame", "encoded AVIF too large", "encoded image too large", "encoded image size mismatch", "invalid encoded image size", "cannot allocate AVIF decoder", "invalid AVIF header", "cannot decode AVIF frame", "cannot resize AVIF frame", "cannot convert AVIF frame",
			"archive contains no readable pages", "压缩包仅含视频，没有漫画页", "ZIP 目录与文件头不一致，请检查归档",
			"ComicInfo.xml 超出大小限制", "PDF 页面或资料过大", "PDF 没有可读页面", "page count changed", "missing PDF page size", "分析期间文件发生变化，请重新扫描", "读取期间文件发生变化", "EPUB 没有可读页面", "sql: database is closed", "sql: transaction has already been committed or rolled back":
			cause = msg
		}
	}
	return []slog.Attr{slog.String("error", cause), slog.String("error_type", fmt.Sprintf("%T", err)), slog.String("stack", frames)}
}

// CallersFrames gives symbolic stack locations without panic data or arguments.
func callers() []uintptr {
	var pc [20]uintptr
	return pc[:runtime.Callers(2, pc[:])]
}
func stack(pc []uintptr) string {
	if len(pc) == 0 {
		return ""
	}
	f := runtime.CallersFrames(pc)
	var b strings.Builder
	for {
		frame, more := f.Next()
		if !strings.HasPrefix(frame.Function, "hamango/internal/observability.") || strings.HasSuffix(frame.File, "_test.go") {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "%s %s:%d", strings.TrimPrefix(frame.Function, "hamango/internal/"), filepath.Base(frame.File), frame.Line)
		}
		if !more || b.Len() > 1800 {
			break
		}
	}
	return b.String()
}
