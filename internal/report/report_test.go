package report

import (
	"testing"
	"time"

	"github.com/Persik17/diskmap/internal/classify"
	"github.com/Persik17/diskmap/internal/scan"
)

// node builds a scan node without touching a filesystem.
func node(path, name string, depth int, own int64, children ...*scan.Node) *scan.Node {
	n := &scan.Node{Path: path, Name: name, Depth: depth, Own: own, Size: own, Children: children}
	for _, c := range children {
		n.Size += c.Size
	}
	return n
}

func result(root *scan.Node) *scan.Result {
	return &scan.Result{Root: root, Bytes: root.Size, Files: 10, Dirs: 4, Duration: time.Second}
}

func find(e *Entry, name string) *Entry {
	if e == nil {
		return nil
	}
	if e.Name == name {
		return e
	}
	for _, c := range e.Children {
		if got := find(c, name); got != nil {
			return got
		}
	}
	return nil
}

func totalOf(rep Report, cat classify.Category) int64 {
	for _, t := range rep.Categories {
		if t.Category == cat {
			return t.Size
		}
	}
	return 0
}

func TestCategoriesSumToTheScanTotal(t *testing.T) {
	t.Parallel()

	root := node(`C:\proj`, "proj", 0, 100,
		node(`C:\proj\src`, "src", 1, 500),
		node(`C:\proj\node_modules`, "node_modules", 1, 9000,
			node(`C:\proj\node_modules\x`, "x", 2, 1000)),
	)

	rep := Build(result(root), classify.New(), Options{MinShare: 0})

	var sum int64
	for _, c := range rep.Categories {
		sum += c.Size
	}
	// The property the whole package is built around. Counting subtree
	// sizes instead would double node_modules into its project.
	if sum != rep.Total {
		t.Errorf("categories sum to %d, scan total is %d", sum, rep.Total)
	}
}

func TestCategoryIsInherited(t *testing.T) {
	t.Parallel()

	root := node(`C:\proj`, "proj", 0, 0,
		node(`C:\proj\node_modules`, "node_modules", 1, 1000,
			node(`C:\proj\node_modules\lodash`, "lodash", 2, 4000)),
	)

	rep := Build(result(root), classify.New(), Options{MinShare: 0})

	lodash := find(rep.Tree, "lodash")
	if lodash == nil {
		t.Fatal("lodash is missing from the tree")
	}
	// An unrecognised folder inside node_modules is still rebuildable.
	// Without inheritance every package inside would read as unknown and
	// the category total would be a tenth of the truth.
	if lodash.Category != classify.Rebuildable {
		t.Errorf("lodash category = %q, want rebuildable", lodash.Category)
	}
	if got := totalOf(rep, classify.Rebuildable); got != 5000 {
		t.Errorf("rebuildable total = %d, want 5000", got)
	}
}

func TestOwnRuleBeatsInheritance(t *testing.T) {
	t.Parallel()

	root := node(`C:\Users\me\Documents`, "Documents", 0, 0,
		node(`C:\Users\me\Documents\proj`, "proj", 1, 100,
			node(`C:\Users\me\Documents\proj\node_modules`, "node_modules", 2, 8000)),
	)

	rep := Build(result(root), classify.New(), Options{MinShare: 0})

	nm := find(rep.Tree, "node_modules")
	if nm == nil || nm.Category != classify.Rebuildable {
		t.Fatalf("node_modules = %+v, want rebuildable", nm)
	}
	// Otherwise the thing taking the space hides inside the category of
	// the folder that happens to contain it.
	if got := totalOf(rep, classify.Data); got >= 8000 {
		t.Errorf("data total = %d, node_modules was counted as documents", got)
	}
}

func TestReclaimableAddsUpCacheAndRebuildable(t *testing.T) {
	t.Parallel()

	root := node(`C:\x`, "x", 0, 0,
		node(`C:\x\Temp`, "Temp", 1, 1000),
		node(`C:\x\node_modules`, "node_modules", 1, 2000),
		node(`C:\x\Documents`, "Documents", 1, 4000),
		node(`C:\x\Windows`, "Windows", 1, 8000),
	)

	rep := Build(result(root), classify.New(), Options{MinShare: 0})

	if rep.Reclaimable != 3000 {
		t.Errorf("Reclaimable = %d, want 3000", rep.Reclaimable)
	}
	// Overstating this is the one number that would make the tool
	// dishonest, so documents and the system must never be in it.
	if rep.Reclaimable >= 4000 {
		t.Error("data or system bytes leaked into the reclaimable total")
	}
}

func TestBiggestExcludesTheRoot(t *testing.T) {
	t.Parallel()

	root := node(`C:\x`, "x", 0, 0,
		node(`C:\x\big`, "big", 1, 9000),
		node(`C:\x\small`, "small", 1, 10),
	)

	rep := Build(result(root), classify.New(), Options{MinShare: 0})

	if len(rep.Biggest) == 0 {
		t.Fatal("nothing in the ranking")
	}
	// The root is every byte by definition.
	if rep.Biggest[0].Path == rep.Root {
		t.Error("the root is listed as the biggest directory")
	}
	if rep.Biggest[0].Name != "big" {
		t.Errorf("first entry = %q, want big", rep.Biggest[0].Name)
	}
}

func TestBiggestRespectsTopDirs(t *testing.T) {
	t.Parallel()

	var kids []*scan.Node
	for i := 0; i < 20; i++ {
		kids = append(kids, node(`C:\x\d`+string(rune('a'+i)), "d"+string(rune('a'+i)), 1, int64(100*(i+1))))
	}
	rep := Build(result(node(`C:\x`, "x", 0, 0, kids...)), classify.New(), Options{TopDirs: 5, MinShare: 0})

	if len(rep.Biggest) != 5 {
		t.Errorf("got %d entries, want 5", len(rep.Biggest))
	}
}

func TestPruneDropsTinyDirectoriesWithoutLosingBytes(t *testing.T) {
	t.Parallel()

	root := node(`C:\x`, "x", 0, 0,
		node(`C:\x\big`, "big", 1, 10000),
		node(`C:\x\dust`, "dust", 1, 1),
	)

	rep := Build(result(root), classify.New(), Options{MinShare: 0.01})

	if find(rep.Tree, "dust") != nil {
		t.Error("a directory below the threshold survived in the tree")
	}
	// Hidden from the drawing, still counted in the totals.
	if rep.Total != 10001 {
		t.Errorf("Total = %d, want 10001", rep.Total)
	}
}

func TestLargestFilesAreClassified(t *testing.T) {
	t.Parallel()

	res := result(node(`C:\x`, "x", 0, 1000))
	res.Largest = []scan.File{
		{Path: `C:\x\node_modules\huge.pack`, Size: 900},
		{Path: `C:\Users\me\Documents\thesis.pdf`, Size: 800},
	}

	rep := Build(res, classify.New(), Options{MinShare: 0})

	if len(rep.LargestFile) != 2 {
		t.Fatalf("got %d files, want 2", len(rep.LargestFile))
	}
	if rep.LargestFile[0].Category != classify.Rebuildable {
		t.Errorf("first file category = %q", rep.LargestFile[0].Category)
	}
	if rep.LargestFile[1].Category != classify.Data {
		t.Errorf("second file category = %q", rep.LargestFile[1].Category)
	}
}

func TestSharesAddUpToAHundred(t *testing.T) {
	t.Parallel()

	root := node(`C:\x`, "x", 0, 0,
		node(`C:\x\Temp`, "Temp", 1, 2500),
		node(`C:\x\Documents`, "Documents", 1, 7500),
	)

	rep := Build(result(root), classify.New(), Options{MinShare: 0})

	var sum float64
	for _, c := range rep.Categories {
		sum += c.Share
	}
	if sum < 99.5 || sum > 100.5 {
		t.Errorf("shares sum to %v, want about 100", sum)
	}
}

func TestEmptyScan(t *testing.T) {
	t.Parallel()

	rep := Build(result(node(`C:\empty`, "empty", 0, 0)), classify.New(), Options{})

	// The front ends range over these and marshal them to JSON.
	if rep.Categories == nil || rep.Biggest == nil || rep.LargestFile == nil {
		t.Error("an empty report has nil slices")
	}
	if rep.Reclaimable != 0 {
		t.Errorf("Reclaimable = %d on an empty scan", rep.Reclaimable)
	}
}

func TestDeterministicOrdering(t *testing.T) {
	t.Parallel()

	root := node(`C:\x`, "x", 0, 0,
		node(`C:\x\a`, "a", 1, 500),
		node(`C:\x\b`, "b", 1, 500),
		node(`C:\x\c`, "c", 1, 500),
	)

	first := Build(result(root), classify.New(), Options{MinShare: 0})
	for i := 0; i < 10; i++ {
		got := Build(result(root), classify.New(), Options{MinShare: 0})
		for j := range got.Biggest {
			if got.Biggest[j].Path != first.Biggest[j].Path {
				t.Fatal("equal sizes are ordered differently between runs")
			}
		}
		for j := range got.Categories {
			if got.Categories[j].Category != first.Categories[j].Category {
				t.Fatal("categories are ordered differently between runs")
			}
		}
	}
}
