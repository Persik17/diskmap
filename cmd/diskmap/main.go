// Command diskmap shows where disk space went.
//
// It measures a folder, classifies every directory as system, cache,
// rebuildable or data, and prints what adds up to what. It never deletes or
// moves anything: the output is a list to act on by hand, or to feed to
// something else with -json.
//
// For a window with a treemap, see cmd/diskmap-app.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Persik17/diskmap/internal/app"
	"github.com/Persik17/diskmap/internal/scan"
)

var version = "dev"

const (
	exitOK      = 0
	exitError   = 1
	exitPartial = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	var (
		depth   int
		top     int
		files   int
		asJSON  bool
		quiet   bool
		showVer bool
	)

	fs := flag.NewFlagSet("diskmap", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.IntVar(&depth, "depth", 6, "how deep to keep the tree")
	fs.IntVar(&top, "top", 20, "how many folders to list")
	fs.IntVar(&files, "files", 15, "how many large files to list")
	fs.BoolVar(&asJSON, "json", false, "print the report as JSON")
	fs.BoolVar(&quiet, "quiet", false, "no progress while scanning")
	fs.BoolVar(&showVer, "version", false, "print the version and exit")

	fs.Usage = func() {
		fmt.Fprintf(stderr, "diskmap %s\n\n", version)
		fmt.Fprintln(stderr, "  Shows where disk space went, and what of it is worth reclaiming.")
		fmt.Fprintln(stderr, "\nUsage:")
		fmt.Fprintln(stderr, "  diskmap [flags] <folder>")
		fmt.Fprintln(stderr, "\nFlags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr, "\nNothing is deleted or changed. This only measures.")
		fmt.Fprintln(stderr, "\nFor a window with a treemap, run diskmap-app.")
		fmt.Fprintln(stderr, "\nExit codes:")
		fmt.Fprintln(stderr, "  0 complete   1 error   2 partial, some folders could not be read")
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitError
	}
	if showVer {
		fmt.Fprintln(stdout, "diskmap", version)
		return exitOK
	}

	// No argument means the whole machine, which is the question people
	// actually arrive with.
	var roots []string
	if p := strings.TrimSpace(fs.Arg(0)); p != "" {
		roots = []string{p}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	req := app.Request{Roots: roots, MaxDepth: depth, TopDirs: top, TopFiles: files}
	if !quiet {
		req.Progress = progressTo(stderr)
	}

	rep, err := app.Run(ctx, req)
	if !quiet {
		fmt.Fprint(stderr, "\r\033[K")
	}
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return exitError
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
			Version string `json:"version"`
			app.Result
		}{version, rep}); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return exitError
		}
	} else {
		print(stdout, rep, files)
	}

	if rep.Partial || len(rep.Skipped) > 0 {
		return exitPartial
	}
	return exitOK
}

// progressTo rewrites one line rather than scrolling, and writes to stderr so
// that piping the report into a file still shows the scan running.
func progressTo(w io.Writer) func(scan.Progress) {
	return func(p scan.Progress) {
		fmt.Fprintf(w, "\r\033[K  %s in %s files, %s folders  %s",
			humanBytes(p.Bytes), count(p.Files), count(p.Dirs), trimPath(p.Current, 48))
	}
}

func print(w io.Writer, res app.Result, topFiles int) {
	rep := res.Report

	fmt.Fprintln(w)
	fmt.Fprintln(w, "  "+title(res))
	fmt.Fprintln(w, "  "+strings.Repeat("─", 74))
	fmt.Fprintf(w, "  %-12s %s in %s files, %s folders, %.1fs\n",
		"measured", humanBytes(rep.Total), count(rep.Files), count(rep.Dirs),
		rep.Duration.Seconds())

	share := 0.0
	if rep.Total > 0 {
		share = float64(rep.Reclaimable) / float64(rep.Total) * 100
	}
	fmt.Fprintf(w, "  %-12s %s  (%.0f%%)\n", "recoverable", humanBytes(rep.Reclaimable), share)

	fmt.Fprintln(w)
	fmt.Fprintln(w, "  WHAT IT IS")
	fmt.Fprintln(w, "  "+strings.Repeat("─", 74))
	for _, c := range rep.Categories {
		mark := " "
		if c.Reclaimable {
			mark = "+"
		}
		fmt.Fprintf(w, "  %s %-12s %10s  %5.1f%%  %s\n",
			mark, c.Category.Label(), humanBytes(c.Size), c.Share, bar(c.Share, 24))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  + is recoverable: cache and rebuildable only, never data or system.")

	if len(rep.Biggest) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "  BIGGEST FOLDERS")
		fmt.Fprintln(w, "  "+strings.Repeat("─", 74))
		for _, d := range rep.Biggest {
			fmt.Fprintf(w, "  %10s  %-12s %s\n",
				humanBytes(d.Size), d.Category.Label(), trimPath(d.Path, 48))
		}
	}

	if len(rep.LargestFile) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "  BIGGEST FILES")
		fmt.Fprintln(w, "  "+strings.Repeat("─", 74))
		n := topFiles
		if n > len(rep.LargestFile) {
			n = len(rep.LargestFile)
		}
		for _, f := range rep.LargestFile[:n] {
			fmt.Fprintf(w, "  %10s  %-12s %s\n",
				humanBytes(f.Size), f.Category.Label(), trimPath(f.Path, 48))
		}
	}

	if len(rep.Skipped) > 0 {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "  NOT MEASURED")
		fmt.Fprintln(w, "  "+strings.Repeat("─", 74))
		fmt.Fprintf(w, "  %s folders could not be read, so the totals are a floor.\n",
			count(int64(len(rep.Skipped))))
		for _, s := range rep.Skipped[:min(4, len(rep.Skipped))] {
			fmt.Fprintf(w, "    %s  (%s)\n", trimPath(s.Path, 52), s.Reason)
		}
	}
	fmt.Fprintln(w)
}

func title(res app.Result) string {
	if len(res.Volumes) > 1 || res.Report.Root == "" {
		return "THIS MACHINE"
	}
	return res.Report.Root
}

func bar(pct float64, cells int) string {
	n := int(pct / 100 * float64(cells))
	if n < 0 {
		n = 0
	}
	if n > cells {
		n = cells
	}
	return strings.Repeat("█", n)
}

func humanBytes(n int64) string {
	if n == 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	v := float64(n)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	if v >= 100 {
		return fmt.Sprintf("%.0f %s", v, units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

func count(n int64) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	lead := len(s) % 3
	if lead > 0 {
		b.WriteString(s[:lead])
	}
	for i := lead; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// trimPath keeps the ends, which is where the meaning is: the drive and the
// folder being talked about.
func trimPath(p string, max int) string {
	if len(p) <= max {
		return p
	}
	keep := (max - 3) / 2
	return p[:keep] + "..." + p[len(p)-keep:]
}
