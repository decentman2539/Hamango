package catalog

import "unsafe"

// IndexMemory estimates storage owned by published indexes. Count the occupied
// map entries, slice capacities and their payloads, excluding allocator and map
// overhead, temporary builders, matching graphs and per-user list caches.
type IndexMemory struct {
	CatalogBytes        int64 `json:"catalogBytes"`
	TagBytes            int64 `json:"tagBytes"`
	RecommendationBytes int64 `json:"recommendationBytes"`
}

// IndexMemory reads the latest published totals without warming either index.
// Each snapshot has its own lifetime. Never nest the library and ranking locks.
func (lib *Library) IndexMemory(tags *Tags) IndexMemory {
	var m IndexMemory
	lib.mu.RLock()
	m.CatalogBytes = sliceBytes(lib.books) + mapBytes(lib.byID) + mapBytes(lib.series) +
		lib.links.bytes() + lib.documents.bytes() + mapBytes(lib.libraryStats) + lib.bookPayloadBytes + mapBytes(lib.order)
	for _, group := range lib.order {
		m.CatalogBytes += sliceBytes(group)
	}
	lib.mu.RUnlock()
	if tags == nil {
		return m
	}
	if filter := tags.filter.Load(); filter != nil {
		m.TagBytes = sliceBytes(filter.books) + mapBytes(filter.postings) + filter.payloadBytes
	}
	idx := &tags.recommendations
	idx.mu.RLock()
	m.RecommendationBytes = mapBytes(idx.books) + mapBytes(idx.postings) + mapBytes(idx.works) + idx.payloadBytes
	idx.mu.RUnlock()
	return m
}

func sliceBytes[T any](s []T) int64 {
	var v T
	return int64(cap(s)) * int64(unsafe.Sizeof(v))
}

func mapBytes[K comparable, V any](m map[K]V) int64 {
	var k K
	var v V
	return int64(len(m)) * int64(unsafe.Sizeof(k)+unsafe.Sizeof(v))
}

func stringListBytes(s []string) int64 {
	n := sliceBytes(s)
	for _, v := range s {
		n += int64(len(v))
	}
	return n
}

func (e *MetadataEdit) payloadBytes() int64 {
	var n int64
	for _, p := range [...]*string{e.ReleaseDate, e.Title, e.Writer, e.Penciller, e.Inker,
		e.Colorist, e.Letterer, e.CoverArtist, e.Editor, e.Summary, e.Number} {
		if p != nil {
			n += int64(unsafe.Sizeof(*p)) + int64(len(*p))
		}
	}
	return n
}

func (m *pageMask) payloadBytes() int64 {
	if m == nil {
		return 0
	}
	return int64(unsafe.Sizeof(*m)) + sliceBytes(m.hidden) + int64(len(m.key))
}

// The effective ComicInfo borrows its strings from the archive, import and
// edit layers. File.Relative, document keys and byID also reuse book fields.
func (b *Book) payloadBytes() int64 {
	a := &b.ArchiveMetadata
	n := int64(len(b.ID) + len(b.Source) + len(b.Path) + len(b.Modified) + len(b.version.Stamp) +
		len(b.metadataWarning) + len(b.digest) + len(b.documentID) + len(b.Series) +
		len(a.SeriesName) + len(a.ReleaseDate) + len(a.Writer) + len(a.Penciller) + len(a.Inker) +
		len(a.Colorist) + len(a.Letterer) + len(a.CoverArtist) + len(a.Editor) + len(a.Summary) + len(a.Number))
	if a.Title != b.Series {
		n += int64(len(a.Title))
	}
	if source := b.SourceMetadata; source != nil {
		n += int64(unsafe.Sizeof(*source)) + int64(len(source.Updated)+len(source.MetadataUpdated)) + source.Fields.payloadBytes()
	}
	return n + b.Edits.payloadBytes() + b.ads.payloadBytes() + stringListBytes(b.Tags)
}

func (b *tagBook) payloadBytes() int64 {
	// Interned tag names are counted once with the posting list.
	return int64(unsafe.Sizeof(*b)) + int64(len(b.id)+len(b.library)+len(b.series)+len(b.title)+len(b.volume.String)) + sliceBytes(b.tags)
}

func tagPostingBytes(name string, list []int) int64 {
	if len(list) == 0 {
		return 0
	}
	return int64(len(name)) + sliceBytes(list)
}

func (b *indexedBook) labelBytes() int64 {
	n := stringListBytes(b.tags)
	if !b.sharedLabels {
		n += stringListBytes(b.labels)
	}
	return n
}

func (b *indexedBook) payloadBytes() int64 {
	// Input strings belong to the catalog. Title pairs are slices of key,
	// and workName and workCreator normally point into the title or credits.
	n := int64(unsafe.Sizeof(*b)) + sliceBytes(b.pairs) + stringListBytes(b.creators) + b.labelBytes()
	n += int64(len(b.workID) + len(b.workOrder) + len(b.characterKey) + len(b.branch) + len(b.chapter) + len(b.storyTail))
	if s := b.serial; s != nil {
		n += int64(unsafe.Sizeof(*s)) + int64(len(s.key)+len(s.subtitle))
	}
	if b.key != b.title {
		n += int64(len(b.key))
	}
	if b.stem != b.key {
		n += int64(len(b.stem))
	}
	if b.searchTitle != b.title {
		n += int64(len(b.searchTitle))
	}
	return n
}
