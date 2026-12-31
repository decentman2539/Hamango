package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"hamango"
	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
)

const sessionCookieName = "hamango_session"

var guideSections = []string{
	"navigation", "home", "collections", "detail", "reader", "dashboard", "libraries", "keys",
}

func guideStep(step string) bool {
	return step == "skip" || slices.Contains(guideSections, step)
}

type scopeKey struct{}

func currentUser(r *http.Request) access.User { return r.Context().Value(scopeKey{}).(access.User) }

func readableSources(lib *catalog.Library, user access.User) ([]catalog.Source, error) {
	sources, err := lib.Sources()
	if err != nil {
		return nil, err
	}
	visible := sources[:0]
	for _, source := range sources {
		if user.CanRead(source.ID) {
			visible = append(visible, source)
		}
	}
	return visible, nil
}

func sessionToken(r *http.Request) string {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func withAccounts(app http.Handler, accounts *access.Accounts, progress *reader.Progress, lib *catalog.Library, tags *catalog.Tags, collections *catalog.Collections) http.Handler {
	mux := obs.NewMux()
	registerAccountRoutes(mux, app, accounts, progress, lib, tags, collections)
	mux.Handle("/", app)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/opds/") {
			w.Header().Set("Cache-Control", "private, no-store")
			if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				obs.TraceRejectedRoute(r, mux, app)
				http.Error(w, "cross-site request", 403)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func registerAccountRoutes(mux routes, app http.Handler, accounts *access.Accounts, progress *reader.Progress, lib *catalog.Library, tags *catalog.Tags, collections *catalog.Collections) {
	mux.HandleFunc("GET /api/docs", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "web/dist/docs.html")
	})
	mux.HandleFunc("GET /api/openapi.json", serveOpenAPI)
	registerAPIKeys(mux, accounts)
	registerMarks(mux, accounts, lib, tags, collections)
	registerSeriesFavorites(mux, accounts, lib, tags, collections)
	mux.HandleFunc("POST /api/me/diagnostics", browserDiagnostic(accounts))
	registerKOReader(mux, accounts, lib, progress)
	registerMihonProgress(mux, accounts, lib, progress)
	preferences := readerPreferences(accounts, progress)
	mux.HandleFunc("GET /api/me/reader-preferences", preferences)
	mux.HandleFunc("PUT /api/me/reader-preferences", preferences)
	shelfSortPreferences := shelfPreferences(accounts)
	mux.HandleFunc("GET /api/me/shelf-preferences", shelfSortPreferences)
	mux.HandleFunc("PUT /api/me/shelf-preferences", shelfSortPreferences)
	avatar := accountAvatar(accounts)
	mux.HandleFunc("PUT /api/me/avatar", avatar)
	mux.HandleFunc("DELETE /api/me/avatar", avatar)
	mux.HandleFunc("PUT /api/me/guide", func(w http.ResponseWriter, r *http.Request) {
		u, err := accounts.Resolve(sessionToken(r))
		if err != nil {
			http.Error(w, "请登录", 401)
			return
		}
		var input struct {
			Step string `json:"step"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128)).Decode(&input) != nil ||
			(input.Step != "reset" && !guideStep(input.Step)) {
			http.Error(w, "无效的引导步骤", 400)
			return
		}
		if err := accounts.MarkGuide(u.ID, input.Step); err != nil {
			obs.Fail(w, err, "无法保存引导进度", 500)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		empty, err := accounts.Unclaimed()
		if err != nil {
			obs.Fail(w, err, "cannot read accounts", 500)
			return
		}
		state := map[string]any{"claim": empty}
		if u, err := requestUser(accounts, r); err == nil {
			if r.URL.Query().Get("catalog") == "1" {
				state["appVersion"] = hamango.Version()
				state["version"] = lib.Version()
				state["workVersion"] = tags.WorkVersion()
				sources, err := readableSources(lib, u)
				if err != nil {
					obs.Fail(w, err, "无法读取书库", 500)
					return
				}
				state["libraries"] = sources
				guide, err := accounts.Guide(u.ID)
				if err != nil {
					obs.Fail(w, err, "无法读取引导进度", 500)
					return
				}
				state["guide"] = slices.DeleteFunc(guide, func(step string) bool { return !guideStep(step) })
				u.Avatar, err = accounts.Avatar(u.ID)
				if err != nil {
					obs.Fail(w, err, "无法读取头像", 500)
					return
				}
			}
			state["user"] = u
		}
		w.Header().Set("Content-Type", "application/json")
		encodeJSON(w, state)
	})
	for _, action := range []string{"claim", "login", "users"} {
		mux.HandleFunc("POST /api/"+action, func(w http.ResponseWriter, r *http.Request) {
			if action == "users" {
				u, err := requestUser(accounts, r)
				if err != nil {
					http.Error(w, "请登录", 401)
					return
				}
				if !u.Admin {
					http.Error(w, "需要管理员权限", 403)
					return
				}
			}
			if action == "claim" {
				empty, err := accounts.Unclaimed()
				if err != nil || !empty {
					http.Error(w, "管理员已创建", 409)
					return
				}
			}
			var credentials struct {
				Email, Password string
				Remember        bool
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&credentials) != nil {
				http.Error(w, "无效请求", 400)
				return
			}
			if action != "login" {
				id, err := accounts.CreateWithID(credentials.Email, credentials.Password, action == "claim")
				if err != nil {
					http.Error(w, "邮箱或密码无效，或账号已存在", 400)
					return
				}
				if action == "users" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(201)
					encodeJSON(w, map[string]int64{"id": id})
					return
				}
			}
			token, err := accounts.Login(credentials.Email, credentials.Password)
			if err != nil {
				http.Error(w, "邮箱或密码错误", 401)
				return
			}
			maxAge := 0
			if credentials.Remember {
				maxAge = int(access.SessionLifetime.Seconds())
			}
			http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: maxAge})
			w.WriteHeader(204)
		})
	}
	mux.HandleFunc("PUT /api/me/password", func(w http.ResponseWriter, r *http.Request) {
		user, err := requestUser(accounts, r)
		if err != nil {
			http.Error(w, "请登录", 401)
			return
		}
		var passwords struct{ Current, Replacement string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&passwords) != nil {
			http.Error(w, "无效请求", 400)
			return
		}
		err = accounts.ChangePassword(user.ID, passwords.Current, passwords.Replacement)
		if errors.Is(err, access.ErrPasswordChange) {
			http.Error(w, err.Error(), 400)
			return
		}
		if err != nil {
			obs.Fail(w, err, "无法修改密码", 500)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Path: "/", MaxAge: -1, HttpOnly: true})
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		if err := accounts.Logout(sessionToken(r)); err != nil {
			obs.Fail(w, err, "退出失败", 500)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Path: "/", MaxAge: -1, HttpOnly: true})
		w.WriteHeader(204)
	})
	protected := func(w http.ResponseWriter, r *http.Request) {
		u, err := requestUser(accounts, r)
		if err != nil {
			obs.TraceRejectedRoute(r, app)
			if opdsCredentialRequest(r) {
				w.Header().Set("WWW-Authenticate", `Basic realm="Hamango OPDS", charset="UTF-8"`)
			}
			http.Error(w, "请登录", 401)
			return
		}
		readOnlyPost := r.Method == http.MethodPost && (r.URL.Path == mihonSeriesListPath || r.URL.Path == mihonBooksListPath || r.URL.Path == imageSearchPath)
		if r.Method != "GET" && r.Method != "HEAD" && !readOnlyPost && !u.Admin && !personalListWrite(app, r) {
			obs.TraceRejectedRoute(r, app)
			http.Error(w, "需要管理员权限", 403)
			return
		}
		app.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), scopeKey{}, u)))
	}
	mux.HandleFunc("/api/", protected)
	mux.HandleFunc("/opds/", protected)
	mux.HandleFunc("PUT /api/series/reading", func(w http.ResponseWriter, r *http.Request) {
		account, err := requestUser(accounts, r)
		if err != nil {
			http.Error(w, "请登录", 401)
			return
		}
		library := r.URL.Query().Get("library")
		series := r.URL.Query().Get("series")
		if !catalog.ValidLibraryID(library) || series == "" {
			http.Error(w, "需要指定书库和系列", 400)
			return
		}
		if !account.CanRead(library) {
			http.NotFound(w, r)
			return
		}
		var completed *bool
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128)).Decode(&completed) != nil || completed == nil {
			http.Error(w, "无效阅读状态", 400)
			return
		}
		if err := progress.MarkSeries(account.ID, library, series, *completed); err != nil {
			obs.Fail(w, err, "无法保存系列进度", 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	bookProgress := func(w http.ResponseWriter, r *http.Request) {
		u, err := requestUser(accounts, r)
		if err != nil {
			http.Error(w, "请登录", 401)
			return
		}
		b, ok := lib.Lookup(r.PathValue("id"))
		if !ok || !u.CanRead(b.LibraryID) {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case "GET":
			if r.URL.Query().Get("location") == "true" {
				pos, err := progress.Location(u.ID, b.ID)
				if err != nil {
					obs.Fail(w, err, "无法读取进度", 500)
					return
				}
				pos = pos.WithinPages(b.Pages)
				w.Header().Set("Content-Type", "application/json")
				encodeJSON(w, pos)
				return
			}
			readPage := progress.Page
			if r.URL.Query().Get("recorded") == "true" {
				readPage = progress.RecordedPage
			}
			page, err := readPage(u.ID, b.ID)
			if err != nil {
				obs.Fail(w, err, "无法读取进度", 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			encodeJSON(w, min(page, b.Pages))
		case "PUT":
			var pos reader.Location
			var payload any = &pos.Page
			if r.URL.Query().Get("location") == "true" {
				payload = &pos
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(payload) != nil || pos.Page < 1 || pos.Page > b.Pages || pos.Block < 0 {
				http.Error(w, "无效页码", 400)
				return
			}
			if err := progress.SaveLocation(u.ID, b.ID, pos); err != nil {
				obs.Fail(w, err, "无法保存进度", 500)
				return
			}
			w.WriteHeader(204)
		case "DELETE":
			if err := progress.Reset(u.ID, b.ID); err != nil {
				obs.Fail(w, err, "无法清除进度", 500)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, PUT, DELETE")
			w.WriteHeader(405)
		}
	}
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		mux.HandleFunc(method+" /api/books/{id}/progress", bookProgress)
	}
}
