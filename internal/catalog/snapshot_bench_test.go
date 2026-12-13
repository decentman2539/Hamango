package catalog

import (
	"reflect"
	"slices"
	"testing"
)

func BenchmarkSnapshotComparison(b *testing.B) {
	previous := make([]Book, 50000)
	for i := range previous {
		previous[i].LibraryID = []string{testLibrary, testOtherLibrary}[i%2]
		previous[i].Pages = i%100 + 1
	}
	next := slices.Clone(previous)
	for _, method := range []struct {
		name  string
		equal func([]Book, []Book) bool
	}{
		{"whole", func(a, c []Book) bool { return reflect.DeepEqual(a, c) }},
		{"perBook", func(a, c []Book) bool {
			if len(a) != len(c) {
				return false
			}
			for i := range a {
				if !reflect.DeepEqual(&a[i], &c[i]) {
					return false
				}
			}
			return true
		}},
	} {
		b.Run(method.name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				if !method.equal(previous, next) {
					b.Fatal("snapshots differ")
				}
			}
		})
	}
}
