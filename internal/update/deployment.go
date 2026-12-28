package update

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Both installers are opt-in. In particular, discovering a Git checkout
// or running in Docker does not authorize us to replace that installation.
func deployment() (string, func(context.Context, string) error) {
	switch os.Getenv("HAMANGO_UPDATE_MODE") {
	case "source":
		root := os.Getenv("HAMANGO_UPDATE_ROOT")
		link, linkErr := os.Lstat(filepath.Join(root, "current"))
		if runtime.GOOS != "linux" || !filepath.IsAbs(root) || linkErr != nil || link.Mode()&os.ModeSymlink == 0 {
			break
		}
		current, err := os.Stat(filepath.Join(root, "current"))
		cwd, cwdErr := os.Stat(".")
		script, scriptErr := os.Stat("scripts/update-source.sh")
		if err == nil && cwdErr == nil && os.SameFile(current, cwd) && scriptErr == nil && script.Mode().IsRegular() {
			return "source", func(ctx context.Context, target string) error {
				if err := exec.CommandContext(ctx, "/bin/sh", "scripts/update-source.sh", target).Run(); err != nil {
					return err
				}
				// Only after the script has exited and verified Restart=always:
				// use the same graceful shutdown as a manual service stop.
				process, err := os.FindProcess(os.Getpid())
				if err != nil {
					return err
				}
				defer process.Release()
				return process.Signal(os.Interrupt)
			}
		}
	case "watchtower":
		base, err := url.Parse(os.Getenv("HAMANGO_WATCHTOWER_URL"))
		token := strings.TrimSpace(os.Getenv("HAMANGO_WATCHTOWER_TOKEN"))
		if err == nil && (base.Scheme == "http" || base.Scheme == "https") && base.Hostname() != "" && base.User == nil && base.RawQuery == "" && base.Fragment == "" && token != "" {
			endpoint := base.JoinPath("v1/update").String()
			return "watchtower", func(ctx context.Context, _ string) error {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
				if err != nil {
					return err
				}
				req.Header.Set("Authorization", "Bearer "+token)
				res, err := client.Do(req)
				if err != nil {
					return err
				}
				defer res.Body.Close()
				if res.StatusCode < 200 || res.StatusCode >= 300 {
					return errors.New("watchtower rejected update")
				}
				return nil
			}
		}
	}
	return "manual", nil
}
