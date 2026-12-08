package httpapi

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReplacedPageArchiveWithRestoredMtime(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "book.cbz")
	second := filepath.Join(dir, "replacement")
	stamp := time.Unix(1700000000, 0)
	for name, contents := range map[string]string{first: "red!", second: "blue"} {
		if err := os.WriteFile(name, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(name, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	version := func() string {
		info, err := os.Stat(first)
		if err != nil {
			t.Fatal(err)
		}
		return pageFileVersion(info)
	}
	before := version()
	if before == "" || before != version() {
		t.Fatal("unstable archive version")
	}
	if err := os.Rename(second, first); err != nil {
		t.Fatal(err)
	}
	if version() == before {
		t.Fatal("replacement reused cached page version")
	}
}
