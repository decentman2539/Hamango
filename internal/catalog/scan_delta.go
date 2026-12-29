package catalog

import (
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"hamango/internal/archive"
	"hamango/internal/scan"
)

// Match WalkDir's depth-first sibling order, including names like "X/1"
// and "X-2/1" whose flat string order differs.
func compareScanBooks(a, b Book) int {
	if a.LibraryID != b.LibraryID {
		return strings.Compare(a.LibraryID, b.LibraryID)
	}
	return compareScanPaths(a.Source, b.Source)
}

func compareScanPaths(a, b string) int {
	for {
		x, restA, _ := strings.Cut(a, "/")
		y, restB, _ := strings.Cut(b, "/")
		if x != y {
			return strings.Compare(x, y)
		}
		if restA == "" || restB == "" {
			return strings.Compare(restA, restB)
		}
		a, b = restA, restB
	}
}

// Keep directory order separate from the dense book slots. An insertion
// near the front of a library shifts only integers, never the entire shelf.
func scanOrder(books []Book, totals map[string]LibraryStats) map[string][]int {
	order := make(map[string][]int, len(totals))
	for library, stats := range totals {
		order[library] = make([]int, 0, stats.Books)
	}
	for i := range books {
		id := books[i].LibraryID
		order[id] = append(order[id], i)
	}
	for _, group := range order {
		slices.SortFunc(group, func(a, b int) int { return compareScanPaths(books[a].Source, books[b].Source) })
	}
	return order
}

func (lib *Library) pathPosition(group []int, name string) int {
	i, _ := slices.BinarySearchFunc(group, name, func(slot int, path string) int { return compareScanPaths(lib.books[slot].Source, path) })
	return i
}

// Remove the selected slots with at most one shift per surviving entry.
// All searches use the old snapshot, before its physical slots are recycled.
func (lib *Library) withoutSlots(group []int, previous []int) []int {
	if len(previous) == 0 {
		return group
	}
	positions := make([]int, 0, len(previous))
	for _, slot := range previous {
		positions = append(positions, lib.pathPosition(group, lib.books[slot].Source))
	}
	slices.Sort(positions)
	dst, src := positions[0], positions[0]
	for _, at := range positions {
		dst += copy(group[dst:], group[src:at])
		src = at + 1
	}
	dst += copy(group[dst:], group[src:])
	return group[:dst]
}

// Merge sorted arrivals from the end, leaving the unsearched prefix intact.
// New books will occupy consecutive slots after the compacted shelf.
func (lib *Library) insertSlots(group []int, books []Book) []int {
	end := len(group)
	group = slices.Grow(group, len(books))[:end+len(books)]
	for i := len(books) - 1; i >= 0; i-- {
		start := lib.pathPosition(group[:end], books[i].Source)
		copy(group[start+i+1:], group[start:end])
		group[start+i] = len(lib.books) + i
		end = start
	}
	return group
}

// Observe versions before changing the published snapshot, then reserve the
// page work before waking any other consumers. Both commit paths use this.
type scanNotifications struct {
	images        []string
	pending       map[string]struct{}
	libraryID     string
	searchEnabled bool
}

func (n *scanNotifications) observe(lib *Library, b *Book) {
	if i, ok := lib.byID[b.ID]; ok {
		old := &lib.books[i]
		if old.version == b.version && old.analysisVersion == b.analysisVersion && old.Path == b.Path && old.Pages == b.Pages && old.ads == b.ads {
			return
		}
	}
	// Registration can enable another library during a scan. The current
	// library's settings stay fixed under scanMu, so read once per group.
	if n.libraryID != b.LibraryID {
		lib.mu.RLock()
		n.searchEnabled = lib.imageSearch.libraries[b.LibraryID] != nil
		lib.mu.RUnlock()
		n.libraryID = b.LibraryID
	}
	if n.searchEnabled && searchableImageBook(b) {
		n.images = append(n.images, b.ID)
	}
	if lib.fileChanges != nil {
		if n.pending == nil {
			n.pending = lib.pendingChanges()
		}
		n.pending[b.ID] = struct{}{}
	}
}

// Requires mu. Empty dirty means the subscriber must compare snapshots,
// e.g. when an ID disappeared or the participating libraries changed.
func (n *scanNotifications) publish(lib *Library, dirty []string, sourcesChanged bool) {
	if lib.imageSearch.dir != "" {
		for _, id := range n.images {
			lib.imageSearch.plan(&lib.books[lib.byID[id]])
		}
	}
	if len(dirty) == 0 {
		lib.booksChanged("")
	} else {
		for _, id := range dirty {
			lib.booksChanged(id)
		}
	}
	lib.version = strconv.FormatInt(time.Now().UnixNano(), 36)
	// Standalone catalogs have no Jobs handoff. Each committed checkpoint
	// (including the last successful one before a failure) owns its pages.
	if len(n.images) > 0 && lib.imageSearch.jobs == nil && !sourcesChanged {
		lib.queueImagePages(scan.PageTask{Report: scan.Report{ImageIDs: n.images}})
	}
}

func (n *scanNotifications) send(lib *Library) []string {
	if n.pending != nil {
		lib.fileChanges <- n.pending
	}
	return n.images
}

// A loose book may share a name with a directory, or several folders may
// have the same basename. Only the last directory removal lowers Series.
type seriesMembers struct{ books, directories int }

func (s *LibraryStats) adjust(b *Book, members map[SeriesRef]seriesMembers, step int) {
	s.Books += step
	s.Pages += step * b.Pages
	s.Bytes += int64(step) * b.Bytes
	if members == nil {
		return
	}
	ref := SeriesRef{b.LibraryID, b.Series}
	m := members[ref]
	m.books += step
	if !b.isLoose() {
		if m.directories == 0 {
			s.Series++
		}
		m.directories += step
		if m.directories == 0 {
			s.Series--
		}
	}
	if m.books == 0 {
		delete(members, ref)
	} else {
		members[ref] = m
	}
}

func (lib *Library) publishDelta(books []Book, byID, previous map[string]int) []string {
	groups := make(map[string][]int)
	for _, slot := range previous {
		id := lib.books[slot].LibraryID
		groups[id] = append(groups[id], slot)
	}
	var notify scanNotifications
	var dirty []string
	removed := false
	membershipChanged := len(previous) != len(books)
	for _, slot := range previous {
		if j, ok := byID[lib.books[slot].ID]; !ok {
			removed = true
			membershipChanged = true
		} else if books[j].Series != lib.books[slot].Series || books[j].isLoose() != lib.books[slot].isLoose() {
			membershipChanged = true
		}
	}
	var members map[SeriesRef]seriesMembers
	if membershipChanged {
		members = maps.Clone(lib.series)
	}
	totals := maps.Clone(lib.libraryStats)
	payload := lib.bookPayloadBytes
	for _, slot := range previous {
		id := lib.books[slot].LibraryID
		stats := totals[id]
		stats.adjust(&lib.books[slot], members, -1)
		totals[id] = stats
		payload -= lib.books[slot].payloadBytes()
	}
	for i := range books {
		b := &books[i]
		stats := totals[b.LibraryID]
		stats.adjust(b, members, 1)
		totals[b.LibraryID] = stats
		payload += b.payloadBytes()
		notify.observe(lib, b)
		if !removed {
			if j, ok := lib.byID[b.ID]; !ok || !reflect.DeepEqual(&lib.books[j], b) {
				dirty = append(dirty, b.ID)
			}
		}
	}
	for id := range groups {
		if totals[id].Books == 0 {
			delete(totals, id)
		}
	}
	if !removed && len(dirty) == 0 {
		return nil
	}
	// Allocate outside mu when the first insertion exhausts capacity.
	next := slices.Grow(lib.books, max(0, len(books)-len(previous)))
	lib.mu.Lock()
	for _, slot := range previous {
		b := &lib.books[slot]
		lib.documents.remove(b.documentID, b.ID)
		lib.links.remove(archive.LinkKey(b.version.Stamp), b.ID)
		if j, ok := byID[b.ID]; !ok || !searchableImageBook(&books[j]) {
			if library := lib.imageSearch.libraries[b.LibraryID]; library != nil {
				library.ready(b.ID)
			}
		}
	}
	lib.books = next
	for id, slots := range groups {
		lib.order[id] = lib.withoutSlots(lib.order[id], slots)
		if len(lib.order[id]) == 0 {
			delete(lib.order, id)
		}
	}
	for id := range previous {
		i := lib.byID[id]
		delete(lib.byID, id)
		last := len(lib.books) - 1
		if i != last {
			b := &lib.books[last]
			if _, moving := previous[b.ID]; !moving {
				others := lib.order[b.LibraryID]
				others[lib.pathPosition(others, b.Source)] = i
			}
			lib.books[i] = *b
			lib.byID[b.ID] = i
		}
		lib.books[last] = Book{}
		lib.books = lib.books[:last]
	}
	for len(books) > 0 {
		id := books[0].LibraryID
		n := 1
		for n < len(books) && books[n].LibraryID == id {
			n++
		}
		lib.order[id] = lib.insertSlots(lib.order[id], books[:n])
		for i := 0; i < n; i++ {
			lib.byID[books[i].ID] = len(lib.books)
			lib.books = append(lib.books, books[i])
			lib.documents.add(books[i].documentID, books[i].ID)
			lib.links.add(archive.LinkKey(books[i].version.Stamp), books[i].ID)
		}
		books = books[n:]
	}
	if len(lib.books) == 0 {
		lib.books = nil
	}
	if members != nil {
		lib.series = members
	}
	lib.libraryStats = totals
	lib.bookPayloadBytes = payload
	notify.publish(lib, dirty, false)
	lib.mu.Unlock()
	return notify.send(lib)
}
