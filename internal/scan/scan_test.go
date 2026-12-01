package scan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// tree builds a directory layout from a map of relative path to byte size.
func tree(t *testing.T, layout map[string]int) string {
	t.Helper()

	root := t.TempDir()
	for rel, size := range layout {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	return root
}

func find(n *Node, name string) *Node {
	if n == nil {
		return nil
	}
	if n.Name == name {
		return n
	}
	for _, c := range n.Children {
		if got := find(c, name); got != nil {
			return got
		}
	}
	return nil
}

func TestWalkTotals(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]int{
		"a.bin":          100,
		"b.bin":          200,
		"sub/c.bin":      300,
		"sub/deep/d.bin": 400,
		"other/e.bin":    50,
	})

	res, err := Walk(context.Background(), root, Options{})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	if res.Bytes != 1050 {
		t.Errorf("Bytes = %d, want 1050", res.Bytes)
	}
	if res.Files != 5 {
		t.Errorf("Files = %d, want 5", res.Files)
	}
	if res.Root.Size != 1050 {
		t.Errorf("root size = %d, want 1050", res.Root.Size)
	}
	// Own counts only the files directly inside, which is what makes a
	// directory's own weight distinguishable from its children's.
	if res.Root.Own != 300 {
		t.Errorf("root own = %d, want 300", res.Root.Own)
	}
}

func TestWalkFoldsChildSizesIntoParents(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]int{
		"sub/one.bin":        1000,
		"sub/deep/two.bin":   2000,
		"sub/deep/three.bin": 3000,
	})

	res, err := Walk(context.Background(), root, Options{})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	sub := find(res.Root, "sub")
	if sub == nil {
		t.Fatal("sub is missing from the tree")
	}
	if sub.Size != 6000 {
		t.Errorf("sub size = %d, want 6000", sub.Size)
	}
	if sub.Own != 1000 {
		t.Errorf("sub own = %d, want 1000", sub.Own)
	}

	deep := find(res.Root, "deep")
	if deep == nil || deep.Size != 5000 {
		t.Errorf("deep = %+v, want size 5000", deep)
	}
}

func TestWalkOrdersChildrenLargestFirst(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]int{
		"small/a.bin":  10,
		"huge/b.bin":   9000,
		"medium/c.bin": 500,
	})

	res, err := Walk(context.Background(), root, Options{})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	want := []string{"huge", "medium", "small"}
	if len(res.Root.Children) != 3 {
		t.Fatalf("got %d children, want 3", len(res.Root.Children))
	}
	for i, w := range want {
		if res.Root.Children[i].Name != w {
			t.Errorf("child %d = %q, want %q", i, res.Root.Children[i].Name, w)
		}
	}
}

func TestWalkIsDeterministic(t *testing.T) {
	t.Parallel()

	// Identical sizes must break the tie the same way every run, or the
	// report reshuffles between two scans of an unchanged disk.
	root := tree(t, map[string]int{
		"aaa/x.bin": 100,
		"bbb/x.bin": 100,
		"ccc/x.bin": 100,
	})

	var first []string
	for i := 0; i < 8; i++ {
		res, err := Walk(context.Background(), root, Options{})
		if err != nil {
			t.Fatalf("Walk: %v", err)
		}
		var got []string
		for _, c := range res.Root.Children {
			got = append(got, c.Name)
		}
		if first == nil {
			first = got
			continue
		}
		for j := range got {
			if got[j] != first[j] {
				t.Fatalf("run %d ordered %v, first run ordered %v", i, got, first)
			}
		}
	}
}

func TestWalkLargestFiles(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]int{
		"a/tiny.bin":   1,
		"b/big.bin":    9000,
		"c/medium.bin": 400,
		"d/small.bin":  20,
	})

	res, err := Walk(context.Background(), root, Options{TopFiles: 2})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	if len(res.Largest) != 2 {
		t.Fatalf("got %d largest files, want 2", len(res.Largest))
	}
	if filepath.Base(res.Largest[0].Path) != "big.bin" {
		t.Errorf("largest = %q", res.Largest[0].Path)
	}
	if res.Largest[0].Size < res.Largest[1].Size {
		t.Error("largest files are not sorted descending")
	}
}

func TestWalkRejectsAFile(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]int{"a.bin": 10})

	if _, err := Walk(context.Background(), filepath.Join(root, "a.bin"), Options{}); !errors.Is(err, ErrNotDirectory) {
		t.Errorf("error = %v, want ErrNotDirectory", err)
	}
}

func TestWalkMissingRoot(t *testing.T) {
	t.Parallel()

	if _, err := Walk(context.Background(), filepath.Join(t.TempDir(), "nope"), Options{}); err == nil {
		t.Error("Walk accepted a path that does not exist")
	}
}

func TestWalkDoesNotFollowSymlinks(t *testing.T) {
	root := tree(t, map[string]int{
		"real/big.bin": 5000,
	})

	link := filepath.Join(root, "link")
	if err := os.Symlink(filepath.Join(root, "real"), link); err != nil {
		// Creating a link needs privilege or developer mode on Windows.
		t.Skipf("cannot create a symlink here: %v", err)
	}

	res, err := Walk(context.Background(), root, Options{})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	// Following it would count the same five kilobytes twice, and a link
	// pointing at an ancestor would never finish at all.
	if res.Bytes >= 10000 {
		t.Errorf("Bytes = %d, the symlinked tree was counted twice", res.Bytes)
	}
	if find(res.Root, "link") != nil {
		t.Error("the symlink was descended into as a directory")
	}
}

func TestWalkRecordsUnreadableDirectories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod does not remove read access on Windows")
	}

	root := tree(t, map[string]int{
		"open/a.bin":   100,
		"closed/b.bin": 100,
	})
	closed := filepath.Join(root, "closed")
	if err := os.Chmod(closed, 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })

	res, err := Walk(context.Background(), root, Options{})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	// A scan of a system drive that stops at the first protected folder
	// has told the user nothing.
	if len(res.Skipped) == 0 {
		t.Error("an unreadable directory was not recorded")
	}
	if res.Bytes < 100 {
		t.Error("the readable half of the tree was lost with the unreadable half")
	}
}

func TestWalkStopsOnCancel(t *testing.T) {
	t.Parallel()

	layout := map[string]int{}
	for i := 0; i < 300; i++ {
		layout[filepath.ToSlash(filepath.Join("d"+string(rune('a'+i%26)), "sub", "f.bin"))] = 1024
	}
	root := tree(t, layout)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	start := time.Now()
	res, err := Walk(ctx, root, Options{})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("Walk took %v with an already cancelled context", elapsed)
	}
	if !res.Partial {
		t.Error("a cancelled scan was not marked partial")
	}
}

func TestWalkReportsProgress(t *testing.T) {
	t.Parallel()

	layout := map[string]int{}
	for i := 0; i < 400; i++ {
		layout[filepath.ToSlash(filepath.Join("dir"+string(rune('a'+i%20)), "f.bin"))] = 4096
	}
	root := tree(t, layout)

	var mu sync.Mutex
	var seen int

	_, err := Walk(context.Background(), root, Options{
		Progress: func(Progress) {
			mu.Lock()
			seen++
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	// Not asserting a count: a fast machine finishes before the first tick.
	// The point is that the callback is safe to pass and never races, which
	// is what -race checks here.
	mu.Lock()
	defer mu.Unlock()
	_ = seen
}

func TestWalkConcurrencyIsBounded(t *testing.T) {
	t.Parallel()

	layout := map[string]int{}
	for i := 0; i < 200; i++ {
		layout[filepath.ToSlash(filepath.Join("d"+string(rune('a'+i%26)), "e", "f.bin"))] = 64
	}
	root := tree(t, layout)

	before := runtime.NumGoroutine()
	if _, err := Walk(context.Background(), root, Options{Workers: 4}); err != nil {
		t.Fatalf("Walk: %v", err)
	}

	// Goroutines must not leak past the end of the walk. An unbounded
	// version of this spawns one per directory and leaves them pending.
	time.Sleep(50 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before+10 {
		t.Errorf("goroutines went from %d to %d", before, after)
	}
}

func TestTrim(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]int{
		"a/b/c/d/e/deep.bin": 1000,
	})

	res, err := Walk(context.Background(), root, Options{})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}

	Trim(res.Root, 2)

	// Trimming hides nodes, it must not lose their bytes.
	if res.Root.Size != 1000 {
		t.Errorf("root size after trim = %d, want 1000", res.Root.Size)
	}
	if find(res.Root, "c") != nil {
		t.Error("a node below the trim depth survived")
	}
	if find(res.Root, "b") == nil {
		t.Error("a node above the trim depth was dropped")
	}
}

func TestEmptyDirectory(t *testing.T) {
	t.Parallel()

	res, err := Walk(context.Background(), t.TempDir(), Options{})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if res.Bytes != 0 || res.Files != 0 {
		t.Errorf("empty scan reported %d bytes in %d files", res.Bytes, res.Files)
	}
	if res.Root == nil {
		t.Error("root node is nil")
	}
}

func TestTrimKeepsEveryByteInSomeNodesOwn(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]int{
		"a/b/c/d/e/deep.bin": 1000,
		"a/shallow.bin":      500,
		"top.bin":            250,
	})

	res, err := Walk(context.Background(), root, Options{})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	Trim(res.Root, 2)

	// The invariant the report depends on: the Own values of the surviving
	// nodes still add up to everything measured. Without the fold, the
	// bytes under the trim depth are in the grand total and in nobody's
	// Own, and the category breakdown silently stops summing to it.
	var own int64
	var walk func(*Node)
	walk = func(n *Node) {
		own += n.Own
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(res.Root)

	if own != res.Bytes {
		t.Errorf("Own values sum to %d, scan measured %d", own, res.Bytes)
	}
}

func TestTrimAtZeroDepthFoldsEverythingIntoTheRoot(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]int{"a/b/c.bin": 400, "d.bin": 100})

	res, err := Walk(context.Background(), root, Options{})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	Trim(res.Root, 0)

	if res.Root.Children != nil {
		t.Error("children survived a trim to depth zero")
	}
	if res.Root.Own != 500 {
		t.Errorf("root Own = %d, want 500", res.Root.Own)
	}
}

func TestTopFilesIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()

	top := newTopFiles(10)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(base int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				top.offer(File{Path: "f", Size: int64(base*200 + j)})
			}
		}(i)
	}
	wg.Wait()

	// The point is the race detector, not the contents: the fast path
	// reads state that the locked path writes, and getting that wrong is
	// invisible everywhere except under -race.
	got := top.sorted()
	if len(got) != 10 {
		t.Fatalf("kept %d files, want 10", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].Size < got[i].Size {
			t.Fatal("kept files are not sorted descending")
		}
	}
	if got[0].Size != 16*200-1 {
		t.Errorf("largest = %d, want %d", got[0].Size, 16*200-1)
	}
}
