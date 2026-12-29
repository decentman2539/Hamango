package catalog

import "slices"

// Most keys have exactly one book. Only copies or hard links need a
// list. IDs and keys borrow the published book's strings.
type bookRefs struct {
	single    map[string]string
	shared    map[string][]string
	listBytes int64
}

func newBookRefs() bookRefs {
	return bookRefs{single: make(map[string]string)}
}

func (refs *bookRefs) add(key, id string) {
	if key == "" {
		return
	}
	if list := refs.shared[key]; len(list) != 0 {
		next := append(list, id)
		refs.shared[key] = next
		refs.listBytes += sliceBytes(next) - sliceBytes(list)
		return
	}
	if first, exists := refs.single[key]; exists {
		if refs.shared == nil {
			refs.shared = make(map[string][]string)
		}
		delete(refs.single, key)
		list := []string{first, id}
		refs.shared[key] = list
		refs.listBytes += sliceBytes(list)
		return
	}
	refs.single[key] = id
}

func (refs *bookRefs) remove(key, id string) {
	if key == "" {
		return
	}
	list := refs.shared[key]
	if len(list) == 0 {
		delete(refs.single, key)
	} else if len(list) == 2 {
		if list[0] == id {
			refs.single[key] = list[1]
		} else {
			refs.single[key] = list[0]
		}
		delete(refs.shared, key)
		refs.listBytes -= sliceBytes(list)
	} else {
		i := slices.Index(list, id)
		refs.shared[key] = slices.Delete(list, i, i+1)
	}
}

func (refs *bookRefs) ids(key string) []string {
	if id := refs.single[key]; id != "" {
		return []string{id}
	}
	return refs.shared[key]
}

func (refs *bookRefs) bytes() int64 {
	return mapBytes(refs.single) + mapBytes(refs.shared) + refs.listBytes
}
