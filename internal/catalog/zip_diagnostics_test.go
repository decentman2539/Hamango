package catalog

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestZIPDiagnosticsSurviveRefreshWithoutReanalyzingReadableBooks(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "Good.cbz")
	for _, name := range []string{"Video.cbz", "Directory.cbz"} {
		var data bytes.Buffer
		z := zip.NewWriter(&data)
		if _, err := z.Create("movie.mp4"); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if name == "Directory.cbz" {
			copy(data.Bytes()[30:], "cover.jpg")
		}
		if err := os.WriteFile(filepath.Join(root, name), data.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, report, err := LoadWithReport(root, db)
	if err != nil || report.Books != 1 || len(report.Errors) != 2 {
		t.Fatalf("initial scan = %+v, %v", report, err)
	}
	for range 2 {
		report, err = lib.Refresh()
		if err != nil || report.Opened != 2 || report.Books != 1 || len(report.Errors) != 2 {
			t.Fatalf("refresh = %+v, %v", report, err)
		}
		for _, want := range []string{
			"Video.cbz: 压缩包仅含视频，没有漫画页",
			"Directory.cbz: ZIP 目录与文件头不一致，请检查归档",
		} {
			found := false
			for _, warning := range report.Errors {
				found = found || strings.HasSuffix(warning, want)
			}
			if !found {
				t.Fatalf("warning %q missing from %v", want, report.Errors)
			}
		}
		var cached int
		if err := db.QueryRow("SELECT COUNT(*) FROM archive_analysis").Scan(&cached); err != nil || cached != 1 {
			t.Fatalf("cached analyses = %d, %v", cached, err)
		}
	}
	fixture(t, root, "Video.cbz")
	fixture(t, root, "Directory.cbz")
	report, err = lib.Refresh()
	if err != nil || report.Opened != 2 || report.Books != 3 || len(report.Errors) != 0 {
		t.Fatalf("repair = %+v, %v", report, err)
	}
	_, report, err = LoadWithReport(root, db)
	if err != nil || report.Opened != 0 || report.Books != 3 || len(report.Errors) != 0 {
		t.Fatalf("restore = %+v, %v", report, err)
	}
}
