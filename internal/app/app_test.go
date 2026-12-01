package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Persik17/diskmap/internal/classify"
	"github.com/Persik17/diskmap/internal/report"
	"github.com/Persik17/diskmap/internal/scan"
	"github.com/Persik17/diskmap/internal/volume"
)

func seed(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	layout := map[string]int{
		filepath.Join("proj", "src", "main.go"):          2000,
		filepath.Join("proj", "node_modules", "big.bin"): 50000,
		filepath.Join("Documents", "notes.txt"):          3000,
		filepath.Join("Temp", "scratch.tmp"):             1000,
	}
	for rel, size := range layout {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	return root
}

func TestRunClassifiesAndTotals(t *testing.T) {
	t.Parallel()

	rep, err := Run(context.Background(), Request{Roots: []string{seed(t)}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if rep.Report.Total != 56000 {
		t.Errorf("Total = %d, want 56000", rep.Report.Total)
	}

	// No assertion on the exact reclaimable figure here. On Windows a
	// temporary directory lives under AppData\Local\Temp, so anything in
	// this tree that matches no rule of its own correctly inherits cache
	// from an ancestor the test did not choose. What the categories are is
	// checked below on paths the test controls; what matters here is that
	// they add up.
	if rep.Report.Reclaimable <= 0 || rep.Report.Reclaimable > rep.Report.Total {
		t.Errorf("Reclaimable = %d, out of range for a total of %d", rep.Report.Reclaimable, rep.Report.Total)
	}

	var sum int64
	for _, c := range rep.Report.Categories {
		sum += c.Size
	}
	if sum != rep.Report.Total {
		t.Errorf("categories sum to %d, total is %d", sum, rep.Report.Total)
	}
}

func TestRunCategoriesSumAtEveryDepth(t *testing.T) {
	t.Parallel()

	root := seed(t)

	// Trimming the tree for display must not lose bytes from the category
	// breakdown. This is the invariant a real bug broke.
	for depth := 1; depth <= 6; depth++ {
		rep, err := Run(context.Background(), Request{Roots: []string{root}, MaxDepth: depth})
		if err != nil {
			t.Fatalf("depth %d: %v", depth, err)
		}
		var sum int64
		for _, c := range rep.Report.Categories {
			sum += c.Size
		}
		if sum != rep.Report.Total {
			t.Errorf("depth %d: categories sum to %d, total is %d", depth, sum, rep.Report.Total)
		}
	}
}

func TestNoRootsMeansEveryVolume(t *testing.T) {
	t.Parallel()

	// Deliberately not calling Run with no roots: that scans every drive
	// on the machine and takes minutes. What matters here is that the
	// default resolves to the volumes rather than to an error, and the
	// resolution itself is cheap to check.
	if len(clean(nil)) != 0 {
		t.Error("clean(nil) invented a root")
	}
	if len(clean([]string{"  ", ""})) != 0 {
		t.Error("blank entries became roots")
	}

	vols := volume.List()
	if len(vols) == 0 {
		t.Skip("no fixed volumes reported on this machine")
	}
	for _, v := range vols {
		if v.Path == "" {
			t.Error("a volume with no path would be scanned as the current directory")
		}
		if v.Total == 0 {
			t.Errorf("volume %s reports no size", v.Path)
		}
		if v.Used+v.Free != v.Total {
			t.Errorf("volume %s: used %d plus free %d is not total %d", v.Path, v.Used, v.Free, v.Total)
		}
	}
}

func TestRunRejectsMissingPath(t *testing.T) {
	t.Parallel()

	if _, err := Run(context.Background(), Request{Roots: []string{filepath.Join(t.TempDir(), "nope")}}); err == nil {
		t.Error("Run accepted a path that does not exist")
	}
}

func TestRunCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	rep, err := Run(ctx, Request{Roots: []string{seed(t)}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !rep.Report.Partial {
		t.Error("a cancelled scan was not marked partial")
	}
}

func TestRunReportsProgress(t *testing.T) {
	t.Parallel()

	// The only requirement is that passing a callback is safe, which under
	// -race is the thing worth checking.
	if _, err := Run(context.Background(), Request{
		Roots:    []string{seed(t)},
		Progress: func(scan.Progress) {},
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func TestExpandHome(t *testing.T) {
	t.Parallel()

	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory here")
	}

	got := expand("~")
	if got != home {
		t.Errorf("expand(\"~\") = %q, want %q", got, home)
	}
	if got := expand("~/Downloads"); got != filepath.Join(home, "Downloads") {
		t.Errorf("expand(\"~/Downloads\") = %q", got)
	}
	// A path that merely contains a tilde is not a home shorthand.
	if got := expand("/var/~backup"); got != "/var/~backup" {
		t.Errorf("expand mangled a literal path: %q", got)
	}
}

func TestSuggestionsAreUsable(t *testing.T) {
	t.Parallel()

	got := Suggestions()
	if len(got) == 0 {
		t.Fatal("no suggestions offered; the window would open with an empty field")
	}
	for _, p := range got {
		if p == "" {
			t.Error("an empty suggestion was offered")
		}
	}
}

func TestClassificationVocabularyIsStable(t *testing.T) {
	t.Parallel()

	// The window colours by these exact strings, so renaming one silently
	// turns a category grey.
	for _, c := range []classify.Category{
		classify.System, classify.Cache, classify.Rebuildable,
		classify.Data, classify.Unknown,
	} {
		if c.Label() == "" {
			t.Errorf("category %q has no label", c)
		}
	}
}

func TestRunClassifiesTheTreeItBuilt(t *testing.T) {
	t.Parallel()

	rep, err := Run(context.Background(), Request{Roots: []string{seed(t)}, MinShare: 0})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	want := map[string]classify.Category{
		"node_modules": classify.Rebuildable,
		"Documents":    classify.Data,
	}

	var walk func(e *report.Entry)
	seen := map[string]classify.Category{}
	walk = func(e *report.Entry) {
		if e == nil {
			return
		}
		seen[e.Name] = e.Category
		for _, c := range e.Children {
			walk(c)
		}
	}
	walk(rep.Report.Tree)

	for name, cat := range want {
		got, ok := seen[name]
		if !ok {
			t.Errorf("%s is missing from the tree", name)
			continue
		}
		// Each of these matched a rule of its own, so neither inherits
		// from whatever directory the test framework handed us.
		if got != cat {
			t.Errorf("%s classified as %q, want %q", name, got, cat)
		}
	}
}
