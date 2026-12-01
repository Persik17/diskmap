// Package app is the use case, with no opinion about how it is driven.
//
// The default is the whole machine. A tool that opens asking which folder to
// look at has handed the user the question they came to have answered: if
// they knew where the space went, they would not be here. So it finds the
// fixed drives itself, reads how full they are from the operating system,
// and starts measuring.
package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Persik17/diskmap/internal/classify"
	"github.com/Persik17/diskmap/internal/report"
	"github.com/Persik17/diskmap/internal/scan"
	"github.com/Persik17/diskmap/internal/volume"
)

// Request is one scan. A zero value means the whole machine.
type Request struct {
	// Roots are the folders to measure. Empty means every fixed drive.
	Roots []string

	Workers  int
	MaxDepth int
	TopDirs  int
	TopFiles int
	MinShare float64

	// Progress, when set, is called while the scan runs.
	Progress func(scan.Progress)
}

// Result is the report plus what the operating system says about the drives.
type Result struct {
	report.Report

	Volumes []volume.Volume `json:"volumes"`

	// VolumeUsed is how much the drives say is in use. Comparing it with
	// Total is the honest part: a scan measures only what it may read, and
	// the gap is what was locked away rather than what is not there.
	VolumeUsed uint64 `json:"volume_used"`
	VolumeFree uint64 `json:"volume_free"`
	Unreadable int64  `json:"unreadable"`
}

// Coverage is how much of the drives' used space the scan accounted for.
func (r Result) Coverage() float64 {
	if r.VolumeUsed == 0 {
		return 0
	}
	return float64(r.Total) / float64(r.VolumeUsed) * 100
}

// Run measures the requested roots, or the whole machine.
func Run(ctx context.Context, req Request) (Result, error) {
	vols := volume.List()

	roots := clean(req.Roots)
	wholeMachine := len(roots) == 0
	if wholeMachine {
		for _, v := range vols {
			roots = append(roots, v.Path)
		}
	}
	if len(roots) == 0 {
		// No drives reported and nothing asked for: fall back to the home
		// directory rather than returning an error nobody can act on.
		if home, err := os.UserHomeDir(); err == nil {
			roots = []string{home}
		} else {
			roots = []string{"."}
		}
	}

	started := time.Now()
	merged := &scan.Node{Name: machineName(), Path: "", Depth: 0}

	var (
		attempted, succeeded int
		files, dirs          int64
		largest              []scan.File
		skipped              []scan.Skip
		partial              bool
		carried              atomic.Int64 // bytes finished before the current root
	)

	for _, root := range roots {
		inner := req.Progress
		if inner != nil {
			base := carried.Load()
			req2 := inner
			inner = func(p scan.Progress) {
				p.Bytes += base
				req2(p)
			}
		}

		attempted++
		res, err := scan.Walk(ctx, root, scan.Options{
			Workers:  req.Workers,
			TopFiles: req.TopFiles,
			Progress: inner,
		})
		if err != nil {
			// One unreadable drive should not cost the others. A root that
			// cannot be opened at all is recorded like any other skip.
			skipped = append(skipped, scan.Skip{Path: root, Reason: err.Error()})
			continue
		}

		// Not trimmed here: the classifier needs the full tree, and the
		// display depth is applied by report.Build once every directory
		// has a category of its own.
		shift(res.Root, 1)

		succeeded++
		merged.Children = append(merged.Children, res.Root)
		merged.Size += res.Root.Size
		merged.Files += res.Root.Files
		merged.Dirs += res.Root.Dirs + 1

		files += res.Files
		dirs += res.Dirs
		largest = append(largest, res.Largest...)
		skipped = append(skipped, res.Skipped...)
		partial = partial || res.Partial
		carried.Add(res.Bytes)
	}

	// A drive that could not be opened is a skip when the tool chose the
	// roots itself. When the caller named them and none could be read,
	// that is their mistake and they want to hear about it rather than
	// receive an empty report.
	if !wholeMachine && succeeded == 0 && attempted > 0 {
		return Result{}, fmt.Errorf("cannot read %s: %s", roots[0], firstReason(skipped))
	}

	largest = topN(largest, orDefault(req.TopFiles, 40))

	rep := report.Build(&scan.Result{
		Root:     merged,
		Files:    files,
		Dirs:     dirs,
		Bytes:    merged.Size,
		Largest:  largest,
		Skipped:  skipped,
		Duration: time.Since(started),
		Partial:  partial,
	}, classify.New(), report.Options{
		MaxDepth: req.MaxDepth,
		TopDirs:  req.TopDirs,
		MinShare: req.MinShare,
	})

	out := Result{Report: rep, Volumes: vols, Unreadable: int64(len(skipped))}
	if wholeMachine {
		for _, v := range vols {
			out.VolumeUsed += v.Used
			out.VolumeFree += v.Free
		}
	} else if len(roots) > 0 {
		if v, err := volume.Usage(roots[0]); err == nil {
			out.VolumeUsed, out.VolumeFree = v.Used, v.Free
		}
	}

	return out, nil
}

// shift renumbers depths after a root is hung under the synthetic machine
// node, so the renderer's idea of how deep something is stays honest.
func firstReason(in []scan.Skip) string {
	if len(in) == 0 {
		return "unknown reason"
	}
	return in[0].Reason
}

func shift(n *scan.Node, by int) {
	if n == nil {
		return
	}
	n.Depth += by
	for _, c := range n.Children {
		shift(c, by)
	}
}

func topN(in []scan.File, n int) []scan.File {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j].Size > in[j-1].Size; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
	if len(in) > n {
		in = in[:n]
	}
	return in
}

func clean(in []string) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, expand(p))
		}
	}
	return out
}

func orDefault(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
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

func machineName() string {
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	if runtime.GOOS == "windows" {
		return "This PC"
	}
	return "This machine"
}

// Suggestions are places worth looking at on their own, offered for a
// narrower scan once the overview has pointed somewhere.
func Suggestions() []string {
	var out []string

	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, home)
		for _, sub := range []string{"Downloads", "Documents", "Desktop"} {
			if p := filepath.Join(home, sub); isDir(p) {
				out = append(out, p)
			}
		}
		if runtime.GOOS == "windows" {
			for _, sub := range []string{`AppData\Local`, `AppData\Roaming`} {
				if p := filepath.Join(home, sub); isDir(p) {
					out = append(out, p)
				}
			}
		}
	}

	for _, v := range volume.List() {
		out = append(out, v.Path)
	}
	return out
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
