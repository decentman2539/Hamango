package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"mangagopher/internal/access"
	"mangagopher/internal/catalog"
	"mangagopher/internal/reader"
)

type syncDocument struct {
	Document   string  `json:"document"`
	Position   string  `json:"progress"`
	Percentage float64 `json:"percentage"`
	Device     string  `json:"device"`
	DeviceID   string  `json:"device_id"`
}

func registerKOReader(mux *http.ServeMux, accounts *access.Accounts, lib *catalog.Library, progress *reader.Progress) {
	mux.HandleFunc("POST /koreader/users/create", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "请使用个人 API 密钥", 403) })
	handler := func(w http.ResponseWriter, r *http.Request) {
		user, err := accounts.ResolveKey(r.Header.Get("X-Auth-User"))
		if err != nil {
			http.Error(w, "无效的设备密钥", 401)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/koreader/users/auth" {
			json.NewEncoder(w).Encode(map[string]string{"authorized": "OK"})
			return
		}
		doc := syncDocument{Document: r.PathValue("hash")}
		if r.Method == http.MethodPut {
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&doc) != nil {
				http.Error(w, "无效进度", 400)
				return
			}
		}
		books := lib.DocumentBooks(doc.Document, user.CanRead)
		if len(books) == 0 {
			http.NotFound(w, r)
			return
		}
		if len(books) > 1 {
			http.Error(w, "多个卷册具有相同文档标识", 409)
			return
		}
		book := books[0]
		if strings.EqualFold(filepath.Ext(book.Source), ".epub") {
			http.Error(w, "尚未支持 EPUB 设备位置", 422)
			return
		}
		if r.Method == http.MethodPut {
			page, err := strconv.Atoi(doc.Position)
			if err != nil || page < 1 || page > book.Pages {
				http.Error(w, "无效页码", 400)
				return
			}
			if err = progress.SaveDeviceLocation(user.ID, book.ID, reader.Location{Page: page}, reader.Device{Name: doc.Device, ID: doc.DeviceID}); err != nil {
				http.Error(w, "无法保存进度", 500)
				return
			}
		}
		page, device, err := progress.DevicePage(user.ID, book.ID)
		if errors.Is(err, sql.ErrNoRows) {
			json.NewEncoder(w).Encode(map[string]string{})
			return
		}
		if err != nil {
			http.Error(w, "无法读取进度", 500)
			return
		}
		page = min(page, book.Pages)
		doc.Position = strconv.Itoa(page)
		doc.Percentage = float64(page) / float64(book.Pages)
		doc.Device, doc.DeviceID = device.Name, device.ID
		if doc.Device == "" {
			doc.Device = "MangaGopher"
		}
		json.NewEncoder(w).Encode(doc)
	}
	mux.HandleFunc("GET /koreader/users/auth", handler)
	mux.HandleFunc("GET /koreader/syncs/progress/{hash}", handler)
	mux.HandleFunc("PUT /koreader/syncs/progress", handler)
}
