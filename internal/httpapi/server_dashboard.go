package httpapi

import (
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
	"hamango/internal/scan"
)

func registerServerDashboard(mux routes, lib *catalog.Library, tags *catalog.Tags, jobs *scan.Jobs, covers *reader.Covers, accounts *access.Accounts) {
	mux.HandleFunc("GET /api/admin/overview", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", 403)
			return
		}
		start := time.Now()
		stats, err := lib.LibraryStats()
		if err != nil {
			obs.Fail(w, err, "无法读取书库统计", 500)
			return
		}
		users, err := accounts.UserCount(r.Context())
		if err != nil {
			obs.Fail(w, err, "无法读取用户统计", 500)
			return
		}
		counts := map[string]int64{"libraries": int64(len(stats)), "users": int64(users), "books": 0, "series": 0, "bytes": 0, "pages": 0}
		for _, s := range stats {
			counts["books"] += int64(s.Books)
			counts["series"] += int64(s.Series)
			counts["bytes"] += s.Bytes
			counts["pages"] += int64(s.Pages)
		}
		obs.Note(r.Context(), obs.Elapsed("query_ms", start))
		writeJSON(w, r, counts, false)
	})

	mux.HandleFunc("GET /api/admin/dashboard", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", http.StatusForbidden)
			return
		}
		start := time.Now()
		q := r.URL.Query()
		from, until, ok := activityRange(q)
		bucket := 60
		switch {
		case !ok || len(q["window"]) > 1 || from != 0 && (q.Has("window") || from%60000 != 0 || until%60000 != 0):
			http.Error(w, "无效的统计时间", 400)
			return
		case from != 0:
		case q.Get("window") == "24h":
			from = start.Truncate(time.Hour).Add(-23 * time.Hour).UnixMilli()
			until = start.UnixMilli() + 1
		case !q.Has("window") || q.Get("window") == "30m":
			bucket = 1
			from = start.Truncate(time.Minute).Add(-29 * time.Minute).UnixMilli()
			until = start.UnixMilli() + 1
		default:
			http.Error(w, "无效的统计时间", 400)
			return
		}
		step := time.Now()
		libraries, err := lib.LibraryStats()
		obs.Note(r.Context(), obs.Elapsed("libraries_ms", step))
		if err != nil {
			obs.Fail(w, err, "无法读取书库统计", http.StatusInternalServerError)
			return
		}
		step = time.Now()
		tasks, err := jobs.RecentSummaries(r.Context())
		obs.Note(r.Context(), obs.Elapsed("tasks_ms", step))
		if err != nil {
			obs.Fail(w, err, "无法读取任务记录", http.StatusInternalServerError)
			return
		}
		step = time.Now()
		cache, err := covers.CacheStatus()
		obs.Note(r.Context(), obs.Elapsed("cache_status_ms", step))
		if err != nil {
			obs.Fail(w, err, "无法读取图片缓存占用", http.StatusInternalServerError)
			return
		}
		indexes := lib.IndexMemory(tags)
		memoryCache := covers.MemoryCache()
		step = time.Now()
		traffic, err := obs.ReadTraffic(r.Context(), from, until, bucket)
		obs.Note(r.Context(), obs.Elapsed("traffic_ms", step))
		if err != nil {
			obs.Fail(w, err, "无法读取接口统计", 500)
			return
		}
		process := obs.CurrentProcess()
		var last obs.ProcessSample
		if n := len(process.Samples); n > 0 {
			last = process.Samples[n-1]
		}
		obs.Note(r.Context(), obs.Elapsed("query_ms", start), slog.Int("process_samples", len(process.Samples)),
			slog.Bool("cpu_available", last.CPUPercent != nil), slog.Bool("rss_available", last.RSSBytes > 0),
			slog.String("memory_source", process.Memory.Source))
		writeJSON(w, r, map[string]any{
			"updated": time.Now().UnixMilli(), "libraries": libraries, "tasks": tasks,
			"cache": cache, "process": process, "traffic": traffic,
			"indexes": indexes, "memoryCache": memoryCache,
		}, true)
	})
}

func optionalPositive(q url.Values, name string) (int64, bool) {
	if !q.Has(name) {
		return 0, true
	}
	n, err := strconv.ParseInt(q.Get(name), 10, 64)
	return n, err == nil && n > 0 && len(q[name]) == 1
}

// Local calendar days can span 23 or 25 hours at daylight-saving boundaries.
func activityRange(q url.Values) (int64, int64, bool) {
	from, a := optionalPositive(q, "from")
	until, b := optionalPositive(q, "until")
	return from, until, a && b && (from == 0 && until == 0 || from > 0 && until > from && until-from <= (25*time.Hour).Milliseconds())
}
