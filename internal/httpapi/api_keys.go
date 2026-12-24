package httpapi

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hamango/internal/access"
	obs "hamango/internal/observability"
)

func requestUser(accounts *access.Accounts, r *http.Request) (access.User, error) {
	start := time.Now()
	defer func() { obs.Note(r.Context(), obs.Elapsed("auth_ms", start)) }()
	if key := r.Header.Get("X-API-Key"); key != "" {
		return keyUser(accounts, r, key, "")
	}
	if email, key, ok := r.BasicAuth(); ok && opdsCredentialRequest(r) {
		if email == "" {
			return access.User{}, sql.ErrNoRows
		}
		return keyUser(accounts, r, key, email)
	}
	return accounts.Resolve(sessionToken(r))
}

func keyUser(accounts *access.Accounts, r *http.Request, key, email string) (access.User, error) {
	user, err := accounts.ResolveKey(key)
	if err != nil {
		return access.User{}, err
	}
	if email != "" && !strings.EqualFold(user.Email, email) {
		return access.User{}, sql.ErrNoRows
	}
	obs.TrackKey(r.Context(), user.ID, user.KeyID)
	return user, nil
}

func opdsCredentialRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if strings.HasPrefix(r.URL.Path, "/opds/v2/") || isAtomRequest(r) {
		return true
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/api/books/")
	id, resource, found := strings.Cut(path, "/")
	return ok && found && id != "" && (resource == "cover" || resource == "file")
}

func registerAPIKeys(mux routes, accounts *access.Accounts) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		user, err := accounts.Resolve(sessionToken(r))
		if err != nil {
			http.Error(w, "请先登录以管理密钥", 401)
			return
		}
		var data any
		status := http.StatusOK
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			if r.URL.Path == "/api/me/api-keys/calls" {
				q := r.URL.Query()
				key, kOK := optionalPositive(q, "keyId")
				before, bOK := optionalPositive(q, "before")
				from, until, ok := activityRange(q)
				if !ok || !kOK || !bOK {
					http.Error(w, "无效的调用记录查询", 400)
					return
				}
				data, err = obs.ReadKeyCalls(r.Context(), user.ID, key, before, from, until, 50)
				break
			}
			var keys []access.APIKey
			keys, err = accounts.Keys(user.ID)
			type keyInfo struct {
				access.APIKey
				Recent []obs.KeyCall `json:"recent,omitempty"`
			}
			if err != nil {
				break
			}
			ids := make([]int64, len(keys))
			for i, key := range keys {
				ids[i] = key.ID
			}
			var recent map[int64][]obs.KeyCall
			recent, err = obs.RecentKeyCalls(r.Context(), user.ID, ids)
			list := make([]keyInfo, len(keys))
			for i, key := range keys {
				list[i] = keyInfo{key, recent[key.ID]}
			}
			data = list
		case http.MethodPost:
			var input struct{ Label string }
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&input) != nil {
				http.Error(w, "无效请求", 400)
				return
			}
			data, err = accounts.CreateKey(user.ID, input.Label)
			status = http.StatusCreated
		case http.MethodDelete:
			id, parseErr := strconv.ParseInt(r.PathValue("id"), 10, 64)
			if parseErr != nil {
				http.NotFound(w, r)
				return
			}
			err = accounts.DeleteKey(user.ID, id)
			status = http.StatusNoContent
		}
		switch {
		case errors.Is(err, sql.ErrNoRows):
			http.NotFound(w, r)
		case errors.Is(err, access.ErrKeyLabel):
			http.Error(w, err.Error(), 400)
		case err != nil:
			obs.Fail(w, err, "密钥操作失败", 500)
		default:
			if status == http.StatusCreated {
				obs.Event(r.Context(), "api_key.create", started, nil)
			}
			if status == http.StatusNoContent {
				obs.Event(r.Context(), "api_key.revoke", started, nil)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			if status != http.StatusNoContent {
				encodeJSON(w, data)
			}
		}
	}
	mux.HandleFunc("GET /api/me/api-keys", handler)
	mux.HandleFunc("GET /api/me/api-keys/calls", handler)
	mux.HandleFunc("POST /api/me/api-keys", handler)
	mux.HandleFunc("DELETE /api/me/api-keys/{id}", handler)
}
