package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"hamango/internal/access"
)

func TestAdminScanScheduleAPI(t *testing.T) {
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	db, app, _, admin := pageFixture(t, data)
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("ordinary@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	ordinary, err := accounts.CreateKey(2, "reader")
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := db.QueryRow("SELECT id FROM library_roots WHERE is_primary").Scan(&id); err != nil {
		t.Fatal(err)
	}
	request := func(key, method, path, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-API-Key", key)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status || status == 204 && w.Body.Len() != 0 {
			t.Errorf("%s %s: got %d want %d", method, body, w.Code, status)
		}
		return w.Body.String()
	}
	library := "/api/libraries/" + id
	const path = "/api/admin/scan-schedule"
	check := func(want string) {
		t.Helper()
		body := request(admin, "GET", path, "", 200)
		if strings.TrimSpace(body) != want {
			t.Errorf("schedule: %s, want %s", body, want)
		}
	}
	const off = `{"mode":"off"}`
	const monthly = `{"mode":"monthly","time":"14:10","day":31}`
	const secondTue = `{"mode":"monthly","time":"08:05","week":2,"weekday":2}`
	const lastSun = `{"mode":"monthly","time":"03:00","week":-1,"weekday":7}`
	check(`{"mode":"weekly","time":"03:00","weekdays":[7]}`)
	for _, plan := range []string{monthly, secondTue, lastSun} {
		request(admin, "PUT", path, plan, 204)
		check(plan)
	}
	for key, status := range map[string]int{"": 401, ordinary.Secret: 403} {
		request(key, "GET", path, "", status)
		request(key, "PUT", path, off, status)
	}
	request(admin, "PUT", library+"/scan-schedule", off, 405)
	for _, url := range []string{"/api/libraries", library} {
		raw := request(admin, "GET", url, "", 200)
		if !json.Valid([]byte(raw)) || strings.Contains(raw, "scanHours") || strings.Contains(raw, "scanSchedule") {
			t.Errorf("stale plan: %s", raw)
		}
	}
	for _, body := range []string{
		`{"scanHours":24}`,
		`{"mode":"interval","minutes":-1}`,
		`{"mode":"weekly","time":"08:30","weekdays":[]}`,
		`{"mode":"monthly","time":"08:30","day":15,"week":1,"weekday":7}`,
		`{"mode":"monthly","time":"08:30","week":6,"weekday":7}`,
		`{"mode":"monthly","time":"08:30","week":-1,"weekday":8}`,
		`{"mode":"monthly","time":"08:30","week":1,"weekdays":[7]}`,
		`{"mode":"off"}{}`,
		`null`,
	} {
		request(admin, "PUT", path, body, 400)
	}
	check(lastSun)
	request(admin, "PUT", path, off, 204)
	check(off)
}
