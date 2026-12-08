package catalog

import (
	"archive/zip"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReplacementPreservingSizeAndMtime(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "A.cbz")
	replacement := filepath.Join(t.TempDir(), "B.cbz")
	stamp := time.Unix(1700000000, 0)
	for path, count := range map[string]int{original: 1, replacement: 2} {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		for _, name := range []string{"1.png", "2.png"}[:count] {
			if _, err = z.Create(name); err != nil {
				t.Fatal(err)
			}
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		if err = f.Truncate(2048); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		if err = os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	old := lib.List()[0]
	if err = os.Rename(replacement, original); err != nil {
		t.Fatal(err)
	}
	lib, report, err := LoadWithReport(root, db)
	if err != nil {
		t.Fatal(err)
	}
	book := lib.List()[0]
	if report.Opened != 1 || book.Pages != 2 || old.FileVersion() == book.FileVersion() {
		t.Fatalf("replacement: opened=%d pages=%d", report.Opened, book.Pages)
	}
	_, report, err = LoadWithReport(root, db)
	if err != nil || report.Opened != 0 {
		t.Fatalf("unchanged restart: %+v, %v", report, err)
	}
}

func TestPDFChangesDuringAnalysis(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "Changing.pdf")
	raw, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	before := lib.List()[0]
	modified := before.version.Modified.Add(time.Second)
	if err := os.Chtimes(path, modified, modified); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "pdfinfo"), []byte("#!/bin/sh\nprintf '\\n' >> \"$3\"\nprintf 'Pages: 42\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	originalPath := os.Getenv("PATH")
	t.Setenv("PATH", bin)
	report, err := lib.Refresh()
	if err != nil || len(report.Errors) != 1 {
		t.Fatalf("changed during analysis: %+v %v", report, err)
	}
	book, ok := lib.Lookup(before.ID)
	if !ok || book.Pages != before.Pages || book.FileVersion() != before.FileVersion() {
		t.Fatal("published unstable analysis")
	}
	t.Setenv("PATH", originalPath)
	report, err = lib.Refresh()
	book, ok = lib.Lookup(before.ID)
	if err != nil || len(report.Errors) != 0 || report.Opened != 1 || !ok || book.Pages != before.Pages || book.FileVersion() == before.FileVersion() {
		t.Fatalf("stable rescan: %+v %v", report, err)
	}

}
