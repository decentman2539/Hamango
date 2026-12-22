package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestVersionMatchesProject(t *testing.T) {
	want, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	withStatus(http.NotFoundHandler(), nil).ServeHTTP(w, httptest.NewRequest("GET", "/version", nil))
	var got struct{ Version, Revision string }
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != strings.TrimSpace(string(want)) || !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(got.Version) || got.Revision == "" {
		t.Fatalf("expected plain VERSION and separate revision, got %+v", got)
	}
}
