// Package app is the use case, with no opinion about how it is driven.
//
// Both front ends call Run: the terminal command and the window. Keeping the
// scan, the classification and the report assembly behind one function is
// what stops the two from drifting into slightly different ideas of what a
// disk report is.
package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Persik17/diskmap/internal/classify"
	"github.com/Persik17/diskmap/internal/report"
	"github.com/Persik17/diskmap/internal/scan"
)

// Request is one scan.
type Request struct {
	Path     string
	Workers  int
	MaxDepth int
	TopDirs  int
	TopFiles int
	MinShare float64

	// Progress, when set, is called while the scan runs.
	Progress func(scan.Progress)
}

// ErrNoPath is returned when nothing was given to scan.
var ErrNoPath = errors.New("no path given")

// Run scans a path and builds the report.
func Run(ctx context.Context, req Request) (report.Report, error) {
	path := strings.TrimSpace(req.Path)
	if path == "" {
		return report.Report{}, ErrNoPath
	}

	abs, err := filepath.Abs(expand(path))
	if err != nil {
		return report.Report{}, err
	}

	res, err := scan.Walk(ctx, abs, scan.Options{
		Workers:  req.Workers,
		MaxDepth: req.MaxDepth,
		TopFiles: req.TopFiles,
		Progress: req.Progress,
	})
	if err != nil {
		return report.Report{}, err
	}

	if req.MaxDepth > 0 {
		scan.Trim(res.Root, req.MaxDepth)
	}

	return report.Build(res, classify.New(), report.Options{
		TopDirs:  req.TopDirs,
		MinShare: req.MinShare,
	}), nil
}

// expand resolves the shorthands a person actually types.
func expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(p, "~"), string(filepath.Separator)))
		}
	}
	return p
}

// Suggestions are the places worth scanning first, which on a full disk is
// almost never the drive root: the interesting growth is in a profile.
func Suggestions() []string {
	var out []string

	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, home)
		for _, sub := range []string{"Downloads", "Documents", "Desktop"} {
			p := filepath.Join(home, sub)
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				out = append(out, p)
			}
		}
		if runtime.GOOS == "windows" {
			for _, sub := range []string{`AppData\Local`, `AppData\Roaming`} {
				p := filepath.Join(home, sub)
				if st, err := os.Stat(p); err == nil && st.IsDir() {
					out = append(out, p)
				}
			}
		}
	}

	if runtime.GOOS == "windows" {
		out = append(out, `C:\`)
	} else {
		out = append(out, "/")
	}
	return out
}
