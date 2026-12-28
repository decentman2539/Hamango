// Package update checks official Hamango releases and serializes administrator
// requests to the deployment's updater. It never accepts a URL or command from HTTP.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"hamango"
	obs "hamango/internal/observability"
)

const (
	latestURL     = "https://api.github.com/repos/decentman2539/Hamango/releases/latest"
	checkInterval = 6 * time.Hour
)

var (
	ErrDisabled = errors.New("automatic update disabled")
	ErrConflict = errors.New("release changed or update in progress")
)

type Status struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Available bool   `json:"available"`
	Notes     string `json:"notes,omitempty"`
	Mode      string `json:"mode"`
	State     string `json:"state"`
}

type Service struct {
	endpoint string
	apply    func(context.Context, string) error

	// Only update requests take this lock. A check includes at most one bounded
	// release lookup; the build or image pull always runs outside the lock.
	mu        sync.Mutex
	status    Status
	checked   time.Time
	checkErr  error
	restartBy time.Time
}

func New() *Service {
	mode, apply := deployment()
	return &Service{endpoint: latestURL, apply: apply, status: Status{Current: hamango.Version(), Mode: mode, State: "idle"}}
}

func versionParts(v string) ([3]uint64, bool) {
	var out [3]uint64
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil || strconv.FormatUint(n, 10) != p {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func ValidVersion(v string) bool {
	_, ok := versionParts(v)
	return ok
}

func (s *Service) Check(ctx context.Context, refresh bool) (Status, error) {
	start := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireRestart()
	ttl := checkInterval
	if s.checkErr != nil {
		ttl = time.Minute
	}
	if s.status.State == "running" || s.status.State == "restarting" || s.checked.After(start) || (!refresh && time.Since(s.checked) < ttl) {
		return s.status, s.checkErr
	}
	err := s.refresh(ctx)
	return s.status, err
}

func (s *Service) refresh(ctx context.Context) error {
	start := time.Now()
	defer obs.AddElapsed(ctx, "release_ms", start)
	next, err := s.fetch(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.checked = time.Now()
	s.checkErr = err
	if err == nil {
		if next.Latest != s.status.Latest {
			next.State = "idle"
		}
		s.status = next
	}
	return err
}

var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (s *Service) fetch(ctx context.Context) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint, nil)
	if err != nil {
		return Status{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Hamango")
	res, err := client.Do(req)
	if err != nil {
		return Status{}, err
	}
	defer res.Body.Close()
	obs.Note(ctx, slog.Int("release_status", res.StatusCode))
	if res.StatusCode != http.StatusOK {
		return Status{}, errors.New("release lookup failed")
	}
	var release struct {
		Tag               string `json:"tag_name"`
		Draft, Prerelease bool
		Body              string
	}
	const limit = 512 << 10
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return Status{}, err
	}
	if len(data) > limit || json.Unmarshal(data, &release) != nil || release.Draft || release.Prerelease {
		return Status{}, errors.New("invalid release")
	}
	latest, tagged := strings.CutPrefix(release.Tag, "v")
	a, valid := versionParts(latest)
	b, currentValid := versionParts(s.status.Current)
	if !tagged || !valid || !currentValid {
		return Status{}, errors.New("invalid release version")
	}
	next := s.status
	next.Latest = latest
	next.Available = slices.Compare(a[:], b[:]) > 0
	next.Notes = strings.TrimSpace(release.Body)
	return next, nil
}

func (s *Service) Start(ctx context.Context, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.apply == nil {
		return ErrDisabled
	}
	s.expireRestart()
	if s.status.State == "running" || s.status.State == "restarting" || !ValidVersion(target) {
		return ErrConflict
	}
	// Never act solely on a browser's cached version.
	if err := s.refresh(ctx); err != nil {
		return err
	}
	if !s.status.Available || s.status.Latest != target {
		return ErrConflict
	}
	s.status.State = "running"
	go s.run(obs.WorkerContext(context.WithoutCancel(ctx)), target, s.status.Mode)
	return nil
}

func (s *Service) run(ctx context.Context, target, mode string) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	err := s.apply(ctx, target)
	obs.Event(ctx, "update.trigger", start, err, slog.String("mode", mode), slog.String("version", target))
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.status.State = "failed"
		return
	}
	// A successful trigger does not establish that this process was replaced.
	s.status.State = "restarting"
	s.restartBy = time.Now().Add(2 * time.Minute)
}

func (s *Service) expireRestart() {
	if s.status.State == "restarting" && time.Now().After(s.restartBy) {
		s.status.State = "failed"
		obs.Warn(context.Background(), "update.restart", "unchanged", slog.String("version", s.status.Latest))
	}
}
