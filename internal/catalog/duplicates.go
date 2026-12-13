package catalog

import "sort"

type DuplicateBook struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	LibraryID string `json:"libraryId"`
	Source    string `json:"source"`
}

type DuplicateGroup struct {
	Key     string
	Members []DuplicateBook
}

// DuplicateBooks returns read-only groups from the current book snapshot.
func (lib *Library) DuplicateBooks() []DuplicateGroup {
	lib.mu.RLock()
	groups := lib.duplicates
	lib.mu.RUnlock()
	if groups != nil {
		return groups
	}
	lib.mu.Lock()
	defer lib.mu.Unlock()
	if lib.duplicates == nil {
		lib.duplicates = groupDuplicates(lib.books)
	}
	return lib.duplicates
}

func groupDuplicates(books []Book) []DuplicateGroup {
	first := make(map[string]int)
	matches := make(map[string][]DuplicateBook)
	for i, book := range books {
		if book.digest == "" {
			continue
		}
		index, seen := first[book.digest]
		if !seen {
			first[book.digest] = i
			continue
		}
		group := matches[book.digest]
		if len(group) == 0 {
			original := books[index]
			group = append(group, DuplicateBook{ID: original.ID, Title: original.Title, LibraryID: original.LibraryID, Source: original.Source})
		}
		matches[book.digest] = append(group, DuplicateBook{ID: book.ID, Title: book.Title, LibraryID: book.LibraryID, Source: book.Source})
	}
	groups := make([]DuplicateGroup, 0, len(matches))
	for digest, group := range matches {
		sort.Slice(group, func(i, j int) bool { return group[i].ID < group[j].ID })
		groups = append(groups, DuplicateGroup{Key: digest, Members: group})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Members[0].ID < groups[j].Members[0].ID })
	return groups
}
