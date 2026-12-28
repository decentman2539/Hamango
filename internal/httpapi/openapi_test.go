package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hamango/internal/catalog"
	"hamango/internal/update"
)

type nativePatterns map[string]bool

func (m nativePatterns) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		switch pattern {
		case "/api/", "/opds/":
		default:
			panic("untyped route " + pattern)
		}
	} else if strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/api/v1/") {
		m[method+" "+path] = true
	}
}

func TestNativeContractMatchesRoutes(t *testing.T) {
	actual := nativePatterns{}
	registerLibraryRoutes(actual, nil, &catalog.Tags{}, nil, nil, nil, &catalog.Collections{}, nil, nil)
	registerAccountRoutes(actual, nil, nil, nil, nil, nil, nil)
	w := httptest.NewRecorder()
	serveOpenAPI(w, httptest.NewRequest("GET", "/api/openapi.json", nil))
	var doc struct {
		OpenAPI    string
		Info       struct{ Title string }
		Components struct {
			SecuritySchemes map[string]struct{ Name string }
		}
		Paths map[string]map[string]struct {
			Summary    string
			Access     string `json:"x-access"`
			Parameters []struct {
				Name, In, Description string
				Required              bool
			}
			Responses map[string]json.RawMessage
			Security  []map[string][]string
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || !strings.HasPrefix(doc.OpenAPI, "3.") {
		t.Fatal("invalid OpenAPI document", err)
	}
	if doc.Info.Title != "Hamango API" || doc.Components.SecuritySchemes["session"].Name != "hamango_session" {
		t.Fatalf("title=%q session=%q", doc.Info.Title, doc.Components.SecuritySchemes["session"].Name)
	}
	for _, path := range []string{"/api/docs", "/api/openapi.json"} {
		op := doc.Paths[path]["get"]
		if op.Security == nil || len(op.Security) != 0 || op.Access != public || op.Responses["401"] != nil {
			t.Error(path, "must override default authentication with an empty security array")
		}
	}
	for path, ops := range doc.Paths {
		for method, op := range ops {
			key := strings.ToUpper(method) + " " + path
			if !actual[key] || op.Summary == "" || op.Access == "" || len(op.Responses) == 0 {
				t.Error("unexpected or incomplete operation", key)
			}
			delete(actual, key)
			left := path
			for _, param := range op.Parameters {
				if param.Description == "" {
					t.Error(key, "missing description", param.Name)
				}
				if param.In == "path" && param.Required {
					left = strings.ReplaceAll(left, "{"+param.Name+"}", "")
				}
			}
			if strings.Contains(left, "{") {
				t.Error(key, "missing path parameter")
			}
			if (strings.Contains(path, "api-keys") || path == "/api/admin/update") && (len(op.Security) != 1 || op.Security[0]["session"] == nil) {
				t.Error(key, "requires session")
			}
		}
	}
	for key := range actual {
		t.Error("undocumented route", key)
	}
	var response struct {
		Content map[string]struct{ Example json.RawMessage }
	}
	if err := json.Unmarshal(doc.Paths["/api/admin/update"]["get"].Responses["200"], &response); err != nil {
		t.Fatal(err)
	}
	var example update.Status
	dec := json.NewDecoder(bytes.NewReader(response.Content["application/json"].Example))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&example); err != nil || len(example.Releases) < 2 ||
		example.Releases[0].Version != example.Latest || example.Releases[1].Notes == "" {
		t.Errorf("invalid update history example: %+v, %v", example, err)
	}
}
