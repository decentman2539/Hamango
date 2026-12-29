package scan

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func BenchmarkDiscovery(b *testing.B) {
	root := b.TempDir()
	names := make([]string, 5000)
	var scattered []string
	for i := range names {
		series := fmt.Sprintf("category/series-%03d", i/20)
		names[i] = fmt.Sprintf("%s/volume-%03d.cbz", series, i%20)
		if i%20 == 0 {
			scattered = append(scattered, names[i])
			if err := os.MkdirAll(filepath.Join(root, series), 0700); err != nil {
				b.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, names[i]), nil, 0600); err != nil {
			b.Fatal(err)
		}
	}
	moved := make([]string, 1000)
	for i := range moved {
		moved[i] = "old/" + names[i]
	}
	w := Walker{Limit: func() int { return 8 }}
	b.Run("full", func(b *testing.B) {
		for range b.N {
			got, dirs, err := w.FilesInDirectory(root, ".", len(names))
			if err != nil || dirs != 252 || len(got) != len(names) {
				b.Fatal(len(got), dirs, err)
			}
		}
	})
	for _, tc := range []struct {
		name        string
		paths       []string
		count, dirs int
	}{
		{"single", names[:1], 1, 0},
		{"siblings", names[:20], 20, 0},
		{"batch", names[:1000], 1000, 0},
		{"scattered", scattered, len(scattered), 0},
		{"removed", moved, 0, 0},
		{"subtree", []string{"category/series-000"}, 20, 1},
	} {
		b.Run(tc.name, func(b *testing.B) {
			changes, err := ChangedPaths(tc.paths)
			if err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for range b.N {
				got, dirs, err := w.FilesChanged(root, changes)
				if err != nil || dirs != tc.dirs || len(got) != tc.count {
					b.Fatal(len(got), dirs, err)
				}
			}
		})
	}
	b.Run("membership", func(b *testing.B) {
		changes := Changes{"category/series-100": {}, names[5]: {}}
		for range b.N {
			var matches int
			for _, name := range names {
				if changes.Includes(name) {
					matches++
				}
			}
			if matches != 21 {
				b.Fatal(matches)
			}
		}
	})
}
