package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"hamango/internal/access"
	"hamango/internal/archive"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
)

type syncDocument struct {
	Timestamp  int64   `json:"timestamp,omitempty"`
	Document   string  `json:"document"`
	Position   string  `json:"progress"`
	Percentage float64 `json:"percentage"`
	Device     string  `json:"device"`
	DeviceID   string  `json:"device_id"`
}

// KOReader sends the position again on suspend, possibly before pulling
// another device's update. There is no base revision on a KOSync PUT.
// Remember only the last position this client knew, not the furthest page.
type syncClient struct {
	user, key int64
	book      string
}
type syncPoint struct {
	position, device string
}
type syncPositions struct {
	mu   sync.Mutex
	last map[syncClient]syncPoint
}

func (s *syncPositions) repeated(client syncClient, doc syncDocument) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	point, ok := s.last[client]
	return ok && point.position == doc.Position && (point.device == "" || point.device == doc.DeviceID)
}

func (s *syncPositions) remember(client syncClient, point syncPoint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Keep only recent syncs in this process; never retain large client strings.
	delete(s.last, client)
	if point.position == "" || len(point.position) > 1024 || len(point.device) > 128 {
		return
	}
	if len(s.last) >= 1024 {
		for key := range s.last {
			delete(s.last, key)
			break
		}
	}
	s.last[client] = point
}

func registerKOReader(mux routes, accounts *access.Accounts, lib *catalog.Library, progress *reader.Progress) {
	positions := syncPositions{last: make(map[syncClient]syncPoint)}
	mux.HandleFunc("POST /koreader/users/create", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "请使用个人 API 密钥", 403) })
	handler := func(w http.ResponseWriter, r *http.Request) {
		user, err := keyUser(accounts, r, r.Header.Get("X-Auth-User"), "")
		if err != nil {
			http.Error(w, "无效的设备密钥", 401)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/koreader/users/auth" {
			encodeJSON(w, map[string]string{"authorized": "OK"})
			return
		}
		doc := syncDocument{Document: r.PathValue("hash")}
		if r.Method == http.MethodPut {
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&doc) != nil {
				http.Error(w, "无效进度", 400)
				return
			}
		}
		book, err := lib.DocumentBook(doc.Document, user.CanRead)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if errors.Is(err, catalog.ErrAmbiguousDocument) {
			http.Error(w, err.Error(), 409)
			return
		}
		if err != nil {
			obs.Fail(w, err, "无法查找卷册", 500)
			return
		}
		client := syncClient{user.ID, user.KeyID, book.ID}
		epub := strings.EqualFold(filepath.Ext(book.Source), ".epub")
		if r.Method == http.MethodPut {
			var pos reader.Location
			device := reader.Device{Name: doc.Device, ID: doc.DeviceID}
			if epub {
				pos.Page, pos.Block, err = archive.DecodeEPUBPosition(book.Path, doc.Position)
				device.Position, device.Percentage = doc.Position, doc.Percentage
				device.FileVersion = book.FileVersion()
			} else {
				pos.Page, err = strconv.Atoi(doc.Position)
			}
			if err != nil || pos.Page < 1 || pos.Page > book.Pages || doc.Percentage < 0 || doc.Percentage > 1 {
				http.Error(w, "无效阅读位置", 400)
				return
			}
			if positions.repeated(client, doc) {
				// Return the current location without changing its device or read_at.
				obs.Note(r.Context(), slog.Bool("sync_replay", true))
			} else {
				if err = progress.SaveDeviceLocation(user.ID, book.ID, pos, device); err != nil {
					obs.Fail(w, err, "无法保存进度", 500)
					return
				}
				positions.remember(client, syncPoint{doc.Position, doc.DeviceID})
			}
		}
		pos, device, readAt, err := progress.DeviceLocation(user.ID, book.ID)
		if errors.Is(err, sql.ErrNoRows) {
			if r.Method == http.MethodGet {
				positions.remember(client, syncPoint{})
			}
			encodeJSON(w, map[string]string{})
			return
		}
		if err != nil {
			obs.Fail(w, err, "无法读取进度", 500)
			return
		}
		doc.Timestamp = readAt.Unix()
		current := pos.WithinPages(book.Pages)
		page := current.Page
		doc.Position = strconv.Itoa(page)
		doc.Percentage = float64(page) / float64(book.Pages)
		if epub {
			exact := device.Position != "" && current == pos
			if exact && device.FileVersion != book.FileVersion() {
				savedPage, savedBlock, err := archive.DecodeEPUBPosition(book.Path, device.Position)
				exact = err == nil && savedPage == page && savedBlock == current.Block
			}
			if exact {
				doc.Position, doc.Percentage = device.Position, device.Percentage
			} else {
				var chapterFraction float64
				doc.Position, chapterFraction, err = archive.EncodeEPUBPosition(book.Path, page, current.Block)
				if err != nil {
					http.Error(w, "无法转换 EPUB 位置", 422)
					return
				}
				doc.Percentage = (float64(page-1) + chapterFraction) / float64(book.Pages)
			}
		}
		doc.Device, doc.DeviceID = device.Name, device.ID
		if doc.Device == "" {
			doc.Device = "Hamango"
		}
		if r.Method == http.MethodGet {
			positions.remember(client, syncPoint{position: doc.Position})
		}
		encodeJSON(w, doc)
	}
	mux.HandleFunc("GET /koreader/users/auth", handler)
	mux.HandleFunc("GET /koreader/syncs/progress/{hash}", handler)
	mux.HandleFunc("PUT /koreader/syncs/progress", handler)
}
