package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"mangagopher/internal/catalog"
)

func registerMihonOptions(mux *http.ServeMux, lib *catalog.Library, store *catalog.Tags) {
	for _, name := range []string{"genres", "authors", "publishers", "tags"} {
		mux.HandleFunc("GET /api/v1/"+name, func(w http.ResponseWriter, r *http.Request) {
			scope, err := visibleLibraries(lib, r, "")
			if err != nil {
				http.Error(w, "无法读取书库", 500)
				return
			}
			options := []string{}
			var authors []mihonAuthor
			switch name {
			case "authors":
				authors, err = store.ShelfCreators(r.Context(), scope, "")
			case "genres":
				options, err = store.ShelfGenres(r.Context(), scope, "")
			case "publishers":
				options, err = store.ShelfPublishers(r.Context(), scope)
			case "tags":
				options, err = mihonTags(r.Context(), store, scope)
			}
			if err != nil {
				http.Error(w, "无法读取筛选选项", 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if name == "authors" {
				json.NewEncoder(w).Encode(authors)
				return
			}
			json.NewEncoder(w).Encode(options)
		})
	}
}

func mihonTags(ctx context.Context, store *catalog.Tags, scope []string) ([]string, error) {
	tags := []string{}
	after := ""
	for {
		page, err := store.ShelfTags(ctx, scope, "", "", after, 100)
		if err != nil {
			return nil, err
		}
		tags = append(tags, page.Items...)
		if !page.HasMore {
			return tags, nil
		}
		after = page.Items[len(page.Items)-1]
	}
}
