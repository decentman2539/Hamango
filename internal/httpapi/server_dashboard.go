package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
	"hamango/internal/scan"
)

func registerServerDashboard(mux routes, lib *catalog.Library, tags *catalog.Tags, jobs *scan.Jobs, covers *reader.Covers) {
	mux.HandleFunc("GET /api/admin/dashboard", func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r).Admin {
			http.Error(w, "需要管理员权限", http.StatusForbidden)
			return
		}
		start := time.Now()
		libraries, err := lib.LibraryStats()
		if err != nil {
			obs.Fail(w, err, "无法读取书库统计", http.StatusInternalServerError)
			return
		}
		tasks, err := jobs.RecentSummaries(r.Context())
		if err != nil {
			obs.Fail(w, err, "无法读取任务记录", http.StatusInternalServerError)
			return
		}
		cache, err := covers.CacheStatus()
		if err != nil {
			obs.Fail(w, err, "无法读取图片缓存占用", http.StatusInternalServerError)
			return
		}
		indexes := lib.IndexMemory(tags)
		memoryCache := covers.MemoryCache()
		traffic := obs.RecentTraffic()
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
