package catalog

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

func TestWorkPreviewWriteFailure(t *testing.T) {
	s, lib, _, _, _ := recommendationFixture(t)
	ctx := context.Background()
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	raw := workImage(53, 20, false)
	stop := obs.Start(&logs, "info")
	err := s.matchWorks(ctx, lib, func(Book, string) WorkPreviews {
		return fullPreviewStore{func(context.Context, int) ([]byte, error) { return raw, nil }}
	}, &workCache{})
	stop()
	if err != nil || strings.Contains(logs.String(), "private-") {
		t.Fatal("optional cache error escaped", err)
	}
	decoder := json.NewDecoder(&logs)
	var first, aliases, editions map[string]any
	if decoder.Decode(&first) != nil || first["msg"] != "cache.index_previews" || first["book_id"] == nil ||
		decoder.Decode(&aliases) != nil || aliases["msg"] != "index.work_aliases" || aliases["generated"] != float64(2) ||
		aliases["preview_errors"] != float64(2) || aliases["failed_pages"] != float64(0) ||
		decoder.Decode(&editions) != nil || editions["msg"] != "index.work_editions" || editions["preview_errors"] != float64(0) {
		t.Fatal("incorrect per-phase cache diagnostics", first, aliases, editions)
	}
	// A failed preview write must not invalidate the successful samples.
	if err := s.matchWorks(ctx, lib, testWorkPages(func(context.Context, Book, int) ([]byte, error) {
		t.Error("retried a book after a cache write failure")
		return raw, nil
	}), &workCache{}); err != nil {
		t.Fatal(err)
	}
}

type samplePages func(context.Context, int) ([]byte, error)

func (p samplePages) Page(ctx context.Context, n int) ([]byte, error) { return p(ctx, n) }
func (p samplePages) DecodePage(ctx context.Context, n int, decode func([]byte, image.Image) error) error {
	data, err := p(ctx, n)
	if err != nil {
		return err
	}
	return decode(data, nil)
}
func (p samplePages) Close() {}
func testWorkPages(preview func(context.Context, Book, int) ([]byte, error)) workPreview {
	return func(b Book, _ string) WorkPreviews {
		return samplePages(func(ctx context.Context, n int) ([]byte, error) { return preview(ctx, b, n) })
	}
}
func workImage(seed, scale int, mark bool) []byte {
	im := image.NewGray(image.Rect(0, 0, 16*scale, 16*scale))
	for y := 0; y < im.Rect.Dy(); y++ {
		for x := 0; x < im.Rect.Dx(); x++ {
			a, b := x/scale, y/scale
			c := byte((a*seed + b*37 + a*b*7) % 256)
			if mark && a > 11 && b < 4 {
				c = 255
			}
			im.Pix[y*im.Stride+x] = c
		}
	}
	var out bytes.Buffer
	jpeg.Encode(&out, im, nil)
	return out.Bytes()
}

func TestPageEvidence(t *testing.T) {
	sample := func(seed, scale int, mark bool) pagePrint {
		p, err := fingerprint(workImage(seed, scale, mark))
		if err != nil || p == (pagePrint{}) {
			t.Fatal(err)
		}
		return p
	}
	a, b, c := sample(13, 4, false), sample(78, 5, false), sample(123, 6, false)
	x, y := sample(13, 8, true), sample(78, 4, true)
	if !samePages(workPrint{a, b, c}, workPrint{c, c, x, {}, y}, 50) {
		t.Fatal("missed translated, shifted pages")
	}
	for _, other := range []workPrint{{a, a, x}, {b, a}, {c}, {}} {
		if samePages(workPrint{a, b, c}, other, 50) {
			t.Fatal("one repeated page or reversed pages are not evidence")
		}
	}
}

func touchSampleFile(t *testing.T, b *Book) {
	t.Helper()
	tm := b.version.Modified.Add(2 * time.Second)
	if err := os.Chtimes(b.Path, tm, tm); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(b.Path)
	if err != nil {
		t.Fatal(err)
	}
	b.version.Modified = info.ModTime()
	b.version.Stamp = archive.FileVersion(info)
}

func TestWorkReusesIndexedBodyWindows(t *testing.T) {
	s, lib, _, a, b := recommendationFixture(t)
	ctx := context.Background()
	for i := range lib.books {
		book := &lib.books[i]
		book.Title = "Orbit 1"
		book.Pages = 9
		book.ads, _ = newMask([]int{2, 5}, book.Pages)
	}
	var blank bytes.Buffer
	if err := jpeg.Encode(&blank, image.NewGray(image.Rect(0, 0, 64, 64)), nil); err != nil {
		t.Fatal(err)
	}
	preview := testWorkPages(func(_ context.Context, book Book, n int) ([]byte, error) {
		if book.IsAd(n) {
			t.Errorf("read ad page %d", n)
		}
		if n == 6 {
			return blank.Bytes(), nil
		}
		return workImage(37*n, 4, false), nil
	})
	stop := startImageSearch(t, lib, t.TempDir(), preview)
	setImageLibrary(t, lib, lib.primaryID, true)
	awaitIndex(t, func() bool { return lib.ImageSearchStatus(func(string) bool { return true }).Indexed == 2 })
	stop()

	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	var cache workCache
	if err := s.matchWorks(ctx, lib, func(book Book, stamp string) WorkPreviews {
		t.Error("opened an indexed volume", book.ID)
		return preview(book, stamp)
	}, &cache); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{a, b} {
		book := s.recommendations.books[id]
		// Windows are in body order. A blank page keeps its slot in the
		// opening; the short final window is padded with three zero prints.
		for i, n := range []int{1, 3, 4, 0, 7, 8, 9, 0, 0, 0} {
			var want pagePrint
			if n != 0 {
				want, _ = fingerprint(workImage(37*n, 4, false))
			}
			if got, ok := cache.windows.page(book, i+1); !ok || got != want {
				t.Fatalf("body position %d: got %x (present %t), want %x", i+1, got, ok, want)
			}
		}
	}
}

func TestWorkAliasRefresh(t *testing.T) {
	var cache workCache
	s, lib, root, a, b := recommendationFixture(t)
	workFixture(t, root, "Orbit 2.cbz")
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, book := range lib.List() {
		title := map[string]string{a: "星の海 1", b: "Orbit 1"}[book.ID]
		if title == "" {
			title = "Orbit 2"
		}
		if _, err := lib.PatchMetadata(book.ID, map[string]*string{"title": &title}); err != nil {
			t.Fatal(err)
		}
		if err := s.Replace(book.ID, []string{"艺术家:A", book.ID}); err != nil {
			t.Fatal(err)
		}
	}
	all := func(string) bool { return true }
	var calls atomic.Int32
	preview := func(ctx context.Context, book Book, page int) ([]byte, error) {
		calls.Add(1)
		if book.Title == "Orbit 2" {
			page += 10
		}
		return workImage(27*page, 6, false), nil
	}
	lib.mu.Lock()
	for i := range lib.books {
		lib.books[i].Pages = 5
	}
	lib.mu.Unlock()
	refresh := func() {
		t.Helper()
		if err := s.WarmRecommendations(ctx, lib); err != nil {
			t.Fatal(err)
		}
		before, catalog := s.WorkVersion(), lib.Version()
		if err := s.matchWorks(ctx, lib, testWorkPages(preview), &cache); err != nil {
			t.Fatal(err)
		}
		if s.WorkVersion() < before+2 || lib.Version() != catalog {
			t.Fatal("alias and edition publications must notify open collections independently of scans")
		}
	}
	refresh()
	if calls.Load() != 15 {
		t.Fatal(calls.Load())
	}
	refresh()
	if calls.Load() != 15 {
		t.Fatal("redecoded cached pages", calls.Load())
	}
	lib.mu.Lock()
	touchSampleFile(t, &lib.books[lib.byID[a]])
	lib.booksChanged("")
	lib.mu.Unlock()
	refresh()
	if calls.Load() != 20 {
		t.Fatal("expected only five pages of replacement to be rendered", calls.Load())
	}
	var id string
	for _, q := range []string{"星の海", "orbit"} {
		items, n, err := s.WorkSeriesPage(ctx, lib, all, CollectionFilter{Query: q, Tags: []string{a, b}}, 0, 24)
		if err != nil || n != 1 || items[0].Count != 2 || id != "" && items[0].ID != id {
			t.Fatalf("alias %q: %+v %v", q, items, err)
		}
		id = items[0].ID
	}
	rec, err := s.Recommendations(ctx, lib, a, 1, all, 8)
	if err != nil || len(rec) != 1 || rec[0].CollectionID != id || rec[0].ID == b {
		t.Fatal(rec, err)
	}
	if err := s.Replace(a, []string{"艺术家:B"}); err != nil {
		t.Fatal(err)
	}
	refresh()
	if _, n, err := s.WorkSeriesPage(ctx, lib, all, CollectionFilter{Query: "星の海"}, 0, 24); n != 0 || err != nil {
		t.Fatal("stale alias", n, err)
	}
}

func TestUncreditedAliasesAndHiddenBridge(t *testing.T) {
	ctx := context.Background()
	var idx recommendationIndex
	a := indexRecommendation(recommendationInput{id: "a", title: "Orbit 1", library: "open", writer: "A"}, nil)
	b := indexRecommendation(recommendationInput{id: "b", title: "旅程 2", library: "hidden"}, nil)
	c := indexRecommendation(recommendationInput{id: "c", title: "Journey 3", library: "open", writer: "B"}, nil)
	if err := idx.publish(ctx, []*indexedBook{a, b, c}, nil, true); err != nil {
		t.Fatal(err)
	}
	_, groups, candidates := idx.workCandidates()
	if len(candidates) != 3 {
		t.Fatalf("missing candidates: %d", len(candidates))
	}
	var p workPrint
	for i := range p {
		p[i], _ = fingerprint(workImage(31*(i+1), 4, false))
	}
	idx.links, _ = matchGroups(ctx, groups, map[string]*workPrint{"a": &p, "b": &p, "c": &p}, nil, nil)
	if f := idx.family(a.workID, func(string) bool { return true }); len(f.books) != 3 {
		t.Fatal("missed multilingual volumes", len(f.books))
	}
	if f := idx.family(a.workID, func(l string) bool { return l != "hidden" }); len(f.books) != 1 {
		t.Fatal("hidden witness bridged visible works")
	}
}

// Isolate candidate matching from archive decoding and catalog I/O.
func BenchmarkWorkMatches50k(b *testing.B) {
	rng := rand.New(rand.NewPCG(1, 2))
	groups := map[string][]*indexedBook{}
	prints := map[string]*workPrint{}
	for i := 0; i < 50000; i++ {
		id := fmt.Sprintf("%064x", i)
		item := &indexedBook{workID: id, stem: id, recommendationInput: recommendationInput{id: id}}
		groups[""] = append(groups[""], item)
		if i%3 != 0 {
			creator := fmt.Sprint(i / 16)
			item.creators = []string{creator}
			groups[creator] = append(groups[creator], item)
		}
		var p workPrint
		for j := range p {
			for k := range p[j] {
				p[j][k] = byte(rng.Uint32())
			}
		}
		prints[id] = &p
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		evidence, _ := titleEvidence(context.Background(), groups)
		_, stats := matchGroups(context.Background(), groups, prints, evidence, nil)
		b.ReportMetric(float64(stats.pairs), "pairs/op")
	}
}

func TestWorkPrintWithoutFileStamp(t *testing.T) {
	b := Book{Bytes: 43}
	v := recommendationFields(&b)
	b.Bytes++
	if v == recommendationFields(&b) {
		t.Fatal("unstamped file replacement would reuse signatures")
	}
}

func TestWorkLargeGroup(t *testing.T) {
	books := make([]*indexedBook, 130)
	prints := map[string]*workPrint{}
	for i := range books {
		id := fmt.Sprintf("%03d", i)
		books[i] = &indexedBook{workID: id, stem: id, recommendationInput: recommendationInput{id: id}}
		p := &workPrint{}
		p[0], _ = fingerprint(workImage(51, 4, false))
		if i == 128 || i == 129 {
			p[1+i%2], _ = fingerprint(workImage(91, 5, i == 129))
		}
		prints[id] = p
	}
	for _, key := range []string{"artist:a", ""} {
		var cache workCache
		graph, stats := matchGroups(context.Background(), map[string][]*indexedBook{key: books}, prints, nil, &cache)
		if key == "" && cache.global != nil {
			t.Fatal("retained an unbounded set of common cover collisions")
		}
		if stats.links != 1 || len(graph["128"]) != 1 || graph["128"][0].to.id != "129" || stats.pairs > len(books)*16*16+32 {
			t.Fatalf("large group %q: links %d pairs %d", key, stats.links, stats.pairs)
		}
	}
}

func TestWorkCompilationAliasExpansion(t *testing.T) {
	var cache workCache
	s, lib, root, _, _ := recommendationFixture(t)
	titles := []string{"Voyage 1-4", "星空 4", "星空 5", "夜空 4", "星空 6", "Viaje 1-4"}
	for i := 2; i < len(titles); i++ {
		workFixture(t, root, fmt.Sprintf("new%d.cbz", i))
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for i, b := range lib.List() {
		title := titles[i]
		ids[title] = b.ID
		if _, err := lib.PatchMetadata(b.ID, map[string]*string{"title": &title}); err != nil {
			t.Fatal(err)
		}
		tags := []string{"艺术家:A", "团队:X"}
		switch title {
		case "星空 5":
			tags = []string{"团队:X"}
		case "星空 6":
			tags = []string{"艺术家:B"}
		}
		if err := s.Replace(b.ID, tags); err != nil {
			t.Fatal(err)
		}
	}
	lib.mu.Lock()
	for i := range lib.books {
		b := &lib.books[i]
		b.Pages = 55
		if b.Title == "Voyage 1-4" || b.Title == "Viaje 1-4" {
			b.Pages = 191
		}
	}
	lib.mu.Unlock()
	ctx := context.Background()
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	preview := func(_ context.Context, b Book, page int) ([]byte, error) {
		calls.Add(1)
		seed := map[string]int{"Voyage 1-4": 1, "Viaje 1-4": 1, "星空 4": 2, "星空 5": 3, "夜空 4": 4, "星空 6": 5}[b.Title]
		if page >= 137 && page <= 141 {
			if b.Title == "Voyage 1-4" {
				seed, page = 2, page-136
			}
		}
		im := image.NewGray(image.Rect(0, 0, 16, 16))
		rng := rand.New(rand.NewPCG(uint64(seed), uint64(page)))
		for i := range im.Pix {
			im.Pix[i] = byte(rng.Uint32())
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, im, nil); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes(), nil
	}
	check := func(want int) {
		t.Helper()
		if err := s.matchWorks(ctx, lib, testWorkPages(preview), &cache); err != nil {
			t.Fatal(err)
		}
		idx := &s.recommendations
		start := idx.books[ids["Viaje 1-4"]]
		f := idx.family(start.workID, func(string) bool { return true })
		got := map[string]bool{}
		for _, b := range f.books {
			got[b.title] = true
		}
		if len(got) != want || got["夜空 4"] || got["星空 6"] {
			t.Errorf("indirect titles, conflicts or extra volume: %v", got)
		}
	}
	check(4)
	if calls.Load() <= 30 || calls.Load() > 4*30+20 {
		t.Errorf("expected bounded compilation check, got %d reads", calls.Load())
	}
	calls.Store(0)
	check(4)
	if calls.Load() != 0 {
		t.Errorf("reread %d cached pages", calls.Load())
	}
	if err := s.Replace(ids["星空 4"], []string{"艺术家:Other"}); err != nil {
		t.Fatal(err)
	}
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	check(2)
	// The previous short volume and its unrelated neighbour shared a
	// window. Removing the latter must retire the last cached excerpt.
	if err := s.Replace(ids["夜空 4"], []string{"艺术家:Else"}); err != nil {
		t.Fatal(err)
	}
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	check(2)
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM work_prints WHERE first_page=137").Scan(&n); err != nil || n != 0 {
		t.Errorf("obsolete excerpts: %v, %v", n, err)
	}
}

func TestWorkPrintWindowMigration(t *testing.T) {
	path := t.TempDir() + "/index.db"
	db, err := OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec("CREATE TABLE work_prints(book_id TEXT PRIMARY KEY,version TEXT,features BLOB); INSERT INTO work_prints VALUES('sample','1:stamp',zeroblob(160))")
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM work_prints WHERE book_id='sample' AND first_page=1 AND version='1:stamp' AND length(features)=160").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestWorkEvidenceBudgetAndConflict(t *testing.T) {
	credits := []string{"团队:Studio"}
	group := []*indexedBook{
		indexRecommendation(recommendationInput{id: "range", title: "Travel 1-4", pages: 300}, credits),
		indexRecommendation(recommendationInput{id: "team", title: "Travel 2"}, credits),
		indexRecommendation(recommendationInput{id: "a", title: "Travel 3", writer: "A"}, credits),
		indexRecommendation(recommendationInput{id: "b", title: "Travel 4", writer: "B"}, credits),
	}
	for i := 0; i < 100; i++ {
		group = append(group, indexRecommendation(recommendationInput{id: fmt.Sprint(i), title: fmt.Sprintf("Other %d story 4", i), pages: 50 + i}, credits))
	}
	edges, windows := titleEvidence(context.Background(), map[string][]*indexedBook{"group:studio": group})
	if len(edges) != 0 || len(windows) > 4 {
		t.Fatalf("ambiguous credits linked or unbounded archive probes: %d, %d", len(edges), len(windows))
	}
}

func TestWorkPeriodicalExtract(t *testing.T) {
	var opening workPrint
	for i := range opening {
		opening[i], _ = fingerprint(workImage(10+i, 4, false))
	}
	for _, tc := range []struct {
		long, short string
		pages       int
		link        bool
	}{
		{"コミック 青空 08 [DL版]", "[森] 星の旅 (コミック 青空 08)", 18, false},
		{"COMIC Sky 2025年6月号", "星の旅", 160, false},
		{"COMIC Sky 2025年6月号", "星の旅", 420, false},
		{"COMIC Sky 2025年6月号", "コミック 青空 08", 160, true},
		{"コミック 青空 08", "Sky magazine", 560, true},
		{"星の旅 1-6", "Journey 1", 55, true},
		{"Comic Journey 1-6", "星の旅 1", 55, true},
		{"Comic Journey", "星の旅 1", 55, true},
		{"[空色] 空色全集 2022", "[空色] 星の旅 1", 55, false},
		{"[空色] 星の旅全集 2022", "[空色] 星の旅 1", 55, true},
	} {
		t.Run(tc.long+" / "+tc.short, func(t *testing.T) {
			a := indexRecommendation(recommendationInput{id: "a", title: tc.long, pages: 600}, nil)
			b := indexRecommendation(recommendationInput{id: "b", title: tc.short, pages: tc.pages}, nil)
			groups := map[string][]*indexedBook{"": {a, b}}
			_, stats := matchGroups(context.Background(), groups, map[string]*workPrint{"a": &opening, "b": &opening}, nil, nil)
			if (stats.links == 1) != tc.link {
				t.Fatalf("got %d links, want link=%t", stats.links, tc.link)
			}
		})
	}
}

func TestWorkShiftedNotices(t *testing.T) {
	books := make([]*indexedBook, 6)
	prints := map[string]*workPrint{}
	first, _ := fingerprint(workImage(31, 4, false))
	second, _ := fingerprint(workImage(57, 4, false))
	for i := range books {
		id := fmt.Sprint(i)
		books[i] = indexRecommendation(recommendationInput{id: id, title: "Album " + id + " travel"}, nil)
		p := new(workPrint)
		offset := 1 + i%3
		p[offset], p[offset+1] = first, second
		p[offset][i] ^= 1
		p[offset+1][i+10] ^= 3
		prints[id] = p
	}
	// Two editions also share a cover and independent interior page.
	for _, id := range []string{"0", "1"} {
		prints[id][0], _ = fingerprint(workImage(12, 4, false))
		prints[id][4], _ = fingerprint(workImage(90, 4, false))
	}
	graph, stats := matchGroups(context.Background(), map[string][]*indexedBook{"": books}, prints, nil, nil)
	if stats.links != 1 || stats.rejected != 14 || len(graph[books[0].workID]) != 1 || graph[books[0].workID][0].to != books[1] {
		t.Fatalf("shifted notice pair connected unrelated works: %d links", stats.links)
	}
	// A long common title corroborates re-used artwork, including a
	// truncated title and a decomposed voiced mark on one edition.
	books[2] = indexRecommendation(recommendationInput{id: "2", title: "夜の海をわたる星たちの物語が始まる 1"}, nil)
	books[3] = indexRecommendation(recommendationInput{id: "3", title: "夜の海をわたる星たちの物語か\u3099始ま"}, nil)
	graph, stats = matchGroups(context.Background(), map[string][]*indexedBook{"": books}, prints, nil, nil)
	if stats.links != 2 || len(graph[books[2].workID]) != 1 || graph[books[2].workID][0].to != books[3] {
		t.Fatalf("lost corroborated title: %d links", stats.links)
	}
	// Reprints sharing the same title should not make a page pair common.
	for i := 2; i < len(books); i++ {
		books[i].workID, books[i].stem = books[2].workID, books[2].stem
	}
	if _, stats := matchGroups(context.Background(), map[string][]*indexedBook{"": books}, prints, nil, nil); stats.links != 3 {
		t.Fatalf("lost legitimate aliases among three titles: %d links", stats.links)
	}
}

func TestWorkRepeatedNotices(t *testing.T) {
	books := make([]*indexedBook, 5)
	prints := map[string]*workPrint{}
	rng := rand.New(rand.NewPCG(22, 3))
	var first workPrint
	for i := range books {
		id := fmt.Sprint(i)
		books[i] = indexRecommendation(recommendationInput{id: id, title: "Album " + id + " travel", writer: "Artist"}, nil)
		p := new(workPrint)
		for k := range p {
			for j := range p[k] {
				p[k][j] = byte(rng.Uint32())
			}
		}
		if i == 0 {
			first = *p
		}
		p[0], p[1] = first[0], first[1]
		if i == 4 {
			p[2], p[3] = first[2], first[3]
		}
		prints[id] = p
	}
	graph, stats := matchGroups(context.Background(), map[string][]*indexedBook{"artist:artist": books}, prints, nil, nil)
	if stats.links != 1 || len(graph[books[0].workID]) != 1 || graph[books[0].workID][0].to != books[4] {
		t.Fatalf("two repeated notices connected unrelated works: %d links", stats.links)
	}
	// A third shared page still leaves only one independent vote once
	// the two known notices are excluded. The genuine pair also shares p[3].
	for _, p := range prints {
		p[2] = first[2]
	}
	graph, stats = matchGroups(context.Background(), map[string][]*indexedBook{"artist:artist": books}, prints, nil, nil)
	if stats.links != 1 || len(graph[books[0].workID]) != 1 || graph[books[0].workID][0].to != books[4] {
		t.Fatalf("shared third page connected unrelated works: %d links", stats.links)
	}
}

func TestWorkVariantOpening(t *testing.T) {
	var a, b workPrint
	rng := rand.New(rand.NewPCG(17, 13))
	for i := range a {
		for j := range a[i] {
			a[i][j] = byte(rng.Uint32())
		}
		b[i] = a[i]
		for j := range 5 {
			b[i][j] ^= 0xff
		}
	}
	a[0] = pagePrint{}
	orig := indexRecommendation(recommendationInput{id: "a", writer: "Sky", title: "星空♡散歩", pages: 188}, nil)
	for _, tt := range []struct {
		title, writer  string
		pages, matches int
		want           bool
	}{
		{"星空 ｖ 散歩", "Sky", 182, 4, true},
		{"星空 ｖ 散歩", "Sky", 182, 3, false},
		{"海辺 ｖ 散歩", "Sky", 182, 4, false},
		{"星空 ｖ 散歩", "Cloud", 182, 4, false},
		{"星空 ｖ 散歩", "Sky", 60, 4, false},
	} {
		other := indexRecommendation(recommendationInput{id: "b", writer: tt.writer, title: tt.title, pages: tt.pages}, nil)
		weak := b
		clear(weak[1+tt.matches:])
		_, stats := matchGroups(context.Background(), map[string][]*indexedBook{"group:g": {orig, other}}, map[string]*workPrint{"a": &a, "b": &weak}, nil, nil)
		if (stats.links == 1) != tt.want || stats.variantOpenings != stats.links || stats.compilationOpenings != 0 {
			t.Errorf("%+v: got %+v", tt, stats)
		}
	}
}

func TestWorkAbbreviatedCompilation(t *testing.T) {
	var p, q pagePrint
	for i := range p {
		p[i], q[i] = 0x55, 0x55
	}
	for i := range 3 {
		q[i] ^= 0xff
	}
	volume := indexRecommendation(recommendationInput{id: "v", writer: "Sky", title: "星空観測クロニクル -星空の旅-", pages: 210}, nil)
	for _, tt := range []struct {
		title, writer string
		pages         int
		next          pagePrint
		want          bool
	}{
		{"星空観測 合集 [12345]", "Sky", 850, q, true},
		{"星空観測 合集", "Sky", 850, p, false},
		{"星空観測 合集", "Sky", 850, pagePrint{}, false},
		{"星空観測 合集", "Cloud", 850, q, false},
		{"星空観測", "Sky", 850, q, false},
		{"星空観測 合集", "Sky", 230, q, false},
		{"銀河観測 合集", "Sky", 850, q, false},
		{"星空観 合集", "Sky", 850, q, false},
	} {
		other := indexRecommendation(recommendationInput{id: "o", title: tt.title, writer: tt.writer, pages: tt.pages}, nil)
		entries := map[string]*workPrint{"v": {p, q}, "o": {p, {}, tt.next}}
		_, stats := matchGroups(context.Background(), map[string][]*indexedBook{"artist:sky": {volume, other}}, entries, nil, nil)
		if (stats.links == 1) != tt.want || stats.compilationOpenings != stats.links || stats.variantOpenings != 0 {
			t.Errorf("%s (%s, %d pages): got %+v, want match=%t", tt.title, tt.writer, tt.pages, stats, tt.want)
		}
	}
}

func TestWorkLabelsDoNotRestartMatching(t *testing.T) {
	s, lib, root, a, b := recommendationFixture(t)
	for i := 0; i < 5; i++ {
		workFixture(t, root, fmt.Sprintf("extras%d.cbz", i))
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	idx := &s.recommendations
	before := idx.matchRevision
	if err := s.Replace(a, []string{"女性:星"}); err != nil {
		t.Fatal(err)
	}
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	if idx.matchRevision != before || !slices.Contains(idx.books[a].labels, "女性:星") {
		t.Error("label-only edit discarded image evidence or stale labels")
	}
	if err := s.Replace(b, []string{"艺术家:Changed"}); err != nil {
		t.Fatal(err)
	}
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	if idx.matchRevision == before {
		t.Error("creator edit did not schedule matching")
	}
	before = idx.matchRevision
	if err := s.Replace(a, []string{"其他:系列作品"}); err != nil {
		t.Fatal(err)
	}
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	if idx.matchRevision == before {
		t.Error("series evidence did not invalidate matching")
	}
}

func TestWorkRetryWithoutCatalogEdits(t *testing.T) {
	var cache workCache
	s, lib, _, a, _ := recommendationFixture(t)
	ctx := context.Background()
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	preview := func(ctx context.Context, b Book, page int) ([]byte, error) {
		if b.ID == a && page == 1 && calls.Add(1) == 1 {
			return nil, errors.New("temporary read failure")
		}
		return workImage(33*page, 4, false), nil
	}
	if err := s.matchWorks(ctx, lib, testWorkPages(preview), &cache); !errors.Is(err, errIncompleteSamples) || cache.heads != nil {
		t.Fatal("partial pass was reported as complete", err)
	}
	if err := s.matchWorks(ctx, lib, testWorkPages(preview), &cache); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected exactly one retry, got %d reads", calls.Load())
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.matchWorks(cancelled, lib, testWorkPages(preview), &cache); !errors.Is(err, context.Canceled) || cache.heads != nil {
		t.Fatal("cancelled pass retained sample state", err)
	}
	if err := s.matchWorks(ctx, lib, testWorkPages(preview), &cache); err != nil || calls.Load() != 2 {
		t.Fatal("lost committed samples after cancellation", err, calls.Load())
	}
}

// A previously redundant pair can be the only witness after a title change.
// Reusing a final graph would lose that edge. Reusing the old pointers would
// also let a credit change keep an invalid link.
func TestWorkMetadataRefreshReusesFiles(t *testing.T) {
	s, lib, root, a, b := recommendationFixture(t)
	for i := 0; i < 65; i++ {
		workFixture(t, root, fmt.Sprintf("extra-%d-sample.cbz", i))
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	for i := range lib.books {
		book := &lib.books[i]
		book.Pages = 5
		if book.ID == a || book.ID == b {
			book.Title = "Orbit 1"
		}
	}
	ctx := context.Background()
	var blank bytes.Buffer
	if err := jpeg.Encode(&blank, image.NewGray(image.Rect(0, 0, 16, 16)), nil); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	preview := func(_ context.Context, book Book, page int) ([]byte, error) {
		calls.Add(1)
		if book.ID != a && book.ID != b {
			return blank.Bytes(), nil
		}
		return workImage(27*page, 4, false), nil
	}
	var cache workCache
	idx := &s.recommendations
	pass := func(want bool) {
		t.Helper()
		if err := s.WarmRecommendations(ctx, lib); err != nil {
			t.Fatal(err)
		}
		if err := s.matchWorks(ctx, lib, testWorkPages(preview), &cache); err != nil {
			t.Fatal(err)
		}
		if got := idx.editions[idx.books[a]][idx.books[b]]; got != want {
			t.Fatalf("edition evidence = %v, want %v", got, want)
		}
	}
	pass(true)
	if cache.global == nil {
		t.Fatal("missing global candidates")
	}
	calls.Store(0)
	original := cache.heads[a]
	lib.books[lib.byID[a]].Title = "Elsewhere"
	idx.enqueue(a, false)
	pass(true)
	if calls.Load() != 0 {
		t.Fatal("rendered unchanged files")
	}
	if cache.heads[a] != original {
		t.Fatal("unnecessary reload from SQLite")
	}
	for id, artist := range map[string]string{a: "A", b: "B"} {
		if err := s.Replace(id, []string{"artist:" + artist}); err != nil {
			t.Fatal(err)
		}
	}
	pass(false)
	if err := s.Replace(a, nil); err != nil {
		t.Fatal(err)
	}
	pass(true)
	if calls.Load() != 0 {
		t.Fatal("rendered after a credit change")
	}
	touchSampleFile(t, &lib.books[lib.byID[b]])
	idx.enqueue(b, false)
	pass(true)
	if calls.Load() != 5 {
		t.Fatalf("changed file: %d page reads", calls.Load())
	}
}

// The first sixteen distinct book ordinals determine which pairs are tried.
// Equal fragments, including repeated scans in the same book, must keep order.
func TestWorkBandOrder(t *testing.T) {
	rng := rand.New(rand.NewPCG(25, 81))
	for _, width := range []int{2, 4} {
		for _, n := range []int{0, 50, 40000} {
			var sorter bandSorter
			for pass := 0; pass < 3; pass++ {
				keys := make([]uint64, n)
				for i := range keys {
					part := rng.Uint32()
					if width == 2 {
						part &= 65535
					}
					if i%5 < 2 {
						part = 42
					}
					keys[i] = uint64(part)<<32 | uint64(i/5)
				}
				want := slices.Clone(keys)
				slices.Sort(want)
				sorter.sort(keys, width)
				if !slices.Equal(keys, want) {
					t.Fatal("unstable order", n, width, pass)
				}
			}
		}
	}
}

func TestWorkDamagedEntryRetainsOtherSamples(t *testing.T) {
	s, lib, _, a, _ := recommendationFixture(t)
	lib.books[lib.byID[a]].Pages = 3
	ctx := context.Background()
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	preview := func(_ context.Context, b Book, page int) ([]byte, error) {
		if b.ID == a && page == 2 {
			calls.Add(1)
			return nil, fmt.Errorf("bad member: %w", zip.ErrFormat)
		}
		return workImage(33*page, 4, false), nil
	}
	for range 2 {
		var cache workCache
		if err := s.matchWorks(ctx, lib, testWorkPages(preview), &cache); err != nil {
			t.Fatal(err)
		}
		if p := cache.heads[a]; p == nil || p[0] == (pagePrint{}) || p[1] != (pagePrint{}) {
			t.Fatal("lost usable page or retained broken page")
		}
	}
	if calls.Load() != 1 {
		t.Fatal("bad entry attempts", calls.Load())
	}
}

func TestWorkIdenticalFilesWithDifferentTitles(t *testing.T) {
	s, lib, root, a, b := recommendationFixture(t)
	workFixture(t, root, "Forest 2.cbz")
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	copyBook, original := &lib.books[lib.byID[b]], &lib.books[lib.byID[a]]
	copyBook.digest, copyBook.Bytes = original.digest, original.Bytes
	ctx := context.Background()
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	idx := &s.recommendations
	blank := func(_ context.Context, b Book, page int) ([]byte, error) { return workImage(14, 4, false), nil }
	if err := s.matchWorks(ctx, lib, testWorkPages(blank), &workCache{}); err != nil {
		t.Fatal(err)
	}
	all := func(string) bool { return true }
	f := idx.family(idx.books[a].workID, all)
	if len(f.books) != 3 {
		t.Fatalf("missing alternate title, got %d", len(f.books))
	}
	h, leaders := f.editions.cluster(f.books)
	if len(h) != 2 || leaders[idx.books[a]] == nil || leaders[idx.books[a]] != leaders[idx.books[b]] {
		t.Fatal("exact copy needs one visible representative")
	}
	lib.books[lib.byID[b]].digest = ""
	lib.booksChanged("")
	if err := s.WarmRecommendations(ctx, lib); err != nil {
		t.Fatal(err)
	}
	if err := s.matchWorks(ctx, lib, testWorkPages(blank), &workCache{}); err != nil {
		t.Fatal(err)
	}
	if f := idx.family(idx.books[b].workID, all); len(f.books) != 1 {
		t.Fatal("stale identity after replacement")
	}
}
