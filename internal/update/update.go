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
	releasesURL   = "https://api.github.com/repos/decentman2539/Hamango/releases"
	checkInterval = 6 * time.Hour
)

var (
	ErrDisabled = errors.New("automatic update disabled")
	ErrConflict = errors.New("release changed or update in progress")
)

type Release struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
}

type Status struct {
	Current   string    `json:"current"`
	Latest    string    `json:"latest"`
	Available bool      `json:"available"`
	Releases  []Release `json:"releases"`
	Mode      string    `json:"mode"`
	State     string    `json:"state"`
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
	return &Service{endpoint: releasesURL, apply: apply, status: Status{Current: hamango.Version(), Mode: mode, State: "idle"}}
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

type githubRelease struct {
	Tag               string `json:"tag_name"`
	Draft, Prerelease bool
	Body              string
}

func (s *Service) fetch(ctx context.Context) (Status, error) {
	current, valid := versionParts(s.status.Current)
	if !valid {
		return Status{}, errors.New("invalid installed version")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// Public releases can arrive out of order. Compare versions, not dates,
	// and never follow a URL supplied by a response header.
	var latest [3]uint64
	next := s.status
	next.Latest = ""
	next.Releases = []Release{}
	seen := make(map[string]bool)
	budget := int64(8 << 20)
	for page := 1; ; page++ {
		items, more, err := s.fetchPage(ctx, page, &budget)
		if err != nil {
			return Status{}, err
		}
		for _, item := range items {
			version, tagged := strings.CutPrefix(item.Tag, "v")
			if !tagged || item.Draft || item.Prerelease || seen[version] {
				continue
			}
			parts, ok := versionParts(version)
			if !ok {
				continue
			}
			seen[version] = true
			if next.Latest == "" || slices.Compare(parts[:], latest[:]) > 0 {
				next.Latest, latest = version, parts
			}
			if slices.Compare(parts[:], current[:]) > 0 {
				next.Releases = append(next.Releases, Release{version, strings.TrimSpace(item.Body)})
			}
		}
		if !more {
			break
		}
	}
	if next.Latest == "" {
		return Status{}, errors.New("no valid official release")
	}
	slices.SortFunc(next.Releases, func(a, b Release) int {
		left, _ := versionParts(a.Version)
		right, _ := versionParts(b.Version)
		return slices.Compare(right[:], left[:])
	})
	next.Available = len(next.Releases) > 0
	return next, nil
}

func (s *Service) fetchPage(ctx context.Context, page int, budget *int64) ([]githubRelease, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint+"?per_page=100&page="+strconv.Itoa(page), nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Hamango")
	obs.Note(ctx, slog.Int("release_pages", page))
	res, err := client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer res.Body.Close()
	obs.Note(ctx, slog.Int("release_status", res.StatusCode))
	if res.StatusCode != http.StatusOK {
		return nil, false, errors.New("release lookup failed")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, *budget+1))
	if err != nil {
		return nil, false, err
	}
	*budget -= int64(len(data))
	var items []githubRelease
	if *budget < 0 || json.Unmarshal(data, &items) != nil || len(items) == 0 {
		return nil, false, errors.New("invalid release list")
	}
	return items, strings.Contains(res.Header.Get("Link"), `rel="next"`), nil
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
