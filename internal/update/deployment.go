package update

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"hamango"
)

// The supervisor owns both files. The application only sends an already
// checked version to the local socket; it has no container management access.
type Progress struct {
	Current string `json:"current"`
	Mode    string `json:"mode"`
	State   string `json:"state"`
	Target  string `json:"target,omitempty"`
}

type guardStatus struct {
	Mode, State, Target, Job string
}

func readStatus(dir string) (guardStatus, error) {
	var info guardStatus
	data, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if err != nil {
		return info, err
	}
	if json.Unmarshal(data, &info) != nil || (info.Mode != "source" && info.Mode != "compose") || (info.Target != "" && !ValidVersion(info.Target)) {
		return info, errors.New("invalid update status")
	}
	switch info.State {
	case "idle", "running", "verifying", "rolling_back", "succeeded", "failed", "rolled_back", "recovery_failed":
		return info, nil
	}
	return info, errors.New("unknown update status")
}

func (s *Service) Progress() Progress {
	p := Progress{Current: hamango.Version(), Mode: "manual", State: "idle"}
	if !filepath.IsAbs(s.dir) {
		return p
	}
	status, err := readStatus(s.dir)
	if err != nil {
		return p
	}
	p.State, p.Target = status.State, status.Target
	if fi, err := os.Stat(filepath.Join(s.dir, "guard.sock")); err == nil && fi.Mode()&os.ModeSocket != 0 {
		p.Mode = status.Mode
	}
	return p
}

func (p Progress) busy() bool {
	return p.State == "running" || p.State == "verifying" || p.State == "rolling_back" || p.State == "recovery_failed"
}

func (s *Service) submit(ctx context.Context, target string) error {
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", filepath.Join(s.dir, "guard.sock"))
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if _, err := io.WriteString(conn, target+"\n"); err != nil {
		return err
	}
	answer, err := bufio.NewReader(io.LimitReader(conn, 16)).ReadString('\n')
	if err != nil {
		return err
	}
	if answer != "ok\n" {
		return ErrConflict
	}
	return nil
}

// Guarded only gates a newly started service. The old process remains usable
// during preparation; after verification normal requests do no filesystem I/O.
func Guarded(next http.Handler, database string) http.Handler {
	dir := os.Getenv("HAMANGO_UPDATE_DIR")
	if !filepath.IsAbs(dir) {
		return next
	}
	var open atomic.Bool
	initial, err := readStatus(dir)
	open.Store(err == nil && !gated(initial.State))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" && r.Header.Get("X-Hamango-Probe") == "1" {
			info, err := readStatus(dir)
			if err == nil && info.Job != "" {
				if id, err := os.ReadFile(database + ".update-probe"); err == nil && string(id) == info.Job {
					w.Header().Set("X-Hamango-Job", info.Job)
				}
			}
		}
		if !open.Load() && r.URL.Path != "/healthz" && r.URL.Path != "/version" {
			info, err := readStatus(dir)
			if err != nil || gated(info.State) {
				w.Header().Set("Retry-After", "3")
				http.Error(w, "程序更新中，请稍后重试", http.StatusServiceUnavailable)
				return
			}
			open.Store(true)
		}
		next.ServeHTTP(w, r)
	})
}

func gated(state string) bool {
	return state == "verifying" || state == "rolling_back" || state == "recovery_failed"
}
