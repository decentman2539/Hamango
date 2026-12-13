package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"regexp"

	"mangagopher/internal/access"
	obs "mangagopher/internal/observability"
)

var requestID = regexp.MustCompile("^[a-f0-9]{16}-[0-9a-z]{1,13}$")

// Browser reports are untrusted hints. Only accept fixed categories, bounded
// timings and a correlation ID. Never accept a URL or a client error message.
func browserDiagnostic(accounts *access.Accounts) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, err := requestUser(accounts, r); err != nil {
			w.WriteHeader(401)
			return
		}
		var sample struct {
			Kind, RequestID               string
			Wait, Transfer, Ready, Server uint32
			Failed                        bool
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		d.DisallowUnknownFields()
		if d.Decode(&sample) != nil || d.Decode(new(any)) != io.EOF ||
			(sample.Kind != "page" && sample.Kind != "thumbnail" && sample.Kind != "cover" && sample.Kind != "catalog") ||
			(sample.RequestID != "" && !requestID.MatchString(sample.RequestID)) ||
			max(sample.Wait, sample.Transfer, sample.Ready, sample.Server) > 600000 ||
			(!sample.Failed && sample.Ready < 1500) {
			w.WriteHeader(400)
			return
		}
		result := "slow"
		if sample.Failed {
			result = "failed"
		}
		obs.Warn(r.Context(), "browser.load", result, slog.String("source_request_id", sample.RequestID), slog.String("kind", sample.Kind), slog.Bool("failed", sample.Failed), slog.Uint64("wait_ms", uint64(sample.Wait)), slog.Uint64("transfer_ms", uint64(sample.Transfer)), slog.Uint64("ready_ms", uint64(sample.Ready)), slog.Uint64("server_ms", uint64(sample.Server)))
		w.WriteHeader(204)
	}
}
